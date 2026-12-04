from tst.make.lib import MakeTest


class PythonImportMaskRecursiveValuesTest(MakeTest):
    def fixture(self, base):
        config = "build/ymake.core.conf"
        original = (self.root / config).read_text()
        self.write_tree(config, original + f"\nE2E_IMPORT_MASK={base}\n")
        self.write("ya.make", """PY3_LIBRARY()
SET(E2E_IMPORT_MASK prefix.\\$E2E_IMPORT_MASK)
SET(NO_CHECK_IMPORTS_FOR_VALUE \\$E2E_IMPORT_MASK)
PY_SRCS(answer.py)
END()
""")
        self.write("answer.py", "ANSWER = 42\n")

    def test_scalar_self_reference_cannot_substitute_a_multiword_import_mask(self):
        self.fixture("first.* second.*")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("unexpected multiargument substitution: E2E_IMPORT_MASK", result.stderr)

    def test_scalar_self_reference_uses_the_inherited_binding(self):
        self.fixture("base.*")
        graph = self.graph()
        masks = [
            arg.split("=", 1)[1]
            for node in graph["graph"]
            for cmd in node["cmds"]
            for arg in cmd["cmd_args"]
            if arg.startswith("py/no_check_imports/")
        ]
        self.assertIn("prefix.base.*", masks)
