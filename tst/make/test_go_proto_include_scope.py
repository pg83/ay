from tst.make.lib import MakeTest, PROJECT


class GoProtoIncludeScopeTest(MakeTest):
    def setUp(self):
        super().setUp()
        for directory in ("shared", "first", "transitive", "second", "private", "native"):
            self.write(f"includes/{directory}/.keep", "")
        self.go_library("transitive", f"ADDINCL(GLOBAL FOR proto {PROJECT}/includes/transitive)")
        self.go_library("first", f"""\
PEERDIR({PROJECT}/transitive)
ADDINCL(GLOBAL FOR proto {PROJECT}/includes/first GLOBAL FOR proto {PROJECT}/includes/shared)
ADDINCL(FOR proto {PROJECT}/includes/private)
""")
        self.go_library("second", f"ADDINCL(GLOBAL FOR proto {PROJECT}/includes/second)")
        self.go_library("bridge", "", "schema")
        self.write("native/ya.make", f"LIBRARY()\nPEERDIR({PROJECT}/schema)\nSRCS(native.cpp)\nEND()\n")
        self.write("native/native.cpp", "int native() { return 0; }\n")
        self.write("native_scope/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
ADDINCL(GLOBAL FOR proto {PROJECT}/includes/native)
SRCS(native.proto)
END()
""")
        self.write("native_scope/native.proto", 'syntax = "proto3";\nmessage Native {}\n')
        self.write("schema/ya.make", f"""\
PROTO_LIBRARY()
IF (GO_PROTO)
    PEERDIR({PROJECT}/first {PROJECT}/second)
    ADDINCL(GLOBAL FOR proto {PROJECT}/includes/shared)
ELSE()
    PEERDIR({PROJECT}/native_scope)
ENDIF()
SET_APPEND(PROTO_FILES answer.proto)
SRCS(${{PROTO_FILES}})
GO_GRPC_GATEWAY_V2_OPENAPI_SRCS(NO_JSON_NAMES_FOR_FIELDS answer.proto)
END()
""")
        self.write("schema/answer.proto", f"""\
syntax = "proto3";
package scope;
option go_package = "a.yandex-team.ru/{PROJECT}/schema";
message Answer {{}}
""")

    def go_library(self, directory, declarations, *imports):
        self.write(f"{directory}/ya.make", f"GO_LIBRARY()\n{declarations}\nSRCS(lib.go)\nEND()\n")
        source = f"package {directory}\n" + "".join(f'import _ "a.yandex-team.ru/{PROJECT}/{peer}"\n' for peer in imports)
        self.write(f"{directory}/lib.go", source)

    @staticmethod
    def proto_includes(node):
        return [
            arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
            for command in node["cmds"] for arg in command["cmd_args"] if arg.startswith("-I=")
        ]

    def test_native_variant_before_go_import(self):
        self.write("ya.make", f"GO_PROGRAM(answer)\nPEERDIR({PROJECT}/native)\nSRCS(main.go)\nEND()\n")
        self.write("main.go", f'package main\nimport _ "a.yandex-team.ru/{PROJECT}/bridge"\nfunc main() {{}}\n')
        graph = self.graph("--dist", "--target-platform=default-linux-x86_64")
        native = self.node(graph, "schema/answer.pb.h")
        self.assertIn(f"-I=$(S)/{PROJECT}/includes/native", self.proto_includes(native))
        self.assert_go_includes(graph)

    def test_explicit_go_peer(self):
        self.write("ya.make", f"GO_PROGRAM(answer)\nPEERDIR({PROJECT}/schema)\nSRCS(main.go)\nEND()\n")
        self.write("main.go", "package main\nfunc main() {}\n")
        self.assert_go_includes(self.graph("--dist", "--target-platform=default-linux-x86_64"))

    def assert_go_includes(self, graph):
        archive = self.node(graph, "schema/schema.a")
        protobuf = "-I=$(S)/contrib/libs/protobuf/src"

        def include(name):
            return f"-I=$(S)/{PROJECT}/includes/{name}"

        expected = [
            "-I=./", "-I=$(S)/", "-I=$(B)", "-I=$(S)",
            include("shared"), protobuf,
            include("first"), include("shared"), include("transitive"), include("second"),
            "-I=$(S)/vendor/github.com/grpc-ecosystem/grpc-gateway/v2",
            "-I=$(B)", protobuf,
        ]
        for output in ("answer.pb.go", "answer.swagger.json"):
            with self.subTest(output=output):
                path = f"$(B)/{PROJECT}/schema/{output}"
                producers = [node for node in graph["graph"] if path in node["outputs"]]
                consumers = [node for node in producers if node["uid"] in archive["deps"]]
                self.assertEqual(len(consumers), 1)
                self.assertEqual(self.proto_includes(consumers[0]), expected)
                self.assertEqual(len(producers), 1)
