from tst.make.lib import MakeTest, PROJECT


LINUX = "--target-platform=default-linux-x86_64"
LD_CONF = "build/conf/linkers/ld.conf"
PLUGIN_RECIPE = "    _LD_ARCHIVER_KV_PLUGIN=--plugin ${input:_AR_PLUGIN}"


class ArchivePluginsTest(MakeTest):
    def library(self, statements, directory=""):
        self.write(f"{directory}ya.make", f"""LIBRARY(answer)
NO_PLATFORM()
SRCS(value.cpp)
SRCS(GLOBAL registration.cpp)
{statements}
END()
""")
        self.write(f"{directory}value.cpp", "int value() { return 7; }\n")
        self.write(f"{directory}registration.cpp", "int registration() { return 8; }\n")

    def generator(self):
        self.write("generate.py", """from pathlib import Path
import sys

for arg in sys.argv[1:]:
    path = Path(arg)
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("# Generated archive plugin\\n")
""")

    def configure_archives(self, *changes):
        config = (self.root / LD_CONF).read_text()
        for original, replacement in changes:
            self.assertEqual(config.count(original), 1, original)
            config = config.replace(original, replacement)
        self.write_tree(LD_CONF, config)

    @staticmethod
    def command(node):
        args, = [command["cmd_args"] for command in node["cmds"]
                 if any(arg.endswith("/build/scripts/link_lib.py") for arg in command["cmd_args"])]
        return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in args]

    def assert_archive(self, archive, output, obj, plugin, *extra_inputs):
        options = ["--plugin", plugin] if plugin else []
        inputs = [plugin] if plugin else []
        self.assert_archive_recipe(archive, output, obj, options, [*inputs, *extra_inputs])

    def assert_archive_recipe(self, archive, output, obj, options, recipe_inputs):
        args = self.command(archive)
        self.assertEqual(args[args.index("--"):], ["--", *options, "--", output, obj])
        inputs = [p for p in archive["inputs"] if f"/{PROJECT}/" in p]
        self.assertCountEqual(inputs, [obj, *recipe_inputs])

    def assert_library_recipe(self, graph, options, inputs):
        for output, member in (("libanswer.a", "value.cpp.o"),
                               ("libanswer.global.a", "registration.cpp.o")):
            with self.subTest(output=output):
                archive = self.node(graph, output)
                obj = self.node(graph, member)
                self.assert_archive_recipe(archive, archive["outputs"][0], obj["outputs"][0], options, inputs)
                self.assertIn(obj["uid"], archive["deps"])

    def assert_library(self, graph, plugin):
        for output, member in (("libanswer.a", "value.cpp.o"),
                               ("libanswer.global.a", "registration.cpp.o")):
            with self.subTest(output=output):
                archive = self.node(graph, output)
                self.assert_archive(archive, f"$(B)/{PROJECT}/{output}", f"$(B)/{PROJECT}/{member}", plugin)
                self.assertIn(self.node(graph, member)["uid"], archive["deps"])

    def test_source_plugin_reaches_native_and_pic_archives(self):
        self.write("ya.make", "RECURSE(library shared)\n")
        self.library("AR_PLUGIN(scripts/adjust)", directory="library/")
        self.write("library/scripts/adjust.pyplugin", "# Archive postprocessing\n")
        self.write("shared/ya.make", f"DLL(consumer)\nNO_PLATFORM()\nPEERDIR({PROJECT}/library)\nSRCS(consumer.cpp)\nEND()\n")
        self.write("shared/consumer.cpp", "int consumer() { return 0; }\n")

        graph = self.graph(LINUX)
        plugin = f"$(S)/{PROJECT}/library/scripts/adjust.pyplugin"
        for output, member in (("libanswer.a", "value.cpp"), ("libanswer.global.a", "registration.cpp")):
            path = f"$(B)/{PROJECT}/library/{output}"
            archives = [node for node in graph["graph"] if path in node["outputs"]]
            self.assertEqual(len(archives), 2)
            for suffix in (".o", ".pic.o"):
                with self.subTest(output=output, suffix=suffix):
                    obj = self.node(graph, f"library/{member}{suffix}")
                    archive, = [node for node in archives if obj["uid"] in node["deps"]]
                    self.assert_archive(archive, path, obj["outputs"][0], plugin)

    def test_last_active_plugin_declaration_wins(self):
        self.library("AR_PLUGIN(first)\nINCLUDE(select.inc)\nIF (OS_WINDOWS)\n    AR_PLUGIN(windows)\nENDIF()")
        self.write("select.inc", "AR_PLUGIN(scripts/selected)\n")
        self.write("first.pyplugin", "# First archive plugin\n")
        self.write("scripts/selected.pyplugin", "# Selected archive plugin\n")
        self.assert_library(self.graph(LINUX), f"$(S)/{PROJECT}/scripts/selected.pyplugin")

    def test_source_plugin_uses_archive_input_resolution(self):
        self.write("scripts/adjust.pyplugin", "# Archive postprocessing\n")
        for selection in (f"SRCDIR({PROJECT}/scripts)\nAR_PLUGIN(adjust)",
                          f"AR_PLUGIN(${{ARCADIA_ROOT}}/{PROJECT}/scripts/adjust)"):
            with self.subTest(selection=selection):
                self.library(selection)
                self.assert_library(self.graph(LINUX), f"$(S)/{PROJECT}/scripts/adjust.pyplugin")

    def test_generated_plugin_adds_its_producer_to_the_global_archive(self):
        self.generator()
        for plugin in ("scripts/adjust", "${BINDIR}/scripts/adjust"):
            with self.subTest(plugin=plugin):
                self.library(f"AR_PLUGIN({plugin})\n"
                             "RUN_PYTHON3(generate.py notes.txt scripts/adjust.pyplugin OUT_NOAUTO notes.txt scripts/adjust.pyplugin)")
                graph = self.graph(LINUX)
                archive = self.node(graph, "libanswer.global.a")
                producer = self.node(graph, "scripts/adjust.pyplugin")
                obj = self.node(graph, "registration.cpp.o")
                self.assert_archive(archive, archive["outputs"][0], obj["outputs"][0],
                                    f"$(B)/{PROJECT}/scripts/adjust.pyplugin", f"$(B)/{PROJECT}/notes.txt")
                self.assertEqual(archive["deps"].count(producer["uid"]), 1)
                self.assertIn(f"$(S)/{PROJECT}/generate.py", producer["inputs"])

    def test_both_archives_depend_on_a_peer_generated_plugin(self):
        self.generator()
        self.library(f"PEERDIR({PROJECT}/generator)\nAR_PLUGIN(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/generator/adjust)")
        self.write("generator/ya.make", """LIBRARY(generator)
NO_PLATFORM()
SRCS(generator.cpp)
RUN_PYTHON3(../generate.py adjust.pyplugin OUT_NOAUTO adjust.pyplugin)
END()
""")
        self.write("generator/generator.cpp", "int generator() { return 9; }\n")
        graph = self.graph(LINUX)
        plugin = self.node(graph, "generator/adjust.pyplugin")
        self.assert_library(graph, plugin["outputs"][0])
        for output in ("libanswer.a", "libanswer.global.a"):
            self.assertEqual(self.node(graph, output)["deps"].count(plugin["uid"]), 1)

    def test_source_plugin_precedes_a_generated_candidate(self):
        self.generator()
        self.write("scripts/adjust.pyplugin", "# Source archive plugin\n")
        self.library("AR_PLUGIN(scripts/adjust)\n"
                     "RUN_PYTHON3(generate.py scripts/adjust.pyplugin OUT_NOAUTO scripts/adjust.pyplugin)")
        graph = self.graph(LINUX)
        archive = self.node(graph, "libanswer.global.a")
        self.assert_archive(archive, f"$(B)/{PROJECT}/libanswer.global.a", f"$(B)/{PROJECT}/registration.cpp.o",
                            f"$(S)/{PROJECT}/scripts/adjust.pyplugin")

    def test_static_analysis_disables_plugin_inputs(self):
        self.library("AR_PLUGIN(absent)")
        self.assert_library(self.graph(LINUX, "-DSYSTEM_STATIC_ANALYZE=yes"), None)

    def test_msvc_archive_does_not_consume_plugin_inputs(self):
        self.library("AR_PLUGIN(absent)")
        graph = self.graph("--target-platform=default-win-x86_64")
        archive = self.node(graph, "answer.lib")
        args = [arg for command in archive["cmds"] for arg in command["cmd_args"]]
        self.assertIn(f"/OUT:{PROJECT}/answer.lib", args)
        self.assertNotIn("--plugin", args)
        self.assertFalse(any(path.endswith(".pyplugin") for path in archive["inputs"]))

    def test_inactive_plugin_declaration_leaves_both_archives_unchanged(self):
        self.library("IF (OS_WINDOWS)\n    AR_PLUGIN(absent)\nENDIF()")
        self.assert_library(self.graph(LINUX), None)

    def test_configured_plugin_preserves_argument_order(self):
        self.configure_archives((
            PLUGIN_RECIPE,
            "    _LD_ARCHIVE_FILTER_FLAG=--archive-filter\n"
            "    _LD_ARCHIVER_KV_PLUGIN=--before $_LD_ARCHIVE_FILTER_FLAG ${input:_AR_PLUGIN} --after",
        ))
        self.library("AR_PLUGIN(scripts/adjust)")
        self.write("scripts/adjust.pyplugin", "# Archive postprocessing\n")
        plugin = f"$(S)/{PROJECT}/scripts/adjust.pyplugin"
        self.assert_library_recipe(self.graph(LINUX), ["--before", "--archive-filter", plugin, "--after"], [plugin])

    def test_configured_plugin_resolves_aliased_and_independent_inputs(self):
        self.configure_archives((
            PLUGIN_RECIPE,
            "    _LD_ARCHIVE_FILTER=$_AR_PLUGIN\n"
            "    _LD_ARCHIVE_FILTER_OPTIONS=scripts/options.txt\n"
            "    _LD_ARCHIVE_FILTER_STAMP=scripts/stamp.txt\n"
            "    _LD_ARCHIVER_KV_PLUGIN=--plugin ${input:_LD_ARCHIVE_FILTER} "
            "--options=${input:_LD_ARCHIVE_FILTER_OPTIONS} ${hide;input:_LD_ARCHIVE_FILTER_STAMP}",
        ))
        self.library("AR_PLUGIN(scripts/adjust)")
        self.write("scripts/adjust.pyplugin", "# Archive postprocessing\n")
        self.write("scripts/options.txt", "format=gnu\n")
        self.write("scripts/stamp.txt", "policy\n")
        plugin = f"$(S)/{PROJECT}/scripts/adjust.pyplugin"
        options = f"$(S)/{PROJECT}/scripts/options.txt"
        stamp = f"$(S)/{PROJECT}/scripts/stamp.txt"
        self.assert_library_recipe(self.graph(LINUX), ["--plugin", plugin, f"--options={options}"], [plugin, options, stamp])

    def test_hidden_generated_plugin_adds_its_producer(self):
        self.configure_archives((PLUGIN_RECIPE, "    _LD_ARCHIVER_KV_PLUGIN=${hide;input:_AR_PLUGIN}"))
        self.generator()
        self.library(f"PEERDIR({PROJECT}/generator)\nAR_PLUGIN(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/generator/adjust)")
        self.write("generator/ya.make", """LIBRARY(generator)
NO_PLATFORM()
SRCS(generator.cpp)
RUN_PYTHON3(../generate.py notes.txt adjust.pyplugin OUT_NOAUTO notes.txt adjust.pyplugin)
END()
""")
        self.write("generator/generator.cpp", "int generator() { return 9; }\n")

        graph = self.graph(LINUX)
        producer = self.node(graph, "generator/adjust.pyplugin")
        self.assertCountEqual(producer["outputs"], [f"$(B)/{PROJECT}/generator/{name}" for name in ("notes.txt", "adjust.pyplugin")])
        self.assert_library_recipe(graph, [], producer["outputs"])
        for output in ("libanswer.a", "libanswer.global.a"):
            self.assertEqual(self.node(graph, output)["deps"].count(producer["uid"]), 1)

    def test_configured_archive_recipe_can_use_an_independent_condition(self):
        self.configure_archives(
            ('when ($_AR_PLUGIN != "" && $SYSTEM_STATIC_ANALYZE != "yes")',
             'when ($ARCHIVE_FILTER_CONFIG != "" && $SYSTEM_STATIC_ANALYZE != "yes")'),
            (PLUGIN_RECIPE, "    _LD_ARCHIVER_KV_PLUGIN=--config ${input:ARCHIVE_FILTER_CONFIG}"),
        )
        self.library("SET(ARCHIVE_FILTER_CONFIG scripts/options.txt)")
        self.write("scripts/options.txt", "format=gnu\n")
        options = f"$(S)/{PROJECT}/scripts/options.txt"
        self.assert_library_recipe(self.graph(LINUX), ["--config", options], [options])

    def test_archive_recipe_resolves_typed_inputs_without_a_plugin(self):
        self.configure_archives(
            ("_LD_ARCHIVER_KV_PLUGIN=\n", "_LD_ARCHIVER_KV_PLUGIN=\nARCHIVE_CONFIG=\nARCHIVE_STAMP=\n"),
            ("$_LD_AR_PLUGIN -- $_LD_ARCHIVER_KV_PLUGIN --",
             "$_LD_AR_PLUGIN -- $IF(${not;empty:ARCHIVE_CONFIG} THEN "
             "--config ${input:ARCHIVE_CONFIG} ${hide;input:ARCHIVE_STAMP}) --"),
        )
        self.generator()
        self.library("SET(ARCHIVE_CONFIG scripts/options.txt)\n"
                     "SET(ARCHIVE_STAMP scripts/stamp.txt)\n"
                     "RUN_PYTHON3(generate.py notes.txt scripts/stamp.txt OUT_NOAUTO notes.txt scripts/stamp.txt)")
        self.write("scripts/options.txt", "format=gnu\n")
        graph = self.graph(LINUX)
        options = f"$(S)/{PROJECT}/scripts/options.txt"
        self.assertIn(options, self.command(self.node(graph, "libanswer.a")))
        producer = self.node(graph, "scripts/stamp.txt")
        self.assert_library_recipe(graph, ["--config", options], [options, *producer["outputs"]])
        for output in ("libanswer.a", "libanswer.global.a"):
            self.assertEqual(self.node(graph, output)["deps"].count(producer["uid"]), 1)

    def test_nested_archive_recipe_uses_each_modules_options(self):
        self.configure_archives(
            ("_LD_ARCHIVER_KV_PLUGIN=\n", 'ARCHIVE_OPTIONS=\n'
             'macro ARCHIVE_OPTIONS_ARGS(Options) {\n'
             '    .CMD=--options=${input:Options} "archive policy"\n'
             '}\n'
             '_LD_ARCHIVER_KV_PLUGIN=\n'),
            ("$_LD_AR_PLUGIN -- $_LD_ARCHIVER_KV_PLUGIN --",
             "$_LD_AR_PLUGIN -- $IF(${not;empty:ARCHIVE_OPTIONS} THEN "
             "$ARCHIVE_OPTIONS_ARGS($ARCHIVE_OPTIONS)) --"),
        )
        self.write("ya.make", "RECURSE(first plain last)\n")
        for directory in ("first", "plain", "last"):
            options = "" if directory == "plain" else f"{directory}.txt"
            self.library(f"SET(ARCHIVE_OPTIONS {options})", directory=f"{directory}/")
            if options:
                self.write(f"{directory}/{options}", "format=gnu\n")

        graph = self.graph(LINUX)
        for directory in ("first", "plain", "last"):
            options = []
            inputs = []
            if directory != "plain":
                path = f"$(S)/{PROJECT}/{directory}/{directory}.txt"
                options = [f"--options={path}", "archive policy"]
                inputs = [path]
            for output, member in (("libanswer.a", "value.cpp.o"),
                                   ("libanswer.global.a", "registration.cpp.o")):
                with self.subTest(directory=directory, output=output):
                    archive = self.node(graph, f"{directory}/{output}")
                    obj = self.node(graph, f"{directory}/{member}")
                    self.assert_archive_recipe(archive, archive["outputs"][0], obj["outputs"][0], options, inputs)

    def check_archive_recipe_scope(self, *, regular):
        regular_options = "$_LD_ARCHIVER_KV_PLUGIN " if regular else ""
        global_options = "" if regular else "$_LD_ARCHIVER_KV_PLUGIN "
        self.configure_archives(
            ("$_LD_AR_PLUGIN -- $_LD_ARCHIVER_KV_PLUGIN --", "$_LD_AR_PLUGIN --"),
            ("LINK_LIB=$_LD_LIB_GENERATE_MF $_LD_ARCHIVER $TARGET",
             f"LINK_LIB=$_LD_LIB_GENERATE_MF $_LD_ARCHIVER {regular_options}-- $TARGET"),
            ("GLOBAL_LINK_LIB=$_LD_ARCHIVER $GLOBAL_TARGET",
             f"GLOBAL_LINK_LIB=$_LD_ARCHIVER {global_options}-- $GLOBAL_TARGET"),
        )
        self.library("AR_PLUGIN(scripts/adjust)")
        self.write("scripts/adjust.pyplugin", "# Archive postprocessing\n")

        graph = self.graph(LINUX)
        plugin = f"$(S)/{PROJECT}/scripts/adjust.pyplugin"
        for output, member, consumes in (("libanswer.a", "value.cpp.o", regular),
                                         ("libanswer.global.a", "registration.cpp.o", not regular)):
            with self.subTest(output=output):
                archive = self.node(graph, output)
                obj = self.node(graph, member)
                self.assert_archive(archive, archive["outputs"][0], obj["outputs"][0], plugin if consumes else None)

    def test_only_the_regular_archive_consumes_the_plugin_recipe(self):
        self.check_archive_recipe_scope(regular=True)

    def test_only_the_global_archive_consumes_the_plugin_recipe(self):
        self.check_archive_recipe_scope(regular=False)
