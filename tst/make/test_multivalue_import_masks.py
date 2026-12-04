from tst.make.lib import MakeTest, plain_stderr


class MultivalueImportMasksTest(MakeTest):
    def test_global_multivalue_import_mask_causes_a_resource_dependency_loop(self):
        self.write("ya.make", "PY3_LIBRARY()\nPY_SRCS(answer.py)\nEND()\n")
        self.write("answer.py", "ANSWER = 42\n")

        # The command-line mask also applies to resource tools and their dependencies.
        result = self.make("-DNO_CHECK_IMPORTS_FOR_VALUE=first.* second.*")

        self.assertNotEqual(result.returncode, 0)
        self.assertRegex(plain_stderr(result), r"Loop \d+ \(size: \d+, bad\):[^\n]*\blibrary/cpp/resource\b")
        self.assertEqual(len(result.stdout), 0, "configure failure produced graph output")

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
