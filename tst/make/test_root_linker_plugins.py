from tst.make.lib import MakeTest, PROJECT


class RootLinkerPluginsTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("empty.policy", "")
        self.write_tree("build/internal/conf/rules.conf", f"PEERDIRS_RULES_PATH={PROJECT}/empty.policy\n")

    def test_a_root_static_library_keeps_its_linker_plugin_producer(self):
        self.write("ya.make", """LIBRARY()
NO_PLATFORM()
SRCS(value.cpp)
LD_PLUGIN(plugin.py)
GLOBAL_SRCS(source.supp)
RUN_PYTHON3(generate.py data.pyres OUT_NOAUTO data.pyres)
RUN_PYTHON3(generate.py consumer.o IN_NOPARSE ${BINDIR}/data.pyres OUT consumer.o)
END()
""")
        self.write("value.cpp", "int value() { return 42; }\n")
        self.write("plugin.py", "def on_link(args): return args\n")
        self.write("source.supp", "source suppression\n")
        self.write("generate.py", "from pathlib import Path\nimport sys\nPath(sys.argv[1]).touch()\n")
        graph = self.graph()
        copied = self.node(graph, "plugin.py.pyplugin")
        self.assertIn(f"$(S)/{PROJECT}/plugin.py", copied["inputs"])
        self.assertIn(copied["uid"], graph["result"])
        generated = self.node(graph, "data.pyres")
        consumer = self.node(graph, "consumer.o")
        self.assertIn(generated["uid"], consumer["deps"])
        self.assertNotIn(generated["uid"], graph["result"])
        self.assertNotIn(consumer["uid"], graph["result"])

    def test_complete_library_keeps_its_linker_plugin_as_an_input(self):
        self.write("ya.make", "DLL(answer)\nNO_PLATFORM()\nSRCS(value.cpp)\nLD_PLUGIN(plugin.py)\nEND()\n")
        self.write("value.cpp", "int value() { return 42; }\n")
        self.write("plugin.py", "def onlink_cmd(cmd): return cmd\n")
        graph = self.graph("--target-platform=default-linux-x86_64")
        plugin = self.node(graph, "plugin.py.pyplugin")
        link = self.node(graph, "libanswer.so")
        self.assertIn(plugin["uid"], link["deps"])
        self.assertEqual(set(graph["result"]), {link["uid"]})
