import ast
import re

from tst.make.lib import MakeTest, ROS_CONFIG, ROS_PLUGIN, plain_stderr, ros_srcs_conditions, ros_supports_services


GENERATOR = "sdg/sdc/ros/misc/ros_msg_generator/yamakes/generator/generator"
ZERO_COPY_SUFFIXES = (".cc", "_zero_copy.cc", ".h", "_zero_copy.h", "_ros_converter.h")
SERVICE_TRAITS = "$(S)/sdg/sdc/bros/traits/include/ros/service_traits.h"


class RosConverterTest(MakeTest):
    def require_converter(self):
        config = (self.root / ROS_CONFIG).read_text()
        if not any(
            isinstance(test, ast.Compare) and any(
                isinstance(value, ast.Constant) and value.value == "INCLUDE_CONVERTER" for value in test.comparators
            )
            for test in ros_srcs_conditions(self.root)
        ):
            self.skipTest("the active ROS_SRCS does not recognize INCLUDE_CONVERTER")
        return config

    def replace_in_tree(self, path, old, new):
        text = (self.root / path).read_text()
        self.assertIn(old, text)
        self.write_tree(path, text.replace(old, new))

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
            node = self.node(self.read_graph(result), "DivideRequest.cc")
            self.assertIn(f"$(S)/{self.project_name}/Divide.srv", node["inputs"])
        else:
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("Unsupported ROS file: Divide.srv", plain_stderr(result))

    def require_services(self):
        if not ros_supports_services(self.root):
            self.skipTest("the active ROS_SRCS does not accept services")
        return any(
            isinstance(test, ast.Compare) and isinstance(test.left, ast.Call)
            and any(isinstance(arg, ast.Constant) and arg.value == "_ROS_SPLIT_GENERATION" for arg in test.left.args)
            for test in ros_srcs_conditions(self.root)
        )

    def test_service_generation_and_archive_members(self):
        split_supported = self.require_services()
        self.write("ya.make", """ROS_LIBRARY(sensor)
ONLY_TAGS(CPP_ROS PY3_CPP_ROS PY3_ROS GO_ROS)
ENABLE(ROS_PURE_PY)
ROS_SRCS(Reading.msg api/Query.srv)
IF (CPP_ROS)
    SRCS(client.cpp)
ENDIF()
END()
""")
        self.write("Reading.msg", "int32 value\n")
        self.write("api/Query.srv", "int32 question\n---\nint32 answer\n")
        self.write("client.cpp", f'#include "{self.project_name}/Query.h"\n')
        build = f"$(B)/{self.project_name}/"
        source = f"$(S)/{self.project_name}/api/Query.srv"
        stems = ("QueryRequest", "QueryResponse")
        service_outputs = {"Query.h", *(stem + ext for stem in stems for ext in (".h", ".cc"))}
        for split in (False, True) if split_supported else (False,):
            with self.subTest(split=split):
                graph = self.graph(f"-D_ROS_SPLIT_GENERATION={'yes' if split else 'no'}")
                outputs = {out.removeprefix(build) for node in graph["graph"] for out in node["outputs"]
                           if out.startswith(build + "Query")}
                self.assertEqual(outputs, service_outputs | {stem + ".cc.o" for stem in stems})
                for output in sorted(service_outputs):
                    node = self.node(graph, output)
                    expected = {output} if split else service_outputs
                    self.assertCountEqual(node["outputs"], [build + name for name in expected])
                    args, = self.generator_args(graph, node, source)
                    self.assertEqual(args[1:3], ["--language", "cpp"])
                    if split:
                        self.assertEqual(args[args.index("--output-file") + 1], output)
                    else:
                        self.assertNotIn("--output-file", args)

                consumer = self.node(graph, "client.cpp.o")
                headers = {"Query.h", *(stem + ".h" for stem in stems)} if split else {"Query.h"}
                self.assert_service_inputs(graph, consumer, build, headers)
                self.assertIn(SERVICE_TRAITS, consumer["inputs"])
                for stem in stems:
                    compiled = self.node(graph, stem + ".cc.o")
                    headers = {stem + ".h"} if split else {"Query.h"}
                    self.assert_service_inputs(graph, compiled, build, {stem + ".cc", *headers})
                    self.assertEqual(SERVICE_TRAITS in compiled["inputs"], not split)

                for archive, members in (("libsensor.a", {"client.cpp.o", *(stem + ".cc.o" for stem in stems)}),
                                         ("libsensor.global.a", {"Reading.cc.o"})):
                    node = self.node(graph, archive)
                    self.assert_service_inputs(graph, node, build, members)
                    args, = [cmd["cmd_args"] for cmd in node["cmds"]
                             if any(arg.endswith("/link_lib.py") for arg in cmd["cmd_args"])]
                    self.assertCountEqual(
                        [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in args if arg.endswith(".o")],
                        [build + member for member in members],
                    )

                args, = self.generator_args(graph, self.node(graph, "srv/_Query.py"), source)
                self.assertEqual(args[1:3], ["--language", "python"])
                reading = f"$(S)/{self.project_name}/Reading.msg"
                for output, lang in (("Reading.py.h", "python_cpp_bindings"), ("msg/_Reading.py", "python"),
                                     ("Reading.go", "golang")):
                    args, = self.generator_args(graph, self.node(graph, output), reading)
                    self.assertEqual(args[1:3], ["--language", lang])
                bindings = self.node(graph, "Reading.py.h")["uid"] == self.node(graph, "Reading.py.cc")["uid"]
                self.assertEqual(bindings, not split)

    def assert_service_inputs(self, graph, node, build, outputs):
        self.assertEqual({out.removeprefix(build) for out in node["inputs"] if out.startswith(build)}, outputs)
        producers = {self.node(graph, out)["uid"] for out in outputs}
        self.assertTrue(producers <= set(node["deps"]))

    def test_typed_service_generation_and_header_inputs(self):
        self.write("ya.make", """ROS_LIBRARY(sensor)
ONLY_TAGS(CPP_ROS)
ROS_SRCS(api/Query.srv Reading.msg Result.msg Unused.msg)
SRCS(client.cpp)
END()
""")
        self.write("api/Query.srv", "Reading reading\n---\nResult result\n")
        for name in ("Reading", "Result", "Unused"):
            self.write(name + ".msg", "int32 value\n")
        self.write("client.cpp", f'#include "{self.project_name}/Query.h"\n')

        if not ros_supports_services(self.root):
            result = self.make()
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("Unsupported ROS file: api/Query.srv", plain_stderr(result))
            return

        split_supported = self.require_services()
        for split in (False, True) if split_supported else (False,):
            with self.subTest(split=split):
                self.assert_typed_service_graph(split)

        if split_supported:
            # The same output names can be passed directly to the configured commands.
            self.replace_in_tree(
                ROS_PLUGIN,
                '_generate_cpp_message(unit, source, name + "Request", service=True)',
                '_generate_file(unit, source, "cpp", name + "Request.h", "_ROS_HEADER_INCLUDES")\n'
                '        _generate_file(unit, source, "cpp", name + "Request.cc", "_ROS_SOURCE_INCLUDES", '
                '[name + "Request.h"])',
            )
            with self.subTest(split=True, explicit_output_names=True):
                self.assert_typed_service_graph(split=True)

    def assert_typed_service_graph(self, split):
        graph = self.graph(f"-D_ROS_SPLIT_GENERATION={'yes' if split else 'no'}")
        build = f"$(B)/{self.project_name}/"
        source = f"$(S)/{self.project_name}/"
        parts = ("QueryRequest", "QueryResponse")
        service_outputs = ("Query.h", *(part + suffix for part in parts for suffix in (".h", ".cc")))
        for output in service_outputs if split else ("Query.h",):
            node = self.node(graph, output)
            self.assertEqual({name.removeprefix(source) for name in node["inputs"] if name.startswith(source)},
                             {"api/Query.srv", "Reading.msg", "Result.msg"})

        # The ROS scanner collects types from both halves of the service.
        message_inputs = {"Reading.h", "Result.h"}
        if not split:
            message_inputs.update(("Reading.cc", "Result.cc"))
        wrapper_inputs = {"Query.h", *message_inputs}
        if split:
            wrapper_inputs.update(part + ".h" for part in parts)
        self.assert_service_inputs(graph, self.node(graph, "client.cpp.o"), build, wrapper_inputs)
        for part in parts:
            header = part + ".h" if split else "Query.h"
            self.assert_service_inputs(graph, self.node(graph, part + ".cc.o"), build,
                                       {part + ".cc", header, *message_inputs})

    def test_service_rejects_zero_copy_and_converter_modifiers(self):
        split_supported = self.require_services()
        self.write("Query.srv", "int32 question\n---\nint32 answer\n")
        modifiers = ("ZERO_COPY", "INCLUDE_CONVERTER", "INCLUDE_CONVERTER ZERO_COPY") if split_supported else ("ZERO_COPY",)
        for modifier in modifiers:
            with self.subTest(modifier=modifier):
                self.write("ya.make", "ROS_LIBRARY(sensor)\nONLY_TAGS(CPP_ROS)\n"
                           f"ROS_SRCS({modifier} Query.srv invalid.ros)\nEND()\n")
                errors = plain_stderr(self.make("-k"))
                if split_supported:
                    self.assertIn("ZERO_COPY and INCLUDE_CONVERTER for .srv files are not allowed", errors)
                    self.assertNotIn("Unsupported ROS file: invalid.ros", errors)
                else:
                    self.assertIn("ZERO_COPY for .srv file is not allowed", errors)
                    self.assertIn("Unsupported ROS file: invalid.ros", errors)

    def test_service_command_does_not_change_ros_srcs(self):
        if ros_supports_services(self.root):
            self.skipTest("the active ROS_SRCS accepts services")
        config = (self.root / ROS_CONFIG).read_text()
        self.assertNotIn("macro ROS_SRV_CMD(", config)
        self.write_tree(ROS_CONFIG, config + "\nmacro ROS_SRV_CMD(SRC) {\n    .CMD=$_ROS_MSG_CMDLINE\n}\n")
        self.write("ya.make", "ROS_LIBRARY(instrument)\nONLY_TAGS(CPP_ROS)\nROS_SRCS(Measure.srv)\nEND()\n")
        self.write("Measure.srv", "int32 value\n---\nint32 result\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Unsupported ROS file: Measure.srv", plain_stderr(result))

    def test_split_converter_ignores_the_grouped_command_signature(self):
        self.require_converter()
        self.replace_in_tree(ROS_CONFIG, "macro ROS_ZERO_COPY_MSG_CMD(SRC, Options...)", "macro ROS_ZERO_COPY_MSG_CMD(SRC)")
        self.write_cpp_messages(
            "wire", "ROS_SRCS(INCLUDE_CONVERTER ZERO_COPY msg/Counter.msg)",
            (("Counter", "int32 value"),), (("read_counter", "Counter.h"),),
        )
        graph = self.graph()
        node = self.node(graph, "wire/Counter.h")
        source = f"$(S)/{self.project_name}/wire/msg/Counter.msg"
        args, = self.generator_args(graph, node, source)
        self.assertIn("--include-ros-converter", args)
        self.assert_header_inputs(graph, "read_counter", "wire", {
            "Counter.h", "Counter_ros_converter.h", "Counter_zero_copy.h",
        })

    def test_split_converter_keyword_comes_from_the_registered_plugin(self):
        self.require_converter()
        self.replace_in_tree(ROS_PLUGIN, 'if arg == "INCLUDE_CONVERTER":', 'if arg == "WITH_CONVERTER":')
        self.replace_in_tree(ROS_PLUGIN, "_generate_separate_files(", "_generate_message_outputs(")
        self.write_cpp_messages(
            "wire", "ROS_SRCS(ZERO_COPY WITH_CONVERTER msg/Gauge.msg ZERO_COPY msg/Level.msg)",
            (("Gauge", "Level level"), ("Level", "int32 value")), (("read_gauge", "Gauge.h"),),
        )
        graph = self.graph()
        for name, enabled in (("Gauge", True), ("Level", False)):
            node = self.node(graph, f"wire/{name}.h")
            source = f"$(S)/{self.project_name}/wire/msg/{name}.msg"
            args, = self.generator_args(graph, node, source)
            self.assertEqual("--include-ros-converter" in args, enabled)
        self.write("ya.make", (self.project / "ya.make").read_text().replace("WITH_CONVERTER", "INCLUDE_CONVERTER"))
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Unsupported ROS file: INCLUDE_CONVERTER", plain_stderr(result))

    def write_generator_configuration(self, command, output):
        old_root = "--third-party-root $ARCADIA_ROOT/sdg/sdc/third_party_root/ros"
        config = (self.root / ROS_CONFIG).read_text()
        self.assertIn(old_root, config)
        config = config.replace(old_root, f"--third-party-root $ARCADIA_ROOT/{self.project_name}/vendor")
        extra_input = "${hide;input:ROS_GENERATOR_CONFIG}"
        extra_include = f'${{hide;output_include:"{self.project_name}/vendor/format.h"}}'
        self.assertEqual(config.count(command + "\n"), 1)
        self.write_tree(ROS_CONFIG, f"ROS_GENERATOR_CONFIG=$B/{self.project_name}/generator.cfg\n" +
                        config.replace(command + "\n", f"{command} {extra_input} {extra_include} {output}\n"))
        self.write("vendor/generator.cfg", "format=plain\n")
        self.write("vendor/format.h", "#pragma once\n")

    def assert_configured_generator(self, graph, name, extra, consumer):
        prefix = f"$(B)/{self.project_name}/wire/"
        node = self.node(graph, f"wire/{name}.h")
        source = f"$(S)/{self.project_name}/wire/msg/{name}.msg"
        args, = self.generator_args(graph, node, source)
        self.assertEqual(args[args.index("--third-party-root") + 1], f"$(S)/{self.project_name}/vendor")
        self.assertIn(f"$(B)/{self.project_name}/generator.cfg", node["inputs"])
        self.assertIn(self.node(graph, "generator.cfg")["uid"], node["deps"])
        self.assertIn(prefix + extra, node["outputs"])
        self.assertEqual(self.node(graph, f"wire/{extra}")["uid"], node["uid"])
        compiled = self.node(graph, consumer + ".cpp.o")
        self.assertIn(prefix + extra, compiled["inputs"])
        self.assertIn(f"$(S)/{self.project_name}/vendor/format.h", compiled["inputs"])
        self.assertIn(node["uid"], compiled["deps"])

    def test_split_generator_uses_its_configured_command(self):
        self.require_converter()
        self.write_generator_configuration(
            "    .CMD=$_ROS_SINGLE_FILE_CMDLINE ${hide;output:Output}",
            "${hide;output;suf=.extra.h:Output}",
        )
        self.write_cpp_messages(
            "wire", "ROS_SRCS(msg/Counter.msg)\nCOPY_FILE(vendor/generator.cfg generator.cfg)",
            (("Counter", "int32 value"),),
            (("read_counter", "Counter.h.extra.h"),),
        )
        self.assert_configured_generator(self.graph(), "Counter", "Counter.h.extra.h", "read_counter")

    def test_grouped_generator_uses_its_configured_command(self):
        self.write_generator_configuration(
            "    .CMD=$_ROS_MSG_CMDLINE", "${hide;output;pre=$B/$_ROS_DIR/;suf=.extra.h;nopath;noext:SRC}",
        )
        self.write_cpp_messages(
            "wire", "ROS_SRCS(msg/Signal.msg)\nROS_MSG_CMD(msg/Status.msg)\nSRCS(msg/Direct.msg)\n"
            "COPY_FILE(vendor/generator.cfg generator.cfg)",
            tuple((name, "int32 value") for name in ("Signal", "Status", "Direct")),
            tuple(("read_" + name.lower(), name + ".extra.h") for name in ("Signal", "Status", "Direct")),
        )
        graph = self.graph("-D_ROS_SPLIT_GENERATION=no")
        for name in ("Signal", "Status", "Direct"):
            with self.subTest(message=name):
                self.assert_configured_generator(graph, name, name + ".extra.h", "read_" + name.lower())
