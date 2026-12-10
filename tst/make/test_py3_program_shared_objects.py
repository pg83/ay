from tst.make.lib import MakeTest

LINUX = "--target-platform=default-linux-x86_64"


def args(node):
    return [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)") for cmd in node["cmds"] for arg in cmd["cmd_args"]]


class Py3ProgramSharedObjectsTest(MakeTest):
    """PY3_PROGRAM (build/conf/python.conf) is the multimodule PY3_BIN + PY3_BIN_LIB, and both
    compile the SRCS of the makefile. An output two submodules add is one node of the graph
    (TModule::AddEntry puts it into the shared entries of the makefile), assembled by the
    submodule declared later, PY3_BIN_LIB; the program links that object."""

    def test_program_links_the_one_object_of_its_sources(self):
        self.write("ya.make", "PY3_PROGRAM(prog)\nPY_SRCS(MAIN main.py)\nSRCS(bench.cpp)\nPY_REGISTER(prog_bench)\nEND()\n")
        self.write("main.py", "print(1)\n")
        self.write("bench.cpp", "int bench() { return 1; }\n")
        graph = self.graph(LINUX)
        objects = [n for n in graph["graph"] if any(o.endswith("/bench.cpp.o") for o in n["outputs"])]
        self.assertEqual(len(objects), 1, [args(n) for n in objects])
        program = self.node(graph, "prog")
        self.assertIn(objects[0]["uid"], program["deps"])

    def test_registration_object_precedes_the_main_resource(self):
        # The object of PY_REGISTER comes before the object of the PY_MAIN resource of
        # PY_SRCS in the link of the program.
        self.write("ya.make", "PY3_PROGRAM(prog)\nPY_SRCS(MAIN main.py)\nSRCS(bench.cpp)\nPY_REGISTER(prog_bench)\nEND()\n")
        self.write("main.py", "print(1)\n")
        self.write("bench.cpp", "int bench() { return 1; }\n")
        program = self.node(self.graph(LINUX), "prog")
        linked = [a.rsplit("/", 1)[-1] for a in args(program) if a.endswith(".o")]
        registered = linked.index("prog_bench.reg3.cpp.o")
        resources = [i for i, name in enumerate(linked) if name.startswith("objcopy_")]
        self.assertTrue(resources)
        self.assertLess(registered, min(resources), linked)


