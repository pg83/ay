import json
import re

from tst.make.lib import MakeTest, PROJECT


IMPLIB = "$(B)/contrib/tools/implib/implib"
CONDITIONAL_INPUT = "$IF(${parse_bool:FROM_BUNDLE} THEN ${input:Path} ELSE $Path)"


class ImplibOptionsTest(MakeTest):
    def configure_implib(self, command, peer=""):
        path = "build/ymake.core.conf"
        core = (self.root / path).read_text()
        macro = (
            'macro GENERATE_IMPLIB(Lib, Path, FROM_BUNDLE?"yes":"no", SONAME="", DLOPEN_CALLBACK="_") {\n'
            f"    .CMD={command} {CONDITIONAL_INPUT} "
            '${hide;output;suf=.init.c;nopath:Path} ${hide;output;suf=.tramp.S;nopath:Path} '
            '${hide;kv:"p IL"} ${hide;kv:"pc yellow"}\n'
            + (f"    PEERDIR({peer})\n" if peer else "")
            + "    LINK_EXCLUDE_LIBRARIES($Lib)\n}"
        )
        core, count = re.subn(r"(?ms)^macro GENERATE_IMPLIB\([^\n]*\) \{.*?^\}", lambda _: macro, core)
        self.assertEqual(count, 1)
        self.write_tree(path, core)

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

    def test_external_import_library_uses_the_configured_clang_resource(self):
        self.write("ya.make", "LIBRARY()\nGENERATE_IMPLIB(answer /usr/lib/libanswer.so)\nEND()\n")
        graph = self.graph()
        node = self.node(graph, "libanswer.so.init.c")
        args = self.implib_args(graph, node)
        clang = self.resource_root(graph, node, args, "CLANG", "/bin/llvm-readelf")
        self.assertEqual(args, [
            IMPLIB, "--readelf", f"{clang}/bin/llvm-readelf", "--cxxfilt", f"{clang}/bin/llvm-cxxfilt",
            "--target", "x86_64", "--dlopen-callback", "_", "--outdir", f"$(B)/{PROJECT}",
            "/usr/lib/libanswer.so",
        ])
        self.assertEqual(node["inputs"], [IMPLIB])

    def test_bundled_libraries_are_inputs_of_import_library_generation(self):
        self.write("ya.make", f"LIBRARY()\nBUNDLE({PROJECT}/shared NAME libanswer.so)\n"
                   "GENERATE_IMPLIB(answer libanswer.so DLOPEN_CALLBACK load_answer FROM_BUNDLE SONAME libanswer.so.1)\nEND()\n")
        self.write("shared/ya.make", "DLL(answer)\nSRCS(answer.cpp)\nEND()\n")
        self.write("shared/answer.cpp", 'extern "C" int answer() { return 42; }\n')
        graph = self.graph()
        bundled = self.node(graph, "libanswer.so")
        generated = self.node(graph, "libanswer.so.init.c")
        self.assertIn(f"$(B)/{PROJECT}/libanswer.so", generated["inputs"])
        self.assertIn(bundled["uid"], generated["deps"])
        args = self.implib_args(graph, generated)
        clang = self.resource_root(graph, generated, args, "CLANG", "/bin/llvm-readelf")
        self.assertEqual(args, [
            IMPLIB, "--readelf", f"{clang}/bin/llvm-readelf", "--cxxfilt", f"{clang}/bin/llvm-cxxfilt",
            "--target", "x86_64", "--dlopen-callback", "load_answer", "--outdir", f"$(B)/{PROJECT}",
            "--library-load-name", "libanswer.so.1", f"$(B)/{PROJECT}/libanswer.so",
        ])

    def test_import_library_uses_the_tool_and_order_from_the_macro_command(self):
        uri = "sbr:123456789"
        self.write("llvm/ya.make", "RESOURCES_LIBRARY()\n"
                   "DECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE_BY_JSON(E2E_ELF_TOOLS tools.json)\nEND()\n")
        self.write("llvm/tools.json", json.dumps({"by_platform": {"linux-x86_64": {"uri": uri}}}))
        self.write("generator/ya.make", "PROGRAM(generate)\nSRCS(main.cpp)\nEND()\n")
        self.write("generator/main.cpp", "int main() { return 0; }\n")
        self.configure_implib(
            f'${{tool:"{PROJECT}/generator"}} --target $HARDWARE_TYPE '
            "--cxxfilt ${E2E_ELF_TOOLS_RESOURCE_GLOBAL}/tools/demangle "
            "--readelf $E2E_ELF_TOOLS_RESOURCE_GLOBAL/tools/inspect-elf "
            "--dlopen-callback $DLOPEN_CALLBACK --outdir $BINDIR ${pre=--library-load-name :SONAME}",
            f"{PROJECT}/llvm",
        )
        self.write("ya.make", "LIBRARY()\nGENERATE_IMPLIB(answer /usr/lib/liborder.so)\nEND()\n")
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
        self.configure_implib(
            '${tool:"contrib/tools/implib"} --target $HARDWARE_TYPE --dlopen-callback $DLOPEN_CALLBACK '
            "--outdir $BINDIR ${pre=--library-load-name :SONAME}",
        )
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
