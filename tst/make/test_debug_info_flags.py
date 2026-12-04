from tst.make.lib import MakeTest, PROJECT


DWARF_DEFAULT = "-fdebug-default-version=4"
LINE_TABLES = "-gline-tables-only"


class DebugInfoFlagsTest(MakeTest):
    linux_flags = (
        "--dist", "--build=release", "--host-build-type=release",
        "--target-platform=default-linux-x86_64", "--target-platform-build-type=relwithdebinfo",
        "--target-platform-flag=DEBUGINFO_LINES_ONLY=yes",
    )

    def setUp(self):
        super().setUp()
        self.write("ya.make", f"""LIBRARY()
SRCS(answer.c answer.cpp entry.S kernel.cu)
SET(CUDA_ARCHITECTURES sm_75)
CUDA_SRCS(split.cu)
RUN_PROGRAM({PROJECT}/generator OUT generated.cpp)
END()
""")
        self.write("answer.c", "int value(void) { return 42; }\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.write("entry.S", ".text\n")
        for name in ("kernel", "split"):
            self.write(f"{name}.cu", f"__global__ void {name}(int* value) {{ *value = 42; }}\n")
        self.write("generator/ya.make", "PROGRAM(generator)\nSRCS(main.cpp)\nEND()\n")
        self.write("generator/main.cpp", "int main() { return 0; }\n")

    def line_debug_flags(self, *dwarf_flags):
        core = (self.root / "build/ymake.core.conf").read_text()
        # The legacy line-tables rule uses only -gline-tables-only.
        return (*dwarf_flags, LINE_TABLES) if "$_DWARF_VERSION_FLAGS" in core else (LINE_TABLES,)

    def assert_debug_flags(self, graph, output, *expected):
        args = self.node(graph, output)["cmds"][0]["cmd_args"]
        start = args.index("-O3") + 1
        end = args.index("-fno-common", start)
        self.assertEqual(args[start:end], list(expected), output)

    def test_line_tables_keep_the_configured_dwarf_version(self):
        graph = self.graph(*self.linux_flags)
        expected = self.line_debug_flags(DWARF_DEFAULT)
        for output in ("answer.c.o", "answer.cpp.o", "entry.S.o", "kernel.cu.o",
                       "split.75.cubin", "split.ii", "split.cudafe1.cpp.o"):
            with self.subTest(output=output):
                self.assert_debug_flags(graph, output, *expected)
        self.assert_debug_flags(graph, "generator/main.cpp.pic.o")

    def test_target_dwarf_override_keeps_host_release_debug_flags(self):
        dwarf_flags = ("-gdwarf-5", "-fdebug-default-version=5")
        graph = self.graph(*self.linux_flags, "--target-platform-flag=_DWARF_VERSION_FLAGS=" + " ".join(dwarf_flags),
                           "--host-platform-flag=NO_DEBUGINFO=no")
        expected = self.line_debug_flags(*dwarf_flags)
        for output in ("answer.cpp.o", "kernel.cu.o"):
            with self.subTest(output=output):
                self.assert_debug_flags(graph, output, *expected)
        self.assert_debug_flags(graph, "generator/main.cpp.pic.o", "-g", DWARF_DEFAULT,
                                "-ggnu-pubnames", "-fdebug-info-for-profiling")

    def test_empty_dwarf_override_keeps_line_tables(self):
        graph = self.graph(*self.linux_flags, "--target-platform-flag=_DWARF_VERSION_FLAGS=")
        for output in ("answer.cpp.o", "kernel.cu.o"):
            self.assert_debug_flags(graph, output, LINE_TABLES)

    def test_no_debug_info_takes_precedence_over_line_tables(self):
        graph = self.graph(*self.linux_flags, "--target-platform-flag=NO_DEBUGINFO=yes")
        for output in ("answer.cpp.o", "kernel.cu.o"):
            self.assert_debug_flags(graph, output)

    def test_clang_cl_uses_codeview_debug_information(self):
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nEND()\n")
        graph = self.graph("--build=relwithdebinfo", "--target-platform=default-win-x86_64",
                           "--target-platform-flag=DEBUGINFO_LINES_ONLY=yes")
        args = self.node(graph, "answer.cpp.obj")["cmds"][0]["cmd_args"]
        self.assertTrue(args[0].endswith("/clang-cl"), args[0])
        self.assertIn("/Z7", args)
        self.assertNotIn(DWARF_DEFAULT, args)
        self.assertNotIn(LINE_TABLES, args)
