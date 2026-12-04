from tst.make.lib import MakeTest, PROJECT


HOST = "default-linux-x86_64"
TARGET = "default-linux-aarch64"
TOOL_OUTPUT = f"$(B)/{PROJECT}/generator/generator"


class PythonProgramToolProducersTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("generator/ya.make", """PY3_PROGRAM(generator)
PY_SRCS(MAIN main.py)
IF (IS_CROSS_TOOLS)
    CFLAGS(-DTOOL_ORIGIN_HOST)
ELSE()
    CFLAGS(-DTOOL_ORIGIN_TARGET)
ENDIF()
END()
""")
        self.write("generator/main.py", 'print("answer = 42")\n')
        self.write("library/ya.make", f"""PY3_LIBRARY()
RUN_PROGRAM({PROJECT}/generator STDOUT_NOAUTO generated.py)
PY_SRCS(generated.py)
END()
""")
        self.write("app/ya.make", f"""PY3_PROGRAM(app)
PY_SRCS(MAIN main.py)
PEERDIR({PROJECT}/library)
END()
""")
        self.write("app/main.py", "print(42)\n")

    def configured_graph(self, *targets, platform=HOST):
        self.write("ya.make", f"RECURSE({' '.join(targets)})\n")
        return self.graph(
            "-k", "--build", "release", "--host-platform", HOST,
            "--target-platform", platform, "--target-platform-build-type", "relwithdebinfo",
            "--target-platform-flag", "DEBUGINFO_LINES_ONLY=yes",
            env={"YA_NO_GEN_RENAMED_RESULTS": "1"},
        )

    @staticmethod
    def tool_links(graph):
        return [node for node in graph["graph"] if TOOL_OUTPUT in node["outputs"]]

    @staticmethod
    def link_args(node):
        return {arg for cmd in node["cmds"] for arg in cmd["cmd_args"]}

    def assert_host_tool(self, graph):
        generated = self.node(graph, "library/generated.py")
        self.assertIn(TOOL_OUTPUT, generated["inputs"])
        self.assertEqual(len(generated["foreign_deps"]["tool"]), 1)
        tool, = [node for node in self.tool_links(graph) if node["uid"] in generated["deps"]]
        self.assertEqual(tool["platform"], HOST)
        self.assertTrue({"-DTOOL_ORIGIN_HOST", "-DNDEBUG", "-fPIC"} <= self.link_args(tool))
        return tool

    def assert_target_tool(self, tool, platform):
        self.assertEqual(tool["platform"], platform)
        self.assertTrue({"-DTOOL_ORIGIN_TARGET", "-UNDEBUG"} <= self.link_args(tool))

    def test_python_tool_is_used_by_a_library_and_by_a_program_using_the_library(self):
        for root in ("library", "app"):
            with self.subTest(root=root):
                graph = self.configured_graph(root)
                tool = self.assert_host_tool(graph)
                self.assertEqual(self.tool_links(graph), [tool])

    def test_program_built_on_its_own_uses_the_target_configuration(self):
        graph = self.configured_graph("generator")
        tool, = self.tool_links(graph)
        self.assert_target_tool(tool, HOST)
        self.assertIn(tool["uid"], graph["result"])

    def test_explicit_target_and_python_tool_keep_distinct_links(self):
        for platform in (HOST, TARGET):
            with self.subTest(platform=platform):
                graph = self.configured_graph("app", "generator", platform=platform)
                host = self.assert_host_tool(graph)
                target, = [node for node in self.tool_links(graph) if node["uid"] != host["uid"]]
                self.assert_target_tool(target, platform)
                self.assertIn(target["uid"], graph["result"])
