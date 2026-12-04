from tst.make.lib import MakeTest, PROJECT


class ProjectBuildDependenciesTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "RECURSE(schema consumer)\n")
        self.proto_library("schema", f"""IF (GO_PROTO)
    PEERDIR({PROJECT}/peer)
ENDIF()
IF (PY3_PROTO)
    GLOBAL_SRCS(native.cpp)
ENDIF()
""")
        self.write("schema/native.cpp", "int native_answer() { return 42; }\n")
        self.proto_library("peer")
        self.write("consumer/ya.make", f"""PY3_PROGRAM(consumer)
PY_SRCS(MAIN main.py)
PEERDIR({PROJECT}/peer {PROJECT}/schema)
END()
""")
        self.write("consumer/main.py", "def main():\n    return 0\n")

    def proto_library(self, directory, body=""):
        self.write(f"{directory}/ya.make", f"""PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO JAVA_PROTO PY3_PROTO GO_PROTO DESC_PROTO)
{body}SRCS(answer.proto)
END()
""")
        self.write(f"{directory}/answer.proto", f'''syntax = "proto3";
package {directory};
option go_package = "a.yandex-team.ru/{PROJECT}/{directory}";
message Answer {{ int32 value = 1; }}
''')

    def test_static_resource_pack_dependencies_and_results(self):
        if "macro _PY3_RESFS_PACK(" not in (self.root / "build/ymake.core.conf").read_text():
            self.skipTest("the build configuration predates static Python resource packs")
        self.check_project_build_dependencies(static=True)

    def test_legacy_resource_archive_remains_a_project_module(self):
        self.check_project_build_dependencies(static=False)

    def check_project_build_dependencies(self, *, static):
        graph = self.graph("-t", "--cache-tests", "--add-modules-to-results",
                           "-DPY3_RESFS_STATIC=" + ("yes" if static else "no"),
                           env={"YA_STRIP_IDLE_BUILD_RESULTS": "0"})
        prefix = f"$(B)/{PROJECT}/"
        nodes = {
            node["outputs"][0].removeprefix(prefix): node
            for node in graph["graph"]
            if node["outputs"] and node["outputs"][0].startswith(prefix) and "/test-results/" not in node["outputs"][0]
        }
        paths = {node["uid"]: output for output, node in nodes.items()}
        schema = {
            f"schema/lib{PROJECT}-schema.a": ("lib", "cpp_proto"),
            f"schema/{PROJECT}-schema.jar": ("bundle", "java_proto"),
            f"schema/{PROJECT}-schema.self.protodesc": ("lib", "desc_proto"),
            f"schema/libpy3{PROJECT}-schema.global.a": ("lib", "py3_proto_global"),
            "schema/schema.a": ("lib", "go_proto"),
        }
        peer = {f"peer/lib{PROJECT}-peer.a": ("lib", "cpp_proto"), "peer/peer.a": ("lib", "go_proto")}
        consumer = {"consumer/consumer": ("bin", "py3_bin")}
        packs = {output for output in nodes if output.endswith(".pyres")}
        if static:
            self.assertCountEqual([output.split("/")[0] for output in packs], ["schema", "peer", "consumer"])
        else:
            self.assertFalse(packs)
            peer[f"peer/libpy3{PROJECT}-peer.global.a"] = ("lib", "py3_proto_global")
            consumer["consumer/libpy3consumer.global.a"] = ("lib", "py3_bin_lib_global")
        modules = schema | peer | consumer

        if self.backend == "ya":
            descriptors = {}
            for output, node in nodes.items():
                props = node.get("target_properties", {})
                if props.get("module_type"):
                    self.assertEqual(props["module_dir"], f"{PROJECT}/{output.split('/')[0]}")
                    descriptors[output] = (props["module_type"], props["module_tag"])
            self.assertEqual(descriptors, modules)

        for suite, expected in (("schema/test-results/govet/meta.json", schema),
                                ("consumer/test-results/import_test/meta.json", consumer)):
            with self.subTest(suite=suite):
                test = self.node(graph, suite)
                self.assertEqual({paths[uid] for uid in test["deps"] if uid in paths}, set(expected))

        with self.subTest(check="build results"):
            start_packs = {output for output in packs if not output.startswith("peer/")}
            self.assertEqual({paths[uid] for uid in graph["result"] if uid in paths}, modules.keys() | start_packs)

        with self.subTest(check="build dependencies"):
            self.assertIn(nodes["peer/peer.a"]["uid"], nodes["schema/schema.a"]["deps"])
            self.assertIn(nodes["schema/native.cpp.py3.o"]["uid"], nodes[f"schema/libpy3{PROJECT}-schema.global.a"]["deps"])
            python_link = nodes["consumer/consumer"]
            link_inputs = packs if static else {f"peer/libpy3{PROJECT}-peer.global.a", "consumer/libpy3consumer.global.a"}
            for output in link_inputs | {f"schema/libpy3{PROJECT}-schema.global.a"}:
                self.assertIn(nodes[output]["uid"], python_link["deps"], output)
            for directory in ("schema", "peer"):
                if static:
                    pack, = (nodes[output] for output in packs if output.startswith(directory + "/"))
                    self.assertIn(nodes[f"{directory}/answer__intpy3___pb2.py"]["uid"], pack["deps"])
