import re

from tst.make.lib import MakeTest, PROJECT


PROTO_CONF = "build/conf/proto.conf"


class JavaProtoArgumentsTest(MakeTest):
    def schema(self, macros):
        self.write("ya.make", (
            "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\n"
            f"PEERDIR({PROJECT}/schema)\nEND()\n"
        ))
        self.write("Answer.java", "public class Answer {}\n")
        self.write("schema/ya.make", f"PROTO_LIBRARY()\n{macros}\nSRCS(answer.proto)\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3"; package e2e; message Answer {}\n')

    def plugin(self):
        self.write("generator/ya.make", "PROGRAM(generator)\nSRCS(main.cpp)\nEND()\n")
        self.write("generator/main.cpp", "int main() { return 0; }\n")
        return f"JAVA_PROTO_PLUGIN(custom {PROJECT}/generator)\n"

    def protoc(self):
        graph = self.graph()
        node = self.node(graph, "schema/answer.jsrc")
        command, = [cmd for cmd in node["cmds"]
                    if any(arg.endswith("/build/scripts/tared_protoc.py") for arg in cmd["cmd_args"])]
        args = [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
                for arg in command["cmd_args"]]
        tail = args[args.index(f"{PROJECT}/schema/answer.proto") + 1:]
        return graph, node, command, tail

    def test_appends_preserve_order_and_duplicates(self):
        self.schema(
            "SET(PROTO_OPTION first)\n"
            "SET_APPEND(JAVA_PROTO_ARGS --custom_opt=${PROTO_OPTION} --experimental_allow_proto3_optional)\n"
            "SET_APPEND(JAVA_PROTO_ARGS --custom_opt=$PROTO_OPTION --custom_opt=first)\n"
            "SET(PROTO_OPTION second)"
        )
        _, _, _, tail = self.protoc()
        self.assertEqual(tail, [
            "--custom_opt=first", "--experimental_allow_proto3_optional",
            "--custom_opt=second", "--custom_opt=first",
        ])

    def test_set_replaces_arguments_and_plugin_tool(self):
        self.schema(self.plugin() + (
            "SET_APPEND(JAVA_PROTO_ARGS --custom_opt=discarded)\n"
            "SET(JAVA_PROTO_ARGS --experimental_allow_proto3_optional)\n"
            "SET_APPEND(JAVA_PROTO_ARGS --custom_opt=kept)"
        ))
        _, node, _, tail = self.protoc()
        self.assertEqual(tail, ["--experimental_allow_proto3_optional", "--custom_opt=kept"])
        self.assertNotIn(f"$(B)/{PROJECT}/generator/generator", node["inputs"])

    def test_empty_set_clears_arguments(self):
        self.schema(self.plugin() + (
            "SET_APPEND(JAVA_PROTO_ARGS --custom_opt=discarded)\n"
            "SET(JAVA_PROTO_ARGS)"
        ))
        _, node, _, tail = self.protoc()
        self.assertEqual(tail, [])
        self.assertNotIn(f"$(B)/{PROJECT}/generator/generator", node["inputs"])

    def test_configured_plugin_command_uses_tool_input_and_resource(self):
        config = (self.root / PROTO_CONF).read_text()
        config, count = re.subn(
            r"(?m)^(macro _JAVA_PROTO_PLUGIN_ARGS_BASE\([^\n]+\{\n[ \t]+\.CMD=)([^\n]+)$",
            lambda match: match[1] + match[2].replace("/java_out", "/configured_java_out")
            + r' --settings=\${input:"settings.txt"} \${env:"PROTO_JDK=$JDK_RESOURCE"}',
            config,
        )
        self.assertEqual(count, 1)
        self.write_tree(PROTO_CONF, config)
        self.schema(self.plugin() + "RUN_PYTHON3(settings.py OUT_NOAUTO settings.txt)")
        self.write("schema/settings.py", 'from pathlib import Path\nPath("settings.txt").write_text("configuration")\n')
        graph, node, cmd, tail = self.protoc()
        self.assertEqual(tail, [
            f"--plugin=protoc-gen-custom=$(B)/{PROJECT}/generator/generator",
            "--custom_out=$(B)/configured_java_out",
            f"--settings=$(B)/{PROJECT}/schema/settings.txt",
        ])
        self.assertIn(f"$(B)/{PROJECT}/schema/settings.txt", node["inputs"])
        self.assertIn(self.node(graph, "schema/settings.txt")["uid"], node["deps"])
        self.assertIn(f"$(B)/{PROJECT}/generator/generator", node["inputs"])
        self.assertIn(self.node(graph, "generator/generator")["uid"], node["deps"])
        for env in (cmd["env"], node["env"]):
            self.assertRegex(env.get("PROTO_JDK", ""), r"^(?:\$\(B\)/resources/JDK17|\$\(JDK17-\d+\))$")
        jdk = cmd["env"]["PROTO_JDK"]
        if jdk.startswith("$(B)/"):
            self.assertTrue(any(jdk in entry["outputs"] and entry["uid"] in node["deps"]
                                for entry in graph["graph"]))
        else:
            self.assertIn(jdk[2:-1], {item["pattern"] for item in graph["conf"]["resources"]})
