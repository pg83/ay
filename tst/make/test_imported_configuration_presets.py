from tst.make.lib import MakeTest


LINUX = "--target-platform=default-linux-x86_64"


class ImportedConfigurationPresetsTest(MakeTest):
    def import_config(self, text):
        core = "build/ymake.core.conf"
        self.write_tree(core, (self.root / core).read_text() + '\n@import "${CONF_ROOT}/conf/e2e_presets.conf"\n')
        self.write_tree("build/conf/e2e_presets.conf", text)

    def test_nested_conditions_run_after_presets_in_each_platform_and_module(self):
        self.import_config('''
E2E_PLAIN = default
E2E_MODE = default
E2E_OUTER = no
E2E_INNER = no
when ($E2E_OUTER == "yes") {
    when ($E2E_INNER == "yes") {
        E2E_MODE = selected
    }
}
''')
        self.write("ya.make", "RECURSE(inherit enable disable)\n")
        modules = (("inherit", ""), ("enable", "SET(E2E_INNER yes)"), ("disable", "SET(E2E_INNER no)"))
        for directory, setting in modules:
            self.write(f"{directory}/ya.make", f"""LIBRARY()
{setting}
CFLAGS(-DE2E_PLAIN=${{E2E_PLAIN}} -DE2E_MODE=${{E2E_MODE}})
SRCS(answer.cpp)
END()
""")
            self.write(f"{directory}/answer.cpp", "int answer() { return 42; }\n")

        manual = ("-DE2E_PLAIN=manual", "-DE2E_MODE=manual")
        cases = (
            ((), "default", ("default", "default", "default")),
            ((*manual, "-DE2E_INNER=yes"), "manual", ("manual", "manual", "manual")),
            ((*manual, "-DE2E_OUTER=yes"), "manual", ("manual", "selected", "manual")),
            ((*manual, "-DE2E_OUTER=yes", "--target-platform-flag=E2E_INNER=yes"),
             "manual", ("selected", "selected", "selected")),
        )
        for flags, plain, modes in cases:
            graph = self.graph(LINUX, *flags)
            for (directory, _), mode in zip(modules, modes, strict=True):
                with self.subTest(flags=flags, module=directory):
                    node = self.node(graph, f"{directory}/answer.cpp.o")
                    args = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]
                    self.assertEqual([arg for arg in args if arg.startswith("-DE2E_MODE=")], [f"-DE2E_MODE={mode}"])
                    self.assertEqual([arg for arg in args if arg.startswith("-DE2E_PLAIN=")], [f"-DE2E_PLAIN={plain}"])

    def test_generated_append_follows_imported_default_before_testing_the_condition(self):
        self.import_config('''
E2E_ORDER := imported
E2E_MODE = default
when ($E2E_ORDER != "imported generated") {
    E2E_MODE = selected
}
''')
        script = "build/ymake_conf.py"
        self.write_tree(script, (self.root / script).read_text() + '''
if __name__ == "__main__":
    print("E2E_ORDER+=generated")
''')
        self.write("ya.make", """LIBRARY()
RUN_PYTHON3(generate.py --mode ${E2E_MODE} --order ${E2E_ORDER} STDOUT answer.cpp)
END()
""")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')

        for flags, mode, first in (((), "manual", "imported"),
                                   (("--target-platform-flag=E2E_ORDER=platform",), "selected", "platform")):
            with self.subTest(flags=flags):
                node = self.node(self.graph(LINUX, "-DE2E_MODE=manual", *flags), "answer.cpp")
                args, = [cmd["cmd_args"] for cmd in node["cmds"] if "--mode" in cmd["cmd_args"]]
                at = args.index("--mode")
                self.assertEqual(args[at:], ["--mode", mode, "--order", first, "generated"])

    def test_compact_comparison_selects_core_library_optimization(self):
        self.write("ya.make", """LIBRARY()
CFLAGS(-DE2E_CORE_OPTIMIZATION=${CORE_LIBS_OPTIMIZATION})
SRCS(answer.c)
END()
""")
        self.write("answer.c", "int answer(void) { return 42; }\n")

        for flags, optimize in (((), "-O3"), (("-DDEBUG_CORE_LIBS=yes",), "-O0")):
            with self.subTest(flags=flags):
                node = self.node(self.graph(LINUX, *flags), "answer.c.o")
                args = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]
                self.assertEqual(
                    [arg for arg in args if arg.startswith("-DE2E_CORE_OPTIMIZATION=")],
                    [f"-DE2E_CORE_OPTIMIZATION={optimize}"],
                )
