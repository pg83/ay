from tst.make.lib import MakeTest


def command_args(node, script):
    commands = (
        [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in cmd["cmd_args"]]
        for cmd in node["cmds"]
    )
    args, = (args for args in commands if any(arg.endswith("/" + script) for arg in args))
    return args


class YqlInternalizedLibraryTest(MakeTest):
    def library(self, name, extra=""):
        self.write(f"{name}/ya.make", f"LIBRARY({name})\nSRCS({name}.cpp)\n{extra}END()\n")
        self.write(f"{name}/{name}.cpp", f"int {name}() {{ return 1; }}\n")

    def wrapper(self):
        project = self.project_name
        self.write("ya.make", f"PROGRAM(driver)\nSRCS(main.cpp)\nPEERDIR({project}/wrapper)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.write("wrapper/ya.make", f"""YQL_INTERNALIZED_LIBRARY(wrapper)
SET(WRAPPER_RESOURCE_DEFAULT 123456781)
SET(WRAPPER_RESOURCE_RELWITHDEBINFO 123456782)
PEERDIR({project}/middle)
SRCS(wrapper.cpp)
END()
""")
        self.write("wrapper/wrapper.cpp", "int wrapper() { return 2; }\n")
        self.library("middle", f"PEERDIR({project}/leaf)\n")
        self.library("leaf")

    def assert_inputs_from(self, node, *producers):
        for producer in producers:
            self.assertIn(producer["uid"], node["deps"])
            self.assertIn(producer["outputs"][0], node["inputs"])

    def test_source_fallback_restores_sources_and_nested_peers(self):
        self.wrapper()
        graph = self.graph("-DBUILD_YQL_FROM_SOURCES=yes")
        wrapper = self.node(graph, "wrapper/libwrapper.a")
        self.assert_inputs_from(wrapper, self.node(graph, "wrapper/wrapper.cpp.o"))
        leaf = self.node(graph, "leaf/libleaf.a")
        middle = self.node(graph, "middle/libmiddle.a")
        driver = self.node(graph, "driver")
        self.assert_inputs_from(driver, leaf, middle, wrapper)
        archives = [arg.removeprefix("$(B)/") for arg in command_args(driver, "link_exe.py") if arg.endswith(".a")]
        expected = [n["outputs"][0].removeprefix("$(B)/") for n in (leaf, middle, wrapper)]
        self.assertEqual([arg for arg in archives if arg in expected], expected)
        self.assertFalse(any(out.endswith("/wrapper.prebuilt.a") for n in graph["graph"] for out in n["outputs"]))

    def test_prebuilt_archive_is_copied_without_source_peers(self):
        self.wrapper()
        graph = self.graph("--build=relwithdebinfo")
        fetch = self.node(graph, "wrapper/wrapper.prebuilt.a")
        args = command_args(fetch, "fetch_from_sandbox.py")
        self.assertEqual(args[args.index("--resource-id") + 1], "123456782")
        self.assertNotIn("--executable", args)
        wrapper = self.node(graph, "wrapper/libwrapper.a")
        self.assertEqual(command_args(wrapper, "fs_tools.py")[-3:], ["copy", fetch["outputs"][0], wrapper["outputs"][0]])
        self.assert_inputs_from(wrapper, fetch)
        self.assert_inputs_from(self.node(graph, "driver"), wrapper)
        prefix = f"$(B)/{self.project_name}/"
        outputs = [out.removeprefix(prefix) for n in graph["graph"] for out in n["outputs"] if out.startswith(prefix)]
        self.assertFalse(any(out.startswith(("middle/", "leaf/")) or out.startswith("wrapper/wrapper.cpp.") for out in outputs))

    def test_fat_archive_exports_and_bundles_both_outputs(self):
        project = self.project_name
        self.write("ya.make", f"""PACKAGE()
BUNDLE({project}/fat NAME archive.a)
BUNDLE_OUTPUT({project}/fat abi_internalized.a RENAME internalized.a)
END()
""")
        self.write("fat/ya.make", f"""YQL_INTERNALIZED_LIBRARY_FAT(abi)
YQL_EXPORT_SYMBOLS(first)
YQL_EXPORT_SYMBOLS(second third)
SRCS(abi.cpp)
PEERDIR({project}/middle {project}/another)
END()
""")
        self.write("fat/abi.cpp", 'extern "C" void first() {}\n')
        self.library("middle", f"PEERDIR({project}/leaf)\nGLOBAL_SRCS(globals.cpp)\n")
        self.write("middle/globals.cpp", 'extern "C" void second() {}\n')
        self.library("leaf")
        self.write("leaf/leaf.cpp", 'extern "C" void third() {}\n')
        self.library("another")
        graph = self.graph()
        fat = self.node(graph, "fat/abi.a")
        self.assertIs(fat, self.node(graph, "fat/abi_internalized.a"))
        self.assertEqual(fat["outputs"], [f"$(B)/{project}/fat/{name}" for name in ("abi.a", "abi_internalized.a")])
        args = command_args(fat, "internalize_library.py")
        self.assertEqual(args[args.index("--output") + 1], fat["outputs"][1])
        self.assertEqual(args[args.index("--output-alias") + 1], fat["outputs"][0])
        self.assertEqual(args[args.index("--exports") + 1:args.index("--global-inputs")], ["first", "second", "third"])

        own = self.node(graph, "fat/abi.cpp.pic.o")
        globals_archive = self.node(graph, "middle/libmiddle.global.a")
        dependencies = [self.node(graph, f"{name}/lib{name}.a") for name in ("leaf", "middle", "another")]
        self.assert_inputs_from(fat, own, globals_archive, *dependencies)
        globals_args = [arg.removeprefix("$(B)/") for arg in args[args.index("--global-inputs") + 1:args.index("--dependency-inputs")]]
        self.assertLess(globals_args.index(own["outputs"][0].removeprefix("$(B)/")),
                        globals_args.index(globals_archive["outputs"][0].removeprefix("$(B)/")))
        dep_args = args[args.index("--dependency-inputs") + 1:args.index("--ya-end-command-file")]
        self.assertEqual([arg for arg in dep_args if arg.startswith(f"$(B)/{project}/")],
                         [node["outputs"][0] for node in dependencies])

        for output, script in (("archive.a", "fs_tools.py"), ("internalized.a", "bundle_output.py")):
            copies = [n for n in graph["graph"] if f"$(B)/{project}/{output}" in n["outputs"] and fat["uid"] in n["deps"]]
            bundle, = copies
            self.assert_inputs_from(bundle, fat)
            self.assertIn(fat["outputs"][0], command_args(bundle, script))

    def test_ubsan_rejects_internalized_archives(self):
        for declaration, settings, message in (
            ("YQL_INTERNALIZED_LIBRARY(abi)", "SET(ABI_RESOURCE_UBSAN 123456784)",
             "Internalized archives are incompatible with UBSan vptr checks"),
            ("YQL_INTERNALIZED_LIBRARY_FAT(abi)", "YQL_EXPORT_SYMBOLS(first)",
             "Internalized libraries are incompatible with UBSan vptr checks"),
        ):
            with self.subTest(declaration=declaration):
                self.write("ya.make", f"{declaration}\n{settings}\nEND()\n")
                result = self.make("-DSANITIZER_TYPE=undefined")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(message, result.stderr)

    def test_fat_archive_is_not_a_peerdir_library(self):
        self.write("ya.make", f"PROGRAM(driver)\nSRCS(main.cpp)\nPEERDIR({self.project_name}/fat)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.write("fat/ya.make", "YQL_INTERNALIZED_LIBRARY_FAT(abi)\nYQL_EXPORT_SYMBOLS(first)\nEND()\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("module types are incompatible", result.stderr)
