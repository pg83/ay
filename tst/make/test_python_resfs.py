import hashlib
import json
import re

from tst.make.lib import MakeTest, PROJECT, plain_stderr


class PythonResfsGraphTest(MakeTest):
    def packs(self, graph):
        return {
            output: node
            for node in graph["graph"]
            for output in node["outputs"]
            if output.startswith(f"$(B)/{PROJECT}/") and output.endswith(".pyres")
        }

    def command_args(self, node):
        return [
            arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
            for command in node["cmds"]
            for arg in command["cmd_args"]
        ]

    def namespace_record(self, path, namespaces):
        record = f"{path}={namespaces}"
        return f"py/namespace/{hashlib.md5(record.encode()).hexdigest()}/{record}"

    def pack_path(self, flags, items, records, module=PROJECT):
        digest = hashlib.md5(json.dumps([flags, items, records]).encode()).hexdigest()[:16]
        return f"$(B)/{module}/pyres_{digest}.pyres"

    def assert_pack(self, node, output, flags, items, inputs, paths, records, selective=False):
        self.assertEqual(node["outputs"], [output])
        self.assertEqual(node["kv"], {"p": "PR", "pc": "yellow", **({"selective_inputs": "yes"} if selective else {})})
        self.assertEqual(node["env"]["PYTHONHASHSEED"], "0")
        self.assertTrue(set(inputs) <= set(node["inputs"]))
        tool, *args = self.command_args(node)
        self.assertTrue(tool.endswith("/tools/pyres_pack/pyres_pack"), tool)
        self.assertEqual(args, [
            "--output", output, "--ya-start-command-file", *flags,
            "--srcx", *(item[0] for item in items),
            "--dest", *(item[1] for item in items),
            "--src", *inputs,
            "--srcpath", *paths,
            *("--kv=" + record for record in records), "--ya-end-command-file",
        ])


class PythonPackArchiveRoutingTest(PythonResfsGraphTest):
    def library(self, directory="", native=False):
        self.write(f"{directory}source.py", "VALUE = 42\n")
        sources = ""
        if native:
            self.write(f"{directory}native.cpp", "int value() { return 42; }\n")
            sources = "SRCS(native.cpp)\n"
        self.write(f"{directory}ya.make", f"PY3_LIBRARY(answer)\nPY_SRCS(TOP_LEVEL source.py)\n{sources}END()\n")

    def python_graph(self, static="yes"):
        return self.graph("--target-platform=default-linux-x86_64", f"-DPY3_RESFS_STATIC={static}")

    def fixture_archives(self, graph):
        return {p for node in graph["graph"] for p in node["outputs"] if f"/{PROJECT}/" in p and p.endswith(".a")}

    def test_pack_only_library_exports_the_pack(self):
        self.library()
        graph = self.python_graph()

        pack, = self.packs(graph).values()
        self.assertIn(pack["uid"], graph["result"])
        self.assertEqual(self.fixture_archives(graph), set())

    def test_native_archive_keeps_the_pack_outside_its_members(self):
        self.library(native=True)
        graph = self.python_graph()

        pack, = self.packs(graph).values()
        archive = self.node(graph, "libpy3answer.a")
        obj = self.node(graph, "native.cpp.o")
        self.assertIn(pack["uid"], graph["result"])
        self.assertIn(obj["uid"], archive["deps"])
        self.assertNotIn(pack["uid"], archive["deps"])
        self.assertEqual([p for p in archive["inputs"] if f"/{PROJECT}/" in p], obj["outputs"])
        args = self.command_args(archive)
        self.assertEqual(args[args.index(archive["outputs"][0]) + 1:], obj["outputs"])

    def test_pack_can_be_selected_by_the_global_archive_extensions(self):
        conf = "build/conf/python.conf"
        text = (self.root / conf).read_text()
        declaration = "module PY3_LIBRARY: _LIBRARY {"
        self.assertIn(declaration, text)
        self.write_tree(conf, text.replace(declaration, declaration + "\n    .GLOBAL_EXTS=.o .obj .pyres", 1))
        self.library()
        graph = self.python_graph()

        pack, = self.packs(graph).values()
        archive = self.node(graph, "libpy3answer.global.a")
        self.assertEqual(self.fixture_archives(graph), set(archive["outputs"]))
        self.assertIn(pack["uid"], archive["deps"])
        self.assertIn(archive["uid"], graph["result"])
        self.assertNotIn(pack["uid"], graph["result"])
        args = self.command_args(archive)
        self.assertEqual(args[args.index(archive["outputs"][0]) + 1:], pack["outputs"])

    def program(self):
        self.write("ya.make", f"""PY3_PROGRAM(app)
PEERDIR({PROJECT}/facade)
PY_SRCS(MAIN main.py)
END()
""")
        self.write("main.py", "def main():\n    return 0\n")
        self.write("facade/ya.make", f"PY3_LIBRARY()\nPEERDIR({PROJECT}/leaf)\nEND()\n")
        self.library("leaf/")

    def test_program_receives_transitive_packs_as_plugin_inputs(self):
        self.program()
        graph = self.python_graph()

        link = self.node(graph, "app")
        packs = self.packs(graph)
        self.assertEqual(len(packs), 2)
        args = self.command_args(link)
        start = args.index("--start-plugin-inputs")
        end = args.index("--end-plugin-inputs")
        for path, pack in packs.items():
            with self.subTest(path=path):
                self.assertIn(path, args[start + 1:end])
                self.assertIn(path, link["inputs"])
                self.assertIn(pack["uid"], link["deps"])
        self.assertEqual(self.fixture_archives(graph), set())

    def test_dynamic_policy_links_resource_object_archives(self):
        self.program()
        graph = self.python_graph(static="no")

        self.assertFalse(self.packs(graph))
        link = self.node(graph, "app")
        archive = self.node(graph, "leaf/libpy3answer.global.a")
        self.assertIn(archive["uid"], link["deps"])
        objects = [p for p in archive["inputs"] if f"/{PROJECT}/leaf/" in p]
        self.assertTrue(objects)
        for obj in objects:
            self.assertTrue(obj.endswith(".o"), obj)
            self.assertIn(self.node(graph, obj.split(f"/{PROJECT}/", 1)[1])["uid"], archive["deps"])

    def test_resource_object_uses_the_configured_output_scope(self):
        conf = "build/ymake.core.conf"
        text = (self.root / conf).read_text()
        original = "${hide;global;output:OUT_GLOBAL}"
        self.assertEqual(text.count(original), 1)
        self.write_tree(conf, text.replace(original, "${hide;noauto;output:OUT_GLOBAL}"))
        self.library()
        graph = self.python_graph(static="no")

        archive = self.node(graph, "libpy3answer.a")
        self.assertEqual(self.fixture_archives(graph), set(archive["outputs"]))
        args = self.command_args(archive)
        objects = args[args.index(archive["outputs"][0]) + 1:]
        self.assertTrue(objects)
        for obj in objects:
            self.assertTrue(obj.endswith(".o"), obj)
            self.assertIn(obj, archive["inputs"])
            self.assertIn(self.node(graph, obj.split(f"/{PROJECT}/", 1)[1])["uid"], archive["deps"])


