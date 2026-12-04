import base64
import hashlib
import json
import re

from tst.make.lib import MakeTest, PROJECT, plain_stderr


CONFTEST = "tests/conftest.py"
TEST_SOURCE = "tests/test_value.py"
SHARED = "tests/shared.py"
SOURCE = f"$(S)/{PROJECT}/"
BUILD = f"$(B)/{PROJECT}/"
REWRITER = "$(B)/tools/py3_assert_rewrite/py3_assert_rewrite"
RESCOMPILER = "$(B)/tools/rescompiler/rescompiler"
RESCOMPRESSOR = "$(B)/tools/rescompressor/rescompressor"
OBJCOPY = "$(S)/build/scripts/objcopy.py"
PY3CC = "$(B)/tools/py3cc/py3cc"
REWRITTEN = ".yapyc3ar"
BYTECODE = ".yapyc3"


class PytestResourceInputsTest(MakeTest):
    def write_source_groups(self, *groups):
        calls = "".join(f"TEST_SRCS({' '.join(group)})\n" for group in groups)
        self.write("ya.make", f"PY3TEST()\n{calls}END()\n")
        for src in dict.fromkeys(entry.split("=", 1)[0] for group in groups for entry in group):
            self.write(src, "def test_value():\n    assert 20 + 22 == 42\n")

    def python_graph(self, *sources, flags):
        self.write_source_groups(sources)
        return self.graph("--target-platform=default-linux-x86_64", *flags)

    def require_rewrite(self):
        if "macro _PY3_ASSERT_REWRITE(" not in (self.root / "build/ymake.core.conf").read_text():
            self.skipTest("the build configuration predates build-time pytest assertion rewriting")

    def rewrite_graph(self, *sources, group=1024, static="yes"):
        self.require_rewrite()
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
        self.assertEqual(producer["outputs"], list(dict.fromkeys(outputs)))
        self.assertEqual(self.args(producer), [REWRITER, "--ya-start-command-file",
                                               *(f"{PROJECT}/{source}-" for source in sources),
                                               *inputs, *outputs, "--ya-end-command-file"])
        self.assertCountEqual(producer["inputs"], [REWRITER, *dict.fromkeys(inputs)])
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

        self.assert_linked_resource(graph, obj)

    def assert_linked_resource(self, graph, obj):
        link = self.node(graph, PROJECT)
        self.assertIn(obj["outputs"][0], link["inputs"])
        self.assertIn(obj["uid"], link["deps"])

    def assert_objcopy_payload(self, graph, producer, payload, *, companion=(), other_producers=()):
        paths = [path for path, _ in payload]
        keys = [f"resfs/file/py/__tests__/{module}.py{REWRITTEN}" for _, module in payload]
        records = [f"resfs/src/{key}={path.split('/', 1)[1]}" for path, key in zip(paths, keys)]
        consumers = []
        for node in graph["graph"]:
            if any(output.startswith(BUILD) for output in node["outputs"]) and len(node["cmds"]) == 1:
                args = self.args(node)
                if OBJCOPY in args and records[-1] in args:
                    consumers.append((node, args))
        self.assertEqual(len(consumers), 1, records[-1])
        consumer, args = consumers[0]
        encoded = [base64.b64encode(key.encode()).decode() for key in keys]
        self.assertEqual(args[args.index("--inputs"):], ["--inputs", *paths, "--keys", *encoded, "--kvs", *records])
        self.assertCountEqual(consumer["inputs"], [RESCOMPILER, RESCOMPRESSOR, OBJCOPY,
                                                   *dict.fromkeys(paths), *companion])
        outputs = [output for dep in (producer, *other_producers) for output in dep["outputs"]]
        self.assert_deps(graph, consumer, RESCOMPILER, RESCOMPRESSOR, *outputs)
        self.assert_linked_resource(graph, consumer)
        return consumer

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

    def test_aliases_repeat_operands_in_resource_order(self):
        graph = self.rewrite_graph(CONFTEST, f"{SHARED}=__tests__.z_alias", f"{SHARED}=__tests__.a_first")
        producer = self.assert_rewrite(graph, SHARED, CONFTEST, SHARED)
        main, _ = producer["outputs"]
        self.assert_resource(graph, CONFTEST, REWRITTEN, producer, raw=True, companion=[main])
        self.assert_objcopy_payload(graph, producer, [(main, "a_first"), (main, "z_alias")])

    def test_repeated_import_name_keeps_one_resource_in_the_partial_graph(self):
        self.require_rewrite()
        alias = f"{SHARED}=__tests__.repeat"
        self.write_source_groups((alias, TEST_SOURCE, alias))
        flags = ("--target-platform=default-linux-x86_64", "-DPY3_RESFS_STATIC=yes", "-DPY3_RESFS_PACK_GROUP=1024")
        message = "Duplicate(s) is found in the PY_SRCS macro: {'__tests__.repeat'}"

        result = self.make(*flags)
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn(message, plain_stderr(result))
        self.assertEqual(result.stdout, "")

        result = self.make(*flags, "-k")
        self.assertIn(message, plain_stderr(result))
        graph = self.read_graph(result)
        shared = self.archive(SHARED, REWRITTEN)
        value = self.archive(TEST_SOURCE, REWRITTEN)
        producer = self.node(graph, shared.removeprefix(BUILD))
        self.assert_objcopy_payload(graph, producer, [(shared, "repeat"), (value, "tests/test_value")])
        self.assert_rewrite(graph, SHARED, SHARED, TEST_SOURCE)
        self.assertIn(f"Duplicated resource file {shared.removeprefix(BUILD)} in RESOURCE_FILES() macro. Skipped it.",
                      plain_stderr(result))

    def test_a_collision_rejects_all_outputs_of_the_later_action(self):
        self.require_rewrite()
        shared = self.archive(SHARED, REWRITTEN)
        missing = self.archive(TEST_SOURCE, REWRITTEN).removeprefix(BUILD)
        duplicate = f"$B/{shared.removeprefix('$(B)/')} was already added in this project. Skip command"
        flags = ["--target-platform=default-linux-x86_64", "-DPY3_RESFS_STATIC=yes", "-DPY3_RESFS_PACK_GROUP=1024"]
        if self.backend == "ya":
            flags.append("--output-style=jsonl")

        for alias in ("aaa", "zzz"):
            self.write_source_groups((f"{SHARED}=__tests__.old", f"{CONFTEST}=__tests__.anchor"),
                                     (f"{SHARED}=__tests__.{alias}", TEST_SOURCE))
            for keep in (False, True):
                with self.subTest(alias=alias, keep_going=keep):
                    result = self.make(*flags, *(["-k"] if keep else []))
                    stderr = plain_stderr(result)
                    self.assertEqual(result.returncode, 0 if keep else 1, stderr)
                    self.assertIn(duplicate, stderr)
                    if self.backend == "ya":
                        events = [json.loads(line) for line in stderr.splitlines() if line.startswith("{")]
                        errors = [event for event in events if event["type"] == "fail" and event["stage"] == "configure"]
                        dup, = [event for event in errors if event["details"].get("sub") == "-WDupSrc"]
                        self.assertRegex(dup["text"], rf"^{re.escape(duplicate)}: \d+$")
                        finished, = [event for event in events if event["type"] == "finished"]
                        self.assertEqual(finished["category"], "configure_error")
                        self.assertEqual(finished["exit_code"], result.returncode)
                    else:
                        self.assertIn(duplicate + ": _PY3_ASSERT_REWRITE", stderr)
                    if keep or self.backend == "ya":
                        self.assertIn(f"cannot find source file: {missing}", stderr)
                    if not keep:
                        self.assertEqual(result.stdout, "")
                        continue

                    self.assertIn(f"File location still unknown: $U/{missing}", stderr)
                    graph = self.read_graph(result)
                    producer = self.assert_rewrite(graph, CONFTEST, SHARED)
                    self.assertFalse(any(BUILD + missing in node["outputs"] for node in graph["graph"]))
                    payload = [(shared, alias), (SOURCE + missing, "tests/test_value")]
                    if alias == "zzz":
                        payload.reverse()
                    self.assert_objcopy_payload(graph, producer, payload, companion=producer["outputs"][:1])

    def test_resource_from_a_rejected_rewrite_uses_the_later_secondary_output(self):
        self.require_rewrite()
        self.write("ya.make", """\
PY3TEST()
TEST_SRCS(shared.py=__tests__.old)
TEST_SRCS(shared.py=__tests__.zzz test_value.py)
RUN_PYTHON3(generate.py OUT_NOAUTO primary.bin test_value.py.yapyc3ar)
END()
""")
        for path in ("shared.py", "test_value.py", "generate.py"):
            self.write(path, "assert True\n")
        result = self.make("--target-platform=default-linux-x86_64", "-DPY3_RESFS_STATIC=yes",
                           "-DPY3_RESFS_PACK_GROUP=1024", "-k")
        stderr = plain_stderr(result)
        self.assertIn(f"$B/{PROJECT}/shared.py.yapyc3ar was already added in this project", stderr)
        self.assertNotIn("cannot find source file", stderr)
        graph = self.read_graph(result)
        shared = self.node(graph, "shared.py.yapyc3ar")
        later = self.node(graph, "test_value.py.yapyc3ar")
        primary, archive = later["outputs"]
        self.assertEqual((primary, archive), (BUILD + "primary.bin", BUILD + "test_value.py.yapyc3ar"))
        self.assertEqual(later["inputs"], [SOURCE + "generate.py"])
        self.assert_objcopy_payload(graph, shared, [(archive, "test_value"), (shared["outputs"][0], "zzz")],
                                    companion=[primary], other_producers=[later])

    def test_rewrite_resource_resolves_the_operand_with_its_declared_root(self):
        self.require_rewrite()
        self.write("ya.make", """\
PY3TEST()
TEST_SRCS(shared.py=__tests__.a ${CURDIR}/shared.py=__tests__.b ${BINDIR}/generated.py=__tests__.c)
COPY_FILE(template.py generated.py)
END()
""")
        for path in ("shared.py", "template.py"):
            self.write(path, "assert True\n")
        flags = ("--target-platform=default-linux-x86_64", "-DPY3_RESFS_STATIC=yes", "-DPY3_RESFS_PACK_GROUP=1024")
        relative = self.archive("shared.py", REWRITTEN).removeprefix(BUILD)
        rooted = f"$S/{PROJECT}/{relative}"
        result = self.make(*flags)
        self.assertEqual(result.returncode, 1, plain_stderr(result))
        self.assertIn(f"cannot find source file: {rooted}", plain_stderr(result))
        self.assertEqual(result.stdout, "")

        resource_outputs = []
        for exists in (False, True):
            with self.subTest(source_archive_exists=exists):
                if exists:
                    self.write(relative, "source archive\n")
                result = self.make(*flags, *([] if exists else ["-k"]))
                stderr = plain_stderr(result)
                if exists:
                    self.assertNotIn("cannot find source file", stderr)
                else:
                    self.assertIn(f"File location still unknown: $U/{rooted}", stderr)
                graph = self.read_graph(result)
                producer = self.node(graph, "shared.py.yapyc3ar")
                main, source_rooted, build_rooted = producer["outputs"]
                self.assertEqual([main, source_rooted, build_rooted], [
                    BUILD + "shared.py.yapyc3ar", BUILD + relative, self.archive("generated.py", REWRITTEN),
                ])
                names = [f"{PROJECT}/shared.py-", f"{PROJECT}/shared.py-", f"{PROJECT}/generated.py-"]
                sources = [SOURCE + "shared.py", SOURCE + "shared.py", BUILD + "generated.py"]
                self.assertEqual(self.args(producer), [REWRITER, "--ya-start-command-file", *names, *sources,
                                                       main, source_rooted, build_rooted, "--ya-end-command-file"])
                self.assertCountEqual(producer["inputs"], [REWRITER, *dict.fromkeys(sources)])
                self.assert_deps(graph, producer, REWRITER, BUILD + "generated.py")
                resource = self.assert_objcopy_payload(
                    graph, producer, [(main, "a"), (SOURCE + (relative if exists else rooted), "b"), (build_rooted, "c")],
                )
                resource_outputs.append(resource["outputs"])
        self.assertEqual(*resource_outputs)

    def assert_bytecode_resources(self, graph):
        # The source link and the prebuilt copy are both module link edges.
        slow_dir = "$(B)/tools/py3cc/slow"
        slow_links = [node for node in graph["graph"] if node.get("kv", {}).get("p") in ("LD", "ld")
                      and any(path.rpartition("/")[0] == slow_dir for path in node["outputs"])]
        self.assertEqual(len(slow_links), 1, f"expected one link edge for {slow_dir}")
        slow_link, = slow_links
        slow_py3cc, = slow_link["outputs"]

        for source, raw in ((CONFTEST, True), (TEST_SOURCE, False)):
            with self.subTest(source=source):
                output = self.archive(source, BYTECODE)
                producer = self.node(graph, output.removeprefix(BUILD))
                self.assertEqual(self.args(producer), [PY3CC, "--slow-py3cc", slow_py3cc,
                                                       f"{PROJECT}/{source}-", SOURCE + source, output])
                self.assertCountEqual(producer["inputs"], [PY3CC, slow_py3cc, SOURCE + source])
                self.assert_deps(graph, producer, PY3CC, slow_py3cc)
                self.assertIn(slow_link["uid"], producer["deps"])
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
