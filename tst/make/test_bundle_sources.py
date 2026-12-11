from tst.make.lib import MakeTest, PROJECT


class BundleSourcesTest(MakeTest):
    def consumer(self):
        self.write("ya.make", f"LIBRARY()\nBUNDLE({PROJECT}/subject NAME bundled)\nRESOURCE(bundled /bundled)\nEND()\n")

    def test_static_library_bundle_targets_are_configuration_errors(self):
        self.consumer()
        self.write("subject/ya.make", "LIBRARY(answer)\nSRCS(answer.cpp)\nEND()\n")
        self.write("subject/answer.cpp", "int answer() { return 42; }\n")
        self.assertNotEqual(self.make().returncode, 0)

    def test_suffix_bundles_rename_the_selected_artifact(self):
        self.write("ya.make", f"LIBRARY()\nBUNDLE({PROJECT}/subject SUFFIX .extra NAME bundled)\nRESOURCE(bundled /bundled)\nEND()\n")
        self.write("subject/ya.make", "PROGRAM(subject)\nSRCS(main.cpp)\nCOPY_FILE(extra.txt subject.extra)\nRESOURCE(subject.extra /extra)\nEND()\n")
        self.write("subject/main.cpp", "int main() { return 0; }\n")
        self.write("subject/extra.txt", "42\n")
        graph = self.graph()
        bundled = self.node(graph, "bundled")
        args = [arg.replace("$(BUILD_ROOT)", "$(B)")
                for command in bundled["cmds"] for arg in command["cmd_args"]]
        self.assertEqual(args[-2:], [f"$(B)/{PROJECT}/subject/subject.extra", f"$(B)/{PROJECT}/bundled"])
        self.assertIn(self.node(graph, "subject/subject")["uid"], bundled["deps"])

    def test_java_program_bundle_output_takes_the_runnable_result(self):
        # The ${result:TARGET} of BUNDLE_OUTPUT_IMPL (build/ymake.core.conf) is a directory dep
        # resolved as a tool dep is (TGeneralParser, devtools/ymake/general_parser.cpp): the
        # final module of a JAVA_PROGRAM is its runnable classpath jar.
        self.write("ya.make", f"UNION()\nBUNDLE_OUTPUT({PROJECT}/subject subject.run.cp.jar.cplst)\nEND()\n")
        self.write("subject/ya.make", "JAVA_PROGRAM(subject)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nEND()\n")
        self.write("subject/Main.java", "public class Main {}\n")
        graph = self.graph()
        bundled, = (node for node in graph["graph"] if node["outputs"] == [f"$(B)/{PROJECT}/subject.run.cp.jar.cplst"])
        args = [arg.replace("$(BUILD_ROOT)", "$(B)")
                for command in bundled["cmds"] for arg in command["cmd_args"]]
        self.assertEqual(args[args.index("--result") + 1], f"$(B)/{PROJECT}/subject/subject.run.cp.jar")

    def test_renamed_bundle_output_is_a_direct_link_input(self):
        self.write("ya.make", f"""PROGRAM(driver)
SRCS(main.cpp)
BUNDLE_OUTPUT({PROJECT}/subject abi_internalized.a RENAME unused.data)
BUNDLE_OUTPUT({PROJECT}/subject abi_internalized.a RENAME cached.a)
COPY_FILE(direct.in direct.a)
SET_APPEND(LDFLAGS -Wl,--no-undefined)
IF (USE_BUNDLE_LINK_FLAG == yes)
    SET_APPEND(LDFLAGS ${{input:"cached.a"}})
ENDIF()
END()
""")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.write("direct.in", "!<arch>\n")
        self.write("subject/ya.make", """YQL_INTERNALIZED_LIBRARY_FAT(abi)
YQL_EXPORT_SYMBOLS(answer)
SRCS(abi.cpp)
END()
""")
        self.write("subject/abi.cpp", 'extern "C" int answer() { return 42; }\n')

        def args(command):
            return [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
                    for arg in command["cmd_args"]]

        prefix = f"$(B)/{PROJECT}/"
        cached, direct, obj, unused = (prefix + name for name in ("cached.a", "direct.a", "main.cpp.o", "unused.data"))
        script = "$(S)/build/scripts/bundle_output.py"
        for flag in ("yes", "no"):
            with self.subTest(use_bundle_link_flag=flag):
                graph = self.graph("--dist", "-DNOUTIL=yes", f"-DUSE_BUNDLE_LINK_FLAG={flag}")
                archive = self.node(graph, "subject/abi.a")
                bundle = self.node(graph, "cached.a")
                driver = self.node(graph, "driver")
                self.assertIs(archive, self.node(graph, "subject/abi_internalized.a"))
                self.assertEqual(bundle["outputs"], [cached])
                self.assertIn(archive["uid"], bundle["deps"])
                self.assertCountEqual(bundle["inputs"], [archive["outputs"][0], script])
                self.assertEqual(args(bundle["cmds"][0])[1:],
                                 [script, "--result", archive["outputs"][0], "--name", "abi_internalized.a", "--output", cached])
                self.assertEqual(driver["outputs"], [prefix + "driver"])
                self.assertIn(driver["uid"], graph["result"])
                self.assertNotIn(bundle["uid"], graph["result"])

                linker, = (args(cmd) for cmd in driver["cmds"]
                           if any(arg.endswith("/link_exe.py") for arg in cmd["cmd_args"]))
                self.assertNotIn(unused, linker)
                self.assertNotIn(unused, driver["inputs"])
                self.assertIn("-Wl,--no-undefined", linker)
                self.assertIn(direct, driver["inputs"])
                self.assertIn(self.node(graph, "direct.a")["uid"], driver["deps"])
                self.assertIn(cached, driver["inputs"])
                self.assertIn(bundle["uid"], driver["deps"])
                self.assertEqual([arg for arg in linker if arg in (cached, direct, obj)], [cached, direct, obj])

    def test_missing_bundle_modules_are_configuration_errors(self):
        self.consumer()
        self.assertNotEqual(self.make().returncode, 0)

    def test_bundle_modules_without_an_artifact_are_configuration_errors(self):
        self.consumer()
        self.write("subject/ya.make", "RESOURCES_LIBRARY()\nDECLARE_EXTERNAL_RESOURCE(E2E_MARK sbr:123456789)\nEND()\n")
        self.assertNotEqual(self.make().returncode, 0)
