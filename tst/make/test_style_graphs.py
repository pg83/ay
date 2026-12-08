import json
import re

from tst.make.arcmount import ArcMount
from tst.make.lib import MakeTest, PROJECT, xfail_on_ay


ADS_STYLE_CONF = "build/internal/conf/project_specific/ads.conf"
LINT_FIELDS = "build/plugins/_dart_fields.py"
LINT_CONSTANTS = "build/plugins/lib/test_const/__init__.py"


def lint_option(node, flag):
    args = next(cmd["cmd_args"] for cmd in node["cmds"] if "run_custom_lint" in cmd["cmd_args"])
    return [value.replace("$(SOURCE_ROOT)", "$(S)") for option, value in zip(args, args[1:]) if option == flag]


class MapsStyleGraphsTest(MakeTest):
    project_name = "maps__ay_e2e__"

    def test_cpp_linter_merges_proto_languages(self):
        project = self.project_name
        self.write("java/ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({project}/schema)\nEND()\n")
        self.write("java/Main.java", "public class Main {}\n")
        self.write("native/ya.make", f"PROGRAM(answer)\nSRCS(main.cpp)\nPEERDIR({project}/schema)\nEND()\n")
        self.write("native/main.cpp", "int main() { return 0; }\n")
        self.write("schema/ya.make", f"PROTO_LIBRARY()\nSRCS(answer.proto)\nGENERATE_ENUM_SERIALIZATION(answer.pb.h)\nSET(CPP_LINTERS_DEFAULT_CONFIGS {project}/configs.json)\nSTYLE_CPP_MAPS()\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3";\npackage e2e;\nenum Answer { UNKNOWN = 0; VALUE = 42; }\n')
        self.write("configs.json", json.dumps({"clang_format_18_vanilla": project + "/.clang-format"}))
        self.write(".clang-format", "BasedOnStyle: WebKit\n")
        for order in ("java native", "native java"):
            with self.subTest(order=order):
                self.write("ya.make", f"RECURSE({order})\n")
                graph = self.graph("-t", "--target-platform=default-linux-x86_64", "--target-platform-build-type=relwithdebinfo", "--host-platform=default-linux-x86_64", "--target-platform-tests", "--add-modules-to-results", "--target-platform-flag=ADD_PEERDIRS_GEN_TESTS=yes")
                node = self.node(graph, "schema/test-results/clang_format_18_vanilla/meta.json")
                args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
                self.assertEqual(any(arg.startswith("JAVA_PROTOC_RESOURCE_GLOBAL::") for arg in args), order.startswith("java"))

    def test_cpp_linter_on_java_proto_uses_java_resources(self):
        project = self.project_name
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({project}/schema)\nEND()\n")
        self.write("Main.java", "public class Main {}\n")
        self.write("schema/ya.make", f"PROTO_LIBRARY()\nSRCS(answer.proto)\nGENERATE_ENUM_SERIALIZATION(answer.pb.h)\nSET(CPP_LINTERS_DEFAULT_CONFIGS {project}/configs.json)\nSTYLE_CPP_MAPS()\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3";\npackage e2e;\nenum Answer { UNKNOWN = 0; VALUE = 42; }\n')
        self.write("configs.json", json.dumps({"clang_format_18_vanilla": project + "/.clang-format"}))
        self.write(".clang-format", "BasedOnStyle: WebKit\n")
        graph = self.graph("-t", "--target-platform=default-linux-x86_64", "--target-platform-build-type=relwithdebinfo", "--host-platform=default-linux-x86_64", "--target-platform-tests", "--add-modules-to-results", "--target-platform-flag=ADD_PEERDIRS_GEN_TESTS=yes")
        node = self.node(graph, "schema/test-results/clang_format_18_vanilla/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertTrue(any(arg.startswith("JAVA_PROTOC_RESOURCE_GLOBAL::") for arg in args))

    def test_maps_cpp_style(self):
        self.write("ya.make", f"LIBRARY()\nSRCS(answer.cpp)\nSET(CPP_LINTERS_DEFAULT_CONFIGS {self.project_name}/configs.json)\nSTYLE_CPP_MAPS()\nEND()\n")
        self.write("configs.json", json.dumps({"clang_format_18_vanilla": self.project_name + "/.clang-format"}))
        self.write(".clang-format", "BasedOnStyle: WebKit\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        graph = self.graph("-t")
        node = self.node(graph, "test-results/clang_format_18_vanilla/meta.json")
        self.assertEqual(lint_option(node, "--extra-param"), [
            "custom_clang_format=maps/tools/clang-format", "custom_clang_format_bin=clang-format",
        ])


class YtCppStyleGraphsTest(MakeTest):
    project_name = "yabs__ay_e2e__"

    def setUp(self):
        super().setUp()
        self.write("format/.clang-format", "BasedOnStyle: WebKit\n")
        self.style = f"SET(MODULE_COMMON_CONFIGS_DIR {self.project_name}/format)\nSTYLE_CPP_YT(CONFIG_TYPE .clang-format)\n"

    def assert_tool(self, graph, module, artifact, params):
        prefix = f"{module}/" if module else ""
        module_path = f"{self.project_name}/{module}" if module else self.project_name
        node = self.node(graph, prefix + "test-results/clang_format_yt/meta.json")
        self.assertEqual(lint_option(node, "--config"), [f"$(S)/{self.project_name}/format/.clang-format"])
        with self.subTest(field="parameters"):
            self.assertEqual(lint_option(node, "--extra-param"), params)
        with self.subTest(field="tool dependency"):
            self.assertEqual(lint_option(node, "--depends"), sorted([module_path, artifact]))
            producers = [candidate for candidate in graph["graph"] if f"$(B)/{artifact}" in candidate["outputs"]]
            self.assertEqual(len(producers), 1, artifact)
            self.assertIn(producers[0]["uid"], node["deps"])
        return node

    def test_yt_style_uses_upstream_dependency(self):
        self.write("ya.make", f"LIBRARY()\nSRCS(answer.cpp)\n{self.style}END()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        graph = self.graph("-t")
        packaged = "ads/core/tools/clang_format"
        if (self.root / packaged / "ya.make").is_file():
            self.assert_tool(graph, "", f"{packaged}/core-tools-clang_format.final.pkg.fake", [
                f"custom_clang_format={packaged}", "custom_clang_format_bin=clang-format",
            ])
        else:
            compiled = "ads/core/contrib/libs/clang16/tools/clang-format"
            self.assert_tool(graph, "", f"{compiled}/clang-format", [f"custom_clang_format={compiled}"])

    def test_configured_tool_dependency_and_parameters_reach_cpp_and_java(self):
        conf = (self.root / ADS_STYLE_CONF).read_text()
        conf, changes = re.subn(r"(?m)^    _ADD_CPP_LINTER_CHECK\(.*\)$", "    E2E_FORMAT_CHECK($CONFIG_TYPE)", conf)
        self.assertEqual(changes, 1)
        self.write_tree(ADS_STYLE_CONF, conf + """
macro E2E_FORMAT_CHECK(Type) {
    _ADD_CPP_LINTER_CHECK(NAME clang_format_yt WRAPPER_SCRIPT tools/cpp_style_checker/wrapper.py DEPENDS $E2E_FORMAT_TOOL CONFIG_TYPE $Type EXTRA_PARAMS custom_clang_format=$E2E_FORMAT_TOOL custom_clang_format_bin=$E2E_FORMAT_BIN mode=strict)
}
""")
        self.write("ya.make", "RECURSE(cpp java)\n")
        self.write("cpp/answer.cpp", "int answer() { return 42; }\n")
        self.write("java/Answer.java", "public class Answer {}\n")
        self.write("java/answer.h", "#pragma once\n")
        modules = {
            "cpp": ("LIBRARY()\nSRCS(answer.cpp)\n", "answer.cpp"),
            "java": ("JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\n", "answer.h"),
        }
        for module, (declaration, _) in modules.items():
            tool = f"tool-{module}"
            name = f"format-{module}"
            self.write(f"{module}/ya.make", declaration + f"SET(E2E_FORMAT_TOOL {self.project_name}/{tool})\n"
                       f"SET(E2E_FORMAT_BIN {name})\n" + self.style + "END()\n")
            self.write(f"{tool}/ya.make", f"PROGRAM({name})\nSRCS(main.cpp)\nEND()\n")
            self.write(f"{tool}/main.cpp", "int main() { return 0; }\n")
        graph = self.graph("-t")
        for module, (_, file) in modules.items():
            with self.subTest(module=module):
                tool = f"{self.project_name}/tool-{module}"
                name = f"format-{module}"
                params = [f"custom_clang_format={tool}", f"custom_clang_format_bin={name}", "mode=strict"]
                node = self.assert_tool(graph, module, f"{tool}/{name}", params)
                self.assertIn(f"$(S)/{self.project_name}/{module}/{file}", node["inputs"])


class WebfreshCppStylePolicyTest(MakeTest):
    project_name = "quality/webfresh__ay_e2e__"

    def test_custom_path_uses_configured_prefixes(self):
        project = self.project_name
        self.write("ya.make", f"LIBRARY()\nSRCS(answer.cpp)\nSET(CPP_LINTERS_DEFAULT_CONFIGS {project}/configs.json)\nSTYLE_CPP_MAPS()\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.write("configs.json", json.dumps({"clang_format_18_vanilla": project + "/.clang-format"}))
        self.write(".clang-format", "BasedOnStyle: WebKit\n")
        policy = (self.root / LINT_FIELDS).read_text().split("_CUSTOM_CLANG_FORMAT_ALLOWED_PATHS = (", 1)[1].split(")", 1)[0]
        result = self.make("-t")
        if "quality/webfresh" in policy:
            node = self.node(self.read_graph(result), "test-results/clang_format_18_vanilla/meta.json")
            self.assertEqual(lint_option(node, "--config"), [f"$(S)/{project}/.clang-format"])
            self.assertIn("maps/tools/clang-format/maps-tools-clang-format.final.pkg.fake", lint_option(node, "--depends"))
        else:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("custom clang-format is not allowed", result.stderr.lower())
            self.assertIn(project, result.stderr)


class CppStylePolicyEditTest(MakeTest):
    tree_index_compared = False

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/_dart_fields.py at run time")
    def test_prefix_edits_change_the_verdict_with_a_warm_tree_index(self):
        self.write("ya.make", f"LIBRARY()\nSRCS(answer.cpp)\nSET(CPP_LINTERS_DEFAULT_CONFIGS {PROJECT}/configs.json)\nSTYLE_CPP_MAPS()\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.write("configs.json", json.dumps({"clang_format_18_vanilla": PROJECT + "/.clang-format"}))
        self.write(".clang-format", "BasedOnStyle: WebKit\n")
        original = (self.root / LINT_FIELDS).read_text()
        self.write_tree(LINT_FIELDS, original)
        flags = ["-t"]
        env = {}
        if self.backend == "ay":
            mount = ArcMount(self.root, self.work)
            mount.commit(self.project)
            mount.edit(self.root, self.root / LINT_FIELDS)
            flags += ["--tree-index", str(self.work / "index")]
            env = {**mount.environment, "AY_TREE_READS": "1"}

        def assert_denied():
            result = self.make(*flags, env=env)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("custom clang-format is not allowed", result.stderr.lower())

        assert_denied()
        assignment = "_CUSTOM_CLANG_FORMAT_ALLOWED_PATHS = ("
        self.assertIn(assignment, original)
        self.write_tree(LINT_FIELDS, original.replace(assignment, assignment + f'\n        "{PROJECT}",', 1))
        if self.backend == "ay":
            mount.edit(self.root, self.root / LINT_FIELDS)
        for _ in range(2):
            result = self.make(*flags, env=env)
            node = self.node(self.read_graph(result), "test-results/clang_format_18_vanilla/meta.json")
            self.assertIn("custom_clang_format_bin=clang-format", lint_option(node, "--extra-param"))
        if self.backend == "ay":
            self.assertNotIn(f"tree: read {LINT_FIELDS}", result.stderr)
        self.write_tree(LINT_FIELDS, original)
        if self.backend == "ay":
            mount.edit(self.root, self.root / LINT_FIELDS)
        assert_denied()


class StyleGraphsTest(MakeTest):
    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_cpp_style_uses_configured_global_resources(self):
        constants = (self.root / LINT_CONSTANTS).read_text()
        constants, changes = re.subn(
            r"(?m)^    CppLinterName\.ClangFormat: .*CLANG_FORMAT_RESOURCE.*,$",
            "    CppLinterName.ClangFormat: (('build/external_resources/black', BLACK_RESOURCE),),",
            constants,
        )
        self.assertEqual(changes, 1)
        self.write_tree(LINT_CONSTANTS, constants)
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nPEERDIR(build/platform/clang/clang-format)\nSTYLE_CPP()\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        node = self.node(self.graph("-t"), "test-results/clang_format/meta.json")
        self.assertEqual({resource.split("::")[0] for resource in lint_option(node, "--global-resource")}, {"BLACK_RESOURCE_GLOBAL"})

    def test_uservices_current_directory_linters(self):
        self.write_tree("build/conf/autoincludes.json", json.dumps([PROJECT]))
        self.write("linters.make.inc", "USRV_STYLE_JSON_CURRENT_DIRECTORY()\nUSRV_STYLE_YAML_CURRENT_DIRECTORY()\n")
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.write("answer.json", '{"answer":42}\n')
        self.write("answer.yaml", "answer: 42\n")
        self.write("nested/ignored.json", '{"ignored":true}\n')
        self.write("nested/ignored.yaml", "ignored: true\n")
        graph = self.graph("-t")
        commands = json.dumps([node["cmds"] for node in graph["graph"]
                               if "yamlfmt" in json.dumps(node["cmds"]) or "clang_format_json" in json.dumps(node["cmds"])])
        for name in ("answer.json", "answer.yaml"):
            self.assertIn(f"/{PROJECT}/{name}", commands)
        self.assertNotIn("ignored.json", commands)
        self.assertNotIn("ignored.yaml", commands)

    def test_yql_style(self):
        self.write("ya.make", "LIBRARY()\nNO_RUNTIME()\nSTYLE_YQL(DIRS_RECURSE queries)\nEND()\n")
        self.write("value.yql", "SELECT 42;\n")
        self.write("queries/nested/answer.yql", "SELECT 42;\n")
        self.write("queries/nested/ignored.json", "{}\n")
        node = self.node(self.graph("-t"), "test-results/yqlfmt/meta.json")
        resources = lint_option(node, "--global-resource")
        self.assertEqual([resource.split("::")[0] for resource in resources], ["YQL_LINT_RESOURCE_GLOBAL"] * 2)
        commands = json.dumps(node["cmds"])
        self.assertIn(f"/{PROJECT}/value.yql", commands)
        self.assertIn(f"/{PROJECT}/queries/nested/answer.yql", commands)
        self.assertNotIn("ignored.json", commands)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_explicit_lint_uses_registry_peers_and_filters_module_resources(self):
        constants = (self.root / LINT_CONSTANTS).read_text()
        self.write_tree(LINT_CONSTANTS, constants + """
LINTER_TO_GLOBAL_RESOURCES[CustomExplicitLinterName.Yqlfmt] = (
    ('build/external_resources/ruff', RUFF_RESOURCE),
    ('build/external_resources/black', BLACK_RESOURCE),
)
""")
        core = "build/ymake.core.conf"
        self.write_tree(core, (self.root / core).read_text() + """
macro E2E_CUSTOM_LINT() {
    _ADD_CUSTOM_EXPLICIT_LINTER_CHECK(NAME yqlfmt WRAPPER_SCRIPT tools/yqlfmt_linter/wrapper.py FILES value.yql)
}
""")
        self.write_tree("build/conf/autoincludes.json", json.dumps([f"{PROJECT}/auto"]))
        self.write("auto/linters.make.inc", "USRV_STYLE_YQL_CURRENT_DIRECTORY()\n")
        self.write("ya.make", "RECURSE(direct custom auto)\n")
        for directory, style in (("direct", "STYLE_YQL()"), ("custom", "E2E_CUSTOM_LINT()"), ("auto", "")):
            self.write(f"{directory}/ya.make", f"LIBRARY()\nNO_RUNTIME()\nPEERDIR(build/external_resources/yql-lint)\n{style}\nEND()\n")
            self.write(f"{directory}/value.yql", "SELECT 42;\n")

        graph = self.graph("-t", "--dist", "--target-platform=default-linux-x86_64",
                           "--target-platform-build-type=relwithdebinfo", "--target-platform-tests")
        for directory in ("direct", "custom", "auto"):
            with self.subTest(directory=directory):
                node = self.node(graph, f"{directory}/test-results/yqlfmt/meta.json")
                resources = lint_option(node, "--global-resource")
                self.assertEqual([resource.split("::")[0] for resource in resources],
                                 ["BLACK_RESOURCE_GLOBAL", "RUFF_RESOURCE_GLOBAL"] * 2)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_explicit_lint_registry_accepts_custom_names_and_empty_resource_lists(self):
        constants = (self.root / LINT_CONSTANTS).read_text()
        self.write_tree(LINT_CONSTANTS, constants + """
LINTER_TO_GLOBAL_RESOURCES.update({
    CustomExplicitLinterName.ClangFormatJson: (('build/external_resources/black', BLACK_RESOURCE),),
    'e2e_custom': (('build/external_resources/ruff', RUFF_RESOURCE),),
    'e2e_no_resources': (),
})
""")
        core = "build/ymake.core.conf"
        self.write_tree(core, (self.root / core).read_text() + f"""
macro E2E_RESOURCE_LINT(Name) {{
    _ADD_CUSTOM_EXPLICIT_LINTER_CHECK(NAME $Name WRAPPER_SCRIPT {PROJECT}/lint.py FILES value.json)
}}
""")
        self.write("ya.make", """\
LIBRARY()
NO_RUNTIME()
PEERDIR(build/external_resources/yql-lint)
STYLE_JSON()
E2E_RESOURCE_LINT(e2e_custom)
E2E_RESOURCE_LINT(e2e_no_resources)
E2E_RESOURCE_LINT(e2e_unregistered)
END()
""")
        self.write("value.json", "{}\n")
        self.write("lint.py", "pass\n")
        graph = self.graph("-t")
        for name, keys in (
            ("clang_format_json", ["BLACK_RESOURCE_GLOBAL"]),
            ("e2e_custom", ["RUFF_RESOURCE_GLOBAL"]),
        ):
            with self.subTest(linter=name):
                node = self.node(graph, f"test-results/{name}/meta.json")
                self.assertEqual([r.split("::")[0] for r in lint_option(node, "--global-resource")], keys * 2)

        empty = self.node(graph, "test-results/e2e_no_resources/meta.json")
        unregistered = self.node(graph, "test-results/e2e_unregistered/meta.json")
        resources = lint_option(empty, "--global-resource")
        self.assertEqual(resources, lint_option(unregistered, "--global-resource"))
        keys = [r.split("::")[0] for r in resources]
        for key in ("BLACK_RESOURCE_GLOBAL", "RUFF_RESOURCE_GLOBAL", "YQL_LINT_RESOURCE_GLOBAL"):
            self.assertEqual(keys.count(key), 2)

    def test_recursive_yaml_and_json_style(self):
        self.write("ya.make", "LIBRARY()\nRESOURCE(value.json /value)\nSTYLE_JSON(DIRS_RECURSE configs)\nCOLLECT_YAML_LINT_SRCS(DIRS_RECURSE configs EXCLUDE **/ignored.yaml)\nSTYLE_YAML_WITH_CONFIG()\nEND()\n")
        self.write("value.json", '{"answer":42}\n')
        self.write("configs/nested/answer.yaml", "answer: 42\n")
        self.write("configs/nested/ignored.yaml", "answer: 42\n")
        self.write("configs/nested/t.yaml", "answer: 42\n")
        self.write("configs/nested/answer.json", '{"answer":42}\n')
        graph = self.graph("-t")
        commands = json.dumps([node.get("cmds", []) for node in graph["graph"]])
        self.assertIn("yamlfmt", commands)
        self.assertIn("clang_format_json", commands)
        yaml_commands = json.dumps([node.get("cmds", []) for node in graph["graph"] if "yamlfmt" in json.dumps(node.get("cmds", []))])
        self.assertIn(f"/{PROJECT}/configs/nested/answer.yaml", yaml_commands)
        self.assertIn(f"/{PROJECT}/configs/nested/t.yaml", yaml_commands)
        self.assertNotIn("ignored.yaml", yaml_commands)
        self.assertNotIn("answer.json", yaml_commands)

    def test_yaml_style_config(self):
        self.write("ya.make", f"LIBRARY()\nRESOURCE(answer.yaml /answer)\nCOLLECT_YAML_LINT_SRCS()\nSET(MODULE_COMMON_CONFIGS_DIR {PROJECT}/config)\nSTYLE_YAML_WITH_CONFIG(CONFIG_TYPE .yamlfmt.yml)\nEND()\n")
        self.write("answer.yaml", "answer: 42\n")
        self.write("config/.yamlfmt.yml", "formatter:\n  type: basic\n")
        graph = self.graph("-t")
        commands = json.dumps([node.get("cmds", []) for node in graph["graph"] if "yamlfmt" in json.dumps(node.get("cmds", []))])
        self.assertIn(f"/{PROJECT}/answer.yaml", commands)
        self.assertIn(f"/{PROJECT}/config/.yamlfmt.yml", commands)

    def test_cpp_linter_on_java_proto_lints_headers(self):
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/schema)\nEND()\n")
        self.write("Main.java", "public class Main {}\n")
        self.write("schema/ya.make", f"PROTO_LIBRARY()\nSRCS(answer.proto)\nSET(CPP_LINTERS_DEFAULT_CONFIGS {PROJECT}/configs.json)\nSTYLE_CPP()\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3";\npackage e2e;\nenum Answer { UNKNOWN = 0; VALUE = 42; }\n')
        self.write("schema/answer.h", "#pragma once\n")
        self.write("configs.json", json.dumps({"clang_format": PROJECT + "/.clang-format"}))
        self.write(".clang-format", "BasedOnStyle: WebKit\n")
        graph = self.graph("-t", "--target-platform=default-linux-x86_64", "--target-platform-build-type=relwithdebinfo", "--host-platform=default-linux-x86_64", "--target-platform-tests", "--add-modules-to-results", "--target-platform-flag=ADD_PEERDIRS_GEN_TESTS=yes")
        node = self.node(graph, "schema/test-results/clang_format/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertTrue(any(arg.endswith(f"/{PROJECT}/schema/answer.h") for arg in args))
