from tst.make.lib import MakeTest, PROJECT


SETTERS = (("ENABLE", "yes"), ("DISABLE", "no"))
INITIAL_VALUES = "SET(E2E_A first)\nSET(E2E_B second)\n"
CPP_FLAGS = "CFLAGS(-DE2E_A=${E2E_A} -DE2E_B=${E2E_B})\n"


class BooleanSettersTest(MakeTest):
    def assert_values(self, node, prefix, first, second):
        names = (f"{prefix}E2E_A=", f"{prefix}E2E_B=")
        actual = {arg for cmd in node["cmds"] for arg in cmd["cmd_args"] if arg.startswith(names)}
        self.assertEqual(actual, {names[0] + first, names[1] + second})

    def native(self, statements):
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\n" + statements + CPP_FLAGS + "END()\n")

    def test_native_setters_overwrite_only_the_first_variable(self):
        for setter, value in SETTERS:
            with self.subTest(setter=setter):
                self.native(INITIAL_VALUES + f"{setter}(E2E_A E2E_B)\n")
                self.assert_values(self.node(self.graph(), "answer.cpp.o"), "-D", value, "second")

    def test_java_setters_overwrite_only_the_first_variable(self):
        self.write("tool/ya.make", "JAVA_PROGRAM(generator)\nJDK_VERSION(17)\nJAVA_SRCS(Generator.java)\nEND()\n")
        self.write("tool/Generator.java", """public class Generator {
    public static void main(String[] args) throws Exception {
        java.nio.file.Files.writeString(java.nio.file.Path.of("Generated.java"), "class Generated {}");
    }
}
""")
        for setter, value in SETTERS:
            with self.subTest(setter=setter):
                self.write("ya.make", "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\n" + INITIAL_VALUES
                           + f"{setter}(E2E_A E2E_B)\n"
                           + "JAVAC_FLAGS(-AE2E_A=${E2E_A} -AE2E_B=${E2E_B})\n"
                           + f"RUN_JAVA_PROGRAM(Generator E2E_A=${{E2E_A}} E2E_B=${{E2E_B}} "
                             f"CLASSPATH {PROJECT}/tool OUT Generated.java)\n"
                           + "JAVA_SRCS(Generated.java)\nEND()\n")
                graph = self.graph()
                with self.subTest(command="javac"):
                    self.assert_values(self.node(graph, "answer.jar"), "-A", value, "second")
                with self.subTest(command="generator"):
                    self.assert_values(self.node(graph, "Generated.java"), "", value, "second")

    def test_directory_setters_overwrite_only_the_first_variable(self):
        for name in ("a", "b"):
            self.write(f"{name}/ya.make", f"LIBRARY({name})\nSRCS(value.cpp)\nEND()\n")
            self.write(f"{name}/value.cpp", f"int {name}() {{ return 42; }}\n")
        for setter, value in SETTERS:
            with self.subTest(setter=setter):
                self.write("ya.make", INITIAL_VALUES + f"""{setter}(E2E_A E2E_B)
IF(E2E_A == "{value}")
    RECURSE(a)
ENDIF()
IF(E2E_B == "second")
    RECURSE(b)
ENDIF()
""")
                graph = self.graph()
                with self.subTest(variable="E2E_A"):
                    self.node(graph, "a/value.cpp.o")
                with self.subTest(variable="E2E_B"):
                    self.node(graph, "b/value.cpp.o")

    def test_configuration_module_setters_overwrite_only_the_first_variable(self):
        config = "build/ymake.core.conf"
        original = (self.root / config).read_text()
        marker = "module LIBRARY: _LIBRARY {"
        self.assertEqual(original.count(marker), 1)
        self.write_tree(config, original.replace(marker, marker + """
    SET(E2E_A first)
    SET(E2E_B second)
    ENABLE(E2E_A E2E_B)
    DISABLE(E2E_B E2E_A)"""))
        self.native("")
        self.assert_values(self.node(self.graph(), "answer.cpp.o"), "-D", "yes", "no")

    def test_makefile_setters_keep_the_first_argument_literal(self):
        self.native(INITIAL_VALUES + "SET(E2E_TARGET E2E_A)\nENABLE(${E2E_TARGET} E2E_B)\n")
        self.assert_values(self.node(self.graph(), "answer.cpp.o"), "-D", "first", "second")

    def test_setters_require_a_variable(self):
        for setter, _ in SETTERS:
            with self.subTest(setter=setter):
                self.native(f"{setter}()\n")
                result = self.make()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("need var name", result.stderr)

    def test_setters_reject_a_private_first_argument(self):
        private_writes = "".join(f"{setter}(_PEERDIR_TO_POLICY_OVERRIDE E2E_A)\n" for setter, _ in SETTERS)
        self.write("Answer.java", "class Answer {}\n")
        for module in ("native", "java"):
            with self.subTest(module=module):
                if module == "native":
                    self.native(private_writes)
                else:
                    self.write("ya.make", "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\n"
                               + private_writes + "END()\n")
                result = self.make("-k")
                for setter, _ in SETTERS:
                    self.assertIn(f"{setter} cannot write private variable", result.stderr)

    def test_single_argument_setters_without_global_peer_rules(self):
        self.write_tree("build/internal/conf/rules.conf", "PEERDIRS_RULES_PATH=\n")
        self.native(INITIAL_VALUES + "ENABLE(E2E_A)\nDISABLE(E2E_B)\n")
        self.assert_values(self.node(self.graph(), "answer.cpp.o"), "-D", "yes", "no")
