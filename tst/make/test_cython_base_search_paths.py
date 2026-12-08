from tst.make.lib import MakeTest, PROJECT


class CythonBaseSearchPathsTest(MakeTest):
    def test_noncanonical_include_requires_an_explicit_cython_directory(self):
        self.write("ya.make", "PY3_LIBRARY()\nPY_SRCS(answer.pyx)\nEND()\n")
        self.write("answer.pyx", 'include "__ay_base_e2e__/./value.pxi"\ndef answer(): return VALUE\n')
        self.write_tree("contrib/libs/linux-headers/__ay_base_e2e__/value.pxi", "DEF VALUE = 42\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("value.pxi", result.stderr)

    def test_own_and_propagated_directories_are_separate_lists(self):
        shared = f"{PROJECT}/shared"
        self.write("ya.make", f"""PY3_LIBRARY()
PEERDIR({PROJECT}/dep)
ADDINCL(FOR cython {shared} FOR cython {PROJECT}/own)
PY_SRCS(answer.pyx)
END()
""")
        self.write("answer.pyx", "def answer(): return 42\n")
        self.write("dep/ya.make", f"PY3_LIBRARY()\nADDINCL(GLOBAL FOR cython {shared} GLOBAL FOR cython {PROJECT}/exported)\nEND()\n")
        for directory in ("shared", "own", "exported"):
            self.write(f"{directory}/value.pxd", "cdef int value\n")

        generated = self.node(self.graph("--target-platform=default-linux-x86_64"), "answer.pyx.cpp")
        prefix = f"-I$(S)/{PROJECT}/"
        includes = [
            arg.replace("$(SOURCE_ROOT)", "$(S)").removeprefix(prefix)
            for command in generated["cmds"] for arg in command["cmd_args"]
            if arg.replace("$(SOURCE_ROOT)", "$(S)").startswith(prefix)
        ]
        self.assertEqual(includes, ["shared", "own", "shared", "exported"])
