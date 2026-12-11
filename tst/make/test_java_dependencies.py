from tst.make.lib import MakeTest, PROJECT


COMMONS = "contrib/java/org/apache/commons/commons-lang3"


class JavaDependenciesTest(MakeTest):
    def test_uberjar_library_classpath_keeps_its_source_closure(self):
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/library)\nEND()\n")
        self.write("Main.java", "public class Main {}\n")
        self.write("library/ya.make", f"JAVA_LIBRARY(library)\nJDK_VERSION(17)\nJAVA_SRCS(Library.java)\nUBERJAR()\nPEERDIR({PROJECT}/leaf)\nEND()\n")
        self.write("library/Library.java", "public class Library {}\n")
        self.write("leaf/ya.make", "JAVA_LIBRARY(leaf)\nJDK_VERSION(17)\nJAVA_SRCS(Leaf.java)\nEND()\n")
        self.write("leaf/Leaf.java", "public class Leaf {}\n")
        node = self.node(self.graph(), "answer.run.cp.jar")
        classpath = next(arg for command in node["cmds"] for arg in command["cmd_args"] if arg.startswith("CLASSPATH="))
        self.assertIn("library.jar", classpath.split("::"))
        self.assertIn("leaf.jar", classpath.split("::"))

    def test_implementation_dependencies_are_hidden_from_transitive_compilation(self):
        peers = {"api": "JAVA_API_PEERDIR", "impl": "JAVA_IMPL_PEERDIR"}
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/library)\nEND()\n")
        self.write("Main.java", "public class Main {}\n")
        self.write("library/ya.make", "JAVA_LIBRARY(library)\nJDK_VERSION(17)\nJAVA_SRCS(Library.java)\n" +
                   "".join(f"{macro}({PROJECT}/{peer})\n" for peer, macro in peers.items()) + "END()\n")
        self.write("library/Library.java", "public class Library {}\n")
        for name in peers:
            self.write(f"{name}/ya.make", f"JAVA_LIBRARY({name})\nJDK_VERSION(17)\nJAVA_SRCS(Value.java)\nEND()\n")
            self.write(f"{name}/Value.java", f"package {name}; public class Value {{}}\n")
        graph = self.graph()
        compile_inputs = self.node(graph, "answer.jar")["inputs"]
        self.assertIn(f"$(B)/{PROJECT}/api/api-interface.jar", compile_inputs)
        self.assertNotIn(f"$(B)/{PROJECT}/impl/impl-interface.jar", compile_inputs)
        runtime_inputs = self.node(graph, "answer.run.cp.jar")["inputs"]
        for name in peers:
            self.assertIn(f"$(B)/{PROJECT}/{name}/{name}.jar", runtime_inputs)

    def test_exclusion_aliases_require_matching_java_module(self):
        self.write("Main.java", "public class Main {}\n")
        self.write("lib/ya.make", f"JAVA_LIBRARY(lib)\nJDK_VERSION(17)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        for declaration, macro in (("JAVA_LIBRARY", "JAVA_RUNTIME_EXCLUDE"),
                                   ("JAVA_LIBRARY", "JAVA_TEST_EXCLUDE"),
                                   ("JAVA_PROGRAM", "JAVA_TEST_EXCLUDE"),
                                   ("JUNIT5", "JAVA_RUNTIME_EXCLUDE")):
            with self.subTest(declaration=declaration, macro=macro):
                self.write("ya.make", f"{declaration}(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/lib)\n{macro}({COMMONS})\nEND()\n")
                self.assertNotEqual(self.make("-t").returncode, 0)

    def test_runtime_and_test_exclusions_filter_matching_classpaths(self):
        self.write("Main.java", "public class Main {}\n")
        self.write("lib/ya.make", f"JAVA_LIBRARY(lib)\nJDK_VERSION(17)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        for declaration, macro, output in (("JAVA_PROGRAM", "JAVA_RUNTIME_EXCLUDE", "answer.run.cp.jar"),
                                           ("JUNIT5", "JAVA_TEST_EXCLUDE", "answer.test.cp.jar")):
            with self.subTest(declaration=declaration):
                self.write("ya.make", f"{declaration}(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/lib)\n{macro}({COMMONS})\nEND()\n")
                graph = self.graph("-t") if declaration == "JUNIT5" else self.graph()
                inputs = self.node(graph, output)["inputs"]
                self.assertNotIn(f"$(B)/{COMMONS}/3.10/commons-lang3-3.10.jar", inputs)

    def test_double_trailing_slash_in_exclusion_does_not_match_a_dependency(self):
        self.write("Main.java", "public class Main {}\n")
        self.write("lib/ya.make", f"JAVA_LIBRARY(lib)\nJDK_VERSION(17)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/lib)\nEXCLUDE({COMMONS}//)\nEND()\n")
        self.assertIn(f"$(B)/{COMMONS}/3.10/commons-lang3-3.10.jar",
                      self.node(self.graph(), "answer.run.cp.jar")["inputs"])

    def test_overlapping_exclusions_preserve_shared_dependencies(self):
        peers = {
            "parent": ("group/upper", "group/lower", "kept"),
            "group/upper": ("group/lower", "leaf"),
            "group/lower": ("leaf", "shared"),
            "kept": ("shared",), "leaf": (), "shared": (),
        }
        for directory, dependencies in peers.items():
            name = directory.rsplit("/", 1)[-1]
            self.write(f"{directory}/ya.make", f"JAVA_LIBRARY({name})\nJDK_VERSION(17)\nJAVA_SRCS(Value.java)\n" +
                       ("PEERDIR(" + " ".join(f"{PROJECT}/{peer}" for peer in dependencies) + ")\n" if dependencies else "") + "END()\n")
            self.write(f"{directory}/Value.java", "public class Value {}\n")
        self.write("Main.java", "public class Main {}\n")
        for suffix in ("", "/"):
            with self.subTest(exclude_suffix=suffix):
                self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/parent)\nEXCLUDE({PROJECT}/group{suffix})\nEND()\n")
                inputs = self.node(self.graph(), "answer.run.cp.jar")["inputs"]
                for directory in peers:
                    name = directory.rsplit("/", 1)[-1]
                    self.assertEqual(f"$(B)/{PROJECT}/{directory}/{name}.jar" in inputs,
                                     directory in ("parent", "kept", "shared"), directory)

    def test_excluded_managed_version_preserves_original_version(self):
        self.write("Main.java", "public class Main {}\n")
        self.write("lib/ya.make", f"JAVA_LIBRARY(lib)\nJDK_VERSION(17)\nJAVA_SRCS(Lib.java)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        self.write("lib/Lib.java", "public class Lib {}\n")
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/lib)\nDEPENDENCY_MANAGEMENT({COMMONS}/3.12.0)\nEXCLUDE({COMMONS}/3.12.0)\nEND()\n")
        inputs = self.node(self.graph(), "answer.run.cp.jar")["inputs"]
        self.assertIn(f"$(B)/{COMMONS}/3.10/commons-lang3-3.10.jar", inputs)
        self.assertNotIn(f"$(B)/{COMMONS}/3.12.0/commons-lang3-3.12.0.jar", inputs)

    def test_explicit_java_target_does_not_publish_excluded_test_dependencies(self):
        makefile = f"PY3TEST()\nTEST_SRCS(test_answer.py)\nDEPENDS({PROJECT}/program)\nEND()\n"
        self.write("test_answer.py", "def test_answer():\n    assert 6 * 7 == 42\n")
        self.write("program/ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/lib)\nEXCLUDE({COMMONS})\nEND()\n")
        self.write("program/Main.java", "public class Main {}\n")
        self.write("lib/ya.make", f"JAVA_CONTRIB(lib)\nLOCAL_JAR(lib.jar)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        (self.project / "lib/lib.jar").write_bytes(b"PK\x05\x06" + b"\0" * 18)
        for mode in ("depends", "recurse", "explicit-first", "explicit-last"):
            with self.subTest(mode=mode):
                self.write("ya.make", makefile + ("RECURSE(program)\n" if mode == "recurse" else ""))
                explicit = mode.startswith("explicit")
                targets = ([PROJECT] if mode == "explicit-last" else []) + ([f"{PROJECT}/program"] if explicit else [])
                graph = self.graph("-t", "--add-modules-to-results", *targets)
                program = self.node(graph, "program/answer.jar")
                self.assertIn(program["uid"], graph["result"])
                self.node(graph, "test-results/py3test/meta.json")
                excluded = {path for node in graph["graph"] for path in node["outputs"]
                            if path.startswith(f"$(B)/{COMMONS}/3.10/") and path.endswith(".jar")}
                self.assertEqual(excluded, set())

    def test_java_depends_uses_each_programs_managed_versions(self):
        self.write("ya.make", "# Test suites are explicit targets.\n")
        for name, peer in (("left", f"{PROJECT}/middle"), ("middle", f"{COMMONS}/3.10"),
                           ("right", f"{COMMONS}/3.12.0")):
            self.write(f"{name}/ya.make", f"JAVA_CONTRIB({name})\nLOCAL_JAR({name}.jar)\nPEERDIR({peer})\nEND()\n")
            (self.project / name / f"{name}.jar").write_bytes(b"PK\x05\x06" + bytes(18))

        versions = {"legacy": "3.10", "modern": "3.12.0"}
        for suite, peers in (("legacy", f"{PROJECT}/left"), ("modern", f"{PROJECT}/left {PROJECT}/right")):
            self.write(f"{suite}/ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\nDEPENDS({PROJECT}/{suite}_app)\nEND()\n")
            self.write(f"{suite}/test_answer.py", "def test_answer(): assert True\n")
            self.write(f"{suite}_app/ya.make", f"JAVA_PROGRAM({suite}_app)\nJDK_VERSION(17)\nUBERJAR()\n"
                       f"JAVA_SRCS(Main.java)\nPEERDIR({peers})\nEND()\n")
            self.write(f"{suite}_app/Main.java", "public class Main { public static void main(String[] args) {} }\n")

        def jars(suites):
            return {f"$(B)/{COMMONS}/{versions[suite]}/commons-lang3-{versions[suite]}{suffix}.jar"
                    for suite in suites for suffix in ("", "-sources")}

        def commons_jars(nodes):
            return {output for node in nodes for output in node["outputs"]
                    if output.startswith(f"$(B)/{COMMONS}/") and output.endswith(".jar")}

        flags = ("-t", "-k", "-DADD_PEERDIRS_GEN_TESTS=yes", "--target-platform=default-linux-x86_64")
        distributed = ("--dist", "--cache-tests", "--output-only-tests")
        add_modules = ("--add-modules-to-results",)

        def check_suites(suites, options):
            graph = self.graph(*flags, *options, *(f"{PROJECT}/{suite}" for suite in suites))
            by_uid = {node["uid"]: node for node in graph["graph"]}
            for suite in suites:
                with self.subTest(suite=suite):
                    test = self.node(graph, f"{suite}/test-results/py3test/meta.json")
                    self.assertEqual(commons_jars(by_uid[uid] for uid in test["deps"]), jars((suite,)))
            self.assertEqual(commons_jars(graph["graph"]), jars(suites))
            self.assertEqual(commons_jars(by_uid[uid] for uid in graph["result"]), jars(suites))

        for options in ((), add_modules, *((option,) for option in distributed), distributed + add_modules):
            with self.subTest(options=options):
                check_suites(("modern",), options)

        for suites in (("modern", "legacy"), ("legacy", "modern")):
            with self.subTest(suites=suites):
                check_suites(suites, distributed + add_modules)

        self.write("filtered/ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\nSIZE(MEDIUM)\nDEPENDS({PROJECT}/modern_app)\nEND()\n")
        self.write("smoke/ya.make", "PY3TEST()\nTEST_SRCS(test_answer.py)\nEND()\n")
        for suite in ("filtered", "smoke"):
            self.write(f"{suite}/test_answer.py", "def test_answer(): assert True\n")

        for options in ((), add_modules):
            with self.subTest(options=options):
                graph = self.graph(*flags, *distributed, "--test-size", "small", *options,
                                   f"{PROJECT}/filtered", f"{PROJECT}/smoke")
                self.node(graph, "smoke/test-results/py3test/meta.json")
                self.assertEqual(commons_jars(graph["graph"]), set())

    def check_filtered_java_depends(self, cases):
        self.write("ya.make", "RECURSE(filtered smoke)\n")
        self.write("filtered/ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\nSIZE(MEDIUM)\nDEPENDS({PROJECT}/app)\nEND()\n")
        self.write("smoke/ya.make", "PY3TEST()\nTEST_SRCS(test_answer.py)\nEND()\n")
        for suite in ("filtered", "smoke"):
            self.write(f"{suite}/test_answer.py", "def test_answer(): assert True\n")
        self.write("app/ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nUBERJAR()\nJAVA_SRCS(Main.java)\n"
                   f"PEERDIR({PROJECT}/lib {COMMONS}/3.12.0)\nEND()\n")
        self.write("app/Main.java", "public class Main { public static void main(String[] args) {} }\n")
        self.write("lib/ya.make", f"JAVA_CONTRIB(lib)\nLOCAL_JAR(lib.jar)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        (self.project / "lib/lib.jar").write_bytes(b"PK\x05\x06" + bytes(18))

        conf = (self.root / "ya.conf").read_text()
        expected = {f"$(B)/{COMMONS}/3.12.0/commons-lang3-3.12.0{suffix}.jar" for suffix in ("", "-sources")}
        flags = ("-t", "-k", "-DADD_PEERDIRS_GEN_TESTS=yes", "--target-platform=default-linux-x86_64",
                 "--dist", "--cache-tests", "--output-only-tests", "--add-modules-to-results", "--test-size=small")
        for config, env, args, keep in cases:
            with self.subTest(config=config, env=env, args=args):
                self.write_tree("ya.conf", f"strip_idle_build_results = {config}\n" + conf)
                graph = self.graph(*flags, *args, env=env)
                self.node(graph, "smoke/test-results/py3test/meta.json")
                outputs = {output for node in graph["graph"] for output in node["outputs"]}
                self.assertNotIn(f"$(B)/{PROJECT}/filtered/test-results/py3test/meta.json", outputs)
                jars = {output for output in outputs if output.startswith(f"$(B)/{COMMONS}/") and output.endswith(".jar")}
                self.assertEqual(jars, expected if keep else set())

    def test_filtered_java_depends_uses_config_and_environment_precedence(self):
        self.check_filtered_java_depends((
            ("false", {}, (), True),
            ("true", {}, (), False),
            ("false", {"YA_STRIP_IDLE_BUILD_RESULTS": "1"}, (), False),
            ("false", {"YA_STRIP_IDLE_BUILD_RESULTS": "T"}, (), False),
            ("true", {"YA_STRIP_IDLE_BUILD_RESULTS": " true"}, (), True),
        ))

    def test_filtered_java_depends_uses_last_cli_option(self):
        on = {"YA_STRIP_IDLE_BUILD_RESULTS": "1"}
        off = {"YA_STRIP_IDLE_BUILD_RESULTS": "0"}
        self.check_filtered_java_depends((
            ("true", on, ("--build-all",), True),
            ("true", on, ("-b",), True),
            ("true", on, ("--no-strip-idle-build-results",), True),
            ("false", off, ("--strip-idle-build-results",), False),
            ("true", on, ("--strip-idle-build-results", "--build-all"), True),
            ("false", off, ("--build-all", "--strip-idle-build-results"), False),
        ))

    def test_java_depends_keeps_native_peers_of_selected_libraries(self):
        self.write("ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\nDEPENDS({PROJECT}/root)\nEND()\n")
        self.write("test_answer.py", "def test_answer(): assert True\n")
        self.write("root/ya.make", f"JAVA_LIBRARY_NON_SPLIT(root)\nJDK_VERSION(17)\nJAVA_SRCS(Root.java)\n"
                   f"PEERDIR({PROJECT}/bridge)\nEND()\n")
        self.write("root/Root.java", "public class Root {}\n")
        self.write("bridge/ya.make", f"JAVA_LIBRARY_NON_SPLIT(bridge)\nJDK_VERSION(17)\nJAVA_SRCS(Bridge.java)\n"
                   f"PEERDIR({PROJECT}/leaf {PROJECT}/native)\nEXCLUDE({COMMONS})\nEND()\n")
        self.write("bridge/Bridge.java", "public class Bridge {}\n")
        self.write("leaf/ya.make", f"JAVA_CONTRIB(leaf)\nLOCAL_JAR(leaf.jar)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        (self.project / "leaf/leaf.jar").write_bytes(b"PK\x05\x06" + bytes(18))
        self.write("native/ya.make", "DLL(native)\nSRCS(value.cpp)\nEND()\n")
        self.write("native/value.cpp", 'extern "C" int value() { return 42; }\n')

        graph = self.graph("-t", "-k", "--dist", "--cache-tests", "--output-only-tests", "--add-modules-to-results",
                           "-DADD_PEERDIRS_GEN_TESTS=yes", "--target-platform=default-linux-x86_64")
        test = self.node(graph, "test-results/py3test/meta.json")
        for output in ("root/root.jar", "bridge/bridge.jar", "leaf/leaf.jar", "native/libnative.so"):
            self.assertIn(self.node(graph, output)["uid"], test["deps"], output)
        self.assertFalse(any(output.startswith(f"$(B)/{COMMONS}/") and output.endswith(".jar")
                             for node in graph["graph"] for output in node["outputs"]))

    def test_python_test_dependency_roots_follow_the_classpath_of_each_jar(self):
        # PyTestSuite.setup_dependencies (devtools/ya/test/test_types/py_test.py) passes the
        # directories of the shared objects BuildPlan.get_target_outputs_by_type finds through the
        # deps of bundle nodes: a jar is compiled against its own classpath, so the program that
        # excludes the native library still reaches it through the peer that compiles against it.
        self.write("ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\nDEPENDS({PROJECT}/app)\nEND()\n")
        self.write("test_answer.py", "def test_answer(): assert True\n")
        self.write("app/ya.make", f"JAVA_PROGRAM(app)\nJDK_VERSION(17)\nJAVA_SRCS(App.java)\n"
                   f"PEERDIR({PROJECT}/middle)\nEXCLUDE({PROJECT}/bridge)\nEND()\n")
        self.write("app/App.java", "public class App {}\n")
        self.write("middle/ya.make", f"JAVA_LIBRARY(middle)\nJDK_VERSION(17)\nJAVA_SRCS(Middle.java)\nPEERDIR({PROJECT}/bridge)\nEND()\n")
        self.write("middle/Middle.java", "public class Middle {}\n")
        self.write("bridge/ya.make", f"JAVA_LIBRARY(bridge)\nJDK_VERSION(17)\nADD_DLLS_TO_JAR()\nJAVA_SRCS(Bridge.java)\n"
                   f"PEERDIR({PROJECT}/native)\nEND()\n")
        self.write("bridge/Bridge.java", "public class Bridge {}\n")
        self.write("native/ya.make", "DLL(native)\nSRCS(value.cpp)\nEND()\n")
        self.write("native/value.cpp", 'extern "C" int value() { return 42; }\n')

        graph = self.graph("-t", "-k", "--dist", "--cache-tests", "--output-only-tests", "--add-modules-to-results",
                           "--target-platform=default-linux-x86_64")
        test = self.node(graph, "test-results/py3test/meta.json")
        args = [arg for command in test["cmds"] for arg in command["cmd_args"]]
        roots = [args[index + 1] for index, arg in enumerate(args) if arg == "--dep-root"]
        self.assertTrue(any(root.startswith("$(") and root.endswith(f"/{PROJECT}/native") for root in roots), roots)

    def test_managed_version_replaces_transitive_version(self):
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/lib)\nDEPENDENCY_MANAGEMENT({COMMONS}/3.12.0)\nEND()\n")
        self.write("Main.java", "public class Main { public static void main(String[] args) {} }\n")
        self.write("lib/ya.make", f"JAVA_LIBRARY(lib)\nJDK_VERSION(17)\nJAVA_SRCS(Lib.java)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        self.write("lib/Lib.java", "public class Lib {}\n")
        graph = self.graph()
        outputs = {path for node in graph["graph"] for path in node["outputs"]}
        self.assertTrue(any(f"/{COMMONS}/3.12.0/" in path and path.endswith(".jar") for path in outputs))

    def test_nearest_version_wins_in_preorder_classpath(self):
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/first {PROJECT}/second)\nEND()\n")
        self.write("Main.java", "public class Main {}\n")
        for directory, peer in (
            ("first", f"{PROJECT}/bridge"),
            ("bridge", f"{COMMONS}/3.12.0"),
            ("second", f"{COMMONS}/3.10"),
        ):
            self.write(f"{directory}/ya.make", f"JAVA_LIBRARY({directory})\nJDK_VERSION(17)\nJAVA_SRCS(Value.java)\nPEERDIR({peer})\nEND()\n")
            self.write(f"{directory}/Value.java", f"package {directory}; public class Value {{}}\n")

        node = self.node(self.graph(), "answer.run.cp.jar")
        classpath, = [arg.removeprefix("CLASSPATH=") for command in node["cmds"]
                      for arg in command["cmd_args"] if arg.startswith("CLASSPATH=")]
        expected = ["first.jar", "bridge.jar", "second.jar", "commons-lang3-3.10.jar"]
        relevant = [jar for jar in classpath.split("::") if jar in expected or jar == "commons-lang3-3.12.0.jar"]
        self.assertEqual(relevant, expected)

    def test_excluded_transitive_dependency(self):
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/lib)\nEXCLUDE({COMMONS})\nEND()\n")
        self.write("Main.java", "public class Main { public static void main(String[] args) {} }\n")
        self.write("lib/ya.make", f"JAVA_LIBRARY(lib)\nJDK_VERSION(17)\nJAVA_SRCS(Lib.java)\nPEERDIR({COMMONS}/3.10)\nEND()\n")
        self.write("lib/Lib.java", "public class Lib {}\n")
        self.node(self.graph(), "answer.jar")

    def test_kotlin_compiler_plugins(self):
        self.write("ya.make", "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nWITH_KOTLIN()\nWITH_KOTLINC_ALLOPEN(annotation=e2e.Open)\nWITH_KOTLINC_NOARG(annotation=e2e.Open)\nWITH_KOTLINC_SERIALIZATION()\nJAVA_SRCS(Answer.kt)\nEND()\n")
        self.write("Answer.kt", "package e2e\nannotation class Open\n@Open class Answer(val value: Int = 42)\n")
        self.node(self.graph(), "answer.jar")

    def test_kapt(self):
        self.write("ya.make", "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nWITH_KOTLIN()\nWITH_KAPT(GENERATE_KOTLIN)\nJAVA_SRCS(Answer.kt)\nEND()\n")
        self.write("Answer.kt", "package e2e\nclass Answer(val value: Int = 42)\n")
        self.node(self.graph(), "answer.jar")
