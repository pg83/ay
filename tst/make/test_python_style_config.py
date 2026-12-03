import json

from tst.make.lib import MakeTest


PYTHON_CONF = "build/conf/python.conf"
PY2_STYLE_CALL = "    STYLE_PY2_FLAKE8()\n"
PY2_STYLE_PEER = "build/external_resources/flake8_py2"
PY2_STYLE_RESOURCE = "FLAKE8_PY2_RESOURCE_GLOBAL"


class PythonStyleConfigTest(MakeTest):
    def setUp(self):
        super().setUp()
        # Use the same simple policy on both backends, including ay before local policy support.
        self.write("peer.policy", "ALLOW .* -> .*\n")
        self.write_tree("build/internal/conf/rules.conf", f"""\
PEERDIRS_RULES_PATH={self.project_name}/peer.policy
macro _PEERDIR_POLICY(Args...) {{
    DEFAULT(E2E_PEER_POLICY allow)
}}
""")
        self.write("answer.py", "ANSWER = 42\n")

    def style_graph(self, module, macros=""):
        self.write("ya.make", f"{module}()\nPY_SRCS(answer.py)\n{macros}END()\n")
        return self.graph("-t", "--add-modules-to-results")

    def assert_no_python2_flake8(self):
        graph = self.style_graph("PY2_LIBRARY", "STYLE_RUFF()\n")
        self.node(graph, "test-results/ruff/meta.json")
        outputs = [output for node in graph["graph"] for output in node["outputs"]]
        self.assertFalse(any("/test-results/py2_flake8/" in output for output in outputs), "unexpected py2_flake8 suite")
        self.assertFalse(PY2_STYLE_RESOURCE in json.dumps(graph), "unexpected Python 2 flake8 resource")

    def test_python2_without_configured_flake8(self):
        config = (self.root / PYTHON_CONF).read_text()
        if PY2_STYLE_CALL in config:
            self.write_tree(PYTHON_CONF, config.replace(PY2_STYLE_CALL, ""))

        self.assert_no_python2_flake8()

    def test_python2_with_configured_flake8(self):
        config = (self.root / PYTHON_CONF).read_text()
        if "macro STYLE_PY2_FLAKE8()" not in config:
            config += """
macro STYLE_PY2_FLAKE8() {
    _ADD_PY_LINTER_CHECK(NAME py2_flake8 WRAPPER_SCRIPT tools/flake8_linter/__main__.py FILE_PROCESSING_TIME $FLAKE8_FILE_PROCESSING_TIME DEFAULT_CONFIGS $PYTHON_LINTERS_DEFAULT_CONFIGS FLAKE_MIGRATIONS_CONFIG $FLAKE_MIGRATIONS_CONFIG EXTRA_PARAMS $FLAKE_EXTRA_PARAMS)
}
"""
        if PY2_STYLE_CALL not in config:
            header = "module PY2_LIBRARY: _LIBRARY {\n"
            self.assertIn(header, config)
            config = config.replace(header, header + PY2_STYLE_CALL, 1)
        self.write_tree(PYTHON_CONF, config)

        # Restore the historical plugin mapping and give it a private graph-only resource.
        plugin = "build/plugins/lib/test_const/__init__.py"
        mapping = (self.root / plugin).read_text()
        self.write_tree(plugin, mapping + f'\nLINTER_TO_GLOBAL_RESOURCES["py2_flake8"] = (("{PY2_STYLE_PEER}", "{PY2_STYLE_RESOURCE}"),)\n')
        self.write_tree(PY2_STYLE_PEER + "/ya.make", "RESOURCES_LIBRARY()\nDECLARE_EXTERNAL_RESOURCE(FLAKE8_PY2 sbr:123456789)\nEND()\n")
        defaults = "build/config/tests/py_style/default_configs.json"
        configs = json.loads((self.root / defaults).read_text())
        configs["py2_flake8"] = configs["flake8"]
        self.write_tree(defaults, json.dumps(configs))

        node = self.node(self.style_graph("PY2_LIBRARY"), "test-results/py2_flake8/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertTrue(any(arg.endswith(f"/{self.project_name}/answer.py") for arg in args))
        self.assertTrue(any(arg.startswith(PY2_STYLE_RESOURCE + "::") for arg in args))

        self.write_tree(PYTHON_CONF, config.replace(PY2_STYLE_CALL, ""))
        self.assert_no_python2_flake8()

    def test_python3_default_flake8_and_explicit_ruff(self):
        graph = self.style_graph("PY3_LIBRARY", "STYLE_RUFF(CHECK_FORMAT)\n")
        self.node(graph, "test-results/flake8/meta.json")
        node = self.node(graph, "test-results/ruff/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertIn("check_format=yes", args)
