from tst.make.lib import MakeTest, PROJECT


class CythonConfigurationTest(MakeTest):
    def command_args(self, node):
        return [
            arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
            for command in node["cmds"]
            for arg in command["cmd_args"]
        ]

    def test_private_wrapper_uses_the_configured_target_platform(self):
        core = "build/ymake.core.conf"
        original = (self.root / core).read_text()
        command = '${tool:"contrib/tools/cython/bin"} --target-platform $TARGET_PLATFORM'
        tool_dir = f"{PROJECT}/wrapper"
        self.assertIn(command, original)
        self.write_tree(core, original.replace(command, '${tool:"' + tool_dir + '"} --target-platform $TARGET_PLATFORM'))
        self.write("wrapper/ya.make", f"""PROGRAM(wrapper)
NO_UTIL()
SRCS(main.cpp)
INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{tool_dir}/manifest.h)
END()
""")
        self.write("wrapper/main.cpp", "int main() { return 0; }\n")
        self.write("wrapper/manifest.h", "#pragma once\n")
        self.write("answer.pyx", "def answer(): return 42\n")
        for target, flags, assignment, expected in (
            ("darwin", (), "", "DARWIN"),
            ("linux", ("-DTARGET_PLATFORM=DARWIN",), "", "DARWIN"),
            ("linux", ("-DTARGET_PLATFORM=DARWIN",), "SET(TARGET_PLATFORM WINDOWS)\n", "WINDOWS"),
        ):
            with self.subTest(target=target, flags=flags, assignment=assignment):
                self.write("ya.make", f"PY3_LIBRARY()\n{assignment}PY_SRCS(answer.pyx)\nEND()\n")
                graph = self.graph("-k", f"--target-platform=default-{target}-x86_64", *flags)
                tool = self.node(graph, "wrapper/wrapper")
                generated = self.node(graph, "answer.pyx.cpp")
                executable = f"$(B)/{tool_dir}/wrapper"
                self.assertEqual(self.command_args(generated)[:3], [executable, "--target-platform", expected])
                self.assertIn(executable, generated["inputs"])
                self.assertIn(tool["uid"], generated["deps"])
                compiled = self.node(graph, "answer.pyx.cpp.o")
                self.assertIn(generated["uid"], compiled["deps"])
                self.assertIn(f"$(S)/{tool_dir}/manifest.h", compiled["inputs"])
                archive = self.node(graph, f"libpy3{PROJECT}.a")
                self.assertIn(f"$(B)/{PROJECT}/answer.pyx.cpp.o", archive["inputs"])

    def specialized_source_includes(self, declaration):
        body_peers = ("direct", "pyx/answer.pyx")
        property_peer = "command_peer"
        core = "build/ymake.core.conf"
        original = (self.root / core).read_text()
        header = 'macro _SRC("pyx", SRC, SRCFLAGS...) {\n'
        property_line = "    .PEERDIR=$CYTHON_DEPS\n"
        self.assertIn(header, original)
        self.assertIn(property_line, original)
        config = original.replace(header, header + f"    PEERDIR({PROJECT}/direct {PROJECT}/$EXT/$SRC)\n", 1)
        self.write_tree(core, config.replace(property_line, f"    .PEERDIR=$CYTHON_DEPS {PROJECT}/{property_peer}\n", 1))
        for name, peer in enumerate((*body_peers, property_peer)):
            self.write(f"{peer}/ya.make", f"LIBRARY(peer{name})\nADDINCL(GLOBAL {PROJECT}/{peer})\nSRCS(peer.cpp)\nEND()\n")
            self.write(f"{peer}/peer.cpp", f"int peer{name}() {{ return {name}; }}\n")
        self.write("answer.pyx", "def answer(): return 42\n")
        self.write("ya.make", f"LIBRARY()\nSET(PYTHON3 yes)\nPYTHON3_ADDINCL()\n{declaration}\nEND()\n")
        graph = self.graph("-k", "--target-platform=default-linux-x86_64")
        compiled = self.node(graph, "answer.pyx.cpp.o")
        prefix = f"-I$(S)/{PROJECT}/"
        return [arg.removeprefix(prefix) for arg in self.command_args(compiled) if arg.startswith(prefix)]

    def test_src_expands_specialized_peerdir_with_its_formal_arguments(self):
        self.assertEqual(
            self.specialized_source_includes("SRC(answer.pyx)"),
            ["direct", "pyx/answer.pyx", "command_peer"],
        )

    def test_srcs_applies_the_specialized_command_peerdir(self):
        self.assertEqual(self.specialized_source_includes("SRCS(answer.pyx)"), ["command_peer"])
