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

    def test_declared_directories_and_excludes_from_variables(self):
        # DECLARE_IN_DIRS passes its DIRS and EXCLUDES to _DECL_IN_DIR_GLOB as they are
        # substituted, and an exclude of a call with SRCDIR matches below any directory.
        for name in ("api/fields.md", "api/README.md", "skills/one/SKILL.md", "skills/one/run.kt",
                     "instructions/read.md", "instructions/write.md", "other/skip.md"):
            self.write(f"res/contracts/{name}", "text\n")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')
        self.write("ya.make", """LIBRARY()
SET(ROOTS api skills instructions)
SET(READ contracts/instructions/read.md)
DECLARE_IN_DIRS(DATA * SRCDIR res/contracts RECURSIVE DIRS ${ROOTS} EXCLUDES **/README.md **/*.kt ${READ})
RUN_PYTHON3(generate.py IN ${DATA_FILES} STDOUT generated.cpp)
END()
""")
        node = self.node(self.graph(), "generated.cpp")
        root = f"$(S)/{self.project_name}/res/contracts/"
        declared = sorted(path.removeprefix(root) for path in node["inputs"] if path.startswith(root))
        self.assertEqual(declared, ["api/fields.md", "instructions/write.md", "skills/one/SKILL.md"])

    def test_escaped_declared_files_expand_to_their_full_names(self):
        # The variable of a late glob holds the matched files themselves
        # (TModuleBuilder::LateGlobStatement): an escaped reference in the arguments of a
        # command expands to their names from the source root, SRCDIR or not.
        self.write("data/a.sql", "SELECT 1;\n")
        self.write("data/sub/b.sql", "SELECT 2;\n")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')
        self.write("ya.make", "LIBRARY()\nDECLARE_IN_DIRS(DATA *.sql RECURSIVE DIRS data)\n"
                   "RUN_PYTHON3(generate.py --files \\${DATA_FILES} IN ${DATA_FILES} STDOUT generated.cpp)\nEND()\n")
        node = self.node(self.graph(), "generated.cpp")
        args = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]
        files = [arg.replace("$(SOURCE_ROOT)", "$(S)") for arg in args[args.index("--files") + 1:]]
        root = f"$(S)/{self.project_name}/data"
        self.assertEqual(sorted(files), [f"{root}/a.sql", f"{root}/sub/b.sql"])

    def test_declared_files_follow_their_names_in_each_directory(self):
        # Each directory is a glob node of its own, and ymake orders the files of a glob node
        # by their names (TYMake::SortAllEdges): the variable lists the directories in their
        # order and the files of each by name, nested ones among them.
        names = ["zdir/z.sql", "zdir/b/x.sql", "zdir/a.sql", "adir/m.sql", "adir/c/w.sql", "adir/B.sql"]
        for name in names:
            self.write(name, "SELECT 1;\n")
        self.write("generate.py", 'print("int answer() { return 42; }")\n')
        self.write("ya.make", "LIBRARY()\nDECLARE_IN_DIRS(DATA *.sql RECURSIVE DIRS zdir adir)\n"
                   "RUN_PYTHON3(generate.py --files \\${DATA_FILES} IN ${DATA_FILES} STDOUT generated.cpp)\nEND()\n")
        node = self.node(self.graph(), "generated.cpp")
        args = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]
        prefix = f"/{self.project_name}/"
        expected = ["zdir/a.sql", "zdir/b/x.sql", "zdir/z.sql", "adir/B.sql", "adir/c/w.sql", "adir/m.sql"]
        self.assertEqual([arg.split(prefix, 1)[1] for arg in args[args.index("--files") + 1:]], expected)
        self.assertEqual([path.split(prefix, 1)[1] for path in node["inputs"] if "dir/" in path], expected)

    def test_java_library_command_takes_declared_files(self):
        # DECLARE_IN_DIRS fills its variable in any module: a command of a Java library takes
        # the declared files as inputs and, through an escaped reference, as arguments.
        self.write("res/api/a.md", "a\n")
        self.write("res/api/b.md", "b\n")
        self.write("generate.py", "open('out.txt', 'w').write('42')\n")
        self.write("ya.make", "JAVA_LIBRARY()\nDECLARE_IN_DIRS(DOCS * SRCDIR res RECURSIVE DIRS api)\n"
                   "RUN_PYTHON3(generate.py --files \\${DOCS_FILES} IN ${DOCS_FILES} OUT generated/out.gentar)\n"
                   "JAVA_SRCS(SRCDIR ${BINDIR}/generated **/*)\nEND()\n")
        node = self.node(self.graph(), "generated/out.gentar")
        root = f"$(S)/{self.project_name}/res/api"
        self.assertEqual(sorted(path for path in node["inputs"] if path.startswith(root)), [f"{root}/a.md", f"{root}/b.md"])
        args = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]
        files = [arg.replace("$(SOURCE_ROOT)", "$(S)") for arg in args[args.index("--files") + 1:]]
        self.assertEqual(sorted(files), [f"{root}/a.md", f"{root}/b.md"])
