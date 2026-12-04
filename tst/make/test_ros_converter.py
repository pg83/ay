import re

from tst.make.lib import MakeTest, ROS_CONFIG, plain_stderr, ros_supports_services


GENERATOR = "sdg/sdc/ros/misc/ros_msg_generator/yamakes/generator/generator"
ZERO_COPY_SUFFIXES = (".cc", "_zero_copy.cc", ".h", "_zero_copy.h", "_ros_converter.h")


class RosConverterTest(MakeTest):
    def require_converter(self):
        config = (self.root / ROS_CONFIG).read_text()
        if not re.search(r"(?m)^\s*macro ROS_ZERO_COPY_MSG_CMD\([^)]*\bOptions\.\.\.", config):
            self.skipTest("the configured ROS_ZERO_COPY_MSG_CMD has no options parameter")
        return config

    def write_cpp_messages(self, directory, declarations, messages, consumers):
        self.write("ya.make", f"""ROS_LIBRARY(instrument)
ONLY_TAGS(CPP_ROS)
ROS_DIR({self.project_name}/{directory})
SRCDIR({self.project_name}/{directory})
{declarations}
SRCS({" ".join(source + ".cpp" for source, _ in consumers)})
END()
""")
        for name, fields in messages:
            self.write(f"{directory}/msg/{name}.msg", fields + "\n")
        for source, header in consumers:
            self.write(f"{source}.cpp", f'#include "{self.project_name}/{directory}/{header}"\n')

    def generator_args(self, graph, node, source, tool=GENERATOR):
        args = [
            [word.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for word in cmd["cmd_args"]]
            for cmd in node["cmds"]
        ]
        tool_path = f"$(B)/{tool}"
        tool_producers = {item["uid"] for item in graph["graph"] if tool_path in item["outputs"]}
        self.assertEqual(len(tool_producers), 1)
        self.assertTrue(tool_producers <= set(node["deps"]))
        self.assertIn(tool_path, node["inputs"])
        self.assertIn(source, node["inputs"])
        for command in args:
            self.assertEqual(command[0], tool_path)
            self.assertIn(source, command)
        return args

    def assert_header_inputs(self, graph, source, directory, headers):
        prefix = f"$(B)/{self.project_name}/{directory}/"
        consumer = self.node(graph, source + ".cpp.o")
        self.assertEqual(
            {name.removeprefix(prefix) for name in consumer["inputs"] if name.startswith(prefix)},
            set(headers),
        )
        for header in headers:
            self.assertIn(self.node(graph, f"{directory}/{header}")["uid"], consumer["deps"])

    def test_split_converter_changes_only_the_selected_cpp_header(self):
        self.require_converter()
        directory = "interfaces/camera"
        self.write_cpp_messages(
            directory,
            "ROS_SRCS(INCLUDE_CONVERTER ZERO_COPY msg/Exposure.msg ZERO_COPY msg/Tick.msg msg/Sample_zero_copy.msg)",
            (("Exposure", "Tick stamp"), ("Tick", "int32 value"), ("Sample_zero_copy", "Tick stamp")),
            (("with_converter", "Exposure.h"), ("without_converter", "Tick.h"),
             ("zero_copy", "Exposure_zero_copy.h"), ("ordinary", "Sample_zero_copy.h")),
        )
        graph = self.graph()
        directory_path = f"$(B)/{self.project_name}/{directory}"
        for name in ("Exposure", "Tick"):
            source = f"$(S)/{self.project_name}/{directory}/msg/{name}.msg"
            for suffix in ZERO_COPY_SUFFIXES:
                output = name + suffix
                with self.subTest(output=output):
                    node = self.node(graph, f"{directory}/{output}")
                    self.assertEqual(node["outputs"], [f"{directory_path}/{output}"])
                    args, = self.generator_args(graph, node, source)
                    self.assertEqual(args[args.index("--output-dir") + 1], directory_path)
                    self.assertEqual(args[args.index("--output-file") + 1], output)
                    self.assertEqual(args[args.index("--language") + 1], "cpp" if suffix in (".h", ".cc") else "cpp_zero_copy")
                    self.assertEqual("--has-zero-copy-peer" in args, suffix == ".cc")
                    self.assertEqual("--include-ros-converter" in args, output == "Exposure.h")
        self.assert_header_inputs(graph, "with_converter", directory, {
            "Exposure.h", "Exposure_ros_converter.h", "Exposure_zero_copy.h",
            "Tick.h", "Tick_ros_converter.h", "Tick_zero_copy.h",
        })
        self.assert_header_inputs(graph, "without_converter", directory, {"Tick.h"})
        self.assert_header_inputs(graph, "zero_copy", directory, {"Exposure_zero_copy.h", "Tick_zero_copy.h"})
        self.assert_header_inputs(graph, "ordinary", directory, {"Sample_zero_copy.h", "Tick.h"})

    def test_split_without_converter_and_direct_src_have_different_producers(self):
        self.require_converter()
        self.write_cpp_messages(
            "wire", "ROS_SRCS(ZERO_COPY msg/Counter.msg)\nSRCS(msg/Direct.msg)",
            (("Counter", "int32 value"), ("Direct", "Counter value")),
            (("read_counter", "Counter.h"),),
        )
        graph = self.graph()
        self.assertNotEqual(self.node(graph, "wire/Counter.h")["uid"], self.node(graph, "wire/Counter.cc")["uid"])
        self.assert_header_inputs(graph, "read_counter", "wire", {"Counter.h"})
        self.assertEqual(self.node(graph, "wire/Direct.h")["uid"], self.node(graph, "wire/Direct.cc")["uid"])

    def test_grouped_commands_pass_converter_option_to_the_cpp_invocation(self):
        config = self.require_converter()
        tool = f"{self.project_name}/tools/ros_emit"
        config, count = re.subn(r"(?m)^ROS_GENERATOR=.*$", 'ROS_GENERATOR=${tool:"' + tool + '"}', config)
        self.assertEqual(count, 1)
        self.write_tree(ROS_CONFIG, config)
        self.write("tools/ros_emit/ya.make", "PROGRAM(emit_message)\nSRCS(main.cpp)\nEND()\n")
        self.write("tools/ros_emit/main.cpp", "int main() { return 0; }\n")
        directory = "signals"
        self.write_cpp_messages(
            directory,
            "ROS_SRCS(ZERO_COPY INCLUDE_CONVERTER msg/Pulse.msg ZERO_COPY msg/Level.msg)\n"
            "ROS_ZERO_COPY_MSG_CMD(msg/Status.msg --include-ros-converter)",
            (("Pulse", "Level level"), ("Level", "int32 value"), ("Status", "int32 value")),
            (("read_pulse", "Pulse.h"),),
        )
        graph = self.graph("-D_ROS_SPLIT_GENERATION=no")
        for name in ("Pulse", "Level", "Status"):
            with self.subTest(message=name):
                node = self.node(graph, f"{directory}/{name}.h")
                self.assertEqual(set(node["outputs"]), {
                    f"$(B)/{self.project_name}/{directory}/{name}{suffix}" for suffix in ZERO_COPY_SUFFIXES
                })
                source = f"$(S)/{self.project_name}/{directory}/msg/{name}.msg"
                cpp, zero = self.generator_args(graph, node, source, tool + "/emit_message")
                self.assertEqual(cpp[1:3], ["--language", "cpp"])
                self.assertEqual(zero[1:3], ["--language", "cpp_zero_copy"])
                self.assertIn("--has-zero-copy-peer", cpp)
                self.assertEqual("--include-ros-converter" in cpp, name != "Level")
                for args in (cpp, zero):
                    self.assertNotIn("--output-file", args)
                self.assertNotIn("--include-ros-converter", zero)
        self.assert_header_inputs(graph, "read_pulse", directory, {"Level.h", "Level.cc", "Pulse.h", "Pulse.cc"})

    def test_converter_does_not_change_python_bindings_python_or_go(self):
        self.require_converter()
        self.write("ya.make", """ROS_LIBRARY(sensor)
ONLY_TAGS(CPP_ROS PY3_CPP_ROS PY3_ROS GO_ROS)
ENABLE(ROS_PURE_PY)
ROS_SRCS(ZERO_COPY INCLUDE_CONVERTER Dial.msg ZERO_COPY Gauge.msg)
END()
""")
        for name in ("Dial", "Gauge"):
            self.write(name + ".msg", "int32 value\n")
        graph = self.graph()
        for name in ("Dial", "Gauge"):
            source = f"$(S)/{self.project_name}/{name}.msg"
            for output, lang in ((name + ".py.h", "python_cpp_bindings"), (name + ".py.cc", "python_cpp_bindings"),
                                 (f"msg/_{name}.py", "python"), (name + ".go", "golang")):
                with self.subTest(output=output):
                    node = self.node(graph, output)
                    self.assertEqual(node["outputs"], [f"$(B)/{self.project_name}/{output}"])
                    args, = self.generator_args(graph, node, source)
                    self.assertEqual(args[1:3], ["--language", lang])
                    self.assertNotIn("--include-ros-converter", args)
                    self.assertNotIn("--has-zero-copy-peer", args)

    def test_invalid_converter_modifiers_report_configuration_errors(self):
        self.require_converter()
        self.write("Dial.msg", "int32 value\n")
        for declaration, error in (
            ("INCLUDE_CONVERTER Dial.msg", "INCLUDE_CONVERTER requires ZERO_COPY for the same .msg file"),
            ("ZERO_COPY INCLUDE_CONVERTER", "Expected a .msg file after INCLUDE_CONVERTER"),
        ):
            with self.subTest(declaration=declaration):
                self.write("ya.make", f"ROS_LIBRARY(sensor)\nONLY_TAGS(CPP_ROS)\nROS_SRCS({declaration})\nEND()\n")
                result = self.make()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(error, plain_stderr(result))

    def test_services_follow_the_configured_ros_macros(self):
        self.write("ya.make", "ROS_LIBRARY(instrument)\nONLY_TAGS(CPP_ROS)\nROS_SRCS(Divide.srv)\nEND()\n")
        self.write("Divide.srv", "int32 value\n---\nint32 result\n")
        result = self.make()
        if ros_supports_services(self.root):
            node = self.node(self.read_graph(result), "Divide.h")
            self.assertIn(f"$(S)/{self.project_name}/Divide.srv", node["inputs"])
        else:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("Unsupported ROS file: Divide.srv", plain_stderr(result))
