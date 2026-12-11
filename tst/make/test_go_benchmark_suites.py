from tst.make.lib import MakeTest, PROJECT


class GoBenchmarkSuitesTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "RECURSE(lib direct plain peer)\n")
        self.write("lib/ya.make", """\
GO_LIBRARY()
TAG(ya:run_go_benchmark inherited)
SRCS(answer.go)
GO_TEST_SRCS(answer_test.go)
END()
RECURSE(gotest)
""")
        self.write("lib/answer.go", "package answer\n")
        self.write("lib/gotest/ya.make", f"""\
GO_TEST_FOR({PROJECT}/lib)
TAG(child)
SIZE(MEDIUM)
ENV(E2E_BENCH=enabled)
GO_BENCH_TIMEOUT(7)
FORK_TESTS()
SPLIT_FACTOR(2)
END()
""")
        test = """\
package answer
import "testing"
func TestAnswer(t *testing.T) {}
func BenchmarkAnswer(b *testing.B) {}
"""
        self.write("lib/answer_test.go", test)
        for directory, sources, metadata in (
            ("direct", "GO_XTEST_SRCS", "TAG(ya:run_go_benchmark direct)\n"),
            ("plain", "GO_TEST_SRCS", ""),
            ("peer", "GO_TEST_SRCS", f"PEERDIR({PROJECT}/lib)\n"),
        ):
            self.write(f"{directory}/ya.make", f"GO_TEST()\n{sources}(answer_test.go)\n{metadata}END()\n")
            self.write(f"{directory}/answer_test.go", test.replace("package answer", "package answer_test")
                       if sources == "GO_XTEST_SRCS" else test)

    def go_roots(self, graph):
        results = set(graph["result"])
        roots = set()
        for node in graph["graph"]:
            for output in node["outputs"]:
                if node["uid"] not in results or not output.endswith("/meta.json"):
                    continue
                relative = output.removeprefix(f"$(B)/{PROJECT}/")
                project, _, work = relative.partition("/test-results/")
                name = project.rsplit("/", 1)[-1]
                if work in (f"{name}/meta.json", f"{name}_bench/meta.json"):
                    roots.add((project, work.removesuffix("/meta.json")))
        return roots

    @staticmethod
    def producer_deps(graph, node):
        return {dep["uid"] for dep in graph["graph"]
                if dep["uid"] in node["deps"] and dep.get("kv", {}).get("p") != "FT"}

    def test_benchmarks_need_a_tag_on_the_test_or_its_go_test_for_source(self):
        graph = self.graph("-tt")
        self.assertEqual(self.go_roots(graph), {
            ("direct", "direct"), ("direct", "direct_bench"),
            ("lib/gotest", "gotest"), ("lib/gotest", "gotest_bench"),
            ("plain", "plain"), ("peer", "peer"),
        })

    def test_select_ordinary_benchmark_and_both_types(self):
        ordinary = {("direct", "direct"), ("lib/gotest", "gotest"), ("plain", "plain"), ("peer", "peer")}
        benchmarks = {("direct", "direct_bench"), ("lib/gotest", "gotest_bench")}
        for types, expected in (
            (["go_test"], ordinary),
            (["go_bench"], benchmarks),
            (["go_test", "go_bench"], ordinary | benchmarks),
        ):
            with self.subTest(types=types):
                graph = self.graph("-tt", *(f"--test-type={kind}" for kind in types))
                self.assertEqual(self.go_roots(graph), expected)

    def test_size_and_tag_filters_apply_to_both_go_suites(self):
        for filters, expected in (
            (("-t", "--test-tag=+ya:run_go_benchmark"), {("direct", "direct"), ("direct", "direct_bench")}),
            (("-t", "--test-size=medium", "--test-tag=+inherited"), {("lib/gotest", "gotest"), ("lib/gotest", "gotest_bench")}),
            (("-tt", "--test-size=small", "--test-tag=+ya:run_go_benchmark"), {("direct", "direct"), ("direct", "direct_bench")}),
            (("-tt", "--test-tag=-ya:run_go_benchmark"), {("plain", "plain"), ("peer", "peer")}),
        ):
            with self.subTest(filters=filters):
                self.assertEqual(self.go_roots(self.graph(*filters)), expected)

    def test_explicit_and_canonical_sandbox_data_follow_the_suite_metadata(self):
        self.write("direct/ya.make", """\
GO_TEST()
GO_XTEST_SRCS(answer_test.go)
TAG(ya:run_go_benchmark)
DATA(sbr://123456788)
END()
""")
        self.write("direct/canondata/result.json", '{"test": {"uri": "sbr://123456789/answer.txt", "checksum": "a1b2"}}')
        graph = self.graph("-t")
        binary = self.node(graph, "direct/direct")
        context = next(n for n in graph["graph"] if "$(B)/common_test.context" in n["outputs"])
        downloads = {output.split("/")[2]: n["uid"] for n in graph["graph"] for output in n["outputs"]
                     if output.startswith("$(B)/sandbox-storage/") and output.endswith("/resource")}
        for suite, resources in (
            ("direct", ["123456788", "123456789=canondata_storage/123456789"]),
            ("direct_bench", ["123456788"]),
        ):
            with self.subTest(suite=suite):
                node = self.node(graph, f"direct/test-results/{suite}/meta.json")
                args = node["cmds"][0]["cmd_args"]
                self.assertCountEqual([v for k, v in zip(args, args[1:]) if k == "--sandbox-resource"], resources)
                self.assertEqual(self.producer_deps(graph, node),
                                 {binary["uid"], context["uid"], *(downloads[r.split("=")[0]] for r in resources)})

    def test_benchmark_uses_the_test_binary_metadata_and_unsplit_runner(self):
        graph = self.graph("-tt", "--test-size=medium")
        project = "lib/gotest"
        binary = self.node(graph, project + "/gotest")
        context = next(n for n in graph["graph"] if "$(B)/common_test.context" in n["outputs"])
        for suite, chunk, size in (("gotest", "/chunk0", 2), ("gotest_bench", "", 1)):
            with self.subTest(suite=suite):
                relative = f"{project}/test-results/{suite}{chunk}"
                node = self.node(graph, relative + "/meta.json")
                self.assertEqual(node["outputs"], [
                    f"$(B)/{PROJECT}/{relative}/{output}"
                    for output in ("meta.json", "ytest.report.trace", "run_test.log", "testing_out_stuff.tar.zstd")
                ])
                self.assertEqual(self.producer_deps(graph, node), {binary["uid"], context["uid"]})
                self.assertEqual(node["env"]["TEST_NAME"], suite)
                self.assertEqual(len(node["cmds"]), 1)
                args = [a.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
                        for a in node["cmds"][0]["cmd_args"]]
                runner = args.index("run_go_test")
                wrapper, cmd = args[:runner - 1], args[runner:]
                self.assertEqual(wrapper[wrapper.index("--test-size") + 1], "medium")
                self.assertEqual(wrapper[wrapper.index("--test-type") + 1], "go_bench" if size == 1 else "go_test")
                self.assertEqual([v for k, v in zip(wrapper, wrapper[1:]) if k == "--tag"],
                                 ["child", "inherited", "ya:run_go_benchmark"])
                self.assertIn("E2E_BENCH=enabled", wrapper)
                self.assertIn("--supports-canonization", wrapper)
                self.assertEqual("--split-count" in wrapper, size == 2)
                work = f"$(B)/{PROJECT}/{relative}"
                expected = [
                    "run_go_test", "--binary", f"$(B)/{PROJECT}/{project}/gotest",
                    "--test-work-dir", work, "--tracefile", f"{work}/ytest.report.trace",
                    "--modulo", str(size), "--modulo-index", "0", "--partition-mode", "SEQUENTIAL",
                    "--output-dir", f"{work}/testing_out_stuff", "--project-path", f"{PROJECT}/{project}",
                    "--timeout", "600", "--verbose",
                ]
                if size == 1:
                    expected += ["--bench-run", "--benchmark-timeout", "7"]
                self.assertEqual(cmd, expected + (["--ya-end-command-file"] if "--ya-start-command-file" in wrapper else []))
