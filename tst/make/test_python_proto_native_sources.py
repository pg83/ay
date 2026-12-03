from tst.make.lib import MakeTest, PROJECT


class PythonProtoNativeSourcesTest(MakeTest):
    def test_proto_variants_inherit_their_source_configuration(self):
        self.write("native.cpp", "int native_answer() { return 42; }\n")
        self.write("ignored.py", "ANSWER = 42\n")
        for tag, version, output in (
            ("PY3_PROTO", "py3", "native.cpp.py3.o"),
            ("CPP_PROTO", "unset", "native.cpp.o"),
        ):
            with self.subTest(tag=tag):
                python_sources = "PY_SRCS(ignored.py)\n" if tag == "CPP_PROTO" else ""
                self.write("ya.make", f"""PROTO_LIBRARY()
ONLY_TAGS({tag})
{python_sources}CFLAGS(-DE2E_PYTHON_VERSION=${{_PYTHON_VER}})
GLOBAL_SRCS(native.cpp)
END()
""")
                graph = self.graph()
                compiled = self.node(graph, output)
                args = [arg for command in compiled["cmds"] for arg in command["cmd_args"]]
                self.assertIn(f"-DE2E_PYTHON_VERSION={version}", args)
                self.assertFalse(any(f"$(S)/{PROJECT}/ignored.py" in node["inputs"] for node in graph["graph"]))

    def test_python_proto_variants_keep_native_global_sources(self):
        self.write("ya.make", "PROTO_LIBRARY()\nONLY_TAGS(PY3_PROTO)\nGLOBAL_SRCS(native.cpp)\nSRCS(answer.proto)\nEND()\n")
        self.write("native.cpp", "int native_answer() { return 42; }\n")
        self.write("answer.proto", 'syntax = "proto2";\nmessage Answer {}\n')
        graph = self.graph()
        compiled = [node for node in graph["graph"] if f"$(S)/{PROJECT}/native.cpp" in node["inputs"] and any(path.endswith(".o") for path in node["outputs"])]
        self.assertEqual(len(compiled), 1)
        objects = set(compiled[0]["outputs"])
        archives = [node for node in graph["graph"] if any(path.endswith(".global.a") and f"/{PROJECT}/" in path for path in node["outputs"])]
        self.assertTrue(any(objects.intersection(node["inputs"]) and compiled[0]["uid"] in node["deps"] for node in archives))
