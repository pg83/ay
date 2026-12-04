from tst.make.lib import MakeTest


class MultivalueImportMasksTest(MakeTest):
    def test_recursive_multivalue_import_mask_is_rejected(self):
        self.write("ya.make", """PY3_LIBRARY()
NO_CHECK_IMPORTS($E2E_IMPORT_MASK extra.*)
SET(E2E_IMPORT_MASK \\$E2E_IMPORT_MASK first.* second.*)
PY_SRCS(answer.py)
END()
""")
        self.write("answer.py", "ANSWER = 42\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("self-contradictory variable definition (E2E_IMPORT_MASK)", result.stderr)
