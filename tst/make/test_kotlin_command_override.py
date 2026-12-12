from tst.make.lib import MakeTest, PROJECT


class KotlinCommandOverrideTest(MakeTest):
    def test_wrapped_compile_command_keeps_the_stock_one(self):
        # The module sets COMPILE_KT to a launcher that takes the stock command through a variable
        # holding $COMPILE_KT: inside its own definition the variable is the configuration value
        # (TCommands::GetVariableDefinition, devtools/ymake/command_store.cpp).
        self.write("Answer.kt", "class Answer\n")
        self.write("launcher.py", "print(1)\n")
        self.write("ya.make", "JAVA_LIBRARY()\nJDK_VERSION(17)\nWITH_KOTLIN()\nJAVA_SRCS(Answer.kt)\n"
                   "SET(_STOCK_KT $COMPILE_KT)\n"
                   "SET(COMPILE_KT \\${cwd:ARCADIA_BUILD_ROOT} $YMAKE_PYTHON3 \\${input:\"launcher.py\"} --module $MODDIR --stock $_STOCK_KT)\n"
                   "END()\n")
        node = self.node(self.graph(), f"{self.project_name}.jar")
        self.assertIn(f"$(S)/{PROJECT}/launcher.py", node["inputs"])
        args = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]
        launcher = next(i for i, arg in enumerate(args) if arg.endswith(f"/{PROJECT}/launcher.py"))
        self.assertEqual(args[launcher + 1:launcher + 4], ["--module", PROJECT, "--stock"])
        self.assertTrue(args[launcher + 5].endswith("/build/scripts/run_javac.py"), args[launcher:launcher + 8])
        self.assertIn("--kotlin", args[launcher + 5:launcher + 8])
