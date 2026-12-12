from tst.make.lib import MakeTest, PROJECT


class GeneratorWorkingDirectoriesTest(MakeTest):
    def test_python_generators_preserve_relative_working_directories(self):
        self.write("ya.make", "LIBRARY()\nRUN_PYTHON3(generate.py STDOUT generated.cpp CWD work)\nEND()\n")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')
        self.write("work/.keep", "")
        generated = self.node(self.graph(), "generated.cpp")
        self.assertTrue(any(command.get("cwd", "").endswith("work") for command in generated["cmds"]))

    def test_tool_generators_preserve_relative_working_directories(self):
        self.write("ya.make", f"LIBRARY()\nRUN_PROGRAM({PROJECT}/tool OUT generated.cpp CWD work)\nEND()\n")
        self.write("tool/ya.make", "PY3_PROGRAM(generator)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("tool/main.py", 'from pathlib import Path\nPath("generated.cpp").write_text("int answer() { return 42; }")\n')
        self.write("work/.keep", "")
        generated = self.node(self.graph(), "generated.cpp")
        self.assertTrue(any(command.get("cwd", "").endswith("work") for command in generated["cmds"]))

    def test_output_another_module_takes_renders_in_its_directories(self):
        # The render walk renders a node from the module it first reaches the node from
        # (Node2Module, TJSONVisitor::PrepareLeaving, devtools/ymake/json_visitor.cpp): the noauto
        # output of gen, which only the module above copies, takes BINDIR from that module
        # (TMakeModuleState, devtools/ymake/mkcmd.cpp) and stays where gen declared it.
        self.write("tool/ya.make", "PY3_PROGRAM(generator)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("tool/main.py", 'import sys\nopen(sys.argv[-1], "w").write("x = 1\\n")\n')
        self.write("gen/ya.make", f"PY3_LIBRARY()\nRUN_PROGRAM({PROJECT}/tool --dir ${{BINDIR}} --out generated.py OUT_NOAUTO generated.py CWD ${{BINDIR}})\nEND()\n")
        self.write("ya.make", f"PY3_LIBRARY()\nPEERDIR({PROJECT}/gen)\nCOPY_FILE(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/gen/generated.py generated.py)\nPY_SRCS(generated.py)\nEND()\n")
        node = self.node(self.graph(), "gen/generated.py")
        build = lambda arg: arg.replace("$(BUILD_ROOT)", "$(B)")
        args = [build(arg) for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertEqual(args[args.index("--dir") + 1], f"$(B)/{PROJECT}")
        self.assertEqual(args[args.index("--out") + 1], f"$(B)/{PROJECT}/gen/generated.py")
        self.assertEqual([build(command["cwd"]) for command in node["cmds"]], [f"$(B)/{PROJECT}"])

