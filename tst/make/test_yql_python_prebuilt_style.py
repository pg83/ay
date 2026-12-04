from tst.make.lib import MakeTest
from tst.make.test_style_graphs import lint_option


CLANG_FORMAT = "CLANG_FORMAT_RESOURCE_GLOBAL"
YMAKE_PYTHON3 = "YMAKE_PYTHON3_RESOURCE_GLOBAL"
RESOURCE_ID = "123456789"


class YqlPythonPrebuiltStyleTest(MakeTest):
    project_name = "yql/essentials/python_udf__ay_e2e__"

    def setUp(self):
        super().setUp()
        conf = (self.root / "build/conf/project_specific/yql_udf.conf").read_text()
        if "module PREBUILT_YQL_PYTHON3_UDF:" not in conf:
            self.skipTest("requires the configured PREBUILT_YQL_PYTHON3_UDF module")

    def wrapper(self, directory=""):
        self.write(f"{directory}ya.make", f"""PREBUILT_YQL_PYTHON3_UDF(answer)
SET(ANSWER_RESOURCE_DEFAULT {RESOURCE_ID})
SRCS(answer.cpp)
UDF_NO_PROBE()
END()
""")
        self.write(f"{directory}answer.cpp", "int answer() { return 42; }\n")

    @staticmethod
    def resources(node, tool):
        args = next(cmd["cmd_args"] for cmd in node["cmds"] if tool in cmd["cmd_args"])
        return {value.split("::")[0] for flag, value in zip(args, args[1:]) if flag == "--global-resource"}

    def test_cached_wrapper_autoincludes_formatter_without_files(self):
        self.wrapper()
        style = self.node(self.graph("-t"), "test-results/clang_format/meta.json")
        project = f"$(S)/{self.project_name}"
        self.assertIn(project, style["inputs"])
        lint_args = next(cmd["cmd_args"] for cmd in style["cmds"] if "run_custom_lint" in cmd["cmd_args"])
        self.assertFalse(any(arg.replace("$(SOURCE_ROOT)", "$(S)").startswith(project + "/") for arg in lint_args))
        self.assertEqual(lint_option(style, "--config"), ["$(S)/yql/essentials/.clang-format"])
        self.assertEqual(self.resources(style, "run_custom_lint"), {CLANG_FORMAT})

        graph = self.graph()
        copy = self.node(graph, "libanswer.so")
        resource = self.node(graph, "libanswer.so.prebuilt")
        self.assertIn(copy["uid"], graph["result"])
        self.assertIn(resource["outputs"][0], copy["inputs"])
        self.assertIn(resource["uid"], copy["deps"])

    def test_cached_dependency_validates_resource_with_bare_link_peers(self):
        self.wrapper("cached/")
        self.write("ya.make", f"PACKAGE()\nPEERDIR({self.project_name}/cached)\nEND()\n")
        graph = self.graph("-t", "--add-modules-to-results", "-DADD_PEERDIRS_GEN_TESTS=yes")
        validation = self.node(graph, "cached/test-results/validate_resource/meta.json")
        self.assertEqual(self.resources(validation, "run_check"), {CLANG_FORMAT, YMAKE_PYTHON3})
        self.assertTrue(any(RESOURCE_ID in cmd["cmd_args"] for cmd in validation["cmds"]))

    def test_source_fallback_compiles_declared_files_and_preserves_autoinclude(self):
        self.wrapper("wrapper/")
        self.write("direct/ya.make", "YQL_PYTHON3_UDF(answer)\nSRCS(answer.cpp)\nUDF_NO_PROBE()\nEND()\n")
        self.write("direct/answer.cpp", "int answer() { return 42; }\n")
        self.write("ya.make", "RECURSE(wrapper direct)\n")
        sources = "-DBUILD_YQL_FROM_SOURCES=yes"
        graph = self.graph("-t", sources)
        outputs = {output for node in graph["graph"] for output in node["outputs"]}
        style = self.node(graph, "wrapper/test-results/clang_format/meta.json")
        self.assertIn(f"$(S)/{self.project_name}/wrapper/answer.cpp", style["inputs"])
        self.assertNotIn(f"$(B)/{self.project_name}/direct/test-results/clang_format/meta.json", outputs)

        graph = self.graph(sources)
        obj = self.node(graph, "wrapper/answer.cpp.pic.o")
        link = self.node(graph, "wrapper/libanswer.so")
        self.assertIn(obj["uid"], link["deps"])
        self.assertNotIn(f"$(B)/{self.project_name}/wrapper/libanswer.so.prebuilt", link["inputs"])

    def test_cached_wrapper_respects_style_guard(self):
        self.wrapper()
        graph = self.graph("-t", "--add-modules-to-results", "-DSKIP_YQL_STYLE_CPP=yes")
        outputs = {output for node in graph["graph"] for output in node["outputs"]}
        self.assertNotIn(f"$(B)/{self.project_name}/test-results/clang_format/meta.json", outputs)
        self.node(graph, "test-results/validate_resource/meta.json")
