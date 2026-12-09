from tst.make.lib import MakeTest

LINUX = "--target-platform=default-linux-x86_64"


def args(node):
    return [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)") for cmd in node["cmds"] for arg in cmd["cmd_args"]]


class PySrcsModdirTest(MakeTest):
    """_root_relative (build/plugins/pybuild.py) names a packed source by its path under its
    root: ymake hands the plugin ${MODDIR}/../x.py with ${MODDIR} substituted, and the path
    resolves to the file it names."""

    def test_moddir_relative_source_keeps_its_root_relative_key(self):
        self.write("tests/ya.make", "PY3TEST()\nPY_SRCS(${MODDIR}/../main.py=answer_main)\nTEST_SRCS(test_answer.py)\nEND()\n")
        self.write("tests/test_answer.py", "def test_answer():\n    pass\n")
        self.write("main.py", "print(42)\n")
        self.write("ya.make", "RECURSE(tests)\n")
        graph = self.graph(LINUX)
        packs = [n for n in graph["graph"] if n.get("kv", {}).get("p") == "PR"
                 and any(o.startswith(f"$(B)/{self.project_name}/tests/pyres_") for o in n["outputs"])]
        keys = [command[i + 1] for n in packs for command in [args(n)] for i, arg in enumerate(command) if arg == "--srcx"]
        self.assertIn(f"{self.project_name}/main.py-", keys)
        self.assertFalse(any("${MODDIR}" in key for key in keys))

    def test_set_variable_source_keeps_its_root_relative_key(self):
        self.write("tests/ya.make", f"PY3TEST()\nSET(DATA_DIR {self.project_name}/tests)\nTEST_SRCS(${{DATA_DIR}}/test_answer.py)\nEND()\n")
        self.write("tests/test_answer.py", "def test_answer():\n    pass\n")
        self.write("ya.make", "RECURSE(tests)\n")
        graph = self.graph(LINUX)
        compiled = [command for n in graph["graph"] for command in [args(n)]
                    if any(a.endswith("test_answer.py-") for a in command)]
        self.assertTrue(compiled)
        self.assertTrue(all(f"{self.project_name}/tests/test_answer.py-" in command for command in compiled))
        self.assertFalse(any("${DATA_DIR}" in a for command in compiled for a in command))
