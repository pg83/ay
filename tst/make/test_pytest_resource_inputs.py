import base64
import hashlib

from tst.make.lib import MakeTest, PROJECT


CONFTEST = "tests/conftest.py"
TEST_SOURCE = "tests/test_value.py"
SOURCE = f"$(S)/{PROJECT}/"
BUILD = f"$(B)/{PROJECT}/"
REWRITER = "$(B)/tools/py3_assert_rewrite/py3_assert_rewrite"
RESCOMPILER = "$(B)/tools/rescompiler/rescompiler"
RESCOMPRESSOR = "$(B)/tools/rescompressor/rescompressor"
OBJCOPY = "$(S)/build/scripts/objcopy.py"
PY3CC = "$(B)/tools/py3cc/py3cc"
SLOW_PY3CC = "$(B)/tools/py3cc/slow/slow"
REWRITTEN = ".yapyc3ar"
BYTECODE = ".yapyc3"


class PytestResourceInputsTest(MakeTest):
    def python_graph(self, *sources, flags):
        self.write("ya.make", f"PY3TEST()\nTEST_SRCS({' '.join(sources)})\nEND()\n")
        for source in sources:
            self.write(source, "def test_value():\n    assert 20 + 22 == 42\n")
        return self.graph("--target-platform=default-linux-x86_64", *flags)

    def rewrite_graph(self, *sources, group=1024, static="yes"):
        if "macro _PY3_ASSERT_REWRITE(" not in (self.root / "build/ymake.core.conf").read_text():
            self.skipTest("the build configuration predates build-time pytest assertion rewriting")
        return self.python_graph(*sources, flags=(f"-DPY3_RESFS_STATIC={static}", f"-DPY3_RESFS_PACK_GROUP={group}"))

    def archive(self, source, extension):
        suffix = base64.b32encode(hashlib.md5(f"$S/{PROJECT}".encode()).digest()).decode()[:4].lower()
        return f"{BUILD}{source}.{suffix}{extension}"

    def args(self, node):
        self.assertEqual(len(node["cmds"]), 1)
        return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
                for arg in node["cmds"][0]["cmd_args"]]

    def assert_deps(self, graph, node, *outputs):
        dep_outputs = [output for dep in graph["graph"] if dep["uid"] in node["deps"]
                       for output in dep["outputs"] if not output.startswith("$(B)/resources/")]
        self.assertCountEqual(dep_outputs, outputs)

    def assert_rewrite(self, graph, *sources):
        outputs = [self.archive(source, REWRITTEN) for source in sources]
        inputs = [SOURCE + source for source in sources]
        producer = self.node(graph, outputs[0].removeprefix(BUILD))
        self.assertEqual(producer["outputs"], outputs)
        self.assertEqual(self.args(producer), [REWRITER, "--ya-start-command-file",
                                               *(f"{PROJECT}/{source}-" for source in sources),
                                               *inputs, *outputs, "--ya-end-command-file"])
        self.assertCountEqual(producer["inputs"], [REWRITER, *inputs])
        self.assert_deps(graph, producer, REWRITER)
        return producer

    def assert_resource(self, graph, source, extension, producer, *, raw, companion=()):
        key = f"resfs/file/py/__tests__/{source}"
        payload = [(self.archive(source, extension), key + extension)]
        if extension == BYTECODE:
            payload.insert(0, (SOURCE + source, key))

        command = RESCOMPILER if raw else OBJCOPY
        records = [f"resfs/src/{key}={path.split('/', 1)[1]}" for path, key in payload]
        consumers = []
        for node in graph["graph"]:
            if not any(output.startswith(BUILD) for output in node["outputs"]) or len(node["cmds"]) != 1:
                continue
            args = self.args(node)
            if command in args and records[-1] in args:
                consumers.append((node, args))
        self.assertEqual(len(consumers), 1, records[-1])
        consumer, args = consumers[0]
        output, = consumer["outputs"]
        paths = [path for path, _ in payload]
        if raw:
            expected = [RESCOMPILER, output]
            for (path, key), metadata in zip(payload, records):
                expected += ["-", metadata, path, "-" + key]
            self.assertEqual(args, expected)
            self.assertCountEqual(consumer["inputs"], [RESCOMPILER, *paths, *companion])
            self.assert_deps(graph, consumer, RESCOMPILER, *producer["outputs"])
            obj = self.node(graph, output.removeprefix(BUILD) + ".o")
            self.assertIn(consumer["uid"], obj["deps"])
        else:
            keys = [base64.b64encode(key.encode()).decode() for _, key in payload]
            self.assertEqual(args[args.index("--inputs"):], ["--inputs", *paths, "--keys", *keys, "--kvs", *records])
            self.assertCountEqual(consumer["inputs"], [RESCOMPILER, RESCOMPRESSOR, OBJCOPY, *paths, *companion])
            self.assert_deps(graph, consumer, RESCOMPILER, RESCOMPRESSOR, *producer["outputs"])
            obj = consumer

        link = self.node(graph, PROJECT)
        self.assertIn(obj["outputs"][0], link["inputs"])
        self.assertIn(obj["uid"], link["deps"])

    def test_objcopy_stages_the_first_output_of_the_rewrite_group(self):
        graph = self.rewrite_graph(TEST_SOURCE, CONFTEST)
        producer = self.assert_rewrite(graph, CONFTEST, TEST_SOURCE)
        self.assert_resource(graph, CONFTEST, REWRITTEN, producer, raw=True)
        self.assert_resource(graph, TEST_SOURCE, REWRITTEN, producer, raw=False, companion=producer["outputs"][:1])

    def test_raw_resource_stages_the_first_output_of_the_rewrite_group(self):
        helper = "tests/a_helper.py"
        graph = self.rewrite_graph(CONFTEST, helper)
        producer = self.assert_rewrite(graph, helper, CONFTEST)
        self.assert_resource(graph, helper, REWRITTEN, producer, raw=False)
        self.assert_resource(graph, CONFTEST, REWRITTEN, producer, raw=True, companion=producer["outputs"][:1])

    def test_separate_rewrite_actions_have_separate_resource_inputs(self):
        graph = self.rewrite_graph(TEST_SOURCE, CONFTEST, group=1)
        raw = self.assert_rewrite(graph, CONFTEST)
        objcopy = self.assert_rewrite(graph, TEST_SOURCE)
        self.assert_resource(graph, CONFTEST, REWRITTEN, raw, raw=True)
        self.assert_resource(graph, TEST_SOURCE, REWRITTEN, objcopy, raw=False)

    def assert_bytecode_resources(self, graph):
        for source, raw in ((CONFTEST, True), (TEST_SOURCE, False)):
            with self.subTest(source=source):
                output = self.archive(source, BYTECODE)
                producer = self.node(graph, output.removeprefix(BUILD))
                self.assertEqual(self.args(producer), [PY3CC, "--slow-py3cc", SLOW_PY3CC,
                                                       f"{PROJECT}/{source}-", SOURCE + source, output])
                self.assertCountEqual(producer["inputs"], [PY3CC, SLOW_PY3CC, SOURCE + source])
                self.assert_deps(graph, producer, PY3CC, SLOW_PY3CC)
                self.assert_resource(graph, source, BYTECODE, producer, raw=raw)

    def test_dynamic_resources_keep_compiled_and_rewritten_bytecode_separate(self):
        graph = self.rewrite_graph(TEST_SOURCE, CONFTEST, static="no")
        self.assert_bytecode_resources(graph)
        producer = self.assert_rewrite(graph, CONFTEST, TEST_SOURCE)
        self.assert_resource(graph, CONFTEST, REWRITTEN, producer, raw=True)
        self.assert_resource(graph, TEST_SOURCE, REWRITTEN, producer, raw=False, companion=producer["outputs"][:1])

    def test_legacy_bytecode_resources_consume_only_their_own_source_and_bytecode(self):
        graph = self.python_graph(TEST_SOURCE, CONFTEST, flags=("-DPY3_RESFS_STATIC=no", "-DPY3_ASSERT_REWRITE=no"))
        self.assertFalse(any(output.startswith(BUILD) and output.endswith(REWRITTEN)
                             for node in graph["graph"] for output in node["outputs"]))
        self.assert_bytecode_resources(graph)
