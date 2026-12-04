from tst.make.lib import MakeTest, PROJECT


CORE_CONF = "build/ymake.core.conf"
TOOL_DIR = f"{PROJECT}/wrapper"
TOOL = f"$(B)/{TOOL_DIR}/wrapper"
PLATFORMS = (
    "--target-platform=default-linux-x86_64",
    "--target-platform-build-type=relwithdebinfo",
    "--build=release",
)


class CythonToolInputsTest(MakeTest):
    def configure_tool(self, declaration):
        conf = (self.root / CORE_CONF).read_text()
        original_tool = '${tool:"contrib/tools/cython/bin"}'
        if original_tool not in conf:
            self.skipTest("the build configuration uses the Cython script")
        self.write_tree(CORE_CONF, conf.replace(original_tool, '${tool:"' + TOOL_DIR + '"}'))
        self.write("wrapper/ya.make", f"""{declaration}
INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{TOOL_DIR}/manifest.h)
END()
""")
        self.write("wrapper/manifest.h", '#include "leaf.h"\n')
        self.write("wrapper/leaf.h", "#pragma once\n")

    def assert_induced_headers(self, graph, output, generated):
        compiled = self.node(graph, output + ".o")
        self.assertIn(generated["uid"], compiled["deps"])
        for header in ("manifest.h", "leaf.h"):
            self.assertIn(f"$(S)/{TOOL_DIR}/{header}", compiled["inputs"])

    def test_python_tool_link_object_is_independent_of_target_planning_order(self):
        self.configure_tool("""PY3_PROGRAM(wrapper)
NO_UTIL()
NO_CHECK_IMPORTS()
NO_IMPORT_TRACING()
NO_PYTHON_COVERAGE()
PY_SRCS(TOP_LEVEL main.py)
PY_MAIN(main)""")
        self.write("wrapper/main.py", "print('wrapper')\n")
        self.write("consumer/ya.make", "PY3_LIBRARY(consumer)\nPY_SRCS(answer.pyx)\nEND()\n")
        self.write("consumer/answer.pyx", "def answer(): return 42\n")

        for projects in ("consumer wrapper", "wrapper consumer"):
            with self.subTest(projects=projects):
                self.write("ya.make", f"RECURSE({projects})\n")
                graph = self.graph(*PLATFORMS)
                output = "consumer/answer.pyx.cpp"
                generated = self.node(graph, output)
                self.assertCountEqual(generated["inputs"], [TOOL, f"$(S)/{PROJECT}/consumer/answer.pyx"])
                nodes = {node["uid"]: node for node in graph["graph"]}
                tool, = (nodes[uid] for uid in generated["deps"])
                self.assertIn(TOOL, tool["outputs"])
                resource, = (
                    path for path in tool["inputs"]
                    if path.startswith(f"$(B)/{TOOL_DIR}/objcopy_") and path.endswith(".o")
                )
                self.assertIn(resource, {path for uid in tool["deps"] for path in nodes[uid]["outputs"]})
                self.assert_induced_headers(graph, output, generated)

    def test_native_tool_keeps_its_generated_cython_source_and_induced_headers(self):
        self.configure_tool("""PROGRAM(wrapper)
NO_UTIL()
SRCS(main.cpp GLOBAL support.cpp)""")
        self.write("wrapper/main.cpp", "int main() { return 0; }\n")
        self.write("wrapper/support.cpp", "int support() { return 1; }\n")
        self.write("ya.make", f"""LIBRARY()
NO_UTIL()
SET(PYTHON3 yes)
PYTHON3_ADDINCL()
RUN_PROGRAM({TOOL_DIR} OUT_NOAUTO answer.pyx)
SRC(answer.pyx)
END()
""")

        graph = self.graph(*PLATFORMS)
        source = self.node(graph, "answer.pyx")
        output = "answer.pyx.cpp"
        generated = self.node(graph, output)
        self.assertCountEqual(generated["inputs"], [TOOL, f"$(B)/{PROJECT}/answer.pyx"])
        self.assertIn(source["uid"], generated["deps"])
        nodes = {node["uid"]: node for node in graph["graph"]}
        tool, = (nodes[uid] for uid in generated["deps"] if uid != source["uid"])
        self.assertIn(TOOL, tool["outputs"])
        self.assertIn(tool["uid"], source["deps"])
        host_object = self.node(graph, "wrapper/support.cpp.pic.o")
        self.assertIn(host_object["uid"], tool["deps"])
        self.assert_induced_headers(graph, output, generated)

    def test_legacy_script_keeps_static_inputs(self):
        conf = (self.root / CORE_CONF).read_text()
        if "_USE_RESOURCE_CYTHON=yes" in conf:
            self.write_tree(CORE_CONF, conf.replace("_USE_RESOURCE_CYTHON=yes", "_USE_RESOURCE_CYTHON=no", 1))
        elif "RUN_CYTHON_SCRIPT=$YMAKE_PYTHON3" not in conf:
            self.skipTest("the build configuration has no legacy Cython script")

        self.write("ya.make", "PY3_LIBRARY()\nPY_SRCS(answer.pyx)\nEND()\n")
        self.write("answer.pyx", "def answer(): return 42\n")
        graph = self.graph(*PLATFORMS)
        generated = self.node(graph, "answer.pyx.cpp")
        for input_path in (
            f"$(S)/{PROJECT}/answer.pyx",
            "$(S)/contrib/tools/cython/cython.py",
            "$(S)/contrib/tools/cython/Cython/Utility/ModuleSetupCode.c",
        ):
            self.assertIn(input_path, generated["inputs"])
        self.assertNotIn("$(B)/contrib/tools/cython/bin/cython", generated["inputs"])
        compiled = self.node(graph, "answer.pyx.cpp.o")
        self.assertIn(generated["uid"], compiled["deps"])
        self.assertIn("$(S)/contrib/tools/cython/generated_cpp_headers.h", compiled["inputs"])
