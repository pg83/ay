import json

from tst.make.lib import MakeTest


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

    def test_python2_has_no_flake8(self):
        self.assert_no_python2_flake8()

    def test_python3_default_flake8_and_explicit_ruff(self):
        graph = self.style_graph("PY3_LIBRARY", "STYLE_RUFF(CHECK_FORMAT)\n")
        self.node(graph, "test-results/flake8/meta.json")
        node = self.node(graph, "test-results/ruff/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertIn("check_format=yes", args)
