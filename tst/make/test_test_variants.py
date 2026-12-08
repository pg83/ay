import base64
import json

from tst.make.lib import MakeTest, PROJECT


class TestVariantsTest(MakeTest):
    def test_y_benchmark(self):
        self.write("ya.make", "RECURSE(benchmark)\n")
        self.write("benchmark/ya.make", "Y_BENCHMARK()\nSRCS(bench.cpp)\nEND()\n")
        self.write("benchmark/bench.cpp", '#include <library/cpp/testing/benchmark/bench.h>\nY_CPU_BENCHMARK(Answer, iface) { for (size_t i = 0; i < iface.Iterations(); ++i) { DoNotOptimizeAway(42); } }\n')
        graph = self.graph("--dist", "--target-platform=default-linux-x86_64", "--target-platform-build-type=relwithdebinfo", "--target-platform-tests", "--output-only-tests", "--add-modules-to-results", "-DAUTOCHECK=yes", "--target-platform-flag=AUTOCHECK=yes", "--test-size=small", "--test-size=medium")
        node = self.node(graph, "benchmark/test-results/benchmark/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertIn("--supports-canonization", args)
        self.assertNotIn("--test-related-path", args)
        self.assertIn(f"$(S)/{PROJECT}/benchmark", node["inputs"])

    def test_run_level_selects_suite_sizes(self):
        self.write("ya.make", "RECURSE(small medium large)\n")
        sizes = ("small", "medium", "large")
        for size in sizes:
            tag = "TAG(ya:fat)\n" if size == "large" else ""
            self.write(f"{size}/ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\nSIZE({size.upper()})\n{tag}END()\n")
            self.write(f"{size}/test_answer.py", "def test_answer():\n    assert 6 * 7 == 42\n")
        cases = (
            (("-t",), {"small"}),
            (("-tt",), {"small", "medium"}),
            (("-ttt",), {"small", "medium", "large"}),
            (("-A",), {"small", "medium", "large"}),
            (("--run-all-tests",), {"small", "medium", "large"}),
            (("-t", "--test-size=medium"), {"medium"}),
            (("-t", "--test-size=MEDIUM", "--test-size=large"), {"medium", "large"}),
        )
        for flags, expected in cases:
            with self.subTest(flags=flags):
                outputs = {output for node in self.graph(*flags)["graph"] for output in node["outputs"]}
                found = {size for size in sizes if f"$(B)/{PROJECT}/{size}/test-results/py3test/meta.json" in outputs}
                self.assertEqual(expected, found)

    def test_explicit_data_keeps_project_input(self):
        self.write("ya.make", "UNITTEST()\nSRCS(answer_ut.cpp)\nEXPLICIT_DATA()\nEND()\n")
        self.write("answer_ut.cpp", "#include <library/cpp/testing/unittest/registar.h>\nY_UNIT_TEST_SUITE(Answer) { Y_UNIT_TEST(Value) { UNIT_ASSERT_VALUES_EQUAL(6 * 7, 42); } }\n")
        node = self.node(self.graph("-t"), "test-results/unittest/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertNotIn("--test-related-path", args)
        self.assertEqual([f"$(S)/{PROJECT}"], node["inputs"])

    def test_zero_ram_disk_requirement_cancels_previous_value(self):
        self.write("test_answer.py", "def test_answer():\n    assert 6 * 7 == 42\n")
        for size in (0, 1):
            with self.subTest(size=size):
                self.write("ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\nREQUIREMENTS(ram_disk:4)\nREQUIREMENTS(ram_disk:{size})\nEND()\n")
                node = self.node(self.graph("-t"), "test-results/py3test/meta.json")
                args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
                self.assertEqual("--requires-ram-disk" in args, size > 0)

    def test_kvm_requirement_and_environment_tags(self):
        self.write("ya.make", "UNITTEST()\nSRCS(answer_ut.cpp)\nTAG(ya:copydataro)\nREQUIREMENTS(kvm)\nEND()\n")
        self.write("answer_ut.cpp", "#include <library/cpp/testing/unittest/registar.h>\nY_UNIT_TEST_SUITE(Answer) { Y_UNIT_TEST(Value) { UNIT_ASSERT_VALUES_EQUAL(6 * 7, 42); } }\n")
        node = self.node(self.graph("-t"), "test-results/unittest/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertIs(True, node["requirements"]["kvm"])
        self.assertEqual(4, node["requirements"]["ram"])
        self.assertEqual("4", args[args.index("--ram-limit-gb") + 1])
        self.assertEqual("copyro", args[args.index("--data-to-environment") + 1])
        self.assertNotIn("--no-clean-environment", args)

        self.write("test_answer.py", "def test_answer():\n    assert 6 * 7 == 42\n")
        self.write("ya.make", "PY3TEST()\nTEST_SRCS(test_answer.py)\nSIZE(MEDIUM)\nTAG(ya:dirty)\nREQUIREMENTS(cpu:4 ram:16)\nREQUIREMENTS(kvm)\nEND()\n")
        node = self.node(self.graph("-tt"), "test-results/py3test/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertIs(True, node["requirements"]["kvm"])
        self.assertEqual(16, node["requirements"]["ram"])
        self.assertIn("--no-clean-environment", args)
        self.assertNotIn("--data-to-environment", args)

    def test_fuzzer_dictionary(self):
        self.write("ya.make", f"FUZZ()\nSRCS(fuzz.cpp)\nFUZZ_DICTS({PROJECT}/words.dict)\nEND()\n")
        self.write("fuzz.cpp", '#include <stddef.h>\n#include <stdint.h>\nextern "C" int LLVMFuzzerTestOneInput(const uint8_t*, size_t) { return 0; }\n')
        self.write("words.dict", 'answer="42"\n')
        graph = self.graph("-t")
        commands = json.dumps([node.get("cmds", []) for node in graph["graph"]])
        self.assertIn(f"/{PROJECT}/words.dict", commands)

    def test_exectest_dependencies(self):
        self.write("ya.make", f"EXECTEST()\nDEPENDS({PROJECT}/tool {PROJECT}/java)\nRUN(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/tool/answer)\nDATA(arcadia/{PROJECT}/data.txt)\nENV(E2E=42)\nTEST_CWD({PROJECT})\nSIZE(SMALL)\nEND()\n")
        self.write("data.txt", "42\n")
        self.write("tool/ya.make", "PY3_PROGRAM(answer)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("tool/main.py", "print(42)\n")
        self.write("java/ya.make", "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\nEND()\n")
        self.write("java/Answer.java", "package e2e; public class Answer {}\n")
        self.write("proto/ya.make", "PROTO_LIBRARY()\nSRCS(answer.proto)\nEND()\n")
        self.write("proto/answer.proto", 'syntax = "proto3"; package e2e; message Answer { int32 value = 1; }\n')
        graph = self.graph("-t", "--cache-tests", "--tests-retries=2")
        self.node(graph, "tool/answer")
        self.node(graph, "java/answer.jar")
        self.assertTrue(any("run_exectest" in json.dumps(node.get("cmds", [])) for node in graph["graph"]))

    def test_style_json_and_yaml(self):
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nSTYLE_JSON(DIRS data)\nSTYLE_YAML(DIRS data)\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.write("data/answer.json", '{"answer": 42}\n')
        self.write("data/answer.yaml", "answer: 42\n")
        graph = self.graph("-t")
        commands = json.dumps([node.get("cmds", []) for node in graph["graph"]])
        self.assertIn("clang_format_json", commands)
        self.assertIn("yamlfmt", commands)

    def test_google_test(self):
        self.write("ya.make", "GTEST()\nSRCS(test.cpp)\nEND()\n")
        self.write("test.cpp", '#include <library/cpp/testing/gtest/gtest.h>\nTEST(Example, Answer) { EXPECT_EQ(42, 6 * 7); }\n')
        graph = self.graph("-t", "--test-size=small", "--test-traceback=long")
        self.assertTrue(any("gtest" in json.dumps(node.get("cmds", [])) for node in graph["graph"]))

    def test_fuzzer(self):
        self.write("ya.make", "FUZZ()\nSRCS(fuzz.cpp)\nFUZZ_OPTS(-max_len=16)\nEND()\n")
        self.write("fuzz.cpp", '#include <stddef.h>\n#include <stdint.h>\nextern "C" int LLVMFuzzerTestOneInput(const uint8_t*, size_t) { return 0; }\n')
        self.graph("-t")

    def test_benchmark(self):
        self.write("ya.make", "G_BENCHMARK()\nSRCS(bench.cpp)\nBENCHMARK_OPTS(--benchmark_min_time=0.01s)\nEND()\n")
        self.write("bench.cpp", '#include <benchmark/benchmark.h>\nstatic void Answer(benchmark::State& s) { for (auto _: s) { benchmark::DoNotOptimize(42); } }\nBENCHMARK(Answer);\n')
        self.graph("-t")

    def test_python_canonical_data(self):
        self.write("ya.make", "PY3TEST()\nTEST_SRCS(test_answer.py)\nEND()\n")
        self.write("test_answer.py", "def test_answer():\n    return 42\n")
        self.write("canondata/result.json", json.dumps({"test_answer.test_answer": {"uri": "file://answer.txt", "checksum": "a1b2"}}))
        self.write("canondata/answer.txt", "42\n")
        self.graph("-t")

    def test_exectest_peerdir_resource_globals(self):
        self.write("ya.make", f"EXECTEST()\nRUN(cat ${{ARCADIA_ROOT}}/{PROJECT}/data.txt)\nDATA(arcadia/{PROJECT}/data.txt)\nPEERDIR({PROJECT}/lib)\nEND()\n")
        self.write("data.txt", "42\n")
        self.write("lib/ya.make", "LIBRARY()\nSRCS(answer.cpp)\nIF (MODULE_LANG == CPP)\n    STYLE_CPP()\nENDIF()\nEND()\n")
        self.write("lib/answer.cpp", "int answer() { return 42; }\n")
        graph = self.graph("-t")
        self.assertEqual([], [out for node in graph["graph"] for out in node["outputs"] if f"/{PROJECT}/lib/" in out])
        node = self.node(graph, "test-results/exectest/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        resources = [args[i + 1].split("::")[0] for i, arg in enumerate(args) if arg == "--global-resource"]
        self.assertIn("CLANG_RESOURCE_GLOBAL", resources)
        self.assertIn("CLANG_FORMAT_RESOURCE_GLOBAL", resources)
        self.assertIn("YMAKE_PYTHON3_RESOURCE_GLOBAL", resources)

    def test_exectest_has_no_module_language(self):
        self.write("ya.make", f"EXECTEST()\nRUN(cat ${{ARCADIA_ROOT}}/{PROJECT}/data.txt)\nDATA(arcadia/{PROJECT}/data.txt)\nIF (MODULE_LANG == CPP)\n    STYLE_CPP()\nENDIF()\nEND()\n")
        self.write("data.txt", "42\n")
        node = self.node(self.graph("-t"), "test-results/exectest/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        resources = [args[i + 1].split("::")[0] for i, arg in enumerate(args) if arg == "--global-resource"]
        self.assertEqual(["YMAKE_PYTHON3_RESOURCE_GLOBAL"], resources)

    def test_exectest_keeps_runtime_variables(self):
        self.write("ya.make", f"EXECTEST()\nINCLUDE(${{ARCADIA_ROOT}}/{PROJECT}/run.inc)\nENV(E2E_DIRECT=${{ARCADIA_ROOT}}/{PROJECT}/data.txt)\nENV(E2E_CUR=${{CURDIR}}/x E2E_SRC=${{TEST_SOURCE_ROOT}}/z E2E_PY=${{PYTHON_BIN}} E2E_U=${{E2E_UNDEFINED}}/u)\nEND()\n")
        self.write("run.inc", f"ENV(E2E_INCLUDED=${{ARCADIA_ROOT}}/{PROJECT}/data.txt)\nRUN(\n    cat\n    ${{ARCADIA_ROOT}}/{PROJECT}/data.txt\n    ${{E2E_UNDEFINED}}\n    ${{BINDIR}}/b ${{TEST_WORK_ROOT}}/w $E2E_UNBRACED\n)\n")
        self.write("data.txt", "42\n")
        node = self.node(self.graph("-t"), "test-results/exectest/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        for name in ("E2E_INCLUDED", "E2E_DIRECT"):
            self.assertIn(f"{name}=${{ARCADIA_ROOT}}/{PROJECT}/data.txt", args)
        self.assertIn("E2E_CUR=${CURDIR}/x E2E_SRC=${TEST_SOURCE_ROOT}/z E2E_PY=${PYTHON_BIN} E2E_U=/u", args)
        commands = [base64.b64decode(arg.split("commands=", 1)[1]).decode() for arg in args if "commands=" in arg]
        self.assertEqual(commands, [f"\ncat ${{ARCADIA_ROOT}}/{PROJECT}/data.txt ${{BINDIR}}/b ${{TEST_WORK_ROOT}}/w $E2E_UNBRACED"])
