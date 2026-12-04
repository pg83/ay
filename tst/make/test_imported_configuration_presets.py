from tst.make import toolchains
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

    def test_toolchain_presets_and_command_root_overlays(self):
        files = toolchains.cxx_files(self)
        for _, _, chain in toolchains.cxx_entries(files):
            extra = chain.setdefault("params", {}).setdefault("extra_flags", {})
            extra["E2E_TOOLCHAIN_LITERAL"] = "left==right&&right!=left"
        toolchains.write(self, files)
        self.import_config('''
E2E_CONFIG_SOURCE_ROOT = unset
E2E_CONFIG_BUILD_ROOT = unset
when ($ARCADIA_ROOT) {
    E2E_CONFIG_SOURCE_ROOT = set
}
when ($ARCADIA_BUILD_ROOT) {
    E2E_CONFIG_BUILD_ROOT = set
}
when ($E2E_TOOLCHAIN_LITERAL=="left==right&&right!=left") {
    E2E_LITERAL = toolchain
}
elsewhen ($E2E_TOOLCHAIN_LITERAL!="left==right&&right!=left") {
    E2E_LITERAL = platform
}
''')
        self.write("ya.make", """LIBRARY()
CFLAGS(
    -DE2E_CONFIG_SOURCE_ROOT=${E2E_CONFIG_SOURCE_ROOT}
    -DE2E_CONFIG_BUILD_ROOT=${E2E_CONFIG_BUILD_ROOT}
    -DE2E_LITERAL=${E2E_LITERAL}
    -DE2E_SOURCE_ROOT=${ARCADIA_ROOT}
    -DE2E_BUILD_ROOT=${ARCADIA_BUILD_ROOT}
)
SRCS(answer.c)
END()
""")
        self.write("answer.c", "int answer(void) { return 42; }\n")

        cases = (
            ((), "unset", "toolchain"),
            (("--target-platform-flag=E2E_TOOLCHAIN_LITERAL=override",), "unset", "platform"),
            (("-DARCADIA_BUILD_ROOT=preset",), "set", "toolchain"),
        )
        for flags, config_build_root, literal in cases:
            with self.subTest(flags=flags):
                node = self.node(self.graph(LINUX, *flags), "answer.c.o")
                args = [
                    arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
                    for cmd in node["cmds"] for arg in cmd["cmd_args"] if arg.startswith("-DE2E_")
                ]
                self.assertEqual(args, [
                    "-DE2E_CONFIG_SOURCE_ROOT=unset",
                    f"-DE2E_CONFIG_BUILD_ROOT={config_build_root}",
                    f"-DE2E_LITERAL={literal}",
                    "-DE2E_SOURCE_ROOT=$(S)",
                    "-DE2E_BUILD_ROOT=$(B)",
                ])
