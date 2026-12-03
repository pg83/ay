from tst.make.lib import MakeTest, PROJECT


class ProtobufTest(MakeTest):
    def test_cpp_proto_runtime_roots_with_split_multimodule_config(self):
        core = self.root / "build/ymake.core.conf"
        self.write_tree("build/ymake.core.conf", core.read_text() + '\n@import "${CONF_ROOT}/conf/ay_e2e_proto_extension.conf"\n')
        self.write_tree("build/conf/ay_e2e_proto_extension.conf", """
multimodule PROTO_LIBRARY {
    module E2E_PROTO_EXTENSION: _CPP_PROTO {
        .PEERDIRSELF=CPP_PROTO
        MODULE_SUFFIX=.e2e
        DISABLE(START_TARGET)
    }
}
""")
        self.write("ya.make", "PROTO_LIBRARY()\nONLY_TAGS(CPP_PROTO)\nSRCS(answer.proto)\nEND()\n")
        self.write("answer.proto", 'syntax = "proto3";\nmessage Answer { int32 value = 1; }\n')

        graph = self.graph()
        generator = self.node(graph, "answer.pb.cc")
        compilation = self.node(graph, "answer.pb.cc.o")
        self.assertIn(f"$(S)/{PROJECT}/answer.proto", generator["inputs"])
        self.assertIn(f"$(B)/{PROJECT}/answer.pb.cc", compilation["inputs"])
        self.assertIn(generator["uid"], compilation["deps"])

        runtime = "contrib/libs/protobuf/src"
        self.assertIn(f"$(S)/{runtime}/google/protobuf/generated_message_reflection.h", compilation["inputs"])
        self.assertIn(f"$(S)/{runtime}/google/protobuf/stubs/common.h", compilation["inputs"])
        args = [arg.replace("$(SOURCE_ROOT)", "$(S)") for command in compilation["cmds"] for arg in command["cmd_args"]]
        self.assertIn(f"-I$(S)/{runtime}", args)

    def test_proto_import_and_generated_cpp(self):
        self.write("ya.make", "PROTO_LIBRARY()\nSRCS(base.proto message.proto)\nEND()\n")
        self.write("base.proto", 'syntax = "proto3";\npackage e2e;\nmessage Base { string value = 1; }\n')
        self.write("message.proto", f'syntax = "proto3";\npackage e2e;\nimport "{PROJECT}/base.proto";\nmessage Message {{ Base base = 1; }}\n')
        graph = self.graph()
        generator = self.node(graph, "message.pb.cc")
        self.assertIn(f"$(S)/{PROJECT}/message.proto", generator["inputs"])
        self.assertIn(f"$(S)/{PROJECT}/base.proto", generator["inputs"])
        compilation = self.node(graph, "message.pb.cc.o")
        self.assertIn(f"$(B)/{PROJECT}/message.pb.cc", compilation["inputs"])
        self.assertIn(generator["uid"], compilation["deps"])
