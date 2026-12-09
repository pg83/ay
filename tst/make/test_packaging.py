from tst.make.lib import MakeTest, PROJECT


class PackagingTest(MakeTest):
    def test_packaging_keeps_global_archives_of_native_peers(self):
        self.write("library/ya.make", "LIBRARY(objects)\nSRCS(GLOBAL answer.cpp)\nEND()\n")
        self.write("library/answer.cpp", "int answer() { return 42; }\n")
        for declaration in ("PACKAGE", "CI_GROUP"):
            with self.subTest(declaration=declaration):
                self.write("ya.make", f"{declaration}(bundle)\nPEERDIR({PROJECT}/library)\nEND()\n")
                graph = self.graph()
                packages = [node for node in graph["graph"] if any(path.startswith(f"$(B)/{PROJECT}/") and path.endswith((".final.pkg.fake", ".ci.pkg.fake")) for path in node["outputs"])]
                self.assertEqual(len(packages), 1)
                self.assertIn(f"$(B)/{PROJECT}/library/libobjects.global.a", packages[0]["inputs"])

    def test_java_program_packaging_keeps_its_runtime_classpath(self):
        self.write("program/ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/library)\nEND()\n")
        self.write("program/Main.java", "public class Main { public static void main(String[] args) {} }\n")
        self.write("library/ya.make", "JAVA_LIBRARY(library)\nJDK_VERSION(17)\nJAVA_SRCS(Value.java)\nEND()\n")
        self.write("library/Value.java", "public class Value {}\n")
        for declaration in ("PACKAGE", "CI_GROUP"):
            with self.subTest(declaration=declaration):
                self.write("ya.make", f"{declaration}(bundle)\nPEERDIR({PROJECT}/program)\nEND()\n")
                graph = self.graph()
                packages = [node for node in graph["graph"] if any(path.startswith(f"$(B)/{PROJECT}/") and path.endswith((".final.pkg.fake", ".ci.pkg.fake")) for path in node["outputs"])]
                self.assertEqual(len(packages), 1)
                for output in ("program/answer.jar", "program/answer.run.cp.jar", "library/library.jar"):
                    self.assertIn(f"$(B)/{PROJECT}/{output}", packages[0]["inputs"])

    def peers(self):
        self.write("app/ya.make", "PROGRAM(answer)\nSRCS(main.cpp)\nEND()\n")
        self.write("app/main.cpp", "int main() { return 0; }\n")
        self.write("files/ya.make", "UNION(data)\nFILES(value.txt)\nEND()\n")
        self.write("files/value.txt", "42\n")

    def test_package_peers(self):
        self.peers()
        self.write("ya.make", f"PACKAGE(answer)\nPEERDIR({PROJECT}/app {PROJECT}/files)\nEND()\n")
        graph = self.graph()
        self.node(graph, "app/answer")
        self.assertTrue(any(f"$(S)/{PROJECT}/files/value.txt" in node["inputs"] for node in graph["graph"]))

    def test_package_takes_module_includes_of_peers(self):
        self.write("ya.make", f"PACKAGE()\nPEERDIR({PROJECT}/plugin {PROJECT}/header {PROJECT}/dll)\nEND()\n")
        self.write("plugin/ya.make", "DLL(plugin)\nSRCS(plugin.cpp)\nLD_PLUGIN(plugin.py)\nEND()\n")
        self.write("plugin/plugin.cpp", 'extern "C" int plugin() { return 42; }\n')
        self.write("plugin/plugin.py", "def plugin():\n    pass\n")
        self.write("proto/ya.make", "PROTO_LIBRARY()\nSRCS(a.proto b.proto)\nEND()\n")
        self.write("proto/a.proto", 'syntax = "proto3"; package e2e; message A { int32 value = 1; }\n')
        self.write("proto/b.proto", 'syntax = "proto3"; package e2e; message B { int32 value = 1; }\n')
        self.write("header/ya.make", f"DLL(header)\nSRCS(header.cpp api.h)\nPEERDIR({PROJECT}/proto)\nEND()\n")
        self.write("header/header.cpp", 'extern "C" int header() { return 42; }\n')
        self.write("header/api.h", f"#pragma once\n#include <{PROJECT}/proto/a.pb.h>\n")
        self.write("lib/ya.make", f"LIBRARY()\nSRCS(lib.cpp api.h)\nPEERDIR({PROJECT}/proto)\nEND()\n")
        self.write("lib/lib.cpp", "int lib() { return 42; }\n")
        self.write("lib/api.h", f"#pragma once\n#include <{PROJECT}/proto/b.pb.h>\n")
        self.write("dll/ya.make", f"DLL(dll)\nSRCS(dll.cpp)\nPEERDIR({PROJECT}/lib)\nEND()\n")
        self.write("dll/dll.cpp", 'extern "C" int dll() { return 42; }\n')
        node = self.node(self.graph(), f"{PROJECT}.final.pkg.fake")
        self.assertIn(f"$(B)/{PROJECT}/plugin/plugin.py.pyplugin", node["inputs"])
        self.assertNotIn(f"$(B)/{PROJECT}/proto/b.pb.h", node["inputs"])

    def test_package_tar(self):
        self.peers()
        self.write("ya.make", f"PACKAGE(answer)\nPEERDIR({PROJECT}/app {PROJECT}/files)\nPACK(tar)\nEND()\n")
        graph = self.graph()
        self.assertTrue(any(path.endswith((".tar", ".tar.gz")) for node in graph["graph"] if node["uid"] in graph["result"] for path in node["outputs"]))

    def test_ci_group(self):
        self.peers()
        self.write("ya.make", f"CI_GROUP(answer)\nPEERDIR({PROJECT}/app)\nFILES(value.txt)\nEND()\n")
        self.write("value.txt", "42\n")
        graph = self.graph()
        self.node(graph, "app/answer")
        self.assertTrue(any(path.endswith(".ci.pkg.fake") for node in graph["graph"] if node["uid"] in graph["result"] for path in node["outputs"]))

    def test_sandbox_archive(self):
        self.write("ya.make", "PACKAGE(data)\nFROM_SANDBOX(123456 OUT_NOAUTO value.txt)\nEND()\n")
        graph = self.graph()
        self.assertTrue(any(f"$(B)/{PROJECT}/value.txt" in node["outputs"] for node in graph["graph"]))

    def test_sandbox_file_rename(self):
        self.write("ya.make", "PACKAGE(data)\nFROM_SANDBOX(FILE 123456 RENAME value.txt OUT_NOAUTO value.txt)\nEND()\n")
        self.assertTrue(any(f"$(B)/{PROJECT}/value.txt" in node["outputs"] for node in self.graph()["graph"]))

    def test_package_lists_each_copied_file_once_in_its_outputs(self):
        # The outputs of a node are the files it adds to the graph, one edge each
        # (TNodeAddCtx::AddOutput): a file of FILES or COPY_FILE of a PACKAGE is its output
        # and an input of its copy at once, and it is listed once.
        self.write("lib/ya.make", "LIBRARY()\nSRCS(a.cpp)\nEND()\n")
        self.write("lib/a.cpp", "int a() { return 1; }\n")
        self.write("conf.json", "{}\n")
        self.write("ya.make", f"PACKAGE()\nPEERDIR({PROJECT}/lib)\nFILES(conf.json)\nSET(YA_MAKE lib/ya.make)\nCOPY_FILE(${{YA_MAKE}} ${{YA_MAKE}})\nEND()\n")
        node = self.node(self.graph(), f"{PROJECT}.final.pkg.fake")
        self.assertEqual(len(node["outputs"]), len(set(node["outputs"])), node["outputs"])
        for copied in ("conf.json", "lib/ya.make"):
            self.assertIn(f"$(B)/{PROJECT}/{copied}", node["outputs"])
