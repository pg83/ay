from tst.make.lib import MakeTest, PROJECT


class SwigCompileEnvironmentTest(MakeTest):
    platforms = (
        "--target-platform=default-linux-x86_64",
        "--target-platform-build-type=relwithdebinfo",
        "--target-platform-flag=E2E_SWIG_ROLE=target",
        "--host-platform-flag=E2E_SWIG_ROLE=host",
    )

    def sources(self, module, body):
        self.write("ya.make", f"{module}(answer)\n{body}\nEND()\n")
        self.write("answer.swg", "%module answer\n%inline %{ int answer() { return 42; } %}\n")
        self.write("neighbor.cpp", "int neighbor() { return 0; }\n")

    def assert_compile_options(self, graph, options, object_suffix=".pic.o"):
        for stem in ("neighbor.cpp", "answer_wrap.swg.cpp"):
            with self.subTest(source=stem):
                args = self.node(graph, stem + object_suffix)["cmds"][-1]["cmd_args"]
                actual = [arg for arg in args if arg.startswith("-DE2E_SWIG_")]
                self.assertEqual(actual, options)

    def test_jni_wrapper_keeps_the_native_environment(self):
        self.sources("DLL_JAVA", """
JDK_VERSION(17)
ADD_DLLS_TO_JAR()
CFLAGS(-DE2E_SWIG_COMMON)
IF (E2E_SWIG_ROLE == "target")
    SET(SSE_CFLAGS -DE2E_SWIG_TARGET_ISA)
ELSE()
    SET(SSE_CFLAGS -DE2E_SWIG_HOST_ISA)
ENDIF()
SRCS(neighbor.cpp answer.swg)
SET(SSE4_CFLAGS -DE2E_SWIG_EXTRA_ISA)
CXXFLAGS(-DE2E_SWIG_CXX)
""")
        graph = self.graph(*self.platforms)
        self.assert_compile_options(graph, ["-DE2E_SWIG_COMMON", "-DE2E_SWIG_TARGET_ISA",
                                            "-DE2E_SWIG_EXTRA_ISA", "-DE2E_SWIG_CXX"])
        wrapper = self.node(graph, "answer_wrap.swg.cpp")
        compile_action = self.node(graph, "answer_wrap.swg.cpp.pic.o")
        self.assertIn(wrapper["uid"], compile_action["deps"])
        archive = self.node(graph, "answer.swg.jsrc")
        self.assertNotIn(archive["uid"], compile_action["deps"])
        self.assertIn(compile_action["uid"], self.node(graph, "libanswer.so")["deps"])

    def test_jni_wrapper_honors_no_sse4_after_sources(self):
        self.sources("DLL_JAVA", """
JDK_VERSION(17)
ADD_DLLS_TO_JAR()
SRCS(answer.swg neighbor.cpp)
SET(SSE4_CFLAGS -DE2E_SWIG_EXTRA_ISA)
SET(SSE_CFLAGS -DE2E_SWIG_BASE_ISA)
NO_SSE4()
""")
        self.assert_compile_options(self.graph(*self.platforms), ["-DE2E_SWIG_BASE_ISA"])

    def test_jni_wrapper_respects_configured_noauto(self):
        config = "build/conf/swig.conf"
        lines = (self.root / config).read_text().splitlines(keepends=True)
        wrapper_output = "${output;suf=_wrap.swg.cpp;noext:SRC}"
        command = next(i for i, line in enumerate(lines) if line.startswith("_SWIG_JNI_CPP_CMD="))
        self.assertIn(wrapper_output, lines[command])
        lines[command] = lines[command].replace(wrapper_output, "${noauto;output;suf=_wrap.swg.cpp;noext:SRC}")
        self.write_tree(config, "".join(lines))
        self.sources("DLL_JAVA", """
JDK_VERSION(17)
ADD_DLLS_TO_JAR()
SRCS(neighbor.cpp answer.swg)
""")
        graph = self.graph(*self.platforms)
        neighbor = self.node(graph, "neighbor.cpp.pic.o")
        self.assertIn(neighbor["uid"], self.node(graph, "libanswer.so")["deps"])
        self.node(graph, "answer.swg.jsrc")
        wrapper_object = f"$(B)/{PROJECT}/answer_wrap.swg.cpp.pic.o"
        self.assertFalse(any(wrapper_object in node["outputs"] for node in graph["graph"]),
                         f"noauto wrapper was compiled: {wrapper_object}")

    def test_native_wrappers_inherit_the_library_compile_options(self):
        for language in ("python", "perl"):
            with self.subTest(language=language):
                self.sources("LIBRARY", f"""
SET(SWIG_LANG {language})
SET(SSE_CFLAGS -DE2E_SWIG_BASE_ISA)
SET(SSE4_CFLAGS -DE2E_SWIG_EXTRA_ISA)
CFLAGS(-DE2E_SWIG_COMMON)
SRCS(answer.swg neighbor.cpp)
CXXFLAGS(-DE2E_SWIG_CXX)
""")
                self.assert_compile_options(self.graph(*self.platforms), [
                    "-DE2E_SWIG_COMMON", "-DE2E_SWIG_BASE_ISA", "-DE2E_SWIG_EXTRA_ISA", "-DE2E_SWIG_CXX",
                ], object_suffix=".o")

    def test_native_tool_wrapper_uses_host_options(self):
        self.write("ya.make", f"LIBRARY()\nRUN_PROGRAM({PROJECT}/tool OUT generated.cpp)\nEND()\n")
        self.write("tool/ya.make", """\
PROGRAM(writer)
IF (E2E_SWIG_ROLE == "host")
    SET(SSE_CFLAGS -DE2E_SWIG_HOST_ISA)
ELSE()
    SET(SSE_CFLAGS -DE2E_SWIG_TARGET_ISA)
ENDIF()
NO_SSE4()
SRCS(main.cpp tool.swg)
END()
""")
        self.write("tool/main.cpp", "int main() { return 0; }\n")
        self.write("tool/tool.swg", "%module tool\n")
        graph = self.graph(*self.platforms)
        tool = self.node(graph, "tool/writer")
        self.assertIn(tool["uid"], self.node(graph, "generated.cpp")["deps"])
        args = self.node(graph, "tool/tool_wrap.swg.cpp.pic.o")["cmds"][-1]["cmd_args"]
        self.assertEqual([arg for arg in args if arg.startswith("-DE2E_SWIG_")], ["-DE2E_SWIG_HOST_ISA"])
