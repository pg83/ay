import re

from tst.make.lib import MakeTest, PROJECT, plain_stderr


class CodegenCollisionsTest(MakeTest):
    def test_two_generators_cannot_publish_the_same_output(self):
        self.write("ya.make", "LIBRARY()\nRUN_PYTHON3(first.py OUT answer.cpp)\nRUN_PYTHON3(second.py OUT answer.cpp)\nEND()\n")
        for name in ("first", "second"):
            self.write(name + ".py", 'from pathlib import Path\nPath("answer.cpp").write_text("int answer() { return 42; }\\n")\n')
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("answer.cpp", result.stderr)

    def test_conflicting_output_rejects_the_whole_action(self):
        self.write("ya.make", """\
LIBRARY()
COPY_FILE(template.cpp.in accepted.cpp AUTO)
RUN_PYTHON3(generate.py OUT rejected.cpp accepted.cpp)
END()
""")
        self.write("template.cpp.in", "int answer() { return 42; }\n")
        self.write("generate.py", "raise AssertionError('the conflicting action must be skipped')\n")
        result = self.make("-k")
        message = f"$B/{PROJECT}/accepted.cpp was already added in this project. Skip command: "
        # ymake names the command by its id (SkipId of the command reference).
        self.assertRegex(plain_stderr(result), re.escape(message) + r"\d+")
        graph = self.read_graph(result)
        source = self.node(graph, "accepted.cpp")
        compiled = self.node(graph, "accepted.cpp.o")
        self.assertIn(source["uid"], compiled["deps"])
        self.assertIn(f"$(S)/{PROJECT}/template.cpp.in", source["inputs"])
        self.assertFalse(any(f"$(B)/{PROJECT}/rejected.cpp" in node["outputs"] for node in graph["graph"]))

    def test_unselected_output_does_not_conflict_with_another_action(self):
        config = "build/ymake.core.conf"
        prefix, run_python = (self.root / config).read_text().split("macro RUN_PYTHON3(", 1)
        operand = "${hide;output:OUT}"
        self.assertIn(operand, run_python)
        self.write_tree(config, prefix + "macro RUN_PYTHON3(" + run_python.replace(
            operand, "$IF(${parse_bool:DECLARE_OPTIONAL_OUTPUT} THEN " + operand + ")", 1,
        ))
        self.write("ya.make", """\
LIBRARY()
SET(DECLARE_OPTIONAL_OUTPUT no)
COPY_FILE(template.cpp.in claimed.cpp AUTO)
RUN_PYTHON3(generate.py OUT claimed.cpp STDOUT generated.cpp)
END()
""")
        self.write("template.cpp.in", "int answer() { return 42; }\n")
        self.write("generate.py", "print('int generated() { return 42; }')\n")
        graph = self.graph()
        for output in ("claimed.cpp", "generated.cpp"):
            with self.subTest(output=output):
                generated = self.node(graph, output)
                self.assertEqual(generated["outputs"], [f"$(B)/{PROJECT}/{output}"])
                compiled = self.node(graph, output + ".o")
                self.assertIn(generated["uid"], compiled["deps"])

    def test_run_program_only_submits_selected_outputs(self):
        config = "build/ymake.core.conf"
        prefix, run_program = (self.root / config).read_text().split("macro RUN_PROGRAM(", 1)
        operand = "${hide;output:OUT}"
        self.assertIn(operand, run_program)
        self.write_tree(config, prefix + "macro RUN_PROGRAM(" + run_program.replace(
            operand, "$IF(${parse_bool:DECLARE_OPTIONAL_OUTPUT} THEN " + operand + ")", 1,
        ))
        self.write("ya.make", f"""\
LIBRARY()
SET(DECLARE_OPTIONAL_OUTPUT no)
COPY_FILE(template.cpp.in claimed.cpp AUTO)
RUN_PROGRAM({PROJECT}/tool OUT claimed.cpp STDOUT generated.cpp)
END()
""")
        self.write("template.cpp.in", "int answer() { return 42; }\n")
        self.write("tool/ya.make", "PROGRAM()\nSRCS(main.cpp)\nEND()\n")
        self.write("tool/main.cpp", "int main() { return 0; }\n")
        graph = self.graph()
        copied = self.node(graph, "claimed.cpp")
        self.assertIn(f"$(S)/{PROJECT}/template.cpp.in", copied["inputs"])
        generated = self.node(graph, "generated.cpp")
        tool = self.node(graph, "tool/tool")
        self.assertEqual(generated["outputs"], [f"$(B)/{PROJECT}/generated.cpp"])
        self.assertIn(tool["uid"], generated["deps"])
        self.assertIn(generated["uid"], self.node(graph, "generated.cpp.o")["deps"])

    def test_unused_peer_generator_does_not_conflict_with_a_shared_header(self):
        self.write("ya.make", f"PROGRAM(answer)\nADDINCL(${{ARCADIA_BUILD_ROOT}}/{PROJECT})\nSRCS(main.cpp)\nPEERDIR({PROJECT}/first {PROJECT}/second)\nEND()\n")
        self.write("main.cpp", '#include "shared.h"\nint main() { return VALUE; }\n')
        for name in ("first", "second"):
            self.write(f"{name}/ya.make", f"LIBRARY()\nCOPY_FILE(template.h ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/shared.h)\nSRCS(value.cpp)\nEND()\n")
            self.write(f"{name}/template.h", "#define VALUE 42\n")
            self.write(f"{name}/value.cpp", f"int {name}() {{ return 42; }}\n")
        graph = self.graph()
        generated = self.node(graph, "shared.h")
        compiled = self.node(graph, "main.cpp.o")
        self.assertIn(f"$(B)/{PROJECT}/shared.h", compiled["inputs"])
        self.assertIn(generated["uid"], compiled["deps"])
        for name in ("first", "second"):
            self.node(graph, f"{name}/value.cpp.o")
