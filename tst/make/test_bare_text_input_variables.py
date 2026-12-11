from tst.make.lib import MakeTest


class BareTextInputVariablesTest(MakeTest):
    def test_appending_an_unbraced_variable_keeps_declared_files_opaque(self):
        self.write("ya.make", "LIBRARY()\nDECLARE_IN_DIRS(DATA *.h DIRS data)\nSET(INPUTS)\nSET_APPEND(INPUTS $DATA_FILES)\nRUN_PYTHON3(generate.py IN $INPUTS STDOUT generated.cpp)\nEND()\n")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')
        self.write("data/value.h", '#include "../unparsed.h"\n')
        self.write("unparsed.h", "#define UNPARSED 1\n")
        node = self.node(self.graph(), "generated.cpp")
        self.assertIn(f"$(S)/{self.project_name}/data/value.h", node["inputs"])
        self.assertNotIn(f"$(S)/{self.project_name}/unparsed.h", node["inputs"])

    def test_declared_file_names_keep_their_spaces(self):
        # Each match of the late glob of DECLARE_IN_DIRS is an element of its own, so a
        # space, a quote or a parenthesis in a file name does not split the file.
        self.write("data/plain.sql", "SELECT 1;\n")
        self.write("data/sub/with space.sql", "SELECT 2;\n")
        self.write("data/sub/it's (copy).sql", "SELECT 3;\n")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')
        root = f"$(S)/{self.project_name}"
        for via, inputs in (("direct", "${DATA_FILES}"), ("appended", "${INPUTS}")):
            with self.subTest(via=via):
                self.write("ya.make", f"""LIBRARY()
DECLARE_IN_DIRS(DATA *.sql RECURSIVE SRCDIR ${{ARCADIA_ROOT}}/{self.project_name}/data DIRS .)
SET(INPUTS)
SET_APPEND(INPUTS ${{ARCADIA_ROOT}}/{self.project_name}/generate.py ${{ARCADIA_ROOT}}/{self.project_name}/ya.make ${{DATA_FILES}})
RUN_PYTHON3(generate.py IN {inputs} STDOUT generated.cpp)
END()
""")
                node = self.node(self.graph(), "generated.cpp")
                self.assertIn(f"{root}/data/plain.sql", node["inputs"])
                self.assertIn(f"{root}/generate.py", node["inputs"])
                self.assertEqual([path for path in node["inputs"] if "space" in path], [f"{root}/data/sub/with space.sql"])
                self.assertEqual([path for path in node["inputs"] if "copy" in path], [f"{root}/data/sub/it's (copy).sql"])
