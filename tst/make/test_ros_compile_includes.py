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

    def test_explicit_build_directories_are_unique_within_each_scope(self):
        project = self.project_name
        build = "${ARCADIA_BUILD_ROOT}/" + project
        self.write("ya.make", f"""LIBRARY()
PEERDIR({project}/native {project}/normalized {project}/wire)
SRCS(client.cpp)
END()
RECURSE(native native/peer normalized normalized/peer wire wire/peer)
""")
        self.write("client.cpp", "int client;\n")
        for directory in ("native", "normalized", "wire"):
            own = f"{build}/{directory}"
            library = "LIBRARY()"
            peer_library = library
            sources = "SRCS(native.cpp)"
            if directory == "wire":
                library = "ROS_LIBRARY(wire)\nONLY_TAGS(CPP_ROS PY3_CPP_ROS)"
                peer_library = "ROS_LIBRARY(peer)\nONLY_TAGS(CPP_ROS PY3_CPP_ROS)"
                sources = "IF(PY3_CPP_ROS)\nSRCS(bindings.cpp)\nELSE()\nSRCS(native.cpp)\nENDIF()"
                self.write("wire/bindings.cpp", "int bindings;\n")

            self.write(f"{directory}/ya.make", f"""{library}
PEERDIR({project}/{directory}/peer)
ADDINCL(GLOBAL {own} GLOBAL {own}/.)
ADDINCL(GLOBAL {own}/own)
{sources}
END()
""")
            self.write(f"{directory}/native.cpp", "int native;\n")
            exported = f"{own}/peer/.." if directory == "normalized" else own
            self.write(f"{directory}/peer/ya.make", f"""{peer_library}
ADDINCL(GLOBAL {own}/peer/first GLOBAL {exported} {own}/peer/private)
END()
""")

        graph = self.graph()
        client_dirs = []
        for directory in ("native", "normalized", "wire"):
            own = f"/{directory}"
            first = f"{own}/peer/first"
            with self.subTest(directory=directory):
                self.assert_compile_includes(graph, f"{directory}/native.cpp.o", own, f"{own}/own", first, own)
            client_dirs.extend((own, f"{own}/own", first))
        self.assert_compile_includes(graph, "wire/bindings.cpp.o", "/wire", "/wire/own", "/wire", "/wire/own", "/wire/peer/first")
        self.assert_compile_includes(graph, "client.cpp.o", *client_dirs)

    def test_archive_output_include_propagates_from_its_owner(self):
        project = self.project_name
        build = "${ARCADIA_BUILD_ROOT}/" + project
        self.write("ya.make", f"LIBRARY()\nPEERDIR({project}/reader)\nSRCS(client.cpp)\nEND()\nRECURSE(reader reader/peer)\n")
        self.write("client.cpp", "int client;\n")
        self.write("reader/ya.make", f"""LIBRARY()
PEERDIR({project}/reader/peer)
ADDINCL(GLOBAL {build}/reader {build}/reader/copied)
SRCS(native.cpp)
END()
""")
        self.write("reader/native.cpp", "#include <bundle.inc>\n")
        self.write("reader/peer/seed.txt", "payload\n")
        self.write("reader/peer/ya.make", f"""LIBRARY()
ADDINCL(GLOBAL {build}/reader/peer)
ARCHIVE(NAME {build}/reader/bundle.inc seed.txt)
COPY_FILE(seed.txt {build}/reader/copied/plain.inc)
END()
""")

        graph = self.graph()
        native = self.assert_compile_includes(graph, "reader/native.cpp.o", "/reader", "/reader/copied", "/reader/peer", "/reader")
        archive = self.node(graph, "reader/bundle.inc")
        self.assertIn(f"$(B)/{project}/reader/bundle.inc", native["inputs"])
        self.assertIn(archive["uid"], native["deps"])
        self.assert_compile_includes(graph, "client.cpp.o", "/reader", "/reader/peer")

    def test_explicit_local_scope_uses_the_same_rule_as_default_scope(self):
        project = self.project_name
        build = "${ARCADIA_BUILD_ROOT}/" + project
        self.write("ya.make", f"LIBRARY()\nPEERDIR({project}/peer)\nSRCS(client.cpp)\nEND()\nRECURSE(peer)\n")
        self.write("client.cpp", "int client;\n")
        self.write("peer/ya.make", f"""LIBRARY()
ADDINCL(LOCAL {build}/peer/private GLOBAL LOCAL {build}/peer/exported {build}/peer/default)
SRCS(native.cpp)
END()
""")
        self.write("peer/native.cpp", "int native;\n")

        graph = self.graph()
        self.assert_compile_includes(graph, "peer/native.cpp.o", "/peer/private", "/peer/exported", "/peer/default")
        self.assert_compile_includes(graph, "client.cpp.o", "/peer/exported")
