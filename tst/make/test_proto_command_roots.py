from tst.make.lib import MakeTest, PROJECT


class ProtoCommandRootsTest(MakeTest):
    @staticmethod
    def args(node, *prefixes):
        return [
            arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
            for command in node["cmds"] for arg in command["cmd_args"]
            if arg.startswith(prefixes)
        ]

    def tool(self):
        self.write("writer/ya.make", "PROGRAM(writer)\nNO_UTIL()\nSRCS(main.cpp)\nEND()\n")
        self.write("writer/main.cpp", "int main() { return 0; }\n")

    def cpp_proto_namespace_args(self, declarations):
        self.write("ya.make", "RECURSE(schema)\n")
        self.write("schema/ya.make", f"""\
PROTO_LIBRARY(schema)
ONLY_TAGS(CPP_PROTO)
SET(PROTOC_TRANSITIVE_HEADERS no)
SRCDIR(${{ARCADIA_ROOT}})
{declarations}
SRCS({PROJECT}/types/answer.proto)
END()
""")
        self.write("types/answer.proto", 'syntax = "proto3";\nmessage Answer {}\n')

        graph = self.graph()
        node = self.node(graph, "types/answer.pb.h")
        self.assertIn(f"$(S)/{PROJECT}/types/answer.proto", node["inputs"])
        self.assertCountEqual(node["outputs"], [
            f"$(B)/{PROJECT}/types/answer.pb.h",
            f"$(B)/{PROJECT}/types/answer.pb.cc",
            f"$(B)/{PROJECT}/types/answer.deps.pb.h",
        ])
        includes = self.args(node, "-I=")
        outputs = self.args(node, "--cpp_out=", "--cpp_styleguide_out=")
        return includes[:2] + outputs

    def test_cpp_proto_explicit_dot_namespace_keeps_command_spelling(self):
        self.assertEqual(self.cpp_proto_namespace_args("""\
IF(CPP_PROTO)
    PROTO_NAMESPACE(GLOBAL .)
ENDIF()
PROTO_ADDINCL(GLOBAL .)
"""), ["-I=./.", "-I=$(S)/.", "--cpp_out=proto_h=true:$(B)/.", "--cpp_styleguide_out=:$(B)/."])

    def test_cpp_proto_default_namespace_is_empty(self):
        self.assertEqual(self.cpp_proto_namespace_args(""),
                         ["-I=./", "-I=$(S)/", "--cpp_out=proto_h=true:$(B)/", "--cpp_styleguide_out=:$(B)/"])

    def test_cpp_proto_namespace_can_be_reset_to_empty(self):
        declarations = 'PROTO_NAMESPACE(GLOBAL .)\nSET(PROTO_NAMESPACE "")'
        self.assertEqual(self.cpp_proto_namespace_args(declarations),
                         ["-I=./", "-I=$(S)/", "--cpp_out=proto_h=true:$(B)/", "--cpp_styleguide_out=:$(B)/"])

    def test_cpp_proto_custom_namespace_keeps_command_spelling_and_exports_include(self):
        self.write("ya.make", "RECURSE(consumer)\n")
        self.write("schema/ya.make", f"""\
PROTO_LIBRARY(schema)
ONLY_TAGS(CPP_PROTO)
PROTO_NAMESPACE(GLOBAL {PROJECT}/types/.)
SRCDIR(${{ARCADIA_ROOT}})
SRCS({PROJECT}/types/base.proto)
END()
""")
        self.write("types/base.proto", 'syntax = "proto3";\nmessage Base {}\n')
        self.write("consumer/ya.make", f"LIBRARY()\nPEERDIR({PROJECT}/schema)\nSRCS(answer.proto)\nEND()\n")
        self.write("consumer/answer.proto", 'syntax = "proto3";\nimport "base.proto";\nmessage Answer { Base value = 1; }\n')

        graph = self.graph()
        base = self.node(graph, "types/base.pb.h")
        self.assertCountEqual(base["outputs"], [f"$(B)/{PROJECT}/types/base.pb.h", f"$(B)/{PROJECT}/types/base.pb.cc"])
        obj = self.node(graph, "consumer/answer.pb.cc.o")
        self.assertIn(f"$(B)/{PROJECT}/types/base.pb.h", obj["inputs"])
        self.assertIn(base["uid"], obj["deps"])
        answer = self.node(graph, "consumer/answer.pb.h")
        self.assertIn(f"$(S)/{PROJECT}/types/base.proto", answer["inputs"])
        self.assertIn(f"-I=$(S)/{PROJECT}/types", self.args(answer, "-I="))

        namespace = f"{PROJECT}/types/."
        self.assertEqual(self.args(base, "-I=")[:2], [f"-I=./{namespace}", f"-I=$(S)/{namespace}"])
        self.assertEqual(self.args(base, "--cpp_out=", "--cpp_styleguide_out="),
                         [f"--cpp_out=:$(B)/{namespace}", f"--cpp_styleguide_out=:$(B)/{namespace}"])

    def test_native_plugins_use_the_declared_namespace(self):
        self.tool()
        self.write("ya.make", "RECURSE(scoped legacy)\n")
        self.write("scoped/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
GRPC_WITH_GMOCK()
CPP_PROTO_PLUGIN2(writer {PROJECT}/writer .writer.h .writer.cc EXTRA_OUT_FLAG mode=custom)
PROTO_NAMESPACE(GLOBAL {PROJECT})
PROTOC_FATAL_WARNINGS()
SRCS(answer.proto)
END()
""")
        self.write("legacy/ya.make", f"""\
LIBRARY()
PROTO_ADDINCL({PROJECT}/legacy)
CPP_PROTO_PLUGIN(writer {PROJECT}/writer .writer.h)
SRCS(answer.proto)
END()
""")
        for directory in ("scoped", "legacy"):
            self.write(f"{directory}/answer.proto", 'syntax = "proto3";\nmessage Answer {}\n')

        graph = self.graph()
        writer = self.node(graph, "writer/writer")
        legacy = self.node(graph, "legacy/answer.writer.h")
        self.assertEqual(self.args(legacy, "--cpp_out=", "--cpp_styleguide_out=", "--grpc_cpp_", "--writer_"),
                         ["--cpp_out=:$(B)/", "--cpp_styleguide_out=:$(B)/", "--writer_out=$(B)/"])
        self.assertIn(f"-I=$(S)/{PROJECT}/legacy", self.args(legacy, "-I="))
        self.assertIn(writer["uid"], legacy["deps"])

        scoped = self.node(graph, "scoped/answer.grpc.pb.cc")
        self.assertEqual(self.args(scoped, "--cpp_out=", "--fatal_warnings", "--cpp_styleguide_out=",
                                   "--grpc_cpp_", "--writer_"), [
            f"--cpp_out=:$(B)/{PROJECT}", "--fatal_warnings", f"--cpp_styleguide_out=:$(B)/{PROJECT}",
            f"--grpc_cpp_out=$(B)/{PROJECT}", "--grpc_cpp_opt=generate_mock_code=true",
            f"--writer_out=$(B)/{PROJECT}", "--writer_opt=mode=custom",
        ])
        self.assertIn(f"$(B)/{PROJECT}/scoped/answer_mock.grpc.pb.h", scoped["outputs"])
        self.assertIn(f"$(B)/{PROJECT}/scoped/answer.writer.h", scoped["outputs"])
        self.assertIn(writer["uid"], scoped["deps"])
        self.assertIn(scoped["uid"], self.node(graph, "scoped/answer.writer.cc.o")["deps"])

    def test_configured_plugin_uses_target_flags_and_module_bindir(self):
        conf = "build/conf/proto.conf"
        self.write_tree(conf, (self.root / conf).read_text() + r"""
PROTO_WRITER_MODE=default

macro E2E_PROTO_WRITER(Tool) {
    SET_APPEND(CPP_PROTO_OPTS $_E2E_PROTO_WRITER_ARGS($Tool mode=$PROTO_WRITER_MODE level=2))
    _ADD_CPP_PROTO_OUT(.writer.h)
}

macro _E2E_PROTO_WRITER_ARGS(Tool, Options...) {
    .CMD=--plugin=protoc-gen-writer=\${tool:"$Tool"} --writer_out=\$BINDIR ${pre=--writer_opt=:Options}
}
""")
        self.write("ya.make", "RECURSE(scoped)\n")
        self.write("scoped/ya.make", f"""\
LIBRARY()
PROTO_NAMESPACE(${{MODDIR}})
IF (NOT PLAIN_CPP)
    E2E_PROTO_WRITER({PROJECT}/writer)
ENDIF()
SRCS(answer.proto)
END()
""")
        self.write("writer/ya.make", """\
PROGRAM(writer)
NO_UTIL()
PROTO_NAMESPACE(${MODDIR})
IF (PLAIN_CPP)
    PROTOC_FATAL_WARNINGS()
ENDIF()
SRCS(main.cpp tool.proto)
END()
""")
        self.write("writer/main.cpp", "int main() { return 0; }\n")
        for path in ("scoped/answer.proto", "writer/tool.proto"):
            self.write(path, 'syntax = "proto3";\nmessage Answer {}\n')

        graph = self.graph(
            "--target-platform=default-linux-aarch64", "--target-platform-flag=PROTO_WRITER_MODE=target",
            "--host-platform-flag=PROTO_WRITER_MODE=host", "--host-platform-flag=PLAIN_CPP=yes",
        )
        target = self.node(graph, "scoped/answer.writer.h")
        self.assertEqual(self.args(target, "--cpp_out=", "--writer_"), [
            f"--cpp_out=:$(B)/{PROJECT}/scoped", f"--writer_out=$(B)/{PROJECT}/scoped",
            "--writer_opt=mode=target", "--writer_opt=level=2",
        ])
        self.assertIn(self.node(graph, "writer/writer")["uid"], target["deps"])
        host = self.node(graph, "writer/tool.pb.h")
        self.assertEqual(self.args(host, "--cpp_out=", "--writer_", "--fatal_warnings"),
                         [f"--cpp_out=:$(B)/{PROJECT}/writer", "--fatal_warnings"])

    def test_go_grpc_uses_the_active_generator_options(self):
        self.write("ya.make", "RECURSE(plain grpc configured)\n")
        cases = (
            ("plain", "", ""),
            ("grpc", "GRPC()", "plugins=grpc"),
            ("configured", "GRPC()\nSET(GO_PROTO_GEN_PLUGINS plugins=grpc,paths=source_relative)",
             "plugins=grpc,paths=source_relative"),
        )
        for directory, declarations, _ in cases:
            self.write(f"{directory}/ya.make", f"PROTO_LIBRARY()\nONLY_TAGS(GO_PROTO)\n{declarations}\nSRCS(answer.proto)\nEND()\n")
            self.write(f"{directory}/answer.proto", 'syntax = "proto3";\nmessage Answer {}\n')

        graph = self.graph()
        for directory, _, options in cases:
            with self.subTest(directory=directory):
                node = self.node(graph, f"{directory}/answer.pb.go")
                self.assertEqual(self.args(node, "--go_opt="), [f"--go_opt={options}"])
