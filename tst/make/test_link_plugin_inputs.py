import sys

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

    def test_windows_link_uses_command_files_for_plugin_inputs(self):
        enabled = self.has_plugin_inputs(self.linker_conf("msvc_linker.conf"), "_MSVC_SRCS_GLOBALS")
        targets = (
            ("empty", "PROGRAM", "answer.exe", "EXE"),
            ("exe", "PROGRAM", "answer.exe", "EXE"),
            ("dyn", "DLL", "answer.dll", "DYN_LIB"),
        )
        self.write_fixture(targets, {"EXE": enabled, "DYN_LIB": enabled})

        graph = self.graph("-k", "--target-platform=default-win-x86_64")
        for directory, _, output, kind in targets:
            with self.subTest(directory=directory):
                wrapper = "fix_msvc_output.py" if kind == "EXE" else "link_dyn_lib.py"
                self.assert_link_inputs(graph, directory, output, wrapper, enabled, windows=True)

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
            return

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
