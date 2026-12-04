from tst.make.lib import MakeTest


class PythonImportMaskSelfReferencesTest(MakeTest):
    def test_self_referencing_import_mask_configuration_is_rejected(self):
        config = "build/ymake.core.conf"
        original = (self.root / config).read_text()
        self.write_tree(config, original + "\nE2E_IMPORT_MASK=$E2E_IMPORT_MASK\n")
        self.write("ya.make", "PY3_PROGRAM(answer)\nNO_CHECK_IMPORTS($E2E_IMPORT_MASK)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("main.py", "print(42)\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("self-contradictory variable definition (E2E_IMPORT_MASK)", result.stderr)

    def test_unused_self_referencing_configuration_is_not_evaluated(self):
        config = "build/ymake.core.conf"
        original = (self.root / config).read_text()
        self.write_tree(config, original + "\nE2E_UNUSED_MASK=$E2E_UNUSED_MASK\n")
        self.write("ya.make", "PY3_PROGRAM(answer)\nNO_CHECK_IMPORTS(optional.*)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("main.py", "print(42)\n")
        self.node(self.graph("-t"), "test-results/import_test/meta.json")
