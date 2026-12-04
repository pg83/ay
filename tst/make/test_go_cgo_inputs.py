from tst.make.lib import MakeTest, PROJECT


class GoCgoInputsTest(MakeTest):
    def test_module_cflags_reach_each_cgo_compile_in_order(self):
        self.write("ya.make", """GO_LIBRARY(answer)
CFLAGS(-DFIRST -DREPEATED)
CGO_CFLAGS(-DSECOND -DREPEATED)
SET(LAST_FLAG -DTHIRD)
CFLAGS(${LAST_FLAG})
SET_APPEND(CGO2_CFLAGS_VALUE -DGENERATED_ONLY)
CGO_SRCS(bridge.go)
SRCS(helper.c)
END()
""")
        self.write("bridge.go", 'package answer\nimport "C"\n')
        self.write("helper.c", "int helper(void) { return 1; }\n")
        graph = self.graph("--target-platform=default-linux-x86_64")
        flags = ["-DFIRST", "-DREPEATED", "-DSECOND", "-DREPEATED", "-DTHIRD"]
        generated_only = "-DGENERATED_ONLY"
        tracked = set(flags) | {generated_only}

        for output, expected in (
            ("bridge.cgo1.go", flags),
            ("_cgo_main.c.o", flags),
            ("bridge.cgo2.c.o", flags + flags + [generated_only]),
            ("helper.c.o", flags + flags),
            ("_cgo_export.c.o", flags),
            ("answer.a", []),
        ):
            with self.subTest(output=output):
                node = self.node(graph, output)
                actual = [[arg for arg in cmd["cmd_args"] if arg in tracked] for cmd in node["cmds"]]
                self.assertEqual(actual, [expected] + [[] for _ in actual[1:]])

    def test_module_cflags_stay_out_of_a_pure_go_compile(self):
        self.write("ya.make", "GO_LIBRARY(answer)\nCFLAGS(-DNATIVE)\nCGO_CFLAGS(-DCGO)\nSRCS(answer.go)\nEND()\n")
        self.write("answer.go", "package answer\n")
        graph = self.graph()
        archive = self.node(graph, "answer.a")
        for command in archive["cmds"]:
            self.assertTrue({"-DNATIVE", "-DCGO"}.isdisjoint(command["cmd_args"]))
        self.assertFalse(any(f"$(B)/{PROJECT}/_cgo_main.c" in node["outputs"] for node in graph["graph"]))

    def test_archive_includes_headers_from_a_regular_go_source(self):
        self.write("ya.make", f"""GO_LIBRARY(answer)
ADDINCL({PROJECT}/include)
SRCS(doc.go)
CGO_SRCS(bridge.go)
END()
""")
        self.write("doc.go", """/*
Example C code:

    #include <api.h>
*/
package answer

func Answer() {}

/*
    #include <later.h>
*/
func Other() {}
""")
        self.write("include/api.h", '#include "detail.h"\n')
        self.write("include/detail.h", "int documented(void);\n")
        self.write("include/later.h", "int later(void);\n")
        self.write("bridge.go", 'package answer\nimport "C"\n')
        graph = self.graph("--target-platform=default-linux-x86_64")
        archive = self.node(graph, "answer.a")
        source = f"$(S)/{PROJECT}/"
        headers = {source + "include/api.h", source + "include/detail.h"}
        self.assertIn(source + "doc.go", archive["inputs"])
        self.assertEqual(headers - set(archive["inputs"]), set())
        self.assertNotIn(source + "include/later.h", archive["inputs"])
        for output in ("bridge.cgo1.go", "bridge.cgo2.c.o", "_cgo_main.c.o", "_cgo_export.c.o"):
            with self.subTest(output=output):
                producer = self.node(graph, output)
                self.assertIn(producer["uid"], archive["deps"])
                self.assertTrue(headers.isdisjoint(producer["inputs"]))
