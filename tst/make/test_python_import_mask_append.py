from tst.make.lib import MakeTest


class PythonImportMaskAppendTest(MakeTest):
    def test_recursive_scalar_append_cannot_expand_a_multiword_import_mask(self):
        config = "build/ymake.core.conf"
        original = (self.root / config).read_text()
        self.write_tree(config, original + "\nE2E_IMPORT_MASK=first.* second.*\n")
        self.write("ya.make", """PY3_LIBRARY()
SET(E2E_IMPORT_MASK prefix.\\$E2E_IMPORT_MASK)
SET_APPEND(NO_CHECK_IMPORTS_FOR_VALUE \\$E2E_IMPORT_MASK)
PY_SRCS(answer.py)
END()
""")
        self.write("answer.py", "ANSWER = 42\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("unexpected multiargument substitution: E2E_IMPORT_MASK", result.stderr)
