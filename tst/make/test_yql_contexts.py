import base64

from tst.make.lib import MakeTest, PROJECT


class YqlContextsTest(MakeTest):
    def test_dynamic_library_links_with_own_global_cflags(self):
        self.write("ya.make", "RECURSE(udf dll)\n")
        self.write("udf/ya.make", "YQL_UDF_CONTRIB(answer_udf)\nSRCS(answer.cpp)\nCFLAGS(-DE2E_OWN)\nIF (OS_LINUX)\n    CFLAGS(GLOBAL -DE2E_GLOBAL)\nENDIF()\nEND()\n")
        self.write("udf/answer.cpp", 'extern "C" int answer() { return 42; }\n')
        self.write("dll/ya.make", "DLL(answer)\nSRCS(answer.cpp)\nCFLAGS(-DE2E_OWN GLOBAL -DE2E_GLOBAL)\nEND()\n")
        self.write("dll/answer.cpp", 'extern "C" int answer() { return 42; }\n')
        graph = self.graph()
        for output in ("udf/libanswer_udf.so", "dll/libanswer.so"):
            with self.subTest(output=output):
                node = self.node(graph, output)
                args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
                self.assertLess(args.index("-DE2E_OWN"), args.index("-DE2E_GLOBAL"))

    def test_static_udf_has_no_link_unit_peers(self):
        # YQL_UDF_STATIC is a library: the link-unit PEERDIRs of
        # COMMON_LINK_SETTINGS come from the program, after the UDF closure.
        self.write("ya.make", f"PY3_PROGRAM(answer)\nPY_SRCS(MAIN main.py)\nPEERDIR({PROJECT}/py)\nNO_COW()\nEND()\n")
        self.write("main.py", "print(42)\n")
        self.write("py/ya.make", f"PY23_LIBRARY()\nPEERDIR({PROJECT}/udf)\nEND()\n")
        self.write("udf/ya.make", f"YQL_UDF(answer_udf)\nYQL_ABI_VERSION(2 9 0)\nSRCS(answer.cpp)\nPEERDIR({PROJECT}/dep)\nEND()\n")
        self.write("udf/answer.cpp", "int answer() { return 42; }\n")
        self.write("dep/ya.make", "LIBRARY()\nSRCS(dep.cpp)\nEND()\n")
        self.write("dep/dep.cpp", "int dep() { return 42; }\n")
        args = [arg for cmd in self.node(self.graph(), "answer")["cmds"] for arg in cmd["cmd_args"]]
        self.assertLess(args.index(f"{PROJECT}/dep/lib{PROJECT}-dep.a"), args.index("build/cow/off/libbuild-cow-off.a"))

    def test_python_udf_main_module_resource_name(self):
        self.write("ya.make", "YQL_PYTHON_UDF(answer)\nREGISTER_YQL_PYTHON_UDF()\nPY_SRCS(__main__.py)\nEND()\n")
        self.write("__main__.py", "def answer(): return 42\n")
        graph = self.graph()
        resources = [node for node in graph["graph"] if f"$(S)/{PROJECT}/__main__.py" in node["inputs"] and any("objcopy_" in path for path in node["outputs"])]
        self.assertEqual(len(resources), 1)
        args = [arg for command in resources[0]["cmds"] for arg in command["cmd_args"]]
        self.assertIn(base64.b64encode(b"/py_modules/__main__").decode(), args)

    def test_conditional_shared_udf_uses_pic_for_its_sources_and_peers(self):
        self.write("ya.make", f"IF (OS_LINUX)\nYQL_UDF(answer)\nSRCS(answer.cpp)\nPEERDIR({PROJECT}/peer)\nEND()\nELSE()\nLIBRARY()\nEND()\nENDIF()\n")
        self.write("answer.cpp", 'extern "C" int answer() { return 42; }\n')
        self.write("peer/ya.make", "LIBRARY()\nSRCS(peer.cpp)\nEND()\n")
        self.write("peer/peer.cpp", "int peer() { return 42; }\n")
        graph = self.graph()
        self.node(graph, "answer.cpp.pic.o")
        self.node(graph, "peer/peer.cpp.pic.o")
        self.assertIn(f"$(B)/{PROJECT}/answer.cpp.pic.o", self.node(graph, "libanswer.so")["inputs"])

    def test_bundle_selects_shared_udf(self):
        self.write("ya.make", f"LIBRARY()\nBUNDLE({PROJECT}/udf NAME bundled)\nRESOURCE(bundled /bundled)\nEND()\n")
        self.write("udf/ya.make", "YQL_UDF(answer)\nSRCS(answer.cpp)\nEND()\n")
        self.write("udf/answer.cpp", 'extern "C" int answer() { return 42; }\n')
        graph = self.graph()
        producer = self.node(graph, "udf/libanswer.so")
        bundle = self.node(graph, "bundled")
        self.assertIn(f"$(B)/{PROJECT}/udf/libanswer.so", bundle["inputs"])
        self.assertIn(producer["uid"], bundle["deps"])

    def test_bundle_accepts_dll_output(self):
        self.write("ya.make", f"LIBRARY()\nBUNDLE({PROJECT}/dll NAME bundled)\nRESOURCE(bundled /bundled)\nEND()\n")
        self.write("dll/ya.make", "DLL(answer)\nSRCS(answer.cpp)\nEND()\n")
        self.write("dll/answer.cpp", 'extern "C" int answer() { return 42; }\n')
        graph = self.graph()
        producer = self.node(graph, "dll/libanswer.so")
        bundle = self.node(graph, "bundled")
        self.assertIn(f"$(B)/{PROJECT}/dll/libanswer.so", bundle["inputs"])
        self.assertIn(producer["uid"], bundle["deps"])
