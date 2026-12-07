from tst.make.lib import MakeTest


class GoAssemblyDependenciesTest(MakeTest):
    def test_symabis_uses_the_configured_go_package(self):
        cases = (
            ("program", "GO_PROGRAM(answer)", "answer", "main", "", "main", []),
            ("named", "GO_LIBRARY(answer)", "answer.a", "main",
             "GO_PACKAGE_NAME(main)\nGO_ASM_FLAGS(-D ASM_TEST)\n", "main", ["-D", "ASM_TEST"]),
            ("ordinary", "GO_LIBRARY(answer)", "answer.a", "answer", "",
             f"a.yandex-team.ru/{self.project_name}/ordinary", []),
        )
        self.write("ya.make", "RECURSE(program named ordinary)\n")
        for directory, module, _, package, settings, _, _ in cases:
            self.write(f"{directory}/ya.make", f"{module}\n{settings}SRCS(answer.go answer.s)\nEND()\n")
            self.write(f"{directory}/answer.go", f"package {package}\nfunc answerAsm()\nfunc main() {{ answerAsm() }}\n")
            self.write(f"{directory}/answer.s", "TEXT ·answerAsm(SB),$0-0\n    RET\n")

        graph = self.graph()
        for directory, _, output, _, _, import_path, asm_flags in cases:
            with self.subTest(directory=directory):
                symabis = self.node(graph, f"{directory}/gen.symabis")
                args = self.normalized_args(symabis, "-gensymabis")
                self.assertEqual(args[args.index("GOARCH_amd64") + 1:args.index("-gensymabis")], ["-p", import_path, *asm_flags])
                link = self.node(graph, f"{directory}/{output}")
                args = self.normalized_args(link, "++asm-flags")
                self.assertEqual(args[args.index("++asm-flags") + 1:args.index("++compile-flags")], asm_flags)

    def test_links_keep_their_assembly_producers_when_idle_results_are_stripped(self):
        project = self.project_name
        self.write("ya.make", "RECURSE(standalone library library/gotest)\n")
        self.write("standalone/ya.make", f"""\
GO_TEST(gotest)
PEERDIR({project}/library)
SRCS(first.s answer.go second.s extra.go)
RUN_PYTHON3(generate.py OUT generated.go)
GO_TEST_SRCS(answer_test.go)
END()
""")
        self.write("standalone/answer.go", "package answer\nfunc answerAsm()\n")
        self.write("standalone/extra.go", "package answer\nconst Extra = 1\n")
        self.write("standalone/first.s", "TEXT ·answerAsm(SB),$0-0\n    RET\n")
        self.write("standalone/second.s", "TEXT ·otherAsm(SB),$0-0\n    RET\n")
        self.write("standalone/generate.py", "from pathlib import Path\nPath('generated.go').write_text('package answer\\n')\n")
        self.write("standalone/answer_test.go", 'package answer\nimport "testing"\nfunc TestAnswer(t *testing.T) { answerAsm() }\n')

        self.write("library/ya.make", "GO_LIBRARY(answer)\nSRCS(answer.s answer.go)\nGO_TEST_SRCS(answer_test.go)\nEND()\n")
        self.write("library/answer.go", "package answer\nfunc answerAsm()\n")
        self.write("library/answer.s", "TEXT ·answerAsm(SB),$0-0\n    RET\n")
        self.write("library/answer_test.go", 'package answer\nimport "testing"\nfunc TestAnswer(t *testing.T) { answerAsm() }\n')
        self.write("library/gotest/ya.make", f"GO_TEST_FOR({project}/library)\nEND()\n")

        source, build = f"$(S)/{project}", f"$(B)/{project}"
        cases = (
            ("standalone/gotest", "standalone", "standalone", ("answer.go", "extra.go"), ("first.s", "second.s")),
            ("library/answer.a", "library", "library", ("answer.go",), ("answer.s",)),
            ("library/gotest/answer", "library/gotest", "library", ("answer.go",), ("answer.s",)),
        )
        for strip in ("0", "1"):
            graph = self.graph("-t", env={"YA_STRIP_IDLE_BUILD_RESULTS": strip})
            for output, module, srcdir, go_files, asm_files in cases:
                with self.subTest(output=output, strip=strip):
                    link = self.node(graph, output)
                    symabis = self.node(graph, f"{module}/gen.symabis")
                    generated = f"{build}/{module}/gen.symabis"
                    asm_sources = [f"{source}/{srcdir}/{name}" for name in asm_files]
                    args = self.normalized_args(symabis, "-gensymabis")
                    self.assertEqual(args[args.index("-p") + 1], f"a.yandex-team.ru/{project}/{srcdir}")
                    self.assertEqual(args[args.index("-o") + 1:], [generated, *asm_sources])
                    self.assertIn(symabis["uid"], link["deps"])
                    self.assertIn(generated, link["inputs"])
                    for asm in asm_sources:
                        self.assertIn(asm, symabis["inputs"])

                    args = self.normalized_args(link, "++srcs")
                    auto = []
                    if module == "standalone":
                        generator = self.node(graph, f"{module}/generated.go")
                        self.assertIn(generator["uid"], link["deps"])
                        auto = [f"{build}/{module}/generated.go"]
                    self.assertEqual(args[args.index("++srcs") + 1:args.index("++asm-flags")], [
                        *auto, generated, *(f"{source}/{srcdir}/{name}" for name in go_files), *asm_sources,
                    ])
                    if output.endswith(".a"):
                        self.assertNotIn("++test_srcs", args)
                    else:
                        self.assertEqual(args[args.index("++test_srcs") + 1], f"{source}/{srcdir}/answer_test.go")

    def normalized_args(self, node, flag):
        args, = [command["cmd_args"] for command in node["cmds"] if flag in command["cmd_args"]]
        return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in args]
