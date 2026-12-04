from tst.make.lib import MakeTest, PROJECT


class JavaNoAutoSourcesTest(MakeTest):
    def generated_sources(self, sources):
        self.write("ya.make", (
            "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\n"
            f"RUN_PROGRAM({PROJECT}/tool OUT_NOAUTO Generated.java)\n"
            f"RUN_PROGRAM({PROJECT}/tool OUT_NOAUTO Selected.txt)\n"
            f"RUN_PROGRAM({PROJECT}/tool OUT_NOAUTO Unused.txt)\n"
            f"RUN_PROGRAM({PROJECT}/tool STDOUT_NOAUTO Redirected.java)\n"
            f"{sources}\nEND()\n"
        ))
        self.write("Answer.java", "public class Answer {}\n")
        self.write("tool/ya.make", "PROGRAM(generator)\nSRCS(main.cpp)\nEND()\n")
        self.write("tool/main.cpp", "int main() { return 0; }\n")
        return self.graph()

    def assert_jar_uses(self, graph, output):
        jar = self.node(graph, "answer.jar")
        producer = self.node(graph, output)
        full = f"$(B)/{PROJECT}/{output}"
        self.assertIn(full, jar["inputs"])
        self.assertIn(producer["uid"], jar["deps"])
        prepare, = [cmd["cmd_args"] for cmd in jar["cmds"]
                    if any(arg.endswith("/prepare_jar_build.py") for arg in cmd["cmd_args"])]
        self.assertIn(full, [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in prepare])
        return producer

    def test_module_input_extension_accepts_noauto_java(self):
        graph = self.generated_sources("")
        self.assert_jar_uses(graph, "Generated.java")
        self.assertNotIn(f"$(B)/{PROJECT}/Selected.txt", self.node(graph, "answer.jar")["inputs"])

    def test_java_srcs_selects_declared_noauto_outputs(self):
        graph = self.generated_sources("JAVA_SRCS(RESOURCES FILES ${BINDIR}/Selected.txt)")
        self.assert_jar_uses(graph, "Selected.txt")
        jar = self.node(graph, "answer.jar")
        unused = f"$(B)/{PROJECT}/Unused.txt"
        self.assertNotIn(unused, jar["inputs"])
        self.assertFalse(any(unused in node["outputs"] for node in graph["graph"]))

    def test_redirected_noauto_java_is_a_module_input(self):
        graph = self.generated_sources("")
        node = self.assert_jar_uses(graph, "Redirected.java")
        self.assertIn(
            f"$(B)/{PROJECT}/Redirected.java",
            [cmd.get("stdout", "").replace("$(BUILD_ROOT)", "$(B)") for cmd in node["cmds"]],
        )
