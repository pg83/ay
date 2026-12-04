import json
from tst.make.lib import MakeTest, PROJECT, ya_tools_conf_supports_tools


class ToolsConfigurationTest(MakeTest):
    def test_tools_configuration_requires_its_directory(self):
        self.write("ya.make", f"PY3_LIBRARY()\nYA_TOOLS_CONF({PROJECT}/missing)\nEND()\n")
        self.assertNotEqual(self.make().returncode, 0)

    def test_tool_definitions_toolchains_and_resource_aliases(self):
        self.write("ya.make", f"PY3_LIBRARY()\nYA_TOOLS_CONF({PROJECT}/conf/)\nEND()\n")
        selected_tools = ya_tools_conf_supports_tools(self.root)
        formula = f"{PROJECT}/conf/formula.json"
        chain_formula = f"{PROJECT}/conf/chain.json"
        self.write("conf/formula.json", "{}\n")
        self.write("conf/chain.json", "{}\n")
        self.write("conf/ya.conf.json", json.dumps({
            "bottles": {"explicit": {"formula": formula}},
            "simple_tools": {"alias": {"resource": "ay_e2e_alias"}},
        }))
        definitions = {
            "tools/internal/tiers.json": {},
            "tools/internal/ya-tool-registry.json": {},
            "tools/tools/explicit.tool.json": {"tool": {"type": "simple", "definition": {"formula": formula}}},
            "tools/tools/ay_e2e_default.tool.json": {"tool": {"type": "simple", "definition": {}}},
            "tools/tools/nested/inline.tool.json": {"tool": {"type": "simple", "definition": {"formula": {}}}},
            "tools/tools/ignored.tool.json": {"tool": {"type": "bottle"}},
            "tools/toolchains/explicit.toolchain.json": {"bottles": {"explicit": {"formula": chain_formula}}},
            "tools/toolchains/nested/ignored.toolchain.json": {"bottles": {"ignored": {"formula": f"{PROJECT}/conf/missing.json"}}},
        }
        for name, value in definitions.items():
            self.write("conf/" + name, json.dumps(value))
        alias = "build/external_resources/ay_e2e_alias/resources.json"
        default = "build/external_resources/ay_e2e_default/resources.json"
        registry = f"{PROJECT}/conf/tools/internal/ya-tool-registry.json"
        manifest = f"{PROJECT}/conf/ya.conf.json"
        for name in (alias, default):
            self.write_tree(name, "{}\n")
        inputs = {path for node in self.graph()["graph"] for path in node["inputs"]}
        nested = "tools/toolchains/nested/ignored.toolchain.json"
        expected = {formula, chain_formula, default, *(f"{PROJECT}/conf/{name}" for name in definitions if name != nested)}
        absent = {f"{PROJECT}/conf/{nested}"}
        if selected_tools:
            absent.update((alias, manifest))
        else:
            expected.update((alias, manifest))
            expected.remove(registry)
            absent.add(registry)
        for name in sorted(expected):
            with self.subTest(input=name):
                self.assertIn("$(S)/" + name, inputs)
        for name in sorted(absent):
            with self.subTest(input=name):
                self.assertNotIn("$(S)/" + name, inputs)

    def test_tools_configuration_without_a_manifest(self):
        self.write("ya.make", f"PY3_LIBRARY()\nYA_TOOLS_CONF({PROJECT}/conf)\nEND()\n")
        config = "conf/tools/tools/parent.tool.json"
        self.write(config, '{"tool": {"type": "parent"}}')
        result = self.make()
        if ya_tools_conf_supports_tools(self.root):
            graph = self.read_graph(result)
            self.assertTrue(any(f"$(S)/{PROJECT}/{config}" in node["inputs"] for node in graph["graph"]))
        else:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("ya.conf.json", result.stderr)

    def test_tools_configuration_checks_selected_names(self):
        if not ya_tools_conf_supports_tools(self.root):
            self.skipTest("YA_TOOLS_CONF has no TOOLS keyword in this configuration")
        self.write("conf/README", "")
        for name, message in (
            ("missing", "missing.tool.json"),
            ("nested/tool", "must not contain path separators"),
        ):
            with self.subTest(tool=name):
                self.write("ya.make", f"PY3_LIBRARY()\nYA_TOOLS_CONF({PROJECT}/conf TOOLS {name})\nEND()\n")
                result = self.make()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(message, result.stderr)

    def test_empty_tool_selection_collects_all_tool_definitions(self):
        if not ya_tools_conf_supports_tools(self.root):
            self.skipTest("YA_TOOLS_CONF has no TOOLS keyword in this configuration")
        self.write("ya.make", f"PY3_LIBRARY()\nYA_TOOLS_CONF({PROJECT}/conf TOOLS ${{UNSET_TOOLS}})\nEND()\n")
        configs = ("conf/tools/tools/parent.tool.json", "conf/tools/tools/nested/child.tool.json")
        for config in configs:
            self.write(config, '{"tool": {"type": "parent"}}')
        inputs = {path for node in self.graph()["graph"] for path in node["inputs"]}
        self.assertFalse({f"$(S)/{PROJECT}/{config}" for config in configs} - inputs)

    def test_tool_configuration_resources_are_linked_into_the_python_program(self):
        config = "conf/tools/tools/parent.tool.json"
        self.write(config, '{"tool": {"type": "parent"}}')
        self.write("conf/ya.conf.json", '{"bottles": {}}')
        self.write("direct.txt", "direct resource\n")
        self.write("main.py", "def main(): return 0\n")
        self.write("ya.make", f"""
PY3_PROGRAM(answer)
RESOURCE_FILES(direct.txt)
YA_TOOLS_CONF({PROJECT}/conf)
PY_SRCS(MAIN main.py)
END()
""")
        graph = self.graph()
        binary = self.node(graph, "answer")
        config_objects = set()
        direct_objects = set()
        for node in graph["graph"]:
            if not any(path.startswith(f"$(B)/{PROJECT}/objcopy_") for path in node["outputs"]):
                continue
            if f"$(S)/{PROJECT}/{config}" in node["inputs"]:
                config_objects.add(node["uid"])
            if f"$(S)/{PROJECT}/direct.txt" in node["inputs"]:
                direct_objects.add(node["uid"])
        self.assertEqual(len(config_objects), 2)
        self.assertEqual(len(config_objects.intersection(binary["deps"])), 1)
        self.assertEqual(len(direct_objects), 1)
        self.assertFalse(direct_objects.intersection(binary["deps"]))

    def test_depends_builds_program_with_selected_tool_configuration(self):
        if not ya_tools_conf_supports_tools(self.root):
            self.skipTest("YA_TOOLS_CONF has no TOOLS keyword in this configuration")
        self.write("ya.make", f"EXECTEST()\nDEPENDS({PROJECT}/tool {PROJECT}/other)\nRUN(echo answer)\nEND()\n")
        self.write("other/ya.make", "PROGRAM(other)\nSRCS(main.cpp)\nEND()\n")
        self.write("other/main.cpp", "int main() { return 0; }\n")
        self.write("tool/ya.make", f"""
PY3_PROGRAM(answer)
ONLY_TAGS(PY3_BIN PY3_BIN_LIB)
SET(TOOLS_LIST parent ay_e2e_selected parent)
YA_TOOLS_CONF({PROJECT}/conf TOOLS ${{TOOLS_LIST}})
PY_SRCS(MAIN main.py)
END()
""")
        self.write("tool/main.py", "def main(): return 0\n")
        self.write("conf/ya.conf.json", "obsolete manifest\n")
        self.write("conf/tools/tools/parent.tool.json", '{"tool": {"type": "parent"}}')
        self.write("conf/tools/tools/ay_e2e_selected.tool.json", '{"tool": {"type": "simple"}}')
        self.write("conf/tools/tools/skipped.tool.json", "unselected config\n")
        self.write("conf/tools/tools/nested/skipped.tool.json", "unselected nested config\n")
        self.write("conf/tools/toolchains/chain.toolchain.json", json.dumps({
            "bottles": {"chain": {"formula": f"{PROJECT}/conf/chain.json"}},
        }))
        self.write("conf/chain.json", "{}\n")
        formula = "build/external_resources/ay_e2e_selected/resources.json"
        self.write_tree(formula, "{}\n")
        graph = self.graph("-t", "--add-modules-to-results")
        suite = self.node(graph, "test-results/exectest/meta.json")
        for output in ("tool/answer", "other/other"):
            self.assertIn(self.node(graph, output)["uid"], suite["deps"])
        tool_outputs = {
            path for node in graph["graph"] if node["uid"] in suite["deps"]
            for path in node["outputs"] if path.startswith(f"$(B)/{PROJECT}/tool/")
        }
        self.assertEqual(tool_outputs, {f"$(B)/{PROJECT}/tool/answer"})
        inputs = {path for node in graph["graph"] for path in node["inputs"]}
        configs = (
            "chain.json", "tools/tools/parent.tool.json", "tools/tools/ay_e2e_selected.tool.json", "tools/toolchains/chain.toolchain.json",
        )
        self.assertFalse({f"$(S)/{formula}", *(f"$(S)/{PROJECT}/conf/{name}" for name in configs)} - inputs)
        absent = ("ya.conf.json", "tools/tools/skipped.tool.json", "tools/tools/nested/skipped.tool.json")
        self.assertFalse({f"$(S)/{PROJECT}/conf/{name}" for name in absent} & inputs)
