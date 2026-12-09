from tst.make.lib import MakeTest

LINUX = "--target-platform=default-linux-x86_64"
PROTO = 'syntax = "proto3";\npackage svc;\noption go_package = "a.yandex-team.ru/x/svc";\nservice S { rpc M(R) returns (R); }\nmessage R {}\n'


def args(node):
    return [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)") for cmd in node["cmds"] for arg in cmd["cmd_args"]]


class GoProtoV2Test(MakeTest):
    """GO_PROTO_USE_V2() (build/conf/proto.conf) switches the Go generator of a PROTO_LIBRARY to
    protoc-gen-go of google.golang.org/protobuf, and GRPC() then adds protoc-gen-go-grpc
    (build/conf/go.conf); the wrapper checks the _grpc.pb.go output either way."""

    def generate(self, grpc):
        self.write("ya.make", "PROTO_LIBRARY()\nGO_PROTO_USE_V2()\n" + ("GRPC()\n" if grpc else "") + "SRCS(svc.proto)\nEND()\n")
        self.write("svc.proto", PROTO)
        graph = self.graph(LINUX)
        return graph, self.node(graph, "svc.pb.go")

    def test_v2_generator_checks_the_grpc_output(self):
        for grpc in (False, True):
            with self.subTest(grpc=grpc):
                graph, node = self.generate(grpc)
                prefix = f"$(B)/{self.project_name}/"
                self.assertEqual(node["outputs"], [prefix + "svc_grpc.pb.go", prefix + "svc.pb.go"])
                command = args(node)
                self.assertEqual(command[command.index("--check") + 1], prefix + "svc_grpc.pb.go")
                self.assertLess(command.index("--check"), command.index("--proto"))
                self.assertIn("--plugin=protoc-gen-go=$(B)/vendor/google.golang.org/protobuf/cmd/protoc-gen-go/protoc-gen-go", command)
                self.assertFalse(any(arg.startswith("--go_opt=") for arg in command))
                grpc_plugin = "--plugin=protoc-gen-go-grpc=$(B)/vendor/google.golang.org/grpc/cmd/protoc-gen-go-grpc/protoc-gen-go-grpc"
                self.assertEqual(grpc_plugin in command, grpc)
                self.assertEqual("--go-grpc_out=$(B)/" in command, grpc)
                archive = next(n for n in graph["graph"] if n.get("kv", {}).get("p") == "GO" and any(o.startswith(prefix) for o in n["outputs"]))
                self.assertIn(prefix + "svc_grpc.pb.go", archive["inputs"])