class SandboxPythonResfsTest(PythonResfsGraphTest):
    flags = ("--target-platform=default-linux-x86_64",)

    def task(self, repeated_source=""):
        self.write("ya.make", f"""\
SANDBOX_PY3_TASK(answer)
PY_SRCS(__init__.py)
{repeated_source}IF(MODULE_PREFIX == "libpy3")
    PY_SRCS(library_only.py)
    SRCS(native.cpp)
ENDIF()
END()
""")
        self.write("__init__.py", "from sandbox import sdk2\nclass Answer(sdk2.Task):\n    pass\n")
        self.write("library_only.py", "VALUE = 42\n")
        self.write("native.cpp", "int value() { return 42; }\n")

    def task_pack(self, graph, source):
        relative = f"{PROJECT}/{source}"
        items = [(relative + "-", f"py/{relative}", source)]
        records = [self.namespace_record(PROJECT, f"{PROJECT}.")]
        output = self.pack_path([], items, records)
        pack = self.node(graph, output.rsplit("/", 1)[-1])
        self.assert_pack(pack, output, [], items, [f"$(S)/{relative}"], [relative], records)
        tool = self.command_args(pack)[0]
        self.assertCountEqual(pack["inputs"], [tool, f"$(S)/{relative}"])
        tool_node, = (node for node in graph["graph"] if tool in node["outputs"] and node["uid"] in pack["deps"])
        self.assertEqual(pack["deps"], [tool_node["uid"]])
        return pack

    def assert_task_link(self, graph, own_pack, library_pack):
        link = self.node(graph, "answer")
        self.assertEqual(link["kv"]["p"], "LD")
        own, = own_pack["outputs"]
        library, = library_pack["outputs"]
        args = self.command_args(link)
        start, end = args.index("--start-plugin-inputs"), args.index("--end-plugin-inputs")
        self.assertEqual(args.count(own), 1, own)
        self.assertIn(own, args[start + 1:end])
        self.assertEqual(link["inputs"].count(own), 1)
        self.assertEqual(link["deps"].count(own_pack["uid"]), 1)
        self.assertNotIn(library, args)
        self.assertNotIn(library, link["inputs"])
        self.assertNotIn(library_pack["uid"], link["deps"])

    def test_task_submodules_share_the_pack_producer(self):
        self.task()
        graph = self.graph(*self.flags, "-DPY3_RESFS_STATIC=yes")
        own_pack = self.task_pack(graph, "__init__.py")
        library_pack = self.task_pack(graph, "library_only.py")
        self.assertEqual(set(self.packs(graph)), set(own_pack["outputs"] + library_pack["outputs"]))

        archive = self.node(graph, "libpy3answer.a")
        native = self.node(graph, "native.cpp.o")
        command = self.command_args(archive)
        self.assertEqual(command[command.index(archive["outputs"][0]) + 1:], native["outputs"])
        for node in (archive, self.node(graph, "libpy3answer.global.a")):
            for pack in (own_pack, library_pack):
                self.assertNotIn(pack["outputs"][0], node["inputs"])
                self.assertNotIn(pack["uid"], node["deps"])

        self.assert_task_link(graph, own_pack, library_pack)

    def test_task_rejects_resubmission_in_the_same_binary_submodule(self):
        self.task('IF(MODULE_TYPE == "PROGRAM")\n    PY_SRCS(__init__.py)\nENDIF()\n')
        result = self.make(*self.flags, "-DPY3_RESFS_STATIC=yes", "-k")
        graph = self.read_graph(result)
        own_pack = self.task_pack(graph, "__init__.py")
        library_pack = self.task_pack(graph, "library_only.py")
        output = own_pack["outputs"][0].replace("$(B)", "$B")
        duplicate = f"{output} was already added in this project. Skip command:"
        self.assertEqual(plain_stderr(result).count(duplicate), 1, plain_stderr(result))
        self.assert_task_link(graph, own_pack, library_pack)

    def test_task_can_use_legacy_resource_registration(self):
        self.task()
        graph = self.graph(*self.flags, "-DPY3_RESFS_STATIC=no")
        self.assertFalse(self.packs(graph))
        self.assertIn(f"$(S)/{PROJECT}/__init__.py", self.node(graph, "__init__.py.yapyc3")["inputs"])
        self.node(graph, "answer")
        self.node(graph, "libpy3answer.global.a")


