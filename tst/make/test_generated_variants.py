from tst.make.lib import MakeTest, PROJECT


class GeneratedVariantsTest(MakeTest):
    def test_enum_serialization_normalizes_parent_segments(self):
        self.write("ya.make", "LIBRARY()\nGENERATE_ENUM_SERIALIZATION(nested/../answer.h)\nEND()\n")
        self.write("nested/.keep", "")
        self.write("answer.h", "#pragma once\nenum class Answer { Value = 42 };\n")
        graph = self.graph()
        generated = self.node(graph, "answer.h_serialized.cpp")
        self.assertIn(f"$(S)/{PROJECT}/answer.h", generated["inputs"])
        self.assertIn(generated["uid"], self.node(graph, "answer.h_serialized.cpp.o")["deps"])

    def test_declare_recursive_inputs(self):
        self.write("ya.make", "LIBRARY()\nDECLARE_IN_DIRS(DATA *.txt RECURSIVE DIRS data)\nRUN_PYTHON3(generate.py IN ${DATA_FILES} STDOUT generated.cpp)\nEND()\n")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')
        self.write("data/one.txt", "1\n")
        self.write("data/nested/two.txt", "2\n")
        graph = self.graph()
        inputs = self.node(graph, "generated.cpp")["inputs"]
        self.assertIn(f"$(S)/{PROJECT}/data/one.txt", inputs)
        self.assertIn(f"$(S)/{PROJECT}/data/nested/two.txt", inputs)

    def test_run_program_output(self):
        self.write("ya.make", f"LIBRARY()\nRUN_PROGRAM({PROJECT}/generator IN value.txt STDOUT generated.cpp ENV E2E=42)\nEND()\n")
        self.write("value.txt", "42\n")
        self.write("generator/ya.make", "PY3_PROGRAM(generator)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("generator/main.py", 'print("int answer() { return 42; }")\n')
        graph = self.graph()
        self.node(graph, "generated.cpp")
        self.node(graph, "generated.cpp.o")

    def test_run_program_input_dot_segment(self):
        self.write("ya.make", f"LIBRARY()\nSET(DATA ${{ARCADIA_ROOT}}/{PROJECT}/data)\nSET_APPEND(FILES ${{DATA}}/./nested/value.txt)\n"
                   f"RUN_PROGRAM({PROJECT}/generator \"${{FILES}}\" IN ${{FILES}} STDOUT generated.cpp)\nEND()\n")
        self.write("data/nested/value.txt", "42\n")
        self.write("generator/ya.make", "PY3_PROGRAM(generator)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("generator/main.py", 'print("int answer() { return 42; }")\n')
        node = self.node(self.graph(), "generated.cpp")
        self.assertEqual([path for path in node["inputs"] if f"/{PROJECT}/data/" in path], [f"$(S)/{PROJECT}/data/nested/value.txt"])
        args = [arg.replace("$(SOURCE_ROOT)", "$(S)") for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertIn(f"$(S)/{PROJECT}/data/./nested/value.txt", args)

    def test_enum_serialization(self):
        self.write("ya.make", "LIBRARY()\nGENERATE_ENUM_SERIALIZATION_WITH_HEADER(value.h)\nEND()\n")
        self.write("value.h", "#pragma once\nenum class Value { Answer = 42, Other = 17 };\n")
        graph = self.graph()
        self.assertTrue(any(f"$(S)/{PROJECT}/value.h" in node["inputs"] and any(path.endswith(".cpp") for path in node["outputs"]) for node in graph["graph"]))

    def test_ragel5(self):
        self.write("ya.make", "LIBRARY()\nSRCS(machine.rl5)\nEND()\n")
        self.write("machine.rl5", '%%{ machine scanner; main := any*; }%%\n%% write data;\n')
        self.node(self.graph(), "machine.rl5.cpp")

    def test_yql_library(self):
        self.write("ya.make", "YQL_LIBRARY(answer)\nSRCS(answer.cpp)\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        graph = self.graph()
        self.assertTrue(any("abi" in path and path.endswith(".a") for node in graph["graph"] if node["uid"] in graph["result"] for path in node["outputs"]))

    def test_yql_native_objects_keep_their_variant_commands(self):
        self.write("ya.make", f"""\
PROGRAM(consumer)
YQL_CURRENT_ABI_VERSION()
SRCS(main.cpp)
PEERDIR({PROJECT}/variant)
END()
RECURSE(variant)
""")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.write("variant/ya.make", f"""\
YQL_LIBRARY(answer)
SRCS(handwritten.cpp)
COPY(WITH_CONTEXT AUTO FROM {PROJECT}/original copied.cpp)
GENERATE_ENUM_SERIALIZATION(choice.h)
END()
""")
        self.write("variant/handwritten.cpp", "int handwritten() { return 1; }\n")
        self.write("original/copied.cpp", "int copied() { return 2; }\n")
        self.write("variant/choice.h", "enum class Choice { First };\n")

        graph = self.graph()
        prefix = f"$(B)/{PROJECT}/variant/"
        generated = {
            "copied.cpp": self.node(graph, "variant/copied.cpp"),
            "choice.h_serialized.cpp": self.node(graph, "variant/choice.h_serialized.cpp"),
        }
        self.assertIn(f"$(S)/{PROJECT}/original/copied.cpp", generated["copied.cpp"]["inputs"])
        self.assertIn(f"$(S)/{PROJECT}/variant/choice.h", generated["choice.h_serialized.cpp"]["inputs"])

        sources = ("handwritten.cpp", *generated)
        variants = ("stable", "current")
        objects = {
            output for node in graph["graph"] if node["kv"]["p"] == "CC"
            for output in node["outputs"] if output.startswith(prefix)
        }
        self.assertEqual(objects, {f"{prefix}{src}.abi_{abi}.o" for src in sources for abi in variants})

        consumer = self.node(graph, "consumer")
        abi_flags = {f"-DUSE_{abi.upper()}_UDF_ABI_VERSION" for abi in variants}
        for abi in variants:
            archive = self.node(graph, f"variant/yql-abi-{abi}-answer.a")
            self.assertEqual(archive["uid"] in consumer["deps"], abi == "current")
            for src in sources:
                with self.subTest(abi=abi, source=src):
                    obj = self.node(graph, f"variant/{src}.abi_{abi}.o")
                    self.assertIn(obj["uid"], archive["deps"])
                    if src in generated:
                        self.assertIn(prefix + src, obj["inputs"])
                        self.assertIn(generated[src]["uid"], obj["deps"])
                    else:
                        self.assertIn(f"$(S)/{PROJECT}/variant/{src}", obj["inputs"])
                    flags = [arg for cmd in obj["cmds"] for arg in cmd["cmd_args"] if arg in abi_flags]
                    self.assertEqual(flags, [f"-DUSE_{abi.upper()}_UDF_ABI_VERSION"])
