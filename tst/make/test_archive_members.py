from tst.make.lib import MakeTest, PROJECT


LINUX = "--target-platform=default-linux-x86_64"


class ArchiveMembersTest(MakeTest):
    def library(self, statements, directory=""):
        self.write(f"{directory}ya.make", f"LIBRARY(answer)\nNO_PLATFORM()\n{statements}\nEND()\n")

    def generator(self):
        self.write("generate.py", "print('generated output')\n")

    def sources(self, *files):
        for file in files:
            self.write(file, "static_assert(true);\n")

    def module_extensions(self, inputs, global_inputs):
        conf = "build/ymake.core.conf"
        declaration = "module LIBRARY: _LIBRARY {"
        text = (self.root / conf).read_text()
        self.assertIn(declaration, text)
        properties = f"\n    .EXTS={inputs}\n    .GLOBAL_EXTS={global_inputs}"
        self.write_tree(conf, text.replace(declaration, declaration + properties, 1))

    def assert_archive(self, graph, output, members, producers, extra_inputs=(), *, variant_object=None):
        output_path = f"$(B)/{PROJECT}/{output}"
        if variant_object is None:
            archive = self.node(graph, output)
        else:
            object_uid = self.node(graph, variant_object)["uid"]
            archive, = [node for node in graph["graph"] if output_path in node["outputs"] and object_uid in node["deps"]]
        args, = [command["cmd_args"] for command in archive["cmds"]
                 if any(arg.endswith("/build/scripts/link_lib.py") for arg in command["cmd_args"])]
        args = [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in args]
        self.assertTrue(args[0].endswith("/bin/python3"), args)
        self.assertEqual(args[1], "$(S)/build/scripts/link_lib.py")
        self.assertTrue(args[2].endswith("/bin/llvm-ar"), args)
        self.assertEqual(args[3:], ["LLVM_AR", "gnu", "$(B)", "None", "--", "--", output_path, *members])
        self.assertCountEqual(archive["inputs"], ["$(S)/build/scripts/link_lib.py", *members, *extra_inputs])

        fixture_nodes = {node["uid"]: node["outputs"] for node in graph["graph"]
                         if any(f"/{PROJECT}/" in path for path in node["outputs"])}
        deps = [uid for uid in archive["deps"] if uid in fixture_nodes]
        unique_deps = set(deps)
        expected = []
        for path in self.paths(*producers):
            matches = [uid for uid in unique_deps if path in fixture_nodes[uid]]
            self.assertEqual(len(matches), 1, f"{output}: expected one dependency producing {path}")
            expected.extend(matches)
        self.assertCountEqual(deps, expected)

    @staticmethod
    def paths(*members):
        return [f"$(B)/{PROJECT}/{member}" for member in members]

    def test_direct_generated_members_precede_compiled_objects(self):
        self.generator()
        self.sources("z.cpp", "a.cpp", "registration.cpp")
        self.write("template.txt", "generated input\n")
        self.library("""SRCS(z.cpp)
RUN_PYTHON3(generate.py OUT z.pyplugin z.o z.a ignored.txt OUT_NOAUTO quiet.pyplugin quiet.o unused.cpp)
COPY_FILE(template.txt copied.pyplugin)
SRCS(a.cpp)
COPY_FILE(template.txt copied.ld AUTO)
RUN_PYTHON3(generate.py OUT a.a a.pyplugin a.o generated.cpp)
RUN_PYTHON3(generate.py STDOUT stdout.pyplugin)
RUN_PYTHON3(generate.py STDOUT_NOAUTO quiet.ld)
RUN_PYTHON3(generate.py OUT unused.txt)
SRCS(GLOBAL registration.cpp)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths(
            "z.pyplugin", "z.o", "z.a", "quiet.pyplugin", "quiet.o", "copied.pyplugin", "copied.ld",
            "a.a", "a.pyplugin", "a.o", "stdout.pyplugin", "quiet.ld", "z.cpp.o", "a.cpp.o", "generated.cpp.o"),
            ("z.pyplugin", "copied.pyplugin", "copied.ld", "a.a", "stdout.pyplugin", "quiet.ld", "z.cpp.o", "a.cpp.o", "generated.cpp.o"))
        self.assert_archive(graph, "libanswer.global.a", self.paths("registration.cpp.o"), ("registration.cpp.o",))

    def test_explicit_source_members_have_separate_paths_from_generated_members(self):
        self.generator()
        self.sources("library/z.cpp", "library/a.cpp", "shared/consumer.cpp")
        self.write("ya.make", "RECURSE(library shared)\n")
        self.write("shared/ya.make", f"DLL(consumer)\nNO_PLATFORM()\nPEERDIR({PROJECT}/library)\nSRCS(consumer.cpp)\nEND()\n")
        for file in ("hook.pyplugin", "unlisted.pyplugin", "seed.o", "seed.a"):
            self.write(f"library/{file}", "source file\n")
        self.library("""SRCS(z.cpp hook.pyplugin seed.o)
RUN_PYTHON3(../generate.py OUT receipt.txt hook.pyplugin generated.pyplugin)
SRCS(a.cpp seed.a)""", "library/")
        graph = self.graph(LINUX)
        sources = [f"$(S)/{PROJECT}/library/{file}" for file in ("hook.pyplugin", "seed.o", "seed.a")]

        for suffix in (".o", ".pic.o"):
            with self.subTest(suffix=suffix):
                objects = (f"library/z.cpp{suffix}", f"library/a.cpp{suffix}")
                self.assert_archive(graph, "library/libanswer.a", [*sources, *self.paths("library/hook.pyplugin", "library/generated.pyplugin", *objects)],
                                    ("library/hook.pyplugin", *objects), self.paths("library/receipt.txt"), variant_object=objects[0])

    def test_explicit_member_must_resolve_before_generator_actions(self):
        self.generator()
        self.sources("value.cpp")

        for path in ("generated.pyplugin", "${BINDIR}/generated.pyplugin"):
            with self.subTest(path=path):
                self.library(f"SRCS(value.cpp {path})\nRUN_PYTHON3(generate.py OUT generated.pyplugin)")
                result = self.make(LINUX)
                self.assertNotEqual(result.returncode, 0, result.stderr)
                self.assertIn("generated.pyplugin", result.stderr)

    def test_output_matching_a_module_extension_can_be_the_only_member(self):
        self.generator()
        self.write("ya.make", "RECURSE(member ignored fake generated consumer)\n")
        self.library("RUN_PYTHON3(../generate.py OUT_NOAUTO lone.pyplugin)", "member/")
        self.library("""RUN_PYTHON3(../generate.py OUT text.txt)
RUN_PYTHON3(../generate.py OUT_NOAUTO unused.cpp)
IF(OS_WINDOWS)
    RUN_PYTHON3(../generate.py OUT inactive.pyplugin)
ENDIF()""", "ignored/")
        self.library("ENABLE(_FAKE_MODULE)\nRUN_PYTHON3(../generate.py OUT fake.pyplugin)", "fake/")
        self.write("generated/ya.make", "GEN_LIBRARY(producer)\nRUN_PYTHON3(../generate.py OUT peer.pyplugin)\nEND()\n")
        self.library(f"PEERDIR({PROJECT}/generated)\nSRCS(value.cpp)", "consumer/")
        self.sources("consumer/value.cpp")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "member/libanswer.a", self.paths("member/lone.pyplugin"), ("member/lone.pyplugin",))
        self.assert_archive(graph, "consumer/libanswer.a", self.paths("consumer/value.cpp.o"), ("consumer/value.cpp.o",))
        self.node(graph, "generated/producer.pkg.fake")
        outputs = {path for node in graph["graph"] for path in node["outputs"]}
        for output in self.paths("ignored/libanswer.a", "ignored/text.txt", "ignored/unused.cpp.o", "ignored/inactive.pyplugin",
                                 "fake/libanswer.a", "fake/fake.pyplugin"):
            self.assertNotIn(output, outputs)

    def test_program_and_extraction_members_follow_output_order(self):
        self.write("tool/ya.make", "PROGRAM(generator)\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        self.write("tool/main.cpp", "int main() { return 0; }\n")
        self.write("seed.tar", "archive input\n")
        self.write("layout.in", "configured linker script\n")
        self.sources("value.cpp")
        self.library(f"""SRCS(value.cpp)
RUN_PROGRAM({PROJECT}/tool second.a first.pyplugin OUT first.pyplugin second.a OUT_NOAUTO unused.cpp last.pyplugin STDOUT_NOAUTO quiet.ld)
FROM_ARCHIVE(seed.tar OUT unpacked.pyplugin OUT_NOAUTO unpacked.a)
FROM_SANDBOX(123456 OUT fetched.pyplugin OUT_NOAUTO fetched.o)
CONFIGURE_FILE(layout.in configured.ld)
ARCHIVE(NAME wrapped.a seed.tar)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths(
            "second.a", "first.pyplugin", "last.pyplugin", "quiet.ld", "unpacked.pyplugin", "unpacked.a",
            "fetched.pyplugin", "fetched.o", "configured.ld", "wrapped.a", "value.cpp.o"),
            ("second.a", "unpacked.pyplugin", "fetched.pyplugin", "configured.ld", "wrapped.a", "value.cpp.o"),
            (f"$(S)/{PROJECT}/layout.in",))

    def test_global_outputs_use_global_extension_rules(self):
        self.generator()
        self.sources("registration.cpp", "value.cpp")
        self.library("""SRCS(GLOBAL registration.cpp)
RUN_PYTHON3(generate.py OUT ordinary.pyplugin ordinary.o OUT_GLOBAL metadata.pyplugin registration.o global.a generated.cpp)
RUN_PYTHON3(generate.py OUT_GLOBAL standalone.pyplugin standalone.a)
SRCS(value.cpp)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths("ordinary.pyplugin", "ordinary.o", "value.cpp.o"),
                            ("ordinary.pyplugin", "value.cpp.o"))
        self.assert_archive(graph, "libanswer.global.a", self.paths("registration.o", "registration.cpp.o", "generated.cpp.o"),
                            ("ordinary.pyplugin", "registration.cpp.o", "generated.cpp.o"), self.paths("ordinary.pyplugin"))
        self.assertNotIn(f"$(B)/{PROJECT}/OUT_GLOBAL", self.node(graph, "registration.o")["outputs"])
        standalone = self.node(graph, "standalone.pyplugin")
        self.assertCountEqual(standalone["outputs"], self.paths("standalone.pyplugin", "standalone.a"))
        self.assertIn(standalone["uid"], graph["result"])

    def resource_output_graph(self, extensions):
        self.module_extensions(extensions, ".o")
        self.generator()
        self.sources("value.cpp")
        self.library("""SRCS(value.cpp)
RUN_PYTHON3(generate.py OUT local.pyres local.o local.a OUT_NOAUTO quiet.pyres OUT_GLOBAL forwarded.pyres global.o global.a)
RUN_PYTHON3(generate.py OUT_GLOBAL standalone.pyres)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.global.a", self.paths("global.o"), ("local.pyres",),
                            self.paths("local.pyres"))
        self.assertCountEqual(self.node(graph, "local.pyres")["outputs"], self.paths(
            "local.pyres", "local.o", "local.a", "quiet.pyres", "forwarded.pyres", "global.o", "global.a"))
        return graph

    def test_resource_extension_is_routed_by_output_scope(self):
        graph = self.resource_output_graph(".o .a .pyres")
        self.assert_archive(graph, "libanswer.a",
                            self.paths("local.pyres", "local.o", "local.a", "quiet.pyres", "value.cpp.o"),
                            ("local.pyres", "value.cpp.o"))
        standalone = self.node(graph, "standalone.pyres")
        self.assertEqual(standalone["outputs"], self.paths("standalone.pyres"))
        self.assertIn(standalone["uid"], graph["result"])

    def test_resource_outputs_without_a_configured_archive_extension(self):
        graph = self.resource_output_graph(".o .a")
        self.assert_archive(graph, "libanswer.a", self.paths("local.o", "local.a", "value.cpp.o"),
                            ("local.pyres", "value.cpp.o"), self.paths("local.pyres"))
        standalone, = self.paths("standalone.pyres")
        self.assertTrue(all(standalone not in node["outputs"] for node in graph["graph"]))

    def test_configured_output_modifiers_control_the_action_queue(self):
        conf = "build/ymake.core.conf"
        text = (self.root / conf).read_text()
        original = "${hide;output:OUT} ${hide;noauto;output:OUT_NOAUTO} ${hide;global;output:OUT_GLOBAL}"
        replacement = "${hide;global;output:OUT} ${hide;tmp:OUT_NOAUTO} ${hide;noauto;output:OUT_GLOBAL}"
        self.assertEqual(text.count(original), 1)
        self.write_tree(conf, text.replace(original, replacement))
        self.generator()
        self.sources("value.cpp")
        self.library("""SRCS(value.cpp)
RUN_PYTHON3(generate.py OUT registration.o OUT_NOAUTO scratch.o OUT_GLOBAL member.a unused.cpp)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths("member.a", "value.cpp.o"),
                            ("member.a", "value.cpp.o"), self.paths("registration.o"))
        self.assert_archive(graph, "libanswer.global.a", self.paths("registration.o"), ("registration.o",))
        self.assertCountEqual(self.node(graph, "member.a")["outputs"],
                              self.paths("registration.o", "scratch.o", "member.a", "unused.cpp"))
        self.assertFalse(any(self.paths("unused.cpp.o")[0] in node["outputs"] for node in graph["graph"]))

    def test_joined_sources_are_members_in_action_order(self):
        self.generator()
        self.sources("value.cpp", "part.cpp")
        self.library("""SRCS(value.cpp)
JOIN_SRCS(joined.pyplugin part.cpp)
RUN_PYTHON3(generate.py OUT later.pyplugin)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths("joined.pyplugin", "later.pyplugin", "value.cpp.o"),
                            ("joined.pyplugin", "later.pyplugin", "value.cpp.o"), (f"$(S)/{PROJECT}/part.cpp",))

    def test_antlr_outputs_route_through_module_extensions(self):
        self.write("Value.g4", "grammar Value; value : 'value';\n")
        self.sources("value.cpp")
        self.library("""SRCS(value.cpp)
RUN_ANTLR4(Value.g4 -Dlanguage=Cpp IN Value.g4 OUT grammar.pyplugin grammar.o OUT_NOAUTO grammar.a unused.cpp)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths("grammar.pyplugin", "grammar.o", "grammar.a", "value.cpp.o"),
                            ("grammar.pyplugin", "value.cpp.o"))

    def test_retried_producer_contributes_members_when_it_is_ready(self):
        self.generator()
        self.sources("z.cpp", "a.cpp")
        self.library("""SRCS(z.cpp)
RUN_PYTHON3(generate.py IN ${BINDIR}/seed.txt OUT deferred.pyplugin)
RUN_PYTHON3(generate.py OUT seed.txt ready.pyplugin)
SRCS(a.cpp)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths("ready.pyplugin", "z.cpp.o", "a.cpp.o", "deferred.pyplugin"),
                            ("ready.pyplugin", "z.cpp.o", "a.cpp.o", "deferred.pyplugin"), self.paths("seed.txt"))
        self.assertIn(self.node(graph, "seed.txt")["uid"], self.node(graph, "deferred.pyplugin")["deps"])

    def test_module_definition_controls_direct_input_extensions(self):
        self.module_extensions(".o .record", ".o .record")
        self.generator()
        self.sources("value.cpp", "registration.cpp")
        self.library("""SRCS(value.cpp GLOBAL registration.cpp)
RUN_PYTHON3(generate.py OUT value.record excluded.pyplugin OUT_GLOBAL registration.record)
RUN_PYTHON3(generate.py OUT_NOAUTO other.record)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths("value.record", "other.record", "value.cpp.o"),
                            ("value.record", "other.record", "value.cpp.o"))
        self.assert_archive(graph, "libanswer.global.a", self.paths("registration.record", "registration.cpp.o"),
                            ("value.record", "registration.cpp.o"), self.paths("value.record"))

    def test_compiler_outputs_require_a_module_input_extension(self):
        self.module_extensions(".record", ".record")
        self.generator()
        self.sources("value.cpp", "registration.cpp")
        self.library("""SRCS(value.cpp GLOBAL registration.cpp)
RUN_PYTHON3(generate.py OUT value.record OUT_GLOBAL registration.record)""")
        graph = self.graph(LINUX)

        self.assert_archive(graph, "libanswer.a", self.paths("value.record"), ("value.record",))
        self.assert_archive(graph, "libanswer.global.a", self.paths("registration.record"),
                            ("value.record",), self.paths("value.record"))
