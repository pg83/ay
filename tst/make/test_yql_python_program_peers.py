from tst.make.lib import MakeTest


RUNTIME_MAIN = "$(B)/library/python/runtime_py3/main/libpython-runtime_py3-main.a"
SQLITE_ARCHIVES = (
    "$(B)/contrib/tools/python3/Modules/_sqlite/libpy3python3-Modules-_sqlite.a",
    "$(B)/contrib/tools/python3/Modules/_sqlite/libpy3python3-Modules-_sqlite.global.a",
    "$(B)/contrib/libs/sqlite3/libcontrib-libs-sqlite3.a",
)


class YqlPythonProgramPeersTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "YQL_PYTHON3_UDF(answer)\nUDF_NO_PROBE()\nEND()\n")

    def assert_linked_archives(self, graph, archives):
        link = self.node(graph, "libanswer.so")
        self.assertIn(link["uid"], graph["result"])
        self.assertEqual(set(archives) - set(link["inputs"]), set(), "missing link inputs")
        nodes = {output: node for node in graph["graph"] for output in node["outputs"]}
        for archive in archives:
            with self.subTest(archive=archive):
                self.assertIn(nodes[archive]["uid"], link["deps"])

    def test_source_udf_links_program_runtime_and_sqlite(self):
        self.assert_linked_archives(self.graph(), (RUNTIME_MAIN, *SQLITE_ARCHIVES))

    def test_source_udf_respects_sqlite_guard(self):
        graph = self.graph("-DPYTHON_SQLITE3=no")
        self.assert_linked_archives(graph, (RUNTIME_MAIN,))
        self.assertTrue(set(SQLITE_ARCHIVES).isdisjoint(self.node(graph, "libanswer.so")["inputs"]))

    def test_source_udf_respects_arcadia_python_guard(self):
        self.write("ya.make", "YQL_PYTHON3_UDF(answer)\nDISABLE(USE_ARCADIA_PYTHON)\nUDF_NO_PROBE()\nEND()\n")
        link = self.node(self.graph(), "libanswer.so")
        self.assertTrue({RUNTIME_MAIN, *SQLITE_ARCHIVES}.isdisjoint(link["inputs"]))
