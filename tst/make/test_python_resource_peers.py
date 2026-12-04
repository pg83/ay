from tst.make.lib import MakeTest, PROJECT


RESOURCE_INCLUDE = "-I$(S)/contrib/restricted/abseil-cpp"


def command_args(node):
    return [
        arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
        for command in node["cmds"]
        for arg in command["cmd_args"]
    ]


class PythonResourcePeersTest(MakeTest):
    def python_graph(self, *flags):
        return self.graph("--target-platform=default-linux-x86_64", *flags)

    def has_static_packs(self):
        return "macro _PY3_RESFS_PACK(" in (self.root / "build/ymake.core.conf").read_text()

    def require_static_packs(self):
        if not self.has_static_packs():
            self.skipTest("the build configuration predates static Python resource packs")

    def write_extension(self, resources=""):
        self.write("ya.make", f"""PY23_LIBRARY()
NO_PYTHON_INCLUDES()
SRCS(extension.cpp)
PY_REGISTER(example.extension)
PY_SRCS(TOP_LEVEL module.py)
{resources}
END()
""")
        self.write("extension.cpp", "#include <Python.h>\n")
        self.write("module.py", "VALUE = 42\n")

    def extension_includes(self, graph):
        for name in ("extension.cpp", "example.extension.reg3.cpp"):
            node = self.node(graph, f"{name}.py3.o")
            yield name, [arg for arg in command_args(node) if arg.startswith("-I")]

    def test_packed_sources_do_not_add_resource_headers_to_native_python_variants(self):
        self.require_static_packs()
        self.write_extension()
        graph = self.python_graph()
        for name, includes in self.extension_includes(graph):
            with self.subTest(source=name):
                self.assertIn("-I$(S)/contrib/libs/python/Include", includes)
                self.assertNotIn(RESOURCE_INCLUDE, includes)

    def test_generated_peer_includes_follow_explicit_search_paths(self):
        self.require_static_packs()
        self.write("ya.make", f"""PY3_LIBRARY()
NO_PYTHON_INCLUDES()
PEERDIR({PROJECT}/packed {PROJECT}/generated library/cpp/resource)
ADDINCL({PROJECT}/include)
SRCS(extension.c)
END()
""")
        self.write("extension.c", """const unsigned char choice[] = {
#include <choice.inc>
};
const unsigned char payload[] = {
#include <payload.inc>
};
""")
        self.write("include/choice.inc", "42\n")
        self.write("packed/ya.make", "PY3_LIBRARY()\nNO_PYTHON_INCLUDES()\nPY_SRCS(TOP_LEVEL module.py)\nEND()\n")
        self.write("packed/module.py", "VALUE = 42\n")
        self.write("generated/ya.make", "LIBRARY()\nARCHIVE(NAME choice.inc input.txt)\nARCHIVE(NAME payload.inc input.txt)\nEND()\n")
        self.write("generated/input.txt", "content\n")

        graph = self.python_graph()
        compiled = self.node(graph, "extension.c.o")
        includes = command_args(compiled)
        self.assertLess(includes.index(f"-I$(S)/{PROJECT}/include"), includes.index(f"-I$(B)/{PROJECT}/generated"))
        self.assertLess(includes.index(f"-I$(B)/{PROJECT}/generated"), includes.index(RESOURCE_INCLUDE))
        self.assertIn(f"$(S)/{PROJECT}/include/choice.inc", compiled["inputs"])
        self.assertNotIn(f"$(B)/{PROJECT}/generated/choice.inc", compiled["inputs"])
        self.assertIn(f"$(B)/{PROJECT}/generated/payload.inc", compiled["inputs"])
        self.assertIn(self.node(graph, "generated/payload.inc")["uid"], compiled["deps"])

    def test_python_program_links_symbols_before_runtime_resource_peers(self):
        self.require_static_packs()
        self.write("ya.make", "PY3_PROGRAM(answer)\nPY_SRCS(MAIN main.py)\nEND()\n")
        self.write("main.py", "def main():\n    return 0\n")

        linked = self.node(self.python_graph(), "answer")
        args = command_args(linked)
        paths = {arg: index for index, arg in enumerate(args) if arg.endswith(".a")}
        first_resource_archive = "contrib/restricted/abseil-cpp/libcontrib-restricted-abseil-cpp.a"
        for archive in (
            "library/python/symbols/module/libpy3python-symbols-module.a",
            "library/python/symbols/registry/libpython-symbols-registry.a",
            "contrib/libs/uuid/libcontrib-libs-uuid.a",
        ):
            with self.subTest(archive=archive):
                self.assertLess(paths[archive], paths[first_resource_archive])
        self.assertLess(
            paths["library/python/symbols/module/libpy3python-symbols-module.global.a"],
            paths["library/cpp/blockcodecs/codecs/zstd/libblockcodecs-codecs-zstd.global.a"],
        )

    def test_legacy_registration_and_explicit_resources_keep_the_resource_peer(self):
        self.write_extension()
        flags = ("-DPY3_RESFS_STATIC=no",) if self.has_static_packs() else ()
        graph = self.python_graph(*flags)
        for name, includes in self.extension_includes(graph):
            with self.subTest(source=name, mode="legacy"):
                self.assertIn(RESOURCE_INCLUDE, includes)

        self.write_extension("RESOURCE_FILES(payload.txt)")
        self.write("payload.txt", "content\n")
        graph = self.python_graph()
        for name, includes in self.extension_includes(graph):
            with self.subTest(source=name, mode="explicit"):
                self.assertIn(RESOURCE_INCLUDE, includes)
