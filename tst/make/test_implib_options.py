import json
import re

from tst.make.lib import MakeTest, PROJECT


IMPLIB = "$(B)/contrib/tools/implib/implib"
IMPLIB_TOOL = '${tool:"contrib/tools/implib"}'
IMPLIB_OPTIONS = "--target $HARDWARE_TYPE --dlopen-callback $DLOPEN_CALLBACK --outdir $BINDIR"
LEGACY_COMMAND = f"{IMPLIB_TOOL} {IMPLIB_OPTIONS} ${{pre=--library-load-name :SONAME}}"
CONDITIONAL_INPUT = "$IF(${parse_bool:FROM_BUNDLE} THEN ${input:Path} ELSE $Path)"
IMPLIB_MACRO = re.compile(r"(?ms)^macro GENERATE_IMPLIB\([^\n]*\) \{.*?^\}")


class ImplibOptionsTest(MakeTest):
    def configure_implib(self, command, peer="", *, operand=CONDITIONAL_INPUT, bundle_values='"yes":"no"', definitions=""):
        path = "build/ymake.core.conf"
        core = (self.root / path).read_text()
        macro = (
            f'macro GENERATE_IMPLIB(Lib, Path, FROM_BUNDLE?{bundle_values}, SONAME="", DLOPEN_CALLBACK="_") {{\n'
            f"    .CMD={command} {operand} "
            '${hide;output;suf=.init.c;nopath:Path} ${hide;output;suf=.tramp.S;nopath:Path} '
            '${hide;kv:"p IL"} ${hide;kv:"pc yellow"}\n'
            + (f"    PEERDIR({peer})\n" if peer else "")
            + "    LINK_EXCLUDE_LIBRARIES($Lib)\n}"
        )
        core, count = IMPLIB_MACRO.subn(lambda _: macro, core)
        self.assertEqual(count, 1)
        self.write_tree(path, core + definitions)

    def implib_args(self, graph, node, tool=IMPLIB):
        self.assertIn(tool, node["inputs"])
        producers = [n for n in graph["graph"] if tool in n["outputs"] and n["uid"] in node["deps"]]
        self.assertEqual(len(producers), 1)
        self.assertEqual(len(node["foreign_deps"]["tool"]), 1)
        command, = node["cmds"]
        return [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]

    def resource_root(self, graph, node, args, pattern, readelf, uri=None):
        self.assertIn("--readelf", args)
        executable = args[args.index("--readelf") + 1]
        self.assertTrue(executable.endswith(readelf), executable)
        root = executable.removesuffix(readelf)
        if root.startswith("$(B)/"):
            self.assertEqual(root, f"$(B)/resources/{pattern}")
            fetch, = [n for n in graph["graph"] if root in n["outputs"]]
            self.assertIn(fetch["uid"], node["deps"])
            if uri:
                command, = fetch["cmds"]
                self.assertIn(uri, " ".join(command["cmd_args"]))
        else:
            self.assertRegex(root, rf"^\$\({pattern}-\d+\)$")
            resource, = [r for r in graph["conf"]["resources"] if r["pattern"] == root[2:-1]]
            if uri:
                self.assertIn(uri, {entry["resource"] for entry in resource["resources"]})
        return root

    def write_bundled_dll(self):
        self.write("shared/ya.make", "DLL(answer)\nSRCS(answer.cpp)\nEND()\n")
        self.write("shared/answer.cpp", 'extern "C" int answer() { return 42; }\n')

    def write_import_library_pair(self, bundled_options="", later=""):
        self.write("ya.make", "LIBRARY(imports)\nGENERATE_IMPLIB(external /usr/lib/libexternal.so)\n"
                   f"GENERATE_IMPLIB(answer libanswer.so FROM_BUNDLE {bundled_options})\n"
                   f"BUNDLE({PROJECT}/shared NAME libanswer.so)\n{later}END()\n")
        self.write_bundled_dll()

    def assert_bundle_input(self, graph, generated):
        bundled = self.node(graph, "libanswer.so")
        self.assertIn(f"$(B)/{PROJECT}/libanswer.so", generated["inputs"])
        self.assertIn(bundled["uid"], generated["deps"])

    def option_args(self, callback="_"):
        return ["--target", "x86_64", "--dlopen-callback", callback, "--outdir", f"$(B)/{PROJECT}"]

    def assert_configured_implib_command(self, graph, node, options):
        args = self.implib_args(graph, node)
        prefix = [IMPLIB]
        macro = IMPLIB_MACRO.search((self.root / "build/ymake.core.conf").read_text()).group()
        if "--readelf" in macro:
            clang = self.resource_root(graph, node, args, "CLANG", "/bin/llvm-readelf")
            prefix += ["--readelf", f"{clang}/bin/llvm-readelf", "--cxxfilt", f"{clang}/bin/llvm-cxxfilt"]
        self.assertEqual(args, prefix + options)

    def test_external_import_library_uses_the_configured_clang_resource(self):
        self.write("ya.make", "LIBRARY()\nGENERATE_IMPLIB(answer /usr/lib/libanswer.so)\nEND()\n")
        graph = self.graph()
        node = self.node(graph, "libanswer.so.init.c")
        self.assert_configured_implib_command(graph, node, self.option_args() + ["/usr/lib/libanswer.so"])
        self.assertEqual(node["inputs"], [IMPLIB])

    def test_bundled_libraries_are_inputs_of_import_library_generation(self):
        self.write("ya.make", f"LIBRARY()\nBUNDLE({PROJECT}/shared NAME libanswer.so)\n"
                   "GENERATE_IMPLIB(answer libanswer.so DLOPEN_CALLBACK load_answer FROM_BUNDLE SONAME libanswer.so.1)\nEND()\n")
        self.write_bundled_dll()
        graph = self.graph()
        generated = self.node(graph, "libanswer.so.init.c")
        self.assert_bundle_input(graph, generated)
        self.assert_configured_implib_command(graph, generated, self.option_args("load_answer") + [
            "--library-load-name", "libanswer.so.1", f"$(B)/{PROJECT}/libanswer.so",
        ])

    def test_import_library_conditional_uses_configured_flag_values(self):
        self.configure_implib(LEGACY_COMMAND, bundle_values='"net":"da"',
                              operand="$IF(${not;parse_bool:FROM_BUNDLE} THEN ${input:Path} ELSE $Path)")
        self.write_import_library_pair()
        graph = self.graph()
        external = self.node(graph, "libexternal.so.init.c")
        bundled = self.node(graph, "libanswer.so.init.c")
        self.assertEqual(self.implib_args(graph, external), [IMPLIB, *self.option_args(), "/usr/lib/libexternal.so"])
        self.assertEqual(external["inputs"], [IMPLIB])
        self.assertEqual(self.implib_args(graph, bundled), [IMPLIB, *self.option_args(), f"$(B)/{PROJECT}/libanswer.so"])
        self.assert_bundle_input(graph, bundled)

    def test_import_library_conditional_keeps_multi_argument_branches_in_order(self):
        self.configure_implib(f"{IMPLIB_TOOL} {IMPLIB_OPTIONS}", operand=(
            '$IF(${parse_bool:FROM_BUNDLE} THEN --library-load-name "bundled library (ELSE)" ${input:Path} '
            "ELSE --library-load-name 'external library (THEN)' $Path)"
        ))
        self.write_import_library_pair()
        graph = self.graph()
        external = self.node(graph, "libexternal.so.init.c")
        bundled = self.node(graph, "libanswer.so.init.c")
        self.assertEqual(self.implib_args(graph, external), [
            IMPLIB, *self.option_args(), "--library-load-name", "external library (THEN)", "/usr/lib/libexternal.so",
        ])
        self.assertEqual(external["inputs"], [IMPLIB])
        self.assertNotIn(self.node(graph, "libanswer.so")["uid"], external["deps"])
        self.assertEqual(self.implib_args(graph, bundled), [
            IMPLIB, *self.option_args(), "--library-load-name", "bundled library (ELSE)", f"$(B)/{PROJECT}/libanswer.so",
        ])
        self.assert_bundle_input(graph, bundled)

    def test_import_library_nested_optional_branches_record_only_selected_inputs_and_tools(self):
        self.write("generator/ya.make", "PROGRAM(generate)\nSRCS(main.cpp)\nEND()\n")
        self.write("generator/main.cpp", "int main() { return 0; }\n")
        self.write("symbols.txt", "answer\n")
        self.configure_implib(
            f'$IF(${{empty:SONAME}} THEN {IMPLIB_TOOL} '
            f'ELSE $IF(${{not;empty:SONAME}} THEN ${{tool:"{PROJECT}/generator"}})) '
            f'{IMPLIB_OPTIONS} $IF(${{empty:SONAME}} ELSE ${{pre=--library-load-name :SONAME}} '
            '${hide;input:"symbols.txt"} ${hide;input:"symbols.list"})',
        )
        self.write_import_library_pair("SONAME libanswer.so.1", "COPY_FILE(symbols.txt symbols.list)\n")
        graph = self.graph()
        external = self.node(graph, "libexternal.so.init.c")
        bundled = self.node(graph, "libanswer.so.init.c")
        tool = f"$(B)/{PROJECT}/generator/generate"
        self.assertEqual(self.implib_args(graph, external), [IMPLIB, *self.option_args(), "/usr/lib/libexternal.so"])
        self.assertEqual(external["inputs"], [IMPLIB])
        self.assertEqual(self.implib_args(graph, bundled, tool), [
            tool, *self.option_args(), "--library-load-name", "libanswer.so.1", f"$(B)/{PROJECT}/libanswer.so",
        ])
        self.assertCountEqual(bundled["inputs"], [
            tool, f"$(S)/{PROJECT}/symbols.txt", f"$(B)/{PROJECT}/symbols.list", f"$(B)/{PROJECT}/libanswer.so",
        ])
        copied = self.node(graph, "symbols.list")
        self.assertIn(copied["uid"], bundled["deps"])
        self.assertNotIn(copied["uid"], external["deps"])
        self.assert_bundle_input(graph, bundled)

    def test_import_library_conditional_can_be_part_of_an_argument(self):
        self.configure_implib(
            f"{IMPLIB_TOOL} {IMPLIB_OPTIONS} --library-load-name="
            '$IF($IF(${empty:SONAME} THEN ${parse_bool:"da"} ELSE ${parse_bool:"net"}) '
            'THEN "external name" ELSE "bundled name").so',
        )
        self.write_import_library_pair("SONAME libanswer.so.1")
        graph = self.graph()
        external = self.node(graph, "libexternal.so.init.c")
        bundled = self.node(graph, "libanswer.so.init.c")
        self.assertEqual(self.implib_args(graph, external), [
            IMPLIB, *self.option_args(), "--library-load-name=external name.so", "/usr/lib/libexternal.so",
        ])
        self.assertEqual(self.implib_args(graph, bundled), [
            IMPLIB, *self.option_args(), "--library-load-name=bundled name.so", f"$(B)/{PROJECT}/libanswer.so",
        ])

    def test_import_library_conditional_can_call_a_configured_command(self):
        self.configure_implib(
            f"{IMPLIB_TOOL} {IMPLIB_OPTIONS} $IF(${{not;empty:SONAME}} THEN $_IMPLIB_LOAD_NAME($SONAME))",
            definitions="\nmacro _IMPLIB_LOAD_NAME(Name) {\n    .CMD=--library-load-name $Name\n}\n",
        )
        self.write_import_library_pair("SONAME libanswer.so.1")
        graph = self.graph()
        external = self.node(graph, "libexternal.so.init.c")
        bundled = self.node(graph, "libanswer.so.init.c")
        self.assertEqual(self.implib_args(graph, external), [IMPLIB, *self.option_args(), "/usr/lib/libexternal.so"])
        self.assertEqual(self.implib_args(graph, bundled), [
            IMPLIB, *self.option_args(), "--library-load-name", "libanswer.so.1", f"$(B)/{PROJECT}/libanswer.so",
        ])
        self.assert_bundle_input(graph, bundled)

    def test_import_library_named_commands_schedule_the_selected_hidden_input(self):
        self.configure_implib(f"{IMPLIB_TOOL} {IMPLIB_OPTIONS}", operand="$E2E_IMPLIB_OPERAND($FROM_BUNDLE $Path)")
        path = "build/ymake.core.conf"
        core = (self.root / path).read_text()
        self.write_tree(path, core + """
macro E2E_IMPLIB_OPERAND(Bundled, Name) {
    .CMD=$E2E_IMPLIB_SELECT($Bundled $Name)
}
macro E2E_IMPLIB_SELECT(Bundled, Name) {
    .CMD=$IF(${parse_bool:Bundled} THEN ${hide;input:"symbols.list"} ${input:Name} ELSE $Name)
}
""")
        self.write("symbols.txt", "answer\n")
        self.write_import_library_pair(later="COPY_FILE(symbols.txt symbols.list)\n")
        graph = self.graph()

        external = self.node(graph, "libexternal.so.init.c")
        bundled = self.node(graph, "libanswer.so.init.c")
        symbols = self.node(graph, "symbols.list")
        self.assertEqual(self.implib_args(graph, external), [IMPLIB, *self.option_args(), "/usr/lib/libexternal.so"])
        self.assertEqual(self.implib_args(graph, bundled), [IMPLIB, *self.option_args(), f"$(B)/{PROJECT}/libanswer.so"])
        self.assertEqual(external["inputs"], [IMPLIB])
        self.assertIn(symbols["outputs"][0], bundled["inputs"])
        self.assertIn(symbols["uid"], bundled["deps"])
        self.assert_bundle_input(graph, bundled)

    def test_import_library_uses_the_tool_and_order_from_the_macro_command(self):
        uri = "sbr:123456789"
        self.write("llvm/ya.make", "RESOURCES_LIBRARY()\n"
                   "DECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE_BY_JSON(E2E_ELF_TOOLS tools.json)\nEND()\n")
        self.write("llvm/tools.json", json.dumps({"by_platform": {"linux-x86_64": {"uri": uri}}}))
        self.write("generator/ya.make", "PROGRAM(generate)\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        self.write("generator/main.cpp", "int main() { return 0; }\n")
        self.configure_implib(
            f'${{tool:"{PROJECT}/generator"}} --target $HARDWARE_TYPE '
            "--cxxfilt ${E2E_ELF_TOOLS_RESOURCE_GLOBAL}/tools/demangle "
            "--readelf $E2E_ELF_TOOLS_RESOURCE_GLOBAL/tools/inspect-elf "
            "--dlopen-callback $DLOPEN_CALLBACK --outdir $BINDIR ${pre=--library-load-name :SONAME}",
            f"{PROJECT}/llvm",
        )
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nGENERATE_IMPLIB(answer /usr/lib/liborder.so)\nEND()\n")
        graph = self.graph("--host-platform=default-linux-x86_64", "--target-platform=default-linux-aarch64")
        node = self.node(graph, "liborder.so.init.c")
        tool = f"$(B)/{PROJECT}/generator/generate"
        args = self.implib_args(graph, node, tool)
        llvm = self.resource_root(graph, node, args, "E2E_ELF_TOOLS", "/tools/inspect-elf", uri)
        self.assertEqual(args, [
            tool, "--target", "aarch64", "--cxxfilt", f"{llvm}/tools/demangle", "--readelf", f"{llvm}/tools/inspect-elf",
            "--dlopen-callback", "_", "--outdir", f"$(B)/{PROJECT}", "/usr/lib/liborder.so",
        ])

    def test_legacy_import_library_command_has_no_llvm_tool_arguments(self):
        self.configure_implib(LEGACY_COMMAND)
        self.write("ya.make", "LIBRARY()\nGENERATE_IMPLIB(answer /usr/lib/liblegacy.so "
                   "SONAME liblegacy.so.1 DLOPEN_CALLBACK load_answer)\nEND()\n")
        graph = self.graph()
        node = self.node(graph, "liblegacy.so.init.c")
        self.assertEqual(self.implib_args(graph, node), [
            IMPLIB, "--target", "x86_64", "--dlopen-callback", "load_answer", "--outdir", f"$(B)/{PROJECT}",
            "--library-load-name", "liblegacy.so.1", "/usr/lib/liblegacy.so",
        ])
        self.assertEqual(node["inputs"], [IMPLIB])
        self.assertEqual(len(node["deps"]), 1)

    def test_legacy_bundled_import_library_feeds_both_objects_to_the_archive(self):
        self.configure_implib(LEGACY_COMMAND)
        self.write("ya.make", "LIBRARY(imports)\nGENERATE_IMPLIB(answer libanswer.so FROM_BUNDLE)\n"
                   f"BUNDLE({PROJECT}/shared NAME libanswer.so)\nEND()\n")
        self.write_bundled_dll()
        graph = self.graph()
        generated = self.node(graph, "libanswer.so.init.c")
        self.assertEqual(self.implib_args(graph, generated), [IMPLIB, *self.option_args(), f"$(B)/{PROJECT}/libanswer.so"])
        self.assert_bundle_input(graph, generated)
        archive = self.node(graph, "libimports.a")
        for source in ("libanswer.so.init.c", "libanswer.so.tramp.S"):
            names = (f"$(B)/{PROJECT}/{source}.o", f"$(B)/{PROJECT}/{source}.pic.o")
            obj, = [path for path in archive["inputs"] if path in names]
            compile_node = self.node(graph, obj.rsplit("/", 1)[-1])
            self.assertIn(generated["uid"], compile_node["deps"])
            self.assertIn(compile_node["uid"], archive["deps"])

    def test_import_library_options_require_values(self):
        for option in ("SONAME", "DLOPEN_CALLBACK"):
            with self.subTest(option=option):
                self.write("ya.make", f"LIBRARY()\nGENERATE_IMPLIB(answer /usr/lib/libanswer.so {option})\nEND()\n")
                self.assertNotEqual(self.make().returncode, 0)

    def test_explicit_empty_import_library_callback_is_kept(self):
        self.write("ya.make", 'LIBRARY()\nGENERATE_IMPLIB(answer /usr/lib/libanswer.so DLOPEN_CALLBACK "")\nEND()\n')
        graph = self.graph()
        node = self.node(graph, "libanswer.so.init.c")
        args = self.implib_args(graph, node)
        callback = args.index("--dlopen-callback")
        self.assertEqual(args[callback + 1:callback + 3], ["", "--outdir"])

    def test_import_library_options_reject_unknown_arguments(self):
        self.write("ya.make", "LIBRARY()\nGENERATE_IMPLIB(answer /usr/lib/libanswer.so UNKNOWN_OPTION)\nEND()\n")
        self.assertNotEqual(self.make().returncode, 0)
