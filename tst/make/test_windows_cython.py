from tst.make.lib import MakeTest, PROJECT


class WindowsCythonTest(MakeTest):
    def test_cython_wrapper_receives_the_windows_target(self):
        self.write("ya.make", "PY3_LIBRARY()\nPY_SRCS(answer.pyx)\nEND()\n")
        self.write("answer.pyx", "def answer():\n    return 42\n")
        graph = self.graph("-k", "--target-platform=default-win-x86_64")
        generated = self.node(graph, "answer.pyx.cpp")
        tool = "$(B)/contrib/tools/cython/bin/cython.exe"
        source = f"$(S)/{PROJECT}/answer.pyx"
        output = f"$(B)/{PROJECT}/answer.pyx.cpp"
        commands = [
            [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
            for command in generated["cmds"]
        ]
        self.assertEqual(commands, [[
            tool, "--target-platform", "WINDOWS", "--module-name", f"{PROJECT}.answer",
            "--init-suffix", f"{len(PROJECT)}{PROJECT}6answer", "--source-root", "$(S)",
            "-X", f"set_initial_path={PROJECT}/answer.pyx", "--cplus", "-I$(B)", "-I$(S)",
            source, "-o", output,
        ]])
        self.assertCountEqual(generated["inputs"], [tool, source])
        producer, = [node for node in graph["graph"] if tool in node["outputs"]]
        self.assertIn(producer["uid"], generated["deps"])

        compiled = self.node(graph, "answer.pyx.cpp.obj")
        self.assertIn(output, compiled["inputs"])
        self.assertIn(generated["uid"], compiled["deps"])
        self.assertIn("$(S)/contrib/tools/cython/induced_deps.h", compiled["inputs"])
