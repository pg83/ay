import ast
import os
import re

from tst.make.arcmount import ArcMount, FAST, SLOW, blob_id
from tst.make.lib import MakeTest, ya_tools_conf_supports_tools


PLUGIN = "build/plugins/res.py"
CONFIG = "build/ymake.core.conf"


class YaToolsConfContractTest(MakeTest):
    def require_tool_selection(self):
        if not ya_tools_conf_supports_tools(self.root):
            self.skipTest("YA_TOOLS_CONF has no TOOLS keyword in this configuration")

    def library(self, body):
        self.write("ya.make", f"PY3_LIBRARY()\n{body}\nEND()\n")

    def configure_wrapper(self, wrapper):
        source = (self.root / CONFIG).read_text()
        source, count = re.subn(r"^macro YA_TOOLS_CONF\([^\n]*\) \{\n[\s\S]*?^\}", lambda _: wrapper, source, flags=re.M)
        self.assertEqual(count, 1)
        self.write_tree(CONFIG, source)

    def plugin_function(self, source):
        return next(node for node in ast.parse(source).body if isinstance(node, ast.FunctionDef) and node.name == "_YA_TOOLS_CONF")

    def configure_special_files(self, source, files):
        body = self.plugin_function(source).body
        index = next(i for i, stmt in enumerate(body) if isinstance(stmt, ast.Assign)
                     and isinstance(stmt.targets[0], ast.Name)
                     and stmt.targets[0].id in ("tier_file", "special_files"))
        lines = source.splitlines(keepends=True)
        lines[body[index].lineno - 1:body[index + 1].end_lineno] = [f"""    candidates = {files!r}
    for candidate in candidates:
        location = os.path.join(conf_abs_path, candidate)
        if os.path.isfile(location):
            add_resource_file(location)
"""]
        self.write_tree(PLUGIN, "".join(lines))

    def packed_tool_files(self, graph):
        prefix = "resfs/src/resfs/file/yatools/"
        root = f"{self.project_name}/conf/"
        return [arg[len(prefix):].split("=", 1)[0]
                for node in graph["graph"] for command in node["cmds"] for arg in command["cmd_args"]
                if arg.startswith(prefix) and f"={root}" in arg]

    def test_upstream_special_files(self):
        candidates = ["tools/internal/bst-registry.json", "tools/internal/tiers.json", "tools/internal/ya-tool-registry.json"]
        for name in (*candidates, "tools/internal/unconfigured.json"):
            self.write(f"conf/{name}", "{}\n")
        self.write("conf/ya.conf.json", '{"bottles": {}}\n')
        self.library(f"YA_TOOLS_CONF({self.project_name}/conf)")
        # The upstream revisions name these candidates as literals in the function.
        plugin = self.plugin_function((self.root / PLUGIN).read_text())
        configured = {node.value for node in ast.walk(plugin) if isinstance(node, ast.Constant) and isinstance(node.value, str)}
        expected = [name for name in candidates if name in configured or "/" + name in configured]
        self.assertIn("tools/internal/tiers.json", expected)
        self.assertEqual(self.packed_tool_files(self.graph()), expected)

    def test_configured_special_files_are_filtered_and_sorted(self):
        source = (self.root / PLUGIN).read_text()
        first, last = "assets/a.json", "assets/z.json"
        self.configure_special_files(source, (last, "assets/directory.json", "assets/missing.json", first))
        self.write("conf/ya.conf.json", '{"bottles": {}}\n')
        for name in (first, last, "assets/extra.json", "assets/directory.json/child", "tools/internal/tiers.json",
                     "tools/internal/bst-registry.json", "tools/internal/ya-tool-registry.json"):
            self.write(f"conf/{name}", "{}\n")
        self.write("conf/tools/toolchains/chain.toolchain.json", '{"bottles": {}}\n')
        self.write("conf/tools/tools/parent.tool.json", '{"tool": {"type": "parent"}}\n')
        self.library(f"YA_TOOLS_CONF({self.project_name}/conf)")
        self.assertEqual(self.packed_tool_files(self.graph()), [first, last, "tools/toolchains/chain.toolchain.json", "tools/tools/parent.tool.json"])

    def test_wrapper_forwards_its_expanded_arguments_to_the_plugin(self):
        self.require_tool_selection()
        self.configure_wrapper("""macro _E2E_FORWARD_TOOLS(Root, USE[]) {
    _YA_TOOLS_CONF($Root alpha $USE)
}

macro YA_TOOLS_CONF(Ignored, Dir, USE[]) {
    _E2E_FORWARD_TOOLS($Dir USE $USE zeta)
    RESOURCE_FILES($Dir/sentinel.txt)
}""")
        self.library(f"""SET(CONF_DIR {self.project_name}/conf)
SET(TOOL_NAMES middle alpha)
YA_TOOLS_CONF(skipped ${{CONF_DIR}} USE ${{TOOL_NAMES}})""")
        for name in ("zeta", "skipped", "middle", "alpha"):
            self.write(f"conf/tools/tools/{name}.tool.json", '{"tool": {"type": "parent"}}\n')
        self.write("conf/sentinel.txt", "reached wrapper\n")
        graph = self.graph()
        self.assertEqual(self.packed_tool_files(graph), [f"tools/tools/{name}.tool.json" for name in ("alpha", "middle", "zeta")])
        self.assertTrue(any(f"$(S)/{self.project_name}/conf/sentinel.txt" in node["inputs"] for node in graph["graph"]))

    def test_wrapper_can_omit_the_plugin_call(self):
        self.configure_wrapper("""macro YA_TOOLS_CONF(Dir, TOOLS[]) {
    RESOURCE_FILES($Dir/sentinel.txt)
}""")
        self.library(f"YA_TOOLS_CONF({self.project_name}/conf TOOLS missing)")
        self.write("conf/sentinel.txt", "reached wrapper\n")
        self.write("conf/tools/internal/tiers.json", "{}\n")
        graph = self.graph()
        self.assertEqual(self.packed_tool_files(graph), [])
        self.assertTrue(any(f"$(S)/{self.project_name}/conf/sentinel.txt" in node["inputs"] for node in graph["graph"]))

    def test_wrapper_without_tools_keyword_still_uses_the_active_plugin(self):
        self.require_tool_selection()
        self.configure_wrapper("""macro YA_TOOLS_CONF(Dir) {
    _YA_TOOLS_CONF($Dir)
}""")
        self.library(f"YA_TOOLS_CONF({self.project_name}/conf)")
        self.write("conf/ya.conf.json", "obsolete manifest\n")
        self.write("conf/tools/tools/parent.tool.json", '{"tool": {"type": "parent"}}\n')
        self.assertEqual(self.packed_tool_files(self.graph()), ["tools/tools/parent.tool.json"])

    def test_legacy_plugin_reads_the_manifest_through_a_wrapper_with_keywords(self):
        if ya_tools_conf_supports_tools(self.root):
            self.skipTest("the active YA_TOOLS_CONF uses selective tool configuration")
        self.configure_wrapper("""macro YA_TOOLS_CONF(Dir, TOOLS[]) {
    _YA_TOOLS_CONF($Dir)
}""")
        self.library(f"YA_TOOLS_CONF({self.project_name}/conf TOOLS ignored)")
        self.write("conf/ya.conf.json", '{"bottles": {}}\n')
        self.write("conf/tools/tools/parent.tool.json", '{"tool": {"type": "parent"}}\n')
        graph = self.graph()
        self.assertEqual(self.packed_tool_files(graph), ["tools/tools/parent.tool.json"])
        self.assertTrue(any(f"$(S)/{self.project_name}/conf/ya.conf.json" in node["inputs"] for node in graph["graph"]))

    def test_invalid_selected_tool_json_reports_the_plugin_error(self):
        self.require_tool_selection()
        directory = f"{self.project_name}/conf"
        self.library(f"YA_TOOLS_CONF({directory} TOOLS broken)")
        self.write("conf/tools/tools/broken.tool.json", '{"tool": }\n')
        message = f"_YA_TOOLS_CONF({directory} broken) was not processed properly: Expecting value: line 1 column 10 (char 9). Skip _YA_TOOLS_CONF"
        context = self.autocheck_configure()
        self.assertEqual(context["configure_errors"], {self.project_name: [[message, 0, 0]]})

    def test_plugin_edit_refreshes_cached_file_selection(self):
        source = (self.root / PLUGIN).read_text()
        self.library(f"YA_TOOLS_CONF({self.project_name}/conf)\nRESOURCE_FILES(anchor.txt)")
        self.write("anchor.txt", "keep the library in the graph\n")
        self.write("conf/ya.conf.json", '{"bottles": {}}\n')
        files = ["assets/first.json", "assets/second.json"]
        for name in files:
            self.write(f"conf/{name}", "{}\n")
        flags, env = [], {}
        if self.backend == "ay":
            mount = ArcMount(self.root, self.work)
            mount.commit(self.project)
            flags = ["--tree-index", str(self.work / "index")]
            env = {**mount.environment, "AY_TREE_READS": "1"}

        for name in files:
            with self.subTest(file=name):
                self.configure_special_files(source, (name,))
                if self.backend == "ay":
                    plugin = self.root / PLUGIN
                    object_id = blob_id(plugin)
                    for attr in (FAST, SLOW):
                        os.setxattr(plugin, attr, object_id)

                result = self.make(*flags, env=env)
                self.assertEqual(self.packed_tool_files(self.read_graph(result)), [name])
                if self.backend == "ay":
                    self.assertEqual(result.stderr.splitlines().count(f"tree: read {PLUGIN}"), 1)
                    warm = self.make(*flags, env=env)
                    self.assertEqual(self.packed_tool_files(self.read_graph(warm)), [name])
                    self.assertNotIn(f"tree: read {PLUGIN}", warm.stderr.splitlines())
