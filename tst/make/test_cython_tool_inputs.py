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
    def configure_tool(self, declaration, manifest="wrapper/manifest.h"):
        conf = (self.root / CORE_CONF).read_text()
        original_tool = '${tool:"contrib/tools/cython/bin"}'
        if original_tool not in conf:
            self.skipTest("the build configuration uses the Cython script")
        self.write_tree(CORE_CONF, conf.replace(original_tool, '${tool:"' + TOOL_DIR + '"}'))
        self.write("wrapper/ya.make", f"""{declaration}
INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/{manifest})
END()
""")
        if manifest == "wrapper/manifest.h":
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

    def tool_header_graph(self, native_sources=""):
        manifest = "provider/internal/manifest.h"
        self.configure_tool(f"""PROGRAM(wrapper)
NO_UTIL()
PEERDIR({PROJECT}/provider)
SRCS(main.cpp)""", manifest)
        self.write("wrapper/main.cpp", "int main() { return 0; }\n")
        self.write("provider/ya.make", f"""LIBRARY(provider)
NO_UTIL()
IF (E2E_TARGET_HEADERS)
    ADDINCL({PROJECT}/provider/target)
ELSE()
    ADDINCL({PROJECT}/provider/host)
ENDIF()
SRCS(main.cpp)
END()
""")
        include_manifest = f"#include <{PROJECT}/{manifest}>\n"
        self.write("provider/main.cpp", include_manifest)
        self.write(manifest, '#include "context_leaf.h"\n')
        for directory in ("provider/target", "provider/host", "consumer/include"):
            self.write(f"{directory}/context_leaf.h", "#pragma once\n")
        self.write("ya.make", "RECURSE(consumer)\n")
        self.write("consumer/ya.make", f"""PY3_LIBRARY(consumer)
ADDINCL({PROJECT}/consumer/include)
PY_SRCS(answer.pyx)
{native_sources}
END()
""")
        self.write("consumer/answer.pyx", "def answer(): return 42\n")
        self.write("consumer/use.cpp", include_manifest)

        graph = self.graph(*PLATFORMS, "--target-platform-flag=E2E_TARGET_HEADERS=yes")
        generated = self.node(graph, "consumer/answer.pyx.cpp")
        compiled = self.node(graph, "consumer/answer.pyx.cpp.o")
        self.assertIn(TOOL, generated["inputs"])
        self.assertIn(generated["uid"], compiled["deps"])
        self.assertIn(f"$(S)/{PROJECT}/{manifest}", compiled["inputs"])
        self.assertNotIn(f"$(S)/{PROJECT}/{manifest}", generated["inputs"])
        self.assert_context_header(self.node(graph, "provider/main.cpp.pic.o"), "provider/host")
        return graph, compiled

    def assert_context_header(self, node, directory):
        headers = [path for path in node["inputs"] if path.endswith("/context_leaf.h")]
        self.assertEqual(headers, [f"$(S)/{PROJECT}/{directory}/context_leaf.h"])

    def test_induced_header_uses_target_tool_peer_includes(self):
        _, compiled = self.tool_header_graph()
        self.assert_context_header(compiled, "provider/target")

    def test_induced_header_keeps_the_native_sources_established_includes(self):
        graph, compiled = self.tool_header_graph("SRCS(use.cpp)")
        self.assert_context_header(self.node(graph, "consumer/use.cpp.o"), "consumer/include")
        self.assert_context_header(compiled, "consumer/include")

    def test_configured_target_tool_name_uses_the_host_executable(self):
        self.configure_tool("""IF (E2E_TARGET_TOOL_NAME)
    PROGRAM(target_wrapper)
ELSE()
    PROGRAM(wrapper)
ENDIF()
NO_UTIL()
SRCS(main.cpp)""")
        self.write("wrapper/main.cpp", "int main() { return 0; }\n")
        self.write("ya.make", "PY3_LIBRARY(consumer)\nPY_SRCS(answer.pyx)\nEND()\n")
        self.write("answer.pyx", "def answer(): return 42\n")

        graph = self.graph(*PLATFORMS, "--target-platform-flag=E2E_TARGET_TOOL_NAME=yes")
        generated = self.node(graph, "answer.pyx.cpp")
        executable = f"$(B)/{TOOL_DIR}/target_wrapper"
        self.assertIn(executable, generated["inputs"])
        self.assertEqual(generated["cmds"][0]["cmd_args"][0].replace("$(BUILD_ROOT)", "$(B)"), executable)
        nodes = {node["uid"]: node for node in graph["graph"]}
        move, = (nodes[uid] for uid in generated["deps"])
        self.assertEqual(move["outputs"], [executable])
        self.assertEqual(move["inputs"], [TOOL])
        self.assertEqual(move["cmds"][0]["cmd_args"][0], "/bin/mv")
        host, = (nodes[uid] for uid in move["deps"])
        self.assertIn(TOOL, host["outputs"])
        self.assert_induced_headers(graph, "answer.pyx.cpp", generated)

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
