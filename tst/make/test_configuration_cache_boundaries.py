from tst.make.lib import MakeTest


class ConfigurationCacheBoundariesTest(MakeTest):

    def test_nested_configuration_macro_declarations_are_rejected(self):
        config = self.root / "build/ymake.core.conf"
        self.write_tree("build/ymake.core.conf", config.read_text() + '''
macro E2E_OUTER() {
    CFLAGS(-DE2E_FIRST=1)
    macro E2E_INNER() {
        CFLAGS(-DE2E_INNER=1)
    }
    CFLAGS(-DE2E_LAST=1)
}
''')
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nE2E_OUTER()\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.assertNotEqual(self.make().returncode, 0)
