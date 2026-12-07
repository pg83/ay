from tst.make.lib import MakeTest


class ConfigurationValueBoundariesTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")

    def test_malformed_root_configuration_is_ignored(self):
        self.write_tree("ya.conf", "[flags\n")
        self.node(self.graph(), "answer.cpp.o")