class PythonResfsPathsTest(PythonResfsGraphTest):
    def python_graph(self, *targets):
        self.write("ya.make", f"RECURSE({' '.join(targets)})\n")
        return self.graph("--target-platform=default-linux-x86_64", "-DPY3_RESFS_STATIC=yes", "-DPY3_RESFS_PACK_GROUP=1024")

    def assert_generated_pack(self, graph, target, items, paths, records=()):
        module = f"{PROJECT}/{target}"
        packs = [node for output, node in self.packs(graph).items() if output.rsplit("/", 1)[0] == f"$(B)/{module}"]
        self.assertEqual(len(packs), 1)
        pack, = packs
        self.assert_pack(pack, self.pack_path([], items, records, module), [], items,
                         [f"$(B)/{path}" for path in paths], paths, records)
        for path in paths:
            self.assertIn(self.node(graph, path.removeprefix(f"{PROJECT}/"))["uid"], pack["deps"])

    def test_explicit_and_unqualified_paths_in_generated_packs(self):
        cases = {
            "single": ("PY3_LIBRARY", "", False),
            "shared": ("PY23_LIBRARY", "", True),
            "selected": ("PY23_LIBRARY", "ONLY_TAGS(PY3)\n", False),
        }
        for target, (kind, tags, _) in cases.items():
            module = f"{PROJECT}/{target}"
            self.write(f"{target}/ya.make", f"""{kind}()
{tags}PY_SRCS(TOP_LEVEL local.py ${{BINDIR}}/./direct.py=direct ${{ARCADIA_BUILD_ROOT}}/{module}/./rooted.py=rooted)
COPY_FILE(template.py local.py)
COPY_FILE(template.py direct.py)
COPY_FILE(template.py rooted.py)
END()
""")
            self.write(f"{target}/template.py", "VALUE = 42\n")

        graph = self.python_graph(*cases)
        for target, (_, _, registered) in cases.items():
            with self.subTest(target=target):
                module = f"{PROJECT}/{target}"
                rooted = "rooted.py" if registered else "./rooted.py"
                items = [
                    (f"{module}/./direct.py-", "py/direct.py", "${BINDIR}/./direct.py"),
                    (f"{module}/local.py-" if registered else "local.py-", "py/local.py", "local.py"),
                    (f"{module}/{rooted}-", "py/rooted.py", f"${{ARCADIA_BUILD_ROOT}}/{module}/./rooted.py"),
                ]
                self.assert_generated_pack(graph, target, items, [f"{module}/{name}.py" for name in ("direct", "local", "rooted")])

    def test_search_dirs_for_pack_names_use_the_plugin_resolution(self):
        for target in ("first", "last"):
            producer = f"{target}/producer"
            consumer = f"{target}/consumer"
            self.write(f"{producer}/ya.make", "PY3_LIBRARY()\nCOPY_FILE(template.py gen/module.py)\nEND()\n")
            self.write(f"{producer}/template.py", "VALUE = 17\n")
            self.write(f"{consumer}/ya.make", f"""PY3_LIBRARY()
PEERDIR({PROJECT}/{producer})
SRCDIR(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/{producer}/gen {PROJECT}/{consumer}/src)
PY_SRCS(NAMESPACE sample module.py)
END()
""")
            self.write(f"{consumer}/src/module.py", "VALUE = 42\n")

        graph = self.python_graph("first/producer", "first/consumer", "last/consumer", "last/producer")
        for target, already_registered in (("first", True), ("last", False)):
            with self.subTest(target=target):
                path = f"{PROJECT}/{target}/producer/gen/module.py"
                source_dir = f"{PROJECT}/{target}/consumer/src"
                source_name = path if already_registered else f"{source_dir}/module.py"
                self.assert_generated_pack(
                    graph, f"{target}/consumer", [(source_name + "-", "py/sample/module.py", "module.py")], [path],
                    [] if already_registered else [self.namespace_record(source_dir, "sample.")],
                )

    def test_tests_of_a_directory_are_queued_before_its_recurses(self):
        # The test reaches the consumer by its PEERDIR before the producer when it peers the
        # consumer first, so the plugin of the consumer does not see the generated source yet.
        cases = {"consumer_first": ("consumer", "producer"), "producer_first": ("producer", "consumer")}
        self.write("ya.make", f"RECURSE({' '.join(cases)})\n")
        for target, peers in cases.items():
            module = f"{PROJECT}/{target}"
            self.write(f"{target}/ya.make", "RECURSE(producer consumer)\nRECURSE_FOR_TESTS(tests)\n")
            self.write(f"{target}/producer/ya.make", "PY3_LIBRARY()\nCOPY_FILE(template.py gen/module.py)\nEND()\n")
            self.write(f"{target}/producer/template.py", "VALUE = 17\n")
            self.write(f"{target}/consumer/ya.make", f"""PY3_LIBRARY()
PEERDIR({module}/producer)
SRCDIR(${{ARCADIA_BUILD_ROOT}}/{module}/producer/gen {module}/consumer/src)
PY_SRCS(NAMESPACE sample module.py)
END()
""")
            self.write(f"{target}/consumer/src/module.py", "VALUE = 42\n")
            self.write(f"{target}/tests/ya.make", f"PY3TEST()\nPEERDIR({' '.join(f'{module}/{peer}' for peer in peers)})\nTEST_SRCS(test_answer.py)\nEND()\n")
            self.write(f"{target}/tests/test_answer.py", "def test_answer():\n    assert True\n")

        graph = self.graph("-t", "--target-platform=default-linux-x86_64", "-DPY3_RESFS_STATIC=yes", "-DPY3_RESFS_PACK_GROUP=1024")
        for target, (first, _) in cases.items():
            with self.subTest(target=target):
                path = f"{PROJECT}/{target}/producer/gen/module.py"
                source_dir = f"{PROJECT}/{target}/consumer/src"
                registered = first == "producer"
                self.assert_generated_pack(
                    graph, f"{target}/consumer", [((path if registered else f"{source_dir}/module.py") + "-", "py/sample/module.py", "module.py")],
                    [path], [] if registered else [self.namespace_record(source_dir, "sample.")],
                )

    def test_packs_wait_for_generated_inputs_in_build_search_dirs(self):
        cases = {
            "search": ("gen/generated.py", "generated.py"),
            "root": ("generated.py", f"{PROJECT}/root/generated.py"),
        }
        for target, (output, token) in cases.items():
            module = f"{PROJECT}/{target}"
            srcdir = f"SRCDIR(${{ARCADIA_BUILD_ROOT}}/{module}/gen)\n" if target == "search" else ""
            self.write(f"{target}/ya.make", f"""PY3_LIBRARY()
{srcdir}COPY_FILE(intermediate.py {output})
COPY_FILE(template.py intermediate.py)
PY_SRCS({token}=generated)
END()
""")
            self.write(f"{target}/template.py", "VALUE = 42\n")

        graph = self.python_graph(*cases)
        for target, (output, token) in cases.items():
            with self.subTest(target=target):
                path = f"{PROJECT}/{target}/{output}"
                self.assert_generated_pack(graph, target, [(token + "-", "py/generated.py", token)], [path])
                self.assertIn(self.node(graph, f"{target}/intermediate.py")["uid"], self.node(graph, f"{target}/{output}")["deps"])


