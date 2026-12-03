import sys
import unittest

from tst.make.lib import MakeTest


START = "--start-plugin-inputs"
END = "--end-plugin-inputs"


class LinkPluginInputsTest(MakeTest):
    def test_native_link_uses_global_plugin_inputs(self):
        ld = self.linker_conf("ld.conf")
        shared_suffix = ".dylib" if sys.platform == "darwin" else ".so"
        targets = (
            ("empty", "PROGRAM", "answer", "EXE"),
            ("exe", "PROGRAM", "answer", "EXE"),
            ("exec_dyn", "SO_PROGRAM", "answer", "EXEC_DYN_LIB"),
            ("dyn", "DLL", "libanswer" + shared_suffix, "DYN_LIB"),
        )
        enabled = {kind: self.has_plugin_inputs(ld, f"REAL_LINK_{kind}_CMDLINE")
                   for _, _, _, kind in targets}
        self.write_fixture(targets, enabled)

        graph = self.graph("-k")
        for directory, _, output, kind in targets:
            with self.subTest(directory=directory):
                wrapper = "link_exe.py" if kind == "EXE" else "link_dyn_lib.py"
                self.assert_link_inputs(graph, directory, output, wrapper, enabled[kind])

    def test_native_link_expands_split_plugin_inputs(self):
        ld = self.linker_conf("ld.conf")
        assignment = f"REAL_LINK_EXE_CMDLINE+={START} ${{ext=.pyres:SRCS_GLOBAL}} {END}"
        if assignment not in ld.splitlines():
            self.skipTest("linker configuration has no GNU plugin-input assignment to split")
        split = (
            f"AY_E2E_LINK_INPUTS_START={START}\n"
            "AY_E2E_LINK_INPUTS_VALUES=${ext=.pyres:SRCS_GLOBAL}\n"
            f"AY_E2E_LINK_INPUTS_END={END}\n"
            "AY_E2E_LINK_INPUTS=$AY_E2E_LINK_INPUTS_START $AY_E2E_LINK_INPUTS_VALUES $AY_E2E_LINK_INPUTS_END\n"
            "REAL_LINK_EXE_CMDLINE+=$AY_E2E_LINK_INPUTS"
        )
        self.write_tree("build/conf/linkers/ld.conf", ld.replace(assignment, split, 1))
        self.write_fixture((("exe", "PROGRAM", "answer", "EXE"),), {"EXE": True})

        self.assert_link_inputs(self.graph("-k"), "exe", "answer", "link_exe.py", True)

    def test_native_link_ignores_marker_substrings_in_quoted_flags(self):
        ld = self.linker_conf("ld.conf")
        block = f"{START} ${{ext=.pyres:SRCS_GLOBAL}} {END}"
        assignment = f"REAL_LINK_EXE_CMDLINE+={block}"
        if assignment not in ld.splitlines():
            self.skipTest("linker configuration has no GNU plugin-input assignment")
        replacement = (
            f"AY_E2E_LINK_INPUTS={block}\n"
            "REAL_LINK_EXE_CMDLINE+=$AY_E2E_LINK_INPUTS\n"
            f'REAL_LINK_EXE_CMDLINE+=--linker-output "fixture {START} {END}.txt"'
        )
        self.write_tree("build/conf/linkers/ld.conf", ld.replace(assignment, replacement, 1))
        self.write_fixture((("exe", "PROGRAM", "answer", "EXE"),), {"EXE": True})

        self.assert_link_inputs(self.graph("-k"), "exe", "answer", "link_exe.py", True)

    def test_native_link_expands_plugin_inputs_from_a_nested_command_call(self):
        ld = self.linker_conf("ld.conf")
        block = f"{START} ${{ext=.pyres:SRCS_GLOBAL}} {END}"
        assignment = f"REAL_LINK_EXE_CMDLINE+={block}"
        if assignment not in ld.splitlines():
            self.skipTest("linker configuration has no GNU plugin-input assignment")
        replacement = (
            "macro AY_E2E_LINK_INPUT_ARGUMENT() {\n"
            "    .CMD=unused\n"
            "}\n"
            "macro AY_E2E_LINK_INPUT_BLOCK(Argument) {\n"
            f"    .CMD={block}\n"
            "}\n"
            "REAL_LINK_EXE_CMDLINE+=$AY_E2E_LINK_INPUT_BLOCK($AY_E2E_LINK_INPUT_ARGUMENT())"
        )
        self.write_tree("build/conf/linkers/ld.conf", ld.replace(assignment, replacement, 1))
        self.write_fixture((("exe", "PROGRAM", "answer", "EXE"),), {"EXE": True})

        self.assert_link_inputs(self.graph("-k"), "exe", "answer", "link_exe.py", True)

    def test_native_link_applies_configured_plugin_input_modifiers(self):
        ld = self.linker_conf("ld.conf")
        assignment = f"REAL_LINK_EXE_CMDLINE+={START} ${{ext=.pyres:SRCS_GLOBAL}} {END}"
        if assignment not in ld.splitlines():
            self.skipTest("linker configuration has no GNU plugin-input assignment")
        replacement = (
            f"REAL_LINK_EXE_CMDLINE+={START} ${{rootrel;ext=.linkdata.pyplugin:SRCS_GLOBAL}} "
            f"${{ext=.linkdata.pyplugin;pre=--data=:SRCS_GLOBAL}} {END}"
        )
        self.write_tree("build/conf/linkers/ld.conf", ld.replace(assignment, replacement, 1))
        self.write("ya.make", f"PROGRAM(answer)\nSRCS(main.cpp)\nLD_PLUGIN(own.linkdata)\nPEERDIR({self.project_name}/peer)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.write("peer/ya.make", "LIBRARY()\nLD_PLUGIN(generated.linkdata)\nLD_PLUGIN(omitted)\nEND()\n")
        for name in ("own.linkdata", "peer/generated.linkdata", "peer/omitted"):
            self.write(name, "def on_link(args): return args\n")

        graph = self.graph("-k")
        linked = self.node(graph, "answer")
        self.assertIn(linked["uid"], graph["result"])
        args, = [cmd["cmd_args"] for cmd in linked["cmds"] if START in cmd["cmd_args"]]
        args = [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in args]
        own = f"{self.project_name}/own.linkdata.pyplugin"
        generated = f"{self.project_name}/peer/generated.linkdata.pyplugin"
        self.assertEqual(args[args.index(START):args.index(END) + 1], [
            START, generated, own, f"--data=$(B)/{generated}", f"--data=$(B)/{own}", END,
        ])
        for relative in ("own.linkdata.pyplugin", "peer/generated.linkdata.pyplugin", "peer/omitted.pyplugin"):
            self.assertEqual(linked["inputs"].count(f"$(B)/{self.project_name}/{relative}"), 1)
            self.assertIn(self.node(graph, relative)["uid"], linked["deps"])

    def test_windows_link_uses_command_files_for_plugin_inputs(self):
        self.check_windows_link()

    @unittest.skipUnless(sys.platform == "linux", "the fixture uses the Linux Wine toolchain")
    def test_windows_wine_link_uses_active_wrappers(self):
        self.check_windows_link(wine=True)

    def check_windows_link(self, *, wine=False):
        enabled = self.has_plugin_inputs(self.linker_conf("msvc_linker.conf"), "_MSVC_SRCS_GLOBALS")
        targets = (
            ("empty", "PROGRAM", "answer.exe", "EXE"),
            ("exe", "PROGRAM", "answer.exe", "EXE"),
            ("dyn", "DLL", "answer.dll", "DYN_LIB"),
        )
        self.write_fixture(targets, {"EXE": enabled, "DYN_LIB": enabled})

        flags = ["-DUSE_MSVC_LINKER=yes"] if wine else []
        graph = self.graph("-k", "--target-platform=default-win-x86_64", *flags)
        link_wrapper = "run_msvc_wine.py" if wine else "fix_msvc_output.py"
        dynamic_wrapper = "link_dyn_lib.py"
        wrappers = {"run_msvc_wine.py", "fix_msvc_output.py", dynamic_wrapper}
        for directory, _, output, kind in targets:
            with self.subTest(directory=directory):
                args = self.assert_link_inputs(graph, directory, output, link_wrapper, enabled, windows=True)
                active = [arg.rsplit("/", 1)[-1] for arg in args if "/build/scripts/" in arg]
                expected = [link_wrapper]
                if kind == "DYN_LIB":
                    expected.insert(0 if wine else 1, dynamic_wrapper)
                    arch = args.index("--arch")
                    self.assertEqual(args[arch + 1], "WINDOWS")
                self.assertEqual([wrapper for wrapper in active if wrapper in wrappers], expected)
                self.assertEqual("/DLL" in args, kind == "DYN_LIB")
                self.assertIn(f"/OUT:{self.project_name}/{directory}/{output}", args)
                self.assertIn(f"{self.project_name}/{directory}/main.cpp.obj", args)
                self.assertTrue(any(arg.endswith("/link.exe" if wine else ("/lld-link", "/lld-link.exe")) for arg in args))

    def linker_conf(self, filename):
        return (self.root / "build/conf/linkers" / filename).read_text()

    @staticmethod
    def has_plugin_inputs(config, variable):
        # Older configurations omit the block entirely.
        for line in config.replace("\\\n", " ").splitlines():
            name, _, value = line.partition("=")
            if name.strip().removesuffix("+").rstrip() == variable and START in value.split():
                return True
        return False

    def write_fixture(self, targets, enabled):
        self.write("peer/ya.make", "LIBRARY()\nGLOBAL_SRCS(peer.pyres)\nEND()\n")
        self.write("peer/peer.pyres", "{}\n")
        self.write("ya.make", f"RECURSE({' '.join(row[0] for row in targets)})\n")
        for directory, declaration, _, kind in targets:
            peer = f"PEERDIR({self.project_name}/peer)\n" if enabled[kind] and directory != "empty" else ""
            self.write(f"{directory}/ya.make", f"{declaration}(answer)\nSRCS(main.cpp)\n{peer}END()\n")
            self.write(f"{directory}/main.cpp", "int main() { return 0; }\n")

    def assert_link_inputs(self, graph, directory, output, wrapper, enabled, *, windows=False):
        linked = self.node(graph, f"{directory}/{output}")
        self.assertIn(linked["uid"], graph["result"])
        commands = [command["cmd_args"] for command in linked["cmds"]
                    if any(arg.endswith("/build/scripts/" + wrapper) for arg in command["cmd_args"])]
        self.assertEqual(len(commands), 1)
        args = [arg.replace("$(SOURCE_ROOT)", "$(S)") for arg in commands[0]]
        if not enabled:
            self.assertNotIn(START, args)
            self.assertNotIn(END, args)
            return args

        pack = f"{self.project_name}/peer/peer.pyres"
        pack_input = f"$(S)/{pack}"
        payload = []
        if directory != "empty":
            payload = [pack if windows else pack_input]
        if windows:
            payload = ["--ya-start-command-file", *payload, "--ya-end-command-file"]
        expected = [START, *payload, END]
        i = args.index("--end-plugins") + 1
        self.assertEqual(args[i:i + len(expected)], expected)
        if directory != "empty":
            self.assertEqual(linked["inputs"].count(pack_input), 1)
            self.assertEqual(args.count(pack if windows else pack_input), 1)
        return args
