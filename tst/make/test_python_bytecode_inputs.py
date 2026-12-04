from tst.make.lib import MakeTest, PROJECT


class PythonBytecodeInputsTest(MakeTest):
    def assert_grouped_consumers(self, graph, python, native, native_object, headers):
        build_root = f"$(B)/{PROJECT}/"
        source_root = f"$(S)/{PROJECT}/"
        generated = self.node(graph, native)
        self.assertEqual(set(generated["outputs"]), {build_root + native, build_root + python})

        native_compile = self.node(graph, native_object)
        native_inputs = {path for path in native_compile["inputs"] if f"/{PROJECT}/" in path}
        self.assertEqual(native_inputs, {build_root + native} | {source_root + header for header in headers})
        self.assertIn(generated["uid"], native_compile["deps"])

        bytecode = [
            node for node in graph["graph"]
            if any(path.startswith(build_root + python + ".") and path.endswith(".yapyc3") for path in node["outputs"])
        ]
        self.assertEqual(len(bytecode), 1)
        compiled = bytecode[0]
        self.assertIn(generated["uid"], compiled["deps"])
        tools = {
            arg.replace("$(BUILD_ROOT)", "$(B)") for arg in compiled["cmds"][0]["cmd_args"]
            if arg.startswith(("$(B)/tools/py3cc/", "$(BUILD_ROOT)/tools/py3cc/"))
        }
        self.assertEqual(len(tools), 2)
        inputs = set(compiled["inputs"])
        expected = tools | {build_root + python, build_root + native}
        self.assertEqual(expected - inputs, set())
        extra = sorted(inputs - expected)
        self.assertEqual(len(extra), 0, f"Extra bytecode inputs include {extra[:8]}")

    def check_swig_outputs(self, mode, native):
        self.write("ya.make", f"""PY3_LIBRARY()
ADDINCL({PROJECT}/include)
PY_SRCS(TOP_LEVEL {mode} binding/answer.swg)
END()
""")
        self.write("binding/answer.swg", '%module answer\n%include "fragment.swg"\n%{\n#include "native.h"\n%}\n')
        self.write("binding/fragment.swg", "%{\n#include <other.h>\n%}\n")
        self.write("include/native.h", '#include "leaf.h"\nint answer(void);\n')
        self.write("include/leaf.h", "int leaf(void);\n")
        self.write("include/other.h", "int other(void);\n")

        graph = self.graph("-DPY3_RESFS_STATIC=no")
        generated = self.node(graph, native)
        self.assertEqual(
            {path for path in generated["inputs"] if path.startswith(f"$(S)/{PROJECT}/")},
            {f"$(S)/{PROJECT}/binding/{name}.swg" for name in ("answer", "fragment")},
        )
        self.assert_grouped_consumers(
            graph, "binding/answer.py", native, f"_/{native}.o",
            ("include/native.h", "include/leaf.h", "include/other.h"),
        )

    def test_swig_c_bytecode_uses_the_generated_sibling_as_a_direct_input(self):
        self.check_swig_outputs("SWIG_C", "binding/answer.swg.c")

    def test_swig_cpp_bytecode_uses_the_generated_sibling_as_a_direct_input(self):
        self.check_swig_outputs("SWIG_CPP", "binding/answer.swg.cpp")

    def test_grouped_action_keeps_typed_headers_on_the_native_consumer(self):
        self.write("ya.make", f"""PY3_LIBRARY()
ADDINCL({PROJECT}/include)
PREPARE_INDUCED_DEPS(NATIVE_HEADERS h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/include/native.h)
RUN_PYTHON3(generate.py OUT native.cpp OUT_NOAUTO bridge.py INDUCED_DEPS $NATIVE_HEADERS)
PY_SRCS(TOP_LEVEL ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/bridge.py)
END()
""")
        self.write("generate.py", "")
        self.write("include/native.h", '#include "leaf.h"\nint answer(void);\n')
        self.write("include/leaf.h", "int leaf(void);\n")

        graph = self.graph("-DPY3_RESFS_STATIC=no")
        self.assert_grouped_consumers(graph, "bridge.py", "native.cpp", "native.cpp.o", ("include/native.h", "include/leaf.h"))
