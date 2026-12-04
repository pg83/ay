import re

from tst.make.lib import MakeTest, PROJECT


PROTO_CONF = "build/conf/proto.conf"
JAVA_PROTO_COMMAND = re.compile(r"(?m)^(macro _JAVA_PROTO_CMD\(File\) \{\n(?:[ \t]+#[^\n]*\n)*[ \t]+\.CMD=)([^\n]+)$")
PROTO_FILE = "${rootrel;input:File}"


def graph_path(path):
    return path.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")


class JavaProtoArgumentsTest(MakeTest):
    def schema(self, macros):
        self.write("ya.make", (
            "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\n"
            f"PEERDIR({PROJECT}/schema)\nEND()\n"
        ))
        self.write("Answer.java", "public class Answer {}\n")
        self.write("schema/ya.make", f"PROTO_LIBRARY()\n{macros}\nSRCS(answer.proto)\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3"; package e2e; message Answer {}\n')

    def write_generator(self):
        self.write("generator/ya.make", "PROGRAM(generator)\nSRCS(main.cpp)\nEND()\n")
        self.write("generator/main.cpp", "int main() { return 0; }\n")

    def plugin(self):
        self.write_generator()
        return f"JAVA_PROTO_PLUGIN(custom {PROJECT}/generator)\n"

    def edit_protoc_command(self, edit):
        config = (self.root / PROTO_CONF).read_text()
        config, count = JAVA_PROTO_COMMAND.subn(lambda match: match[1] + edit(match[2]), config)
        self.assertEqual(count, 1)
        self.write_tree(PROTO_CONF, config)

    def protoc_command(self, graph, name="answer"):
        node = self.node(graph, f"schema/{name}.jsrc")
        command, = [cmd for cmd in node["cmds"]
                    if any(arg.endswith("/build/scripts/tared_protoc.py") for arg in cmd["cmd_args"])]
        return node, command, [graph_path(arg) for arg in command["cmd_args"]]

    def protoc(self):
        graph = self.graph()
        node, command, args = self.protoc_command(graph)
        tail = args[args.index(f"{PROJECT}/schema/answer.proto") + 1:]
        return graph, node, command, tail

    def test_java_proto_args_follow_the_command_order(self):
        self.edit_protoc_command(lambda cmd: cmd.replace(" $JAVA_PROTO_ARGS ", " ").replace(
            f"$_PROTOC_FLAGS {PROTO_FILE}",
            f"$JAVA_PROTO_ARGS $_PROTOC_FLAGS {PROTO_FILE} --experimental_allow_proto3_optional $JAVA_PROTO_ARGS",
        ))
        self.schema("SET_APPEND(JAVA_PROTO_ARGS --custom_opt=first --custom_opt=second)\nPROTOC_FATAL_WARNINGS()")
        _, _, args = self.protoc_command(self.graph())
        self.assertEqual(args[args.index("--java_out=$(B)/java_out") + 1:], [
            "--custom_opt=first", "--custom_opt=second", "--fatal_warnings",
            f"{PROJECT}/schema/answer.proto", "--experimental_allow_proto3_optional",
            "--custom_opt=first", "--custom_opt=second",
        ])

    def test_omitted_java_proto_args_do_not_add_arguments_or_tool(self):
        self.edit_protoc_command(lambda cmd: cmd.replace(" $JAVA_PROTO_ARGS ", " "))
        self.schema(self.plugin())
        _, node, _, tail = self.protoc()
        self.assertEqual(tail, [])
        self.assertNotIn(f"$(B)/{PROJECT}/generator/generator", node["inputs"])

    def test_java_proto_args_in_an_unselected_branch_do_not_add_a_tool(self):
        self.edit_protoc_command(lambda cmd: cmd.replace(
            "$JAVA_PROTO_ARGS", "$IF(${parse_bool:ENABLE_CUSTOM_PLUGIN} THEN $JAVA_PROTO_ARGS ELSE --fatal_warnings)",
        ))
        self.schema(self.plugin() + "DISABLE(ENABLE_CUSTOM_PLUGIN)")
        _, node, _, tail = self.protoc()
        self.assertEqual(tail, ["--fatal_warnings"])
        self.assertNotIn(f"$(B)/{PROJECT}/generator/generator", node["inputs"])

    def test_javalite_changes_the_java_output_option(self):
        self.schema("USE_JAVALITE()")
        _, _, args = self.protoc_command(self.graph())
        self.assertEqual([arg for arg in args if arg.startswith("--java_out=")], ["--java_out=lite:$(B)/java_out"])

    def test_direct_inputs_and_tools_are_tracked_once(self):
        settings = '--descriptor_set_in=${input:"settings.txt"}'
        plugin = f'--plugin=protoc-gen-check=${{tool:"{PROJECT}/generator"}}'
        self.edit_protoc_command(lambda cmd: cmd + (
            f' {settings} {plugin} {settings} {plugin} ${{hide;input:"manifest.txt"}}'
        ))
        self.schema("RUN_PYTHON3(settings.py OUT_NOAUTO settings.txt)")
        self.write_generator()
        self.write("schema/settings.py", 'from pathlib import Path\nPath("settings.txt").write_text("configuration")\n')
        self.write("schema/manifest.txt", "inputs\n")
        graph, node, _, tail = self.protoc()
        settings_path = f"$(B)/{PROJECT}/schema/settings.txt"
        tool_path = f"$(B)/{PROJECT}/generator/generator"
        self.assertEqual(tail, [f"--descriptor_set_in={settings_path}", f"--plugin=protoc-gen-check={tool_path}"] * 2)
        for path in (settings_path, tool_path, f"$(S)/{PROJECT}/schema/manifest.txt"):
            self.assertEqual(node["inputs"].count(path), 1)
        for output in ("schema/settings.txt", "generator/generator"):
            self.assertEqual(node["deps"].count(self.node(graph, output)["uid"]), 1)

    def test_direct_command_resource_is_used(self):
        option = "--plugin=protoc-gen-check=${JDK_RESOURCE}/bin/java"
        self.edit_protoc_command(lambda cmd: cmd + f" {option} {option}")
        self.schema("")
        graph, node, _, tail = self.protoc()
        self.assertEqual(len(tail), 2)
        first, second = tail
        self.assertEqual(first, second)
        self.assertRegex(first, r"^--plugin=protoc-gen-check=(?:\$\(B\)/resources/JDK17|\$\(JDK17-\d+\))/bin/java$")
        jdk = first.removeprefix("--plugin=protoc-gen-check=").removesuffix("/bin/java")
        if jdk.startswith("$(B)/"):
            fetch, = [entry for entry in graph["graph"] if jdk in entry["outputs"]]
            self.assertEqual(node["deps"].count(fetch["uid"]), 1)
        else:
            self.assertIn(jdk[2:-1], {item["pattern"] for item in graph["conf"]["resources"]})

    def test_working_directory_comes_from_the_command(self):
        self.edit_protoc_command(lambda cmd: cmd.replace("${cwd;rootdir;input:File}", "${cwd:BINDIR}"))
        self.schema("")
        _, cmd, _ = self.protoc_command(self.graph())
        self.assertEqual(graph_path(cmd["cwd"]), f"$(B)/{PROJECT}/schema")

    def test_file_operands_use_the_root_of_each_proto(self):
        self.edit_protoc_command(lambda cmd: cmd.replace(PROTO_FILE, f"--proto_path=${{rootdir;input:File}} {PROTO_FILE}"))
        self.schema(f"IF (GEN_PROTO)\nRUN_PROGRAM({PROJECT}/generator OUT_NOAUTO gen.proto)\nENDIF()\nSRCS(gen.proto)")
        self.write_generator()
        graph = self.graph()
        for name, root in (("answer", "$(S)"), ("gen", "$(B)")):
            with self.subTest(proto=name):
                node, cmd, args = self.protoc_command(graph, name)
                path = f"{PROJECT}/schema/{name}.proto"
                self.assertEqual(graph_path(cmd["cwd"]).rstrip("/"), root)
                self.assertEqual(args[args.index(path) - 1], f"--proto_path={root}")
                self.assertEqual(node["inputs"].count(f"{root}/{path}"), 1)
                if name == "gen":
                    self.assertIn(self.node(graph, "schema/gen.proto")["uid"], node["deps"])

    def test_prefixed_outputs_keep_each_proto_directory(self):
        self.edit_protoc_command(lambda cmd: cmd.replace(
            "norel;output;suf=.jsrc", "norel;output;pre=generated/;suf=.jsrc",
        ))
        self.schema("SRCS(first/detail.proto second/detail.proto)")
        self.write("schema/first/detail.proto", 'syntax = "proto3"; package e2e; message First {}\n')
        self.write("schema/second/detail.proto", 'syntax = "proto3"; package e2e; message Second {}\n')
        graph = self.graph()
        for directory in ("first", "second"):
            with self.subTest(directory=directory):
                name = f"{directory}/generated/detail"
                node, _, args = self.protoc_command(graph, name)
                output = f"$(B)/{PROJECT}/schema/{name}.jsrc"
                self.assertEqual(args[args.index("--tar-output") + 1], output)
                self.assertIn(f"$(S)/{PROJECT}/schema/{directory}/detail.proto", node["inputs"])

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
