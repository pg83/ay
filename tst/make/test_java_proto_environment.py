import re

from tst.make.lib import MakeTest, PROJECT


PROTO_CONF = "build/conf/proto.conf"
TOOL_OPTIONS = "-Xlog:disable -Xlog:all=warning:stderr"
TOOL_OPTIONS_ENV = f'''${{env:"JAVA_TOOL_OPTIONS='{TOOL_OPTIONS}'"}}'''
KOTLIN_JAVA_HOME_ENV = "_KOTLIN_GRPC_JAVA_HOME_ENV=JAVA_HOME=$JDK_RESOURCE"


class JavaProtoEnvironmentTest(MakeTest):
    def test_java_protoc_environment(self):
        self.assert_protoc_environment(TOOL_OPTIONS)

    def test_kotlin_grpc_protoc_environment(self):
        self.assert_protoc_environment(TOOL_OPTIONS, kotlin_grpc=True)

    def test_configured_protoc_environment_uses_selected_jdk(self):
        config = (self.root / PROTO_CONF).read_text()
        self.assertIn(TOOL_OPTIONS_ENV, config)
        self.assertIn(KOTLIN_JAVA_HOME_ENV, config)
        self.write_tree(PROTO_CONF, config.replace(TOOL_OPTIONS_ENV, "$E2E_PROTO_ENV").replace(
            "macro _JAVA_PROTO_CMD(File) {",
            "E2E_PROTO_ENV=$E2E_PROTO_MODIFIER\n"
            "E2E_PROTO_MODIFIER=${env:E2E_PROTO_OPTIONS}\n"
            "E2E_PROTO_OPTIONS=JAVA_TOOL_OPTIONS=-De2e.module=$MODDIR\n"
            "macro _JAVA_PROTO_CMD(File) {",
        ).replace(
            KOTLIN_JAVA_HOME_ENV,
            "E2E_PROTO_JDK=${JDK_RESOURCE}/configured\n"
            "_KOTLIN_GRPC_JAVA_HOME_ENV=JAVA_HOME=$E2E_PROTO_JDK",
        ))
        self.assert_protoc_environment(
            f"-De2e.module={PROJECT}/schema",
            kotlin_grpc=True, jdk=21, java_home_suffix="/configured",
        )

    def test_legacy_inline_kotlin_grpc_environment(self):
        config = (self.root / PROTO_CONF).read_text()
        self.write_tree(PROTO_CONF, config.replace(TOOL_OPTIONS_ENV, "").replace(
            KOTLIN_JAVA_HOME_ENV + "\n", "",
        ).replace(r"\${env:_KOTLIN_GRPC_JAVA_HOME_ENV}", '${env:"JAVA_HOME=${JDK_RESOURCE}"}'))
        self.assert_protoc_environment(None, kotlin_grpc=True)

    def assert_protoc_environment(self, options, *, kotlin_grpc=False, jdk=None, java_home_suffix=""):
        self.write("ya.make", f"JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\nPEERDIR({PROJECT}/schema)\nEND()\n")
        self.write("Answer.java", "public class Answer {}\n")
        self.write("schema/ya.make", (
            "PROTO_LIBRARY()\n"
            + (f"JDK_VERSION({jdk})\n" if jdk else "")
            + ("GRPC()\nWITH_KOTLIN_GRPC()\nPROTOC_FATAL_WARNINGS()\nSRCS(answer.proto)\n"
               if kotlin_grpc else "SRCS(GLOBAL answer.proto)\n")
            + "END()\n"
        ))
        self.write("schema/answer.proto", (
            'syntax = "proto3"; package e2e; message Answer { int32 value = 1; } '
            'service Answers { rpc Get(Answer) returns (Answer); }\n'
        ))
        node = self.node(self.graph(), "schema/answer.jsrc")
        self.assertIn(f"$(S)/{PROJECT}/schema/answer.proto", node["inputs"])
        commands = [cmd for cmd in node["cmds"]
                    if any(arg.endswith("/build/scripts/tared_protoc.py") for arg in cmd["cmd_args"])]
        self.assertEqual(len(commands), 1)
        command = commands[0]
        args = command["cmd_args"]
        output = args[args.index("--tar-output") + 1].replace("$(BUILD_ROOT)", "$(B)")
        self.assertIn(output, node["outputs"])
        grpc_plugin = "--plugin=protoc-gen-kotlin_grpc="
        plugins = [arg.removeprefix(grpc_plugin) for arg in args if arg.startswith(grpc_plugin)]
        self.assertEqual(len(plugins), int(kotlin_grpc))

        for owner, env in (("command", command["env"]), ("node", node["env"])):
            with self.subTest(owner=owner, variable="JAVA_TOOL_OPTIONS"):
                if options is None:
                    self.assertNotIn("JAVA_TOOL_OPTIONS", env)
                else:
                    self.assertEqual(env.get("JAVA_TOOL_OPTIONS"), options)
            with self.subTest(owner=owner, variable="JAVA_HOME"):
                if kotlin_grpc:
                    version = jdk or 17
                    jdk_resource = rf"^(?:\$\((?:B|BUILD_ROOT)\)/resources/JDK{version}|\$\(JDK{version}-\d+\))"
                    self.assertRegex(env.get("JAVA_HOME", ""), jdk_resource + re.escape(java_home_suffix) + "$")
                else:
                    self.assertNotIn("JAVA_HOME", env)
            with self.subTest(owner=owner, variable="KOTLIN_GRPC_JAR"):
                if kotlin_grpc:
                    jar = plugins[0].removesuffix("/grpc_kotlin") + "/protoc-gen-grpc-kotlin-1.3.1.jar"
                    self.assertEqual(env.get("KOTLIN_GRPC_JAR"), jar)
                else:
                    self.assertNotIn("KOTLIN_GRPC_JAR", env)
