from tst.make.lib import MakeTest


YQL_CONFIG = "build/conf/project_specific/yql_udf.conf"
FAT_DECLARATION = "module YQL_INTERNALIZED_LIBRARY_FAT: FAT_OBJECT {"


def command_args(node, script):
    commands = (
        [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in cmd["cmd_args"]]
        for cmd in node["cmds"]
    )
    args, = (args for args in commands if any(arg.endswith("/" + script) for arg in args))
    return args


class YqlInternalizedLibraryTest(MakeTest):
    def configure(self, *replacements):
        source = (self.root / YQL_CONFIG).read_text()
        for old, new in replacements:
            self.assertEqual(source.count(old), 1, old)
            source = source.replace(old, new)
        self.write_tree(YQL_CONFIG, source)

    def library(self, name, extra=""):
        self.write(f"{name}/ya.make", f"LIBRARY({name})\nSRCS({name}.cpp)\n{extra}END()\n")
        self.write(f"{name}/{name}.cpp", f"int {name}() {{ return 1; }}\n")

    def wrapper(self):
        project = self.project_name
        self.write("ya.make", f"PROGRAM(driver)\nSRCS(main.cpp)\nPEERDIR({project}/wrapper)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.write("wrapper/ya.make", f"""YQL_INTERNALIZED_LIBRARY(wrapper)
SET(WRAPPER_RESOURCE_DEFAULT 123456781)
SET(WRAPPER_RESOURCE_RELWITHDEBINFO 123456782)
PEERDIR({project}/middle)
SRCS(wrapper.cpp)
END()
""")
        self.write("wrapper/wrapper.cpp", "int wrapper() { return 2; }\n")
        self.library("middle", f"PEERDIR({project}/leaf)\n")
        self.library("leaf")

    def assert_inputs_from(self, node, *producers):
        for producer in producers:
            self.assertIn(producer["uid"], node["deps"])
            self.assertIn(producer["outputs"][0], node["inputs"])

    def fat_library(self, declaration="YQL_INTERNALIZED_LIBRARY_FAT"):
        self.write("fat/ya.make", f"""{declaration}(abi)
YQL_EXPORT_SYMBOLS(first second)
SRCS(abi.cpp)
PEERDIR({self.project_name}/leaf)
END()
""")
        self.write("fat/abi.cpp", 'extern "C" void first() {}\n')
        self.library("leaf")

    def fat_consumer(self):
        self.write("ya.make", f"PROGRAM(driver)\nSRCS(main.cpp)\nPEERDIR({self.project_name}/fat)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")

    def test_source_fallback_restores_sources_and_nested_peers(self):
        self.wrapper()
        graph = self.graph("-DBUILD_YQL_FROM_SOURCES=yes")
        wrapper = self.node(graph, "wrapper/libwrapper.a")
        self.assert_inputs_from(wrapper, self.node(graph, "wrapper/wrapper.cpp.o"))
        leaf = self.node(graph, "leaf/libleaf.a")
        middle = self.node(graph, "middle/libmiddle.a")
        driver = self.node(graph, "driver")
        self.assert_inputs_from(driver, leaf, middle, wrapper)
        archives = [arg.removeprefix("$(B)/") for arg in command_args(driver, "link_exe.py") if arg.endswith(".a")]
        expected = [n["outputs"][0].removeprefix("$(B)/") for n in (leaf, middle, wrapper)]
        self.assertEqual([arg for arg in archives if arg in expected], expected)
        self.assertFalse(any(out.endswith("/wrapper.prebuilt.a") for n in graph["graph"] for out in n["outputs"]))

    def test_prebuilt_archive_is_copied_without_source_peers(self):
        self.wrapper()
        graph = self.graph("--build=relwithdebinfo")
        fetch = self.node(graph, "wrapper/wrapper.prebuilt.a")
        args = command_args(fetch, "fetch_from_sandbox.py")
        self.assertEqual(args[args.index("--resource-id") + 1], "123456782")
        self.assertNotIn("--executable", args)
        wrapper = self.node(graph, "wrapper/libwrapper.a")
        self.assertEqual(command_args(wrapper, "fs_tools.py")[-3:], ["copy", fetch["outputs"][0], wrapper["outputs"][0]])
        self.assert_inputs_from(wrapper, fetch)
        self.assert_inputs_from(self.node(graph, "driver"), wrapper)
        prefix = f"$(B)/{self.project_name}/"
        outputs = [out.removeprefix(prefix) for n in graph["graph"] for out in n["outputs"] if out.startswith(prefix)]
        self.assertFalse(any(out.startswith(("middle/", "leaf/")) or out.startswith("wrapper/wrapper.cpp.") for out in outputs))

    def test_prebuilt_archive_keeps_the_system_libraries_of_the_module(self):
        # EXTRALIBS of the module are its global link flags (OBJADDE_LIB_GLOBAL), whichever
        # command makes its archive: the copy of a prebuilt archive passes them on to the link
        # of a consumer as the compiled library does (yt/yql/purecalc/io_specs/mkql/abi).
        self.wrapper()
        self.write("wrapper/ya.make", (self.project / "wrapper/ya.make").read_text().replace("SRCS(wrapper.cpp)\n", "SRCS(wrapper.cpp)\nEXTRALIBS(-lutil)\n"))
        for flags in (("--build=relwithdebinfo",), ("-DBUILD_YQL_FROM_SOURCES=yes",)):
            with self.subTest(flags=flags):
                graph = self.graph(*flags)
                self.assertIn("-lutil", command_args(self.node(graph, "driver"), "link_exe.py"))

    def test_fat_archive_compiles_its_inherited_source(self):
        project = self.project_name
        cases = [("abi/fat", "__/__/__/"), ("alternate/abi/fat", "__/__/__/__/")]
        self.write("ya.make", "RECURSE(abi/fat alternate/abi/fat)\n")
        for directory, _ in cases:
            self.write(f"{directory}/ya.make", f"""YQL_INTERNALIZED_LIBRARY_FAT(abi)
YQL_EXPORT_SYMBOLS(first)
PEERDIR({project}/leaf)
END()
""")
        self.library("leaf")
        graph = self.graph("-DNOUTIL=yes")
        leaf = self.node(graph, "leaf/libleaf.a")
        source = "$(S)/build/scripts/_fake_src.cpp"
        for directory, up in cases:
            with self.subTest(directory=directory):
                obj = self.node(graph, f"{directory}/{up}build/scripts/_fake_src.cpp.pic.o")
                self.assertCountEqual(obj["inputs"], ["$(S)/build/scripts/wrapcc.py", source])
                args = command_args(obj, "wrapcc.py")
                self.assertEqual(args[args.index("--source-file") + 1], source)
                self.assertEqual(args[args.index("-o") + 1], obj["outputs"][0])
                self.assertIn("-fPIC", args)

                fat = self.node(graph, f"{directory}/abi.a")
                output_dir = f"$(B)/{project}/{directory}"
                self.assertEqual(fat["outputs"], [f"{output_dir}/abi.a", f"{output_dir}/abi_internalized.a"])
                self.assert_inputs_from(fat, obj, leaf)
                args = command_args(fat, "internalize_library.py")
                self.assertEqual(args[args.index("--global-inputs") + 1:args.index("--dependency-inputs")],
                                 [obj["outputs"][0], f"{output_dir}/__vcs_version__.c.pic.o"])

    def test_fat_archive_replays_nested_inherited_sources_in_order(self):
        core = "build/ymake.core.conf"
        config = (self.root / core).read_text()
        start = config.index("module FAT_OBJECT: LIBRARY {")
        source = config.index("    SRCS(build/scripts/_fake_src.cpp)\n", start)
        end = config.index("\n", source)
        self.write_tree(core, config[:source] + """\
    when ($OS_LINUX == "yes") {
        _E2E_INHERITED_MODE=compile
        _E2E_INHERITED_SOURCE=build/scripts/_fake_src.cpp
    }
    SRCS(first.cpp)
    _E2E_INHERITED_ROUTE($_E2E_INHERITED_MODE $_E2E_INHERITED_SOURCE)
    _E2E_INHERITED_ROUTE(empty unused.cpp)
    _E2E_INHERITED_ADD(second.cpp)
    SRCS(last.cpp)""" + config[end:] + """
macro _E2E_INHERITED_ROUTE(Mode, File) {
    _E2E_INHERITED_SELECT($Mode $File)
}

macro _E2E_INHERITED_SELECT(Mode, File) {
}

macro _E2E_INHERITED_SELECT("compile", File) {
    SRCS($File)
}

macro _E2E_INHERITED_SELECT("empty", File) {
    SET(_E2E_INHERITED_EMPTY yes)
}

macro _E2E_INHERITED_ADD(File) {
    SRCS($File)
}

module E2E_INHERITED_IGNORE_SRCS: YQL_INTERNALIZED_LIBRARY_FAT {
    .IGNORED=SRCS
}

module E2E_INHERITED_IGNORE_ROUTE: YQL_INTERNALIZED_LIBRARY_FAT {
    .IGNORED=_E2E_INHERITED_ROUTE
}

module E2E_INHERITED_IGNORE_GENERIC: YQL_INTERNALIZED_LIBRARY_FAT {
    .IGNORED=_E2E_INHERITED_SELECT
}
""")
        nested = "__/__/build/scripts/_fake_src.cpp"
        all_sources = ["first.cpp", nested, "second.cpp", "last.cpp", "listed.cpp"]
        cases = {
            "one": ("YQL_INTERNALIZED_LIBRARY_FAT", all_sources),
            "two": ("YQL_INTERNALIZED_LIBRARY_FAT", all_sources),
            "ignored": ("E2E_INHERITED_IGNORE_SRCS", []),
            "ignore_route": ("E2E_INHERITED_IGNORE_ROUTE", ["first.cpp", "second.cpp", "last.cpp", "listed.cpp"]),
            "ignore_generic": ("E2E_INHERITED_IGNORE_GENERIC", all_sources),
        }
        self.write("ya.make", f"RECURSE({' '.join(cases)})\n")
        for directory, (module, _) in cases.items():
            self.write(f"{directory}/ya.make", f"{module}(abi)\nYQL_EXPORT_SYMBOLS(first)\nSRCS(listed.cpp)\nEND()\n")
            for name in ("first", "second", "last", "listed", "unused"):
                self.write(f"{directory}/{name}.cpp", f"int {name}() {{ return 1; }}\n")

        graph = self.graph("-DNOUTIL=yes", "--target-platform=default-linux-x86_64")
        for directory, (_, sources) in cases.items():
            with self.subTest(directory=directory):
                archive = self.node(graph, f"{directory}/abi.a")
                objects = [self.node(graph, f"{directory}/{name}.pic.o") for name in sources]
                self.assert_inputs_from(archive, *objects)
                args = command_args(archive, "internalize_library.py")
                global_inputs = args[args.index("--global-inputs") + 1:args.index("--dependency-inputs")]
                self.assertEqual(global_inputs, [obj["outputs"][0] for obj in objects] + [
                    f"$(B)/{self.project_name}/{directory}/__vcs_version__.c.pic.o",
                ])
                prefix = f"$(B)/{self.project_name}/{directory}/"
                self.assertCountEqual(
                    [out for node in graph["graph"] for out in node["outputs"]
                     if out.startswith(prefix) and out.endswith(".cpp.pic.o")],
                    [prefix + f"{name}.pic.o" for name in sources],
                )

    def test_fat_archive_exports_and_bundles_both_outputs(self):
        project = self.project_name
        self.write("ya.make", f"""PACKAGE()
BUNDLE({project}/fat NAME archive.a)
BUNDLE_OUTPUT({project}/fat abi_internalized.a RENAME internalized.a)
END()
""")
        self.write("fat/ya.make", f"""YQL_INTERNALIZED_LIBRARY_FAT(abi)
YQL_EXPORT_SYMBOLS(first)
YQL_EXPORT_SYMBOLS(second third)
SRCS(abi.cpp)
PEERDIR({project}/middle {project}/another)
END()
""")
        self.write("fat/abi.cpp", 'extern "C" void first() {}\n')
        self.library("middle", f"PEERDIR({project}/leaf)\nGLOBAL_SRCS(globals.cpp)\n")
        self.write("middle/globals.cpp", 'extern "C" void second() {}\n')
        self.library("leaf")
        self.write("leaf/leaf.cpp", 'extern "C" void third() {}\n')
        self.library("another")
        graph = self.graph()
        fat = self.node(graph, "fat/abi.a")
        self.assertIs(fat, self.node(graph, "fat/abi_internalized.a"))
        self.assertEqual(fat["outputs"], [f"$(B)/{project}/fat/{name}" for name in ("abi.a", "abi_internalized.a")])
        args = command_args(fat, "internalize_library.py")
        self.assertEqual(args[args.index("--output") + 1], fat["outputs"][1])
        self.assertEqual(args[args.index("--output-alias") + 1], fat["outputs"][0])
        self.assertEqual(args[args.index("--exports") + 1:args.index("--global-inputs")], ["first", "second", "third"])

        own = self.node(graph, "fat/abi.cpp.pic.o")
        globals_archive = self.node(graph, "middle/libmiddle.global.a")
        dependencies = [self.node(graph, f"{name}/lib{name}.a") for name in ("leaf", "middle", "another")]
        self.assert_inputs_from(fat, own, globals_archive, *dependencies)
        globals_args = [arg.removeprefix("$(B)/") for arg in args[args.index("--global-inputs") + 1:args.index("--dependency-inputs")]]
        self.assertLess(globals_args.index(own["outputs"][0].removeprefix("$(B)/")),
                        globals_args.index(globals_archive["outputs"][0].removeprefix("$(B)/")))
        dep_args = args[args.index("--dependency-inputs") + 1:args.index("--ya-end-command-file")]
        self.assertEqual([arg for arg in dep_args if arg.startswith(f"$(B)/{project}/")],
                         [node["outputs"][0] for node in dependencies])

        for output, script in (("archive.a", "fs_tools.py"), ("internalized.a", "bundle_output.py")):
            copies = [n for n in graph["graph"] if f"$(B)/{project}/{output}" in n["outputs"] and fat["uid"] in n["deps"]]
            bundle, = copies
            self.assert_inputs_from(bundle, fat)
            self.assertIn(fat["outputs"][0], command_args(bundle, script))

    def test_ubsan_rejects_internalized_archives(self):
        for declaration, settings, message in (
            ("YQL_INTERNALIZED_LIBRARY(abi)", "SET(ABI_RESOURCE_UBSAN 123456784)",
             "Internalized archives are incompatible with UBSan vptr checks"),
            ("YQL_INTERNALIZED_LIBRARY_FAT(abi)", "YQL_EXPORT_SYMBOLS(first)",
             "Internalized libraries are incompatible with UBSan vptr checks"),
        ):
            with self.subTest(declaration=declaration):
                self.write("ya.make", f"{declaration}\n{settings}\nEND()\n")
                result = self.make("-DSANITIZER_TYPE=undefined")
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(message, result.stderr)

    def test_fat_archive_is_not_a_peerdir_library(self):
        self.fat_consumer()
        self.write("fat/ya.make", "YQL_INTERNALIZED_LIBRARY_FAT(abi)\nYQL_EXPORT_SYMBOLS(first)\nEND()\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("module types are incompatible", result.stderr)

    def test_fat_archive_as_include_peer_keeps_its_pic_transition(self):
        self.configure((FAT_DECLARATION, FAT_DECLARATION + "\n    .PEERDIR_POLICY=as_include"))
        self.fat_consumer()
        self.fat_library()
        graph = self.graph()
        fat = self.node(graph, "fat/abi.a")
        leaf = self.node(graph, "leaf/libleaf.a")
        self.assert_inputs_from(fat, self.node(graph, "fat/abi.cpp.pic.o"))
        self.assert_inputs_from(leaf, self.node(graph, "leaf/leaf.cpp.o"))
        self.assert_inputs_from(self.node(graph, "driver"), fat, leaf)
        args = command_args(fat, "internalize_library.py")
        self.assertEqual(args[args.index("--dependency-inputs") + 1], "--ya-end-command-file")
        self.assertNotIn(leaf["outputs"][0], fat["inputs"])

    def test_fat_archive_inherits_peerdir_policy_in_a_derived_module(self):
        config = (self.root / YQL_CONFIG).read_text()
        self.write_tree(YQL_CONFIG, config + "\nmodule ABI_ARCHIVE: YQL_INTERNALIZED_LIBRARY_FAT {\n}\n")
        self.fat_library("ABI_ARCHIVE")
        self.write("ya.make", f"PACKAGE()\nBUNDLE({self.project_name}/fat NAME archive.a)\nEND()\n")
        graph = self.graph()
        fat = self.node(graph, "fat/abi.a")
        self.assertIs(fat, self.node(graph, "fat/abi_internalized.a"))
        self.assert_inputs_from(fat, self.node(graph, "fat/abi.cpp.pic.o"), self.node(graph, "leaf/libleaf.a"))

        self.fat_consumer()
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("module types are incompatible", result.stderr)

    def test_fat_archive_bundle_uses_the_configured_render_role(self):
        declaration = FAT_DECLARATION + "\n    .FINAL_TARGET=yes\n    .TRANSITION=pic\n    .SYMLINK_POLICY="
        self.configure((declaration + "SO", declaration + "NONE"))
        self.fat_library()
        self.write("ya.make", f"PACKAGE()\nBUNDLE({self.project_name}/fat NAME archive.a)\nEND()\n")
        graph = self.graph()
        self.assert_inputs_from(self.node(graph, "fat/abi.a"), self.node(graph, "fat/abi.cpp.o"))

    def test_fat_archive_bundle_requires_a_final_target(self):
        self.configure((FAT_DECLARATION + "\n    .FINAL_TARGET=yes", FAT_DECLARATION + "\n    .FINAL_TARGET=no"))
        self.fat_library()
        self.write("ya.make", f"PACKAGE()\nBUNDLE({self.project_name}/fat NAME archive.a)\nEND()\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("No suitable TOOL module found", result.stderr)

    def test_fat_archive_uses_the_configured_command_alias(self):
        config = (self.root / YQL_CONFIG).read_text()
        self.configure(
            (FAT_DECLARATION, FAT_DECLARATION + "\n    .CMD=$ABI_ARCHIVE_RECIPE"),
            ("LINK_FAT_OBJECT=$GENERATE_MF", "ABI_ARCHIVE_RECIPE=$GENERATE_MF"),
            *[(line, line.replace("_YQL_INTERNALIZED_EXPORTS", "ABI_ARCHIVE_SYMBOLS"))
              for line in config.splitlines() if "_YQL_INTERNALIZED_EXPORTS" in line],
        )
        self.fat_library()
        self.write("ya.make", f"PACKAGE()\nBUNDLE({self.project_name}/fat NAME archive.a)\nEND()\n")
        graph = self.graph()
        fat = self.node(graph, "fat/abi.a")
        args = command_args(fat, "internalize_library.py")
        self.assertEqual(args[args.index("--exports") + 1:args.index("--global-inputs")], ["first", "second"])
        self.assertIs(fat, self.node(graph, "fat/abi_internalized.a"))
        self.assert_inputs_from(fat, self.node(graph, "leaf/libleaf.a"))

    def test_fat_archive_retains_the_configured_command_steps(self):
        self.configure(
            ("LINK_FAT_OBJECT=$GENERATE_MF && $GENERATE_VCS_C_INFO_NODEP &&",
             'LINK_FAT_OBJECT=$YMAKE_PYTHON3 ${input:"build/scripts/touch.py"} ${output:"archive.stamp"} &&'),
            ("--global-inputs $AUTO_INPUT $VCS_C_OBJ", "--global-inputs $AUTO_INPUT"),
        )
        self.fat_library()
        self.write("ya.make", f"""PACKAGE()
BUNDLE({self.project_name}/fat NAME archive.a)
BUNDLE_OUTPUT({self.project_name}/fat archive.stamp RENAME stamp)
END()
""")
        graph = self.graph()
        fat = self.node(graph, "fat/abi.a")
        self.assertIs(fat, self.node(graph, "fat/archive.stamp"))
        self.assertEqual(command_args(fat, "touch.py")[-1], f"$(B)/{self.project_name}/fat/archive.stamp")
        self.assertEqual(len(fat["cmds"]), 2)
        self.assertTrue(any(fat["uid"] in node["deps"] and f"$(B)/{self.project_name}/stamp" in node["outputs"]
                            for node in graph["graph"]))
