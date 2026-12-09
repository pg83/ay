from tst.make.lib import MakeTest

LINUX = "--target-platform=default-linux-x86_64"


def args(node):
    return [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)") for cmd in node["cmds"] for arg in cmd["cmd_args"]]


class GoAntlrTest(MakeTest):
    """RUN_ANTLR4_GO (build/ymake.core.conf) runs ANTLR4 for Go into the build directory of a
    GO_LIBRARY; the lexer, the parser and the visitor it names in lower case are Go
    sources of the module."""

    def test_generated_go_sources_reach_the_archive(self):
        self.write("ya.make", "GO_LIBRARY()\nRUN_ANTLR4_GO(\n    Conditions.g4\n    -package\n    parser\n    VISITOR\n)\nEND()\n")
        self.write("Conditions.g4", "grammar Conditions;\nr : ;\n")
        graph = self.graph(LINUX)
        prefix = f"$(B)/{self.project_name}/"
        names = ["conditions_lexer.go", "conditions_parser.go", "conditions_visitor.go", "conditions_base_visitor.go"]
        generator = self.node(graph, "conditions_lexer.go")
        self.assertEqual(generator["outputs"], [prefix + name for name in names])
        command = args(generator)
        self.assertIn("-Dlanguage=Go", command)
        self.assertEqual(command[command.index("-o") + 1], prefix.rstrip("/"))
        self.assertIn("-visitor", command)
        self.assertIn("-no-listener", command)
        archive = next(n for n in graph["graph"] if n.get("kv", {}).get("p") == "GO" and any(o.startswith(prefix) for o in n["outputs"]))
        for name in names:
            self.assertIn(prefix + name, archive["inputs"])
        self.assertIn(generator["uid"], archive["deps"])
