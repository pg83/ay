import base64

from tst.make.lib import MakeTest, PROJECT


class PytestAssertRewriteTest(MakeTest):
    def setUp(self):
        super().setUp()
        if "macro _PY3_ASSERT_REWRITE(" not in (self.root / "build/ymake.core.conf").read_text():
            self.skipTest("the build configuration predates build-time pytest assertion rewriting")
        self.write("empty.policy", "")
        self.write_tree("build/internal/conf/rules.conf", f"PEERDIRS_RULES_PATH={PROJECT}/empty.policy\n")
        self.write("ya.make", f"""PY3TEST(rewrite_test)
SRCDIR({PROJECT}/sources)
COPY_FILE(template.py generated.py)
TEST_SRCS(zeta.py ${{BINDIR}}/generated.py=__tests__.bravo nested/alpha.py first.py=__tests__.first test_outside.py=outside)
PY_SRCS(TOP_LEVEL test_ordinary.py regular.py=__tests__.regular)
END()
""")
        for path in ("zeta.py", "first.py", "sources/nested/alpha.py", "template.py",
                     "test_outside.py", "test_ordinary.py", "regular.py"):
            self.write(path, "def test_value():\n    assert 20 + 22 == 42\n")

    def python_graph(self, *flags):
        # Older ay versions report unrelated configure errors in the Python runtime's peers.
        keep_going = ("-k",) if self.backend == "ay" else ()
        return self.graph("--target-platform=default-linux-x86_64", "-DPY3_RESFS_PACK_GROUP=2", *keep_going, *flags)

    def command_args(self, node):
        return [
            arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
            for command in node["cmds"] for arg in command["cmd_args"]
        ]

    def rewrite_nodes(self, graph):
        return [node for node in graph["graph"] if any(
            output.startswith(f"$(B)/{PROJECT}/") and output.endswith(".yapyc3ar") for output in node["outputs"]
        )]

    def assert_rewritten_resources(self, graph):
        # The hash cuts after first.py, leaving the last two TEST_SRCS in the tail.
        # The alias in PY_SRCS forms a separate group.
        groups = [
            [("bravo", "generated.py", "generated.py.pccg", "B"), ("first", "first.py", "first.py", "S")],
            [("nested/alpha", "sources/nested/alpha.py", "nested/alpha.py.pccg", "S"),
             ("zeta", "zeta.py", "zeta.py", "S")],
            [("regular", "regular.py", "regular.py", "S")],
        ]
        expected = {
            tuple(f"$(B)/{PROJECT}/{output}.yapyc3ar" for _, _, output, _ in group): group for group in groups
        }
        nodes = self.rewrite_nodes(graph)
        self.assertCountEqual([tuple(node["outputs"]) for node in nodes], expected.keys(),
                              "expected ordered .yapyc3ar producers for the resolved test modules")

        tool = "$(B)/tools/py3_assert_rewrite/py3_assert_rewrite"
        tool_nodes = [node for node in graph["graph"] if tool in node["outputs"]]
        self.assertEqual(len(tool_nodes), 1)
        generated = self.node(graph, "generated.py")
        link = self.node(graph, "rewrite_test")
        for node in nodes:
            outputs = node["outputs"]
            group = expected[tuple(outputs)]
            with self.subTest(outputs=outputs):
                names = [f"{PROJECT}/{source}-" for _, source, _, _ in group]
                inputs = [f"$({root})/{PROJECT}/{source}" for _, source, _, root in group]
                self.assertEqual(node["kv"], {"p": "AR", "pc": "yellow"})
                self.assertEqual(node["env"]["PYTHONHASHSEED"], "0")
                self.assertEqual(self.command_args(node), [
                    tool, "--ya-start-command-file", *names, *inputs, *outputs, "--ya-end-command-file",
                ])
                self.assertTrue({tool, *inputs} <= set(node["inputs"]))
                self.assertIn(tool_nodes[0]["uid"], node["deps"])
                if f"$(B)/{PROJECT}/generated.py" in inputs:
                    self.assertIn(generated["uid"], node["deps"])

                for (module, _, _, _), output in zip(group, outputs):
                    key = f"resfs/file/py/__tests__/{module}.py.yapyc3ar"
                    encoded = base64.b64encode(key.encode()).decode()
                    consumers = []
                    for consumer in graph["graph"]:
                        if output in consumer["inputs"]:
                            args = self.command_args(consumer)
                            if encoded in args:
                                consumers.append((consumer, args))
                    self.assertEqual(len(consumers), 1, f"expected a resource consumer for {output}")
                    consumer, args = consumers[0]
                    self.assertEqual(args.index(output) - args.index("--inputs"),
                                     args.index(encoded) - args.index("--keys"))
                    self.assertIn(f"resfs/src/{key}={output.removeprefix('$(B)/')}", args)
                    self.assertIn(node["uid"], consumer["deps"])
                    self.assertIn(consumer["outputs"][0], link["inputs"])
                    self.assertIn(consumer["uid"], link["deps"])

    def test_build_time_rewrite_groups_are_linked_as_resources(self):
        graph = self.python_graph()
        self.assert_rewritten_resources(graph)
        self.assertTrue(any(output.startswith(f"$(B)/{PROJECT}/") and output.endswith(".pyres")
                            for node in graph["graph"] for output in node["outputs"]))

    def test_rewrite_groups_without_static_packs_or_embedded_source(self):
        graph = self.python_graph("-DPY3_RESFS_STATIC=no", "-DPYBUILD_NO_PY=yes")
        self.assert_rewritten_resources(graph)
        self.node(graph, "zeta.py.yapyc3")
        self.assertFalse(any(output.startswith(f"$(B)/{PROJECT}/") and output.endswith(".pyres")
                             for node in graph["graph"] for output in node["outputs"]))

    def test_py3test_bin_guard_leaves_explicit_test_modules(self):
        graph = self.python_graph("-DPY3TEST_BIN=no")
        self.assertEqual([node["outputs"] for node in self.rewrite_nodes(graph)],
                         [[f"$(B)/{PROJECT}/regular.py.yapyc3ar"]])

    def test_rewrite_is_disabled_by_the_upstream_guards(self):
        for flag in ("PY3_ASSERT_REWRITE=no", "PYBUILD_NO_PYC=yes", "EXTERNAL_PY_FILES=yes", "YA_IDE_VENV=yes"):
            with self.subTest(flag=flag):
                graph = self.python_graph("-D" + flag)
                self.node(graph, "rewrite_test")
                self.assertFalse(self.rewrite_nodes(graph))