class PythonResfsTest(PythonResfsGraphTest):
    def setUp(self):
        super().setUp()
        self.write("empty.policy", "")
        self.write_tree("build/internal/conf/rules.conf", f"PEERDIRS_RULES_PATH={PROJECT}/empty.policy\n")

    def python_graph(self, *flags):
        return self.graph("--target-platform=default-linux-x86_64", "-k", *flags)

    def selective_graph(self, *flags):
        # A separate target keeps the graph available even if a backend rejects the modifier.
        self.write("control/ya.make", "LIBRARY(control)\nSRCS(control.cpp)\nEND()\n")
        self.write("control/control.cpp", "int answer() { return 42; }\n")
        return self.python_graph(f"{PROJECT}/control", *flags)

    def test_default_packs_use_resource_order_and_content_boundaries(self):
        self.write("ya.make", f"""PY3_LIBRARY()
SRCDIR({PROJECT}/src)
PY_SRCS(NAMESPACE mixed gamma.py beta.py alpha.py alias.py=custom.tone𐐀 TOP_LEVEL bare.py)
PY_SRCS(TOP_LEVEL z.py y.py i.py hhh.py h.py ggg.py g.py e.py d.py aaa.py)
END()
""")
        sources = {
            "bare": ("bare.py", "bare.py"),
            "custom/tone𐐀": ("alias.py", "alias.py"),
            "mixed/alpha": ("alpha.py", "alpha.py"),
            "mixed/beta": ("beta.py", "beta.py"),
            "mixed/gamma": ("gamma.py", "src/gamma.py"),
            **{name: (name + ".py", name + ".py") for name in "aaa d e g ggg h hhh i y z".split()},
        }
        for _, path in sources.values():
            self.write(path, "VALUE = 42\n")
        graph = self.python_graph("-DPY3_RESFS_PACK_GROUP=2")
        packs = self.packs(graph)
        # The second call hits the size cap after eight names and ends with a tail.
        groups = [
            (["bare"], [
                self.namespace_record(PROJECT, ".:mixed."),
                self.namespace_record(f"{PROJECT}/src", "mixed."),
            ]),
            (["custom/tone𐐀", "mixed/alpha"], []),
            (["mixed/beta"], []),
            (["mixed/gamma"], []),
            ("aaa d e g ggg h hhh i".split(), [self.namespace_record(PROJECT, ".")]),
            (["y", "z"], []),
        ]
        expected = {}
        for names, records in groups:
            paths = [f"{PROJECT}/{sources[name][1]}" for name in names]
            items = [(path + "-", f"py/{name}.py", sources[name][0]) for name, path in zip(names, paths)]
            output = self.pack_path([], items, records)
            expected[output] = (items, paths, records)
        self.assertEqual(packs.keys(), expected.keys(), "expected six content-named .pyres producers")
        for output, (items, paths, records) in expected.items():
            self.assert_pack(packs[output], output, [], items, ["$(S)/" + path for path in paths], paths, records)
            self.assertIn(packs[output]["uid"], graph["result"])
        self.assertFalse(any(path.endswith(".yapyc3") and path.startswith(f"$(B)/{PROJECT}/")
                             for node in graph["graph"] for path in node["outputs"]))

    def test_selective_packs_keep_generated_input_producers(self):
        self.write("ya.make", f"""PY3_LIBRARY()
RUN_PYTHON3(generate.py direct.py found/search.py rooted.py OUT_NOAUTO direct.py found/search.py rooted.py)
SRCDIR(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/found)
PY_SRCS(${{BINDIR}}/direct.py=direct search.py=search ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/rooted.py=rooted SELECTIVE_INPUTS)
PY_SRCS(TOP_LEVEL plain.py)
END()
""")
        self.write("generate.py", """from pathlib import Path
import sys

for filename in sys.argv[1:]:
    output = Path(filename)
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text('VALUE = 42\\n')
""")
        self.write("plain.py", "VALUE = 42\n")
        graph = self.selective_graph("-DPY3_RESFS_STATIC=yes", "-DPY3_RESFS_PACK_GROUP=1", "-DPYBUILD_NO_PY=yes")
        packs = self.packs(graph)
        self.assertEqual(len(packs), 4, "expected one .pyres producer per source")
        generated = self.node(graph, "direct.py")
        flags = ["--no-py"]
        for path, dest, token, source_name in [
            ("direct.py", "direct", "${BINDIR}/direct.py", f"{PROJECT}/direct.py"),
            ("rooted.py", "rooted", f"${{ARCADIA_BUILD_ROOT}}/{PROJECT}/rooted.py", f"{PROJECT}/rooted.py"),
            ("found/search.py", "search", "search.py", "search.py"),
        ]:
            with self.subTest(path=path):
                root_relative = f"{PROJECT}/{path}"
                items = [(source_name + "-", f"py/{dest}.py", token)]
                output = self.pack_path(flags, items, [])
                self.assertIn(output, packs)
                node = packs[output]
                self.assertIn(generated["uid"], node["deps"])
                self.assert_pack(node, output, flags, items, [f"$(B)/{root_relative}"], [root_relative], [], selective=True)
                self.assertEqual({p for p in node["inputs"] if f"/{PROJECT}/" in p}, {
                    f"$(B)/{root_relative}", f"$(B)/{PROJECT}/direct.py",
                })
        records = [self.namespace_record(PROJECT, ".")]
        items = [(f"{PROJECT}/plain.py-", "py/plain.py", "plain.py")]
        output = self.pack_path(flags, items, records)
        self.assertIn(output, packs)
        self.assert_pack(packs[output], output, flags, items, [f"$(S)/{PROJECT}/plain.py"], [f"{PROJECT}/plain.py"], records)

    def test_external_sources_keep_metadata_and_generated_sources_pack_without_bytecode(self):
        self.write("ya.make", """PY3_LIBRARY()
COPY_FILE(template.py generated.py)
PY_SRCS(NAMESPACE external source.py generated.py)
END()
""")
        for name in ("source.py", "template.py"):
            self.write(name, "VALUE = 42\n")
        graph = self.python_graph("-DEXTERNAL_PY_FILES=yes", "-DPYBUILD_NO_PYC=yes")
        flags = ["--no-pyc"]
        items = [("generated.py-", "py/external/generated.py", "generated.py")]
        records = [self.namespace_record(PROJECT, "external.")]
        output = self.pack_path(flags, items, records)
        packs = self.packs(graph)
        self.assertEqual(packs.keys(), {output})
        self.assert_pack(packs[output], output, flags, items, [f"$(B)/{PROJECT}/generated.py"], [f"{PROJECT}/generated.py"], records)
        self.assertIn(packs[output]["uid"], graph["result"])
        self.assertNotIn(f"$(S)/{PROJECT}/source.py", packs[output]["inputs"])
        self.assertIn(self.node(graph, "generated.py")["uid"], packs[output]["deps"])
        arguments = [arg for node in graph["graph"] for arg in self.command_args(node)]
        self.assertIn(f"resfs/src/resfs/file/py/external/source.py={PROJECT}/source.py", arguments)

    def test_proto_and_swig_generated_sources_follow_their_own_py_srcs_calls(self):
        self.write("ya.make", "PY3_LIBRARY()\nPY_SRCS(TOP_LEVEL answer.proto second.proto SWIG_CPP api.swg)\nEND()\n")
        for name in ("answer", "second"):
            self.write(name + ".proto", f'syntax = "proto3"; message {name.title()} {{ int32 value = 1; }}\n')
        self.write("api.swg", '%module api\n%inline %{ int answer(void) { return 42; } %}\n')
        graph = self.python_graph("-DPY3_RESFS_PACK_GROUP=1024")
        packs = self.packs(graph)
        self.assertEqual(len(packs), 2, "expected separate .pyres producers for SWIG and the proto batch")
        for sources in [[("api.py", "api.py")], [
            ("answer__intpy3___pb2.py", "answer_pb2.py"), ("second__intpy3___pb2.py", "second_pb2.py"),
        ]]:
            paths = [f"{PROJECT}/{path}" for path, _ in sources]
            items = [(path + "-", "py/" + dest, "${ARCADIA_BUILD_ROOT}/" + path) for path, (_, dest) in zip(paths, sources)]
            output = self.pack_path([], items, [])
            self.assertIn(output, packs)
            node = packs[output]
            self.assert_pack(node, output, [], items, ["$(B)/" + path for path in paths], paths, [])
            self.assertIn(node["uid"], graph["result"])
            for path, _ in sources:
                self.assertIn(self.node(graph, path)["uid"], node["deps"])

    def test_swig_module_is_packed_by_its_own_py_srcs_call(self):
        self.write("ya.make", "RECURSE(mixed py23)\n")
        self.write("mixed/ya.make", "PY3_LIBRARY()\nPY_SRCS(SWIG_C TOP_LEVEL lib/__init__.py lib/_api.swg)\nEND()\n")
        self.write("mixed/lib/__init__.py", "value = 1\n")
        self.write("py23/ya.make", "PY23_LIBRARY()\nPY_SRCS(TOP_LEVEL api.swg=yandex_api)\nEND()\n")
        for swig in ("mixed/lib/_api.swg", "py23/api.swg"):
            self.write(swig, "%module api\n%inline %{ int answer(void) { return 42; } %}\n")
        packs = self.packs(self.python_graph())
        namespace = [self.namespace_record(f"{PROJECT}/mixed", ".")]
        expected = {
            "mixed": [([("mixed/lib/__init__.py", "py/lib/__init__.py", False)], namespace),
                      ([("mixed/lib/_api.py", "py/lib/_api.py", True)], [])],
            "py23": [([("py23/yandex_api.py", "py/yandex_api.py", True)], [])],
        }
        outputs = set()
        for directory, batches in expected.items():
            for batch, records in batches:
                paths = [f"{PROJECT}/{path}" for path, _, _ in batch]
                # A source keeps the path written in PY_SRCS; a generated one is named from the build root.
                items = [(path + "-", dest, "${ARCADIA_BUILD_ROOT}/" + path if generated else written.split("/", 1)[1])
                         for path, (written, dest, generated) in zip(paths, batch)]
                inputs = [("$(B)/" if generated else "$(S)/") + path for path, (_, _, generated) in zip(paths, batch)]
                output = self.pack_path([], items, records, f"{PROJECT}/{directory}")
                with self.subTest(pack=batch[0][0]):
                    self.assertIn(output, packs)
                    self.assert_pack(packs[output], output, [], items, inputs, paths, records)
                outputs.add(output)
        self.assertEqual(set(packs), outputs)

    def test_program_receives_own_and_transitive_pack_outputs(self):
        self.write("ya.make", f"""PY3_PROGRAM(answer)
PY_SRCS(MAIN main.py)
PEERDIR({PROJECT}/middle)
LD_PLUGIN(shared.py)
IF (MODULE_TAG == PY3_BIN_LIB)
    LD_PLUGIN(library.py)
ELSE()
    LD_PLUGIN(binary.py)
ENDIF()
END()
""")
        self.write("main.py", "def main():\n    return 0\n")
        self.write("middle/ya.make", f"PY3_LIBRARY()\nPEERDIR({PROJECT}/leaf)\nEND()\n")
        self.write("leaf/ya.make", "PY3_LIBRARY()\nPY_SRCS(TOP_LEVEL leaf.py)\nLD_PLUGIN(plugin.py)\nEND()\n")
        self.write("leaf/leaf.py", "VALUE = 42\n")
        for name in ("library.py", "binary.py", "shared.py", "leaf/plugin.py"):
            self.write(name, "def onlink_cmd(cmd): return cmd\n")
        graph = self.python_graph()
        packs = self.packs(graph)
        self.assertEqual(len(packs), 2)
        link = self.node(graph, "answer")
        self.assertIn(link["uid"], graph["result"])
        for output, node in packs.items():
            self.assertIn(output, link["inputs"])
            self.assertIn(node["uid"], link["deps"])
            self.assertEqual(node["uid"] in graph["result"], f"/{PROJECT}/leaf/" not in output)
        for name, result in (("library.py", True), ("binary.py", False), ("shared.py", True), ("leaf/plugin.py", False)):
            with self.subTest(plugin=name):
                plugin = self.node(graph, name + ".pyplugin")
                self.assertIn(plugin["outputs"][0], link["inputs"])
                self.assertIn(plugin["uid"], link["deps"])
                self.assertEqual(plugin["uid"] in graph["result"], result)

    def test_explicit_python_binary_keeps_its_pack_as_a_link_input(self):
        self.write("ya.make", "PY3_PROGRAM_BIN(answer)\nPY_SRCS(MAIN main.py)\nLD_PLUGIN(plugin.py)\nEND()\n")
        self.write("main.py", "def main():\n    return 0\n")
        self.write("plugin.py", "def onlink_cmd(cmd): return cmd\n")
        graph = self.python_graph()
        packs = self.packs(graph)
        self.assertEqual(len(packs), 1)
        pack, = packs.values()
        link = self.node(graph, "answer")
        self.assertIn(pack["outputs"][0], link["inputs"])
        self.assertIn(pack["uid"], link["deps"])
        self.assertIn(self.node(graph, "plugin.py.pyplugin")["uid"], link["deps"])
        self.assertEqual(set(graph["result"]), {link["uid"]})

    def test_python_library_variant_can_be_excluded_from_start_targets(self):
        self.write("ya.make", """PY3_PROGRAM(answer)
PY_SRCS(MAIN main.py)
IF (MODULE_TAG == PY3_BIN_LIB)
    DISABLE(START_TARGET)
ENDIF()
END()
""")
        self.write("main.py", "def main():\n    return 0\n")
        graph = self.python_graph()
        packs = self.packs(graph)
        self.assertEqual(len(packs), 1)
        pack, = packs.values()
        link = self.node(graph, "answer")
        self.assertIn(pack["uid"], link["deps"])
        self.assertEqual(set(graph["result"]), {link["uid"]})

    def test_program_uses_only_configured_variants(self):
        path = "build/conf/python.conf"
        conf, replaced = re.subn(
            r"(?ms)^multimodule PY3_PROGRAM \{.*?^\}",
            "multimodule PY3_PROGRAM {\n    module PY3_BIN: PY3_PROGRAM_BIN {\n    }\n}",
            (self.root / path).read_text(),
        )
        self.assertEqual(replaced, 1)
        self.write_tree(path, conf)
        self.write("ya.make", "PY3_PROGRAM(answer)\nPY_SRCS(MAIN main.py)\nSRCS(native.cpp)\nEND()\n")
        self.write("main.py", "def main():\n    return 0\n")
        self.write("native.cpp", "int value() { return 42; }\n")
        graph = self.python_graph()
        self.assertEqual(
            [output for node in graph["graph"] if node["uid"] in graph["result"] for output in node["outputs"]],
            [f"$(B)/{PROJECT}/answer"],
        )

    def test_program_respects_configured_submodule_exclusion(self):
        self.write("ya.make", "PY3_PROGRAM(answer)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("main.py", "def main():\n    return 0\n")
        graph = self.python_graph("-DEXCLUDE_SUBMODULES=PY3_BIN_LIB")
        self.assertFalse(self.packs(graph))
        self.assertEqual(set(graph["result"]), {self.node(graph, "answer")["uid"]})

    def test_program_respects_the_library_variants_default_tag_selection(self):
        path = "build/conf/python.conf"
        conf = (self.root / path).read_text()
        library = "module PY3_BIN_LIB: PY3_LIBRARY {"
        self.assertIn(library, conf)
        self.write_tree(path, conf.replace(library, library + "\n        .INCLUDE_TAG=no", 1))
        self.write("main.py", "def main():\n    return 0\n")
        for tags in ("", "ONLY_TAGS(PY3_BIN PY3_BIN_LIB)"):
            with self.subTest(tags=tags):
                self.write("ya.make", f"PY3_PROGRAM(answer)\n{tags}\nPY_SRCS(MAIN main.py)\nEND()\n")
                graph = self.python_graph()
                link = self.node(graph, "answer")
                packs = self.packs(graph)
                expected = {link["uid"]}
                if tags:
                    pack, = packs.values()
                    self.assertIn(pack["uid"], link["deps"])
                    expected.add(pack["uid"])
                else:
                    self.assertFalse(packs)
                self.assertEqual(set(graph["result"]), expected)

    def test_only_tags_keeps_just_the_selected_python_program_variant(self):
        self.write("main.py", "def main():\n    return 0\n")
        self.write("native.cpp", "int value() { return 42; }\n")
        for tag in ("PY3_BIN", "PY3_BIN_LIB"):
            with self.subTest(tag=tag):
                self.write("ya.make", f"PY3_PROGRAM(answer)\nONLY_TAGS({tag})\nPY_SRCS(MAIN main.py)\nSRCS(native.cpp)\nEND()\n")
                graph = self.python_graph()
                packs = self.packs(graph)
                if tag == "PY3_BIN":
                    self.assertFalse(packs)
                    expected = {self.node(graph, "answer")["uid"]}
                else:
                    pack, = packs.values()
                    expected = {self.node(graph, "libpy3answer.a")["uid"], pack["uid"]}
                self.assertEqual(set(graph["result"]), expected)

    def test_only_tags_uses_the_first_configured_variant(self):
        self.write("ya.make", """PY3_PROGRAM(answer)
IF (MODULE_TAG == PY3_BIN_LIB)
    ONLY_TAGS(PY3_BIN_LIB)
ENDIF()
PY_SRCS(MAIN main.py)
SRCS(native.cpp)
END()
""")
        self.write("main.py", "def main():\n    return 0\n")
        self.write("native.cpp", "int value() { return 42; }\n")
        graph = self.python_graph()
        pack, = self.packs(graph).values()
        archive = self.node(graph, "libpy3answer.a")
        self.assertEqual(set(graph["result"]), {pack["uid"], archive["uid"]})

    def test_program_library_variant_exports_legacy_global_archive(self):
        self.write("ya.make", "PY3_PROGRAM(answer)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("main.py", "def main():\n    return 0\n")
        graph = self.python_graph("-DPY3_RESFS_STATIC=no")
        self.assertFalse(self.packs(graph))
        link = self.node(graph, "answer")
        archive = self.node(graph, "libpy3answer.global.a")
        self.assertIn(archive["uid"], link["deps"])
        self.assertIn(archive["uid"], graph["result"])

    def test_bundle_does_not_promote_its_python_members_packs(self):
        self.write("ya.make", f"UNION()\nBUNDLE({PROJECT}/member)\nEND()\n")
        self.write("member/ya.make", "PY3_PROGRAM(answer)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("member/main.py", "def main():\n    return 0\n")
        graph = self.python_graph()
        packs = self.packs(graph)
        self.assertEqual(len(packs), 1)
        pack, = packs.values()
        self.assertIn(pack["uid"], self.node(graph, "member/answer")["deps"])
        self.assertNotIn(pack["uid"], graph["result"])

    def test_selective_bytecode_is_scoped_to_its_call_when_static_packs_are_off(self):
        self.write("ya.make", """PY3_LIBRARY()
COPY_FILE(template.py generated.py)
COPY_FILE(template.py rooted.py)
PY_SRCS(marked.py generated.py ${BINDIR}/rooted.py=rooted SELECTIVE_INPUTS)
PY_SRCS(plain.py)
END()
""")
        for name in ("marked.py", "plain.py", "template.py"):
            self.write(name, "VALUE = 42\n")
        graph = self.selective_graph("-DPY3_RESFS_STATIC=no")
        self.assertFalse(self.packs(graph))
        for name in ("marked", "generated", "rooted", "plain"):
            with self.subTest(name=name):
                suffix = ".py.pccg.yapyc3" if name == "rooted" else ".py.yapyc3"
                compiled = self.node(graph, name + suffix)
                expected = None if name == "plain" else "yes"
                self.assertEqual(compiled["kv"].get("selective_inputs"), expected)
                is_generated = name in ("generated", "rooted")
                path = f"$({'B' if is_generated else 'S'})/{PROJECT}/{name}.py"
                self.assertIn(path, compiled["inputs"])
                if is_generated:
                    self.assertIn(self.node(graph, name + ".py")["uid"], compiled["deps"])
                if name == "rooted":
                    self.assertIn(path + "-", self.command_args(compiled))
