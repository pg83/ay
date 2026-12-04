from tst.make.lib import MakeTest


class RosCompileIncludesTest(MakeTest):
    def ros_library(self, directory, body):
        package = directory.rsplit("/", 1)[-1]
        self.write(f"{directory}/ya.make", f"ROS_LIBRARY({package})\nONLY_TAGS(CPP_ROS)\n{body}\nEND()\n")

    def assert_compile_includes(self, graph, output, *directories):
        node = self.node(graph, output)
        prefix = f"-I$(B)/{self.project_name}"
        flags = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in node["cmds"][0]["cmd_args"]]
        self.assertEqual(
            [flag for flag in flags if flag == prefix or flag.startswith(prefix + "/")],
            [prefix + directory for directory in directories],
            output,
        )
        return node

    def check_peer_includes(self, *flags):
        project = self.project_name
        self.write("ya.make", f"LIBRARY()\nPEERDIR({project}/wire)\nSRCS(client.cpp)\nEND()\nRECURSE(wire)\n")
        self.write("client.cpp", "#include <Packet.h>\n")
        self.ros_library("wire", f"""PEERDIR({project}/wire/codec {project}/support)
ROS_DIR({project}/wire)
ROS_SRCS(Packet.msg ZERO_COPY Batch.msg)
SRCS(native.cpp)""")
        self.write("wire/Packet.msg", "int32 value\n")
        self.write("wire/Batch.msg", "int32 value\n")
        self.write("wire/native.cpp", "#include <Packet.h>\n")
        self.ros_library("wire/codec", f"ROS_DIR({project}/wire/codec)\nROS_SRCS(Sample.msg)")
        self.write("wire/codec/Sample.msg", "int32 value\n")
        self.ros_library("support", f"ADDINCL(GLOBAL ${{ARCADIA_BUILD_ROOT}}/{project}/support)")

        graph = self.graph(*flags)
        for output in ("Packet.cc.o", "Batch.cc.o", "Batch_zero_copy.cc.o", "native.cpp.o"):
            with self.subTest(output=output):
                self.assert_compile_includes(graph, f"wire/{output}", "/wire", "", "/wire/codec", "/wire", "/support")
        consumer = self.assert_compile_includes(graph, "client.cpp.o", "/wire", "", "/wire/codec", "/support")
        self.assertIn(f"$(B)/{project}/wire/Packet.h", consumer["inputs"])

    def test_cpp_compiles_keep_the_peer_include_after_local_includes(self):
        self.check_peer_includes()

    def test_grouped_cpp_compiles_keep_the_peer_include(self):
        self.check_peer_includes("-D_ROS_SPLIT_GENERATION=no")

    def test_explicit_and_implicit_output_directories(self):
        project = self.project_name
        self.write("ya.make", "RECURSE(sensor implicit)\n")
        self.ros_library("sensor", f"""PEERDIR({project}/adapter)
ROS_DIR({project}/sensor/generated)
ADDINCL(GLOBAL ${{ARCADIA_BUILD_ROOT}}/{project}/support)
ROS_SRCS(Reading.msg)""")
        self.write("sensor/Reading.msg", "int32 value\n")
        self.ros_library("adapter", f"ROS_DIR({project}/sensor/generated/adapter)\nROS_SRCS(Adapter.msg)")
        self.write("adapter/Adapter.msg", "int32 value\n")
        self.ros_library("implicit", "ROS_SRCS(State.msg)")
        self.write("implicit/State.msg", "int32 value\n")

        graph = self.graph()
        self.assert_compile_includes(graph, "implicit/State.cc.o")
        self.assert_compile_includes(
            graph, "sensor/_/generated/Reading.cc.o",
            "/sensor/generated", "/sensor", "/support", "/sensor/generated/adapter", "/sensor/generated",
        )
