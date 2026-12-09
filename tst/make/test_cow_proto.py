from tst.make.lib import MakeTest, PROJECT


COW_TOOL = "$(B)/apphost/gp/lib/proto/cow/generator/generator"


class CowProtoTest(MakeTest):
    def args(self, node):
        return [
            arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
            for command in node["cmds"] for arg in command["cmd_args"]
        ]

    def write_proto(self):
        self.write("proto/ya.make", "PROTO_LIBRARY()\nONLY_TAGS(CPP_PROTO CPP_COW_PROTO)\nSRCS(answer.proto)\nEND()\n")
        self.write("proto/answer.proto", 'syntax = "proto3"; package fixture; message Answer { string name = 1; }\n')

    def write_consumer(self, directory, module, source):
        self.write(f"{directory}/ya.make", f"{module}()\nUSE_COW_PROTO()\nPEERDIR({PROJECT}/proto)\nSRCS({source})\nEND()\n")
        self.write(f"{directory}/{source}", f"#include <{PROJECT}/proto/answer.cow.pb.h>\nint {source.split('.')[0]}() {{ return 0; }}\n")

    def test_consumer_compiles_against_the_cow_wrappers(self):
        self.write_proto()
        self.write_consumer("consumer", "LIBRARY", "use.cpp")
        self.write("ya.make", "RECURSE(consumer)\n")
        graph = self.graph()

        cow = self.node(graph, "proto/answer.cow.pb.h")
        self.assertEqual(cow["outputs"], [f"$(B)/{PROJECT}/proto/answer.cow.pb.h", f"$(B)/{PROJECT}/proto/answer.cow.pb.cpp"])
        self.assertEqual(cow["kv"]["p"], "COW")
        args = self.args(cow)
        self.assertEqual(args[-3:], [f"--plugin=protoc-gen-apphost_cow={COW_TOOL}", "--apphost_cow_out=$(B)/",
                                     f"{PROJECT}/proto/answer.proto"])
        self.assertNotIn("--cpp_out=:$(B)/", args)

        use = self.node(graph, "consumer/use.cpp.o")
        self.assertIn(cow["uid"], use["deps"])
        self.assertIn(self.node(graph, "proto/answer.pb.h")["uid"], use["deps"])

    def test_program_links_the_cow_archive_after_the_regular_one(self):
        self.write_proto()
        self.write_consumer("app", "PROGRAM", "main.cpp")
        self.write("ya.make", "RECURSE(app)\n")
        graph = self.graph()

        archive = self.node(graph, "proto/lib__ay_e2e__-proto.cow.a")
        compiled = self.node(graph, "proto/answer.cow.pb.cpp.o")
        self.assertIn(compiled["uid"], archive["deps"])
        self.assertIn(f"$(B)/{PROJECT}/proto/answer.cow.pb.cpp.o", self.args(archive))

        links = [arg for arg in self.args(self.node(graph, "app/app")) if arg.endswith(".a") and f"{PROJECT}/" in arg]
        self.assertEqual(links, [f"{PROJECT}/proto/lib__ay_e2e__-proto.a", f"{PROJECT}/proto/lib__ay_e2e__-proto.cow.a"])

    def test_wrapper_resolves_for_a_module_that_does_not_peer_the_cow_submodule(self):
        # TDirParser configures CPP_COW_PROTO in every reached PROTO_LIBRARY, so its wrappers
        # are known to a source whose module peers only the ordinary CPP_PROTO; the wrappers
        # are built, their object is not.
        self.write_proto()
        self.write("plain/ya.make", f"LIBRARY()\nPEERDIR({PROJECT}/proto)\nSRCS(use.cpp)\nEND()\n")
        self.write("plain/use.cpp", f"#include <{PROJECT}/proto/answer.cow.pb.h>\nint use() {{ return 0; }}\n")
        self.write("ya.make", "RECURSE(plain)\n")
        graph = self.graph()

        cow = self.node(graph, "proto/answer.cow.pb.h")
        self.assertEqual(cow["kv"]["p"], "COW")
        use = self.node(graph, "plain/use.cpp.o")
        self.assertIn(f"$(B)/{PROJECT}/proto/answer.cow.pb.h", use["inputs"])
        self.assertIn(f"$(B)/{PROJECT}/proto/answer.pb.h", use["inputs"])
        self.assertIn(cow["uid"], use["deps"])
        self.assertFalse(any(o.endswith("answer.cow.pb.cpp.o") for n in graph["graph"] for o in n["outputs"]))
