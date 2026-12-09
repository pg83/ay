import re

from tst.make.lib import MakeTest, PROJECT, xfail_on_ay

# ya puts on a link every generated file the declared headers of its peers include; the
# comparison with ya drops the generated headers and sources (h, hpp, inc, pch, cc, cpp)
# from the reference links (refLinkPrunedExts, dev/norm/normalize.go), and ay leaves them
# out on purpose. The other generated files (.inl, .ipp ...) reach the link on both.
LINK_HEADERS = "ay leaves generated headers and sources off a link: the comparison with ya drops them"


class PeerIncludeLinkInputsTest(MakeTest):
    def test_search_only_headers_do_not_retry_initially_missing_generated_includes(self):
        project = self.project_name
        self.write("shared/public.h", f"#include <{project}/generated/value.h>\n")
        for directory in ("first", "later"):
            peers = f"PEERDIR({project}/generated)\n" if directory == "later" else ""
            self.write(f"{directory}/ya.make", f"""LIBRARY()
{peers}SRCS(native.cpp ${{ARCADIA_ROOT}}/{project}/shared/public.h)
END()
""")
            self.write(f"{directory}/native.cpp", f"int {directory}() {{ return 42; }}\n")
        self.write("generated/ya.make", """LIBRARY()
COPY_FILE(seed.h value.h)
SRCS(native.cpp)
END()
""")
        self.write("generated/seed.h", "#pragma once\n")
        self.write("generated/native.cpp", f"#include <{project}/generated/value.h>\nint generated;\n")
        self.write("tool/ya.make", f"""PY3_PROGRAM(tool)
PY_SRCS(MAIN main.py)
PEERDIR({project}/first {project}/later)
END()
""")
        self.write("tool/main.py", "print(42)\n")
        self.write("consumer/ya.make", f"""LIBRARY()
RUN_PROGRAM({project}/tool STDOUT generated.cpp)
END()
""")
        self.write("ya.make", "RECURSE(consumer)\n")

        graph = self.graph("-k", "--target-platform=default-linux-x86_64")
        link = self.node(graph, "tool/tool")
        consumer = self.node(graph, "consumer/generated.cpp")
        self.assertIn(link["uid"], consumer["deps"])
        header = self.node(graph, "generated/value.h")
        compiled = self.node(graph, "generated/native.cpp.pic.o")
        self.assertIn(header["uid"], compiled["deps"])
        self.assertEqual(
            (header["outputs"][0] in link["inputs"], header["uid"] in link["deps"]),
            (False, False),
        )

    def write_peers(self):
        self.write("middle/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
PEERDIR({PROJECT}/api)
SRCS(middle.cpp)
END()
""")
        self.write("middle/middle.cpp", "int middle;\n")
        self.write("api/api.cpp", '#include "api.hpp"\nint api;\n')
        self.write("api/api.hpp", '#include "facade.hpp"\n')
        self.write("bundle/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
PEERDIR({PROJECT}/bundle/gen)
ADDINCL(GLOBAL ${{CMAKE_CURRENT_BINARY_DIR}})
PREPARE_INDUCED_DEPS(DEPS h+cpp ${{CMAKE_CURRENT_BINARY_DIR}}/selected.inl)
RUN_PYTHON3(unpack.py IN ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/bundle/gen/data.tar
    OUT facade.hpp generated.cpp OUT_NOAUTO selected.inl spare.inl INDUCED_DEPS $DEPS)
END()
""")
        self.write("bundle/unpack.py", "# Graph-only extraction fixture\n")
        self.write("bundle/gen/ya.make", "GEN_LIBRARY()\nRUN_PYTHON3(pack.py OUT_NOAUTO manifest data.tar)\nEND()\n")
        self.write("bundle/gen/pack.py", "# Graph-only archive fixture\n")

    def write_api(self, declared):
        header = " api.hpp" if declared else ""
        self.write("api/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
PEERDIR({PROJECT}/bundle)
SRCS(api.cpp{header})
END()
""")

    def producer(self, graph, *outputs):
        node = self.node(graph, outputs[0])
        self.assertCountEqual(node["outputs"], [f"$(B)/{PROJECT}/{output}" for output in outputs])
        return node

    def assert_input_edge(self, consumer, producer, *outputs):
        self.assertIn(producer["uid"], consumer["deps"])
        for output in outputs:
            self.assertIn(f"$(B)/{PROJECT}/{output}", consumer["inputs"])

    def unpack_producer(self, graph):
        unpack = self.producer(
            graph, "bundle/selected.inl", "bundle/facade.hpp", "bundle/generated.cpp", "bundle/spare.inl",
        )
        self.assertEqual(unpack["outputs"][0], f"$(B)/{PROJECT}/bundle/facade.hpp")
        pack = self.node(graph, "bundle/gen/data.tar")
        self.assertEqual(pack["outputs"], [f"$(B)/{PROJECT}/bundle/gen/{name}" for name in ("manifest", "data.tar")])
        self.assert_input_edge(unpack, pack, "bundle/gen/manifest", "bundle/gen/data.tar")
        return unpack

    def assert_search_inputs(self, consumer, unpack, expected):
        included = {f"$(B)/{PROJECT}/bundle/{name}" for name in ("facade.hpp", "selected.inl")}
        self.assertEqual(
            (set(unpack["outputs"]).intersection(consumer["inputs"]), unpack["uid"] in consumer["deps"]),
            (included if expected else set(), expected),
            consumer["outputs"],
        )

    def assert_native_archive_inputs(self, graph, consumer, unpack):
        for peer in ("middle", "api", "bundle"):
            output = f"{peer}/lib{PROJECT}-{peer}.a"
            archive = self.producer(graph, output)
            self.assert_input_edge(consumer, archive, output)
            self.assert_search_inputs(archive, unpack, False)

    @xfail_on_ay(LINK_HEADERS)
    def test_declared_peer_header_passes_generated_includes_to_link(self):
        self.write_peers()
        self.write("ya.make", f"""\
PROGRAM(driver)
NO_PLATFORM()
PEERDIR({PROJECT}/middle)
SRCS(driver.cpp)
END()
""")
        self.write("driver.cpp", "int main() { return 0; }\n")

        for declared in (False, True):
            with self.subTest(declared=declared):
                self.write_api(declared)
                graph = self.graph("--target-platform=default-linux-x86_64")
                unpack = self.unpack_producer(graph)
                compiled = self.producer(graph, "api/api.cpp.o")
                self.assert_search_inputs(compiled, unpack, True)

                api_archive = self.producer(graph, f"api/lib{PROJECT}-api.a")
                self.assertEqual(api_archive["kv"]["p"], "AR")
                self.assert_input_edge(api_archive, compiled, "api/api.cpp.o")
                self.assert_search_inputs(api_archive, unpack, False)

                link = self.node(graph, "driver")
                self.assert_search_inputs(link, unpack, declared)
                selected = f"$(B)/{PROJECT}/bundle/selected.inl"
                for command in link["cmds"]:
                    args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
                    self.assertFalse(any(selected in arg for arg in args))

    @xfail_on_ay(LINK_HEADERS)
    def test_build_from_search_inputs_reach_the_go_archive(self):
        self.write_peers()
        self.write("ya.make", f"""\
GO_LIBRARY(driver)
PEERDIR({PROJECT}/middle)
CGO_SRCS(bridge.go)
END()
""")
        self.write("bridge.go", '''\
package driver
/* static int value() { return 42; } */
import "C"

func value() int { return int(C.value()) }
''')

        for declared in (False, True):
            with self.subTest(declared=declared):
                self.write_api(declared)
                graph = self.graph("--target-platform=default-linux-x86_64", "-DGO_VET=no")
                unpack = self.unpack_producer(graph)
                archive = self.producer(graph, "driver.a")
                self.assertEqual(archive["kv"]["p"], "GO")
                self.assertIn(archive["uid"], graph["result"])
                self.assert_native_archive_inputs(graph, archive, unpack)

                cgo = self.producer(
                    graph, "bridge.cgo1.go", "bridge.cgo2.c",
                    "_cgo_export.h", "_cgo_export.c", "_cgo_gotypes.go", "_cgo_main.c",
                )
                cgo_import = self.producer(graph, "_cgo_import.go", "_cgo_main.c.o", "_cgo_.o")
                self.assert_input_edge(cgo_import, cgo, "_cgo_export.h", "_cgo_main.c")
                self.assert_input_edge(archive, cgo, "bridge.cgo1.go", "_cgo_gotypes.go")
                self.assert_input_edge(archive, cgo_import, "_cgo_import.go", "_cgo_main.c.o")
                self.assert_search_inputs(cgo, unpack, False)
                self.assert_search_inputs(cgo_import, unpack, False)

                for source in ("bridge.cgo2.c", "_cgo_export.c"):
                    output = f"{source}.o"
                    compiled = self.producer(graph, output)
                    self.assert_input_edge(compiled, cgo, source)
                    self.assert_input_edge(cgo_import, compiled, output)
                    self.assert_input_edge(archive, compiled, output)
                    self.assert_search_inputs(compiled, unpack, False)

                self.assert_search_inputs(archive, unpack, declared)

    @xfail_on_ay(LINK_HEADERS)
    def test_build_from_search_inputs_follow_the_configured_module_command(self):
        config_path = "build/conf/project_specific/yql_udf.conf"
        source = self.root / config_path
        config = source.read_text() if source.is_file() else ""

        display = r'(?m)^([ \t]*LINK_FAT_OBJECT[ \t]*=(?:.*\\[ \t]*\n)*.*\bkv:[ \t]*"p[ \t]+)LD(?=")'
        config, changed = re.subn(display, r"\g<1>AR", config)
        self.assertEqual(changed, 1, "expected an LD display label on the configured LINK_FAT_OBJECT command")
        self.write_tree(config_path, config)
        self.write_peers()
        self.write_api(declared=True)
        self.write("ya.make", f"""\
YQL_INTERNALIZED_LIBRARY_FAT(driver)
YQL_EXPORT_SYMBOLS(driver)
PEERDIR({PROJECT}/middle)
SRCS(driver.cpp)
END()
""")
        self.write("driver.cpp", 'extern "C" int driver() { return 0; }\n')

        graph = self.graph("--target-platform=default-linux-x86_64")
        unpack = self.unpack_producer(graph)
        archive = self.producer(graph, "driver.a", "driver_internalized.a")
        self.assertIs(archive, self.node(graph, "driver_internalized.a"))
        self.assertEqual(archive["kv"]["p"], "AR")
        self.assert_native_archive_inputs(graph, archive, unpack)

        compiled = self.producer(graph, "driver.cpp.pic.o")
        self.assert_input_edge(archive, compiled, "driver.cpp.pic.o")
        self.assert_search_inputs(compiled, unpack, False)
        self.assert_search_inputs(archive, unpack, True)

    @xfail_on_ay(LINK_HEADERS)
    def test_build_from_search_follows_a_peer_include_resolved_by_compilation(self):
        self.write("ya.make", f"""\
PROGRAM(driver)
NO_PLATFORM()
PEERDIR({PROJECT}/bundle)
SRCS(driver.cpp)
END()
""")
        self.write("driver.cpp", "int main() { return 0; }\n")
        self.write("bundle/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
PEERDIR({PROJECT}/bundle/api)
SRCS(use.cpp)
RUN_PYTHON3(generate.py OUT api/generated.cpp api/facade.hpp OUT_NOAUTO api/spare.hpp)
END()
""")
        self.write("bundle/generate.py", "# Graph-only generator\n")
        self.write("bundle/api/api.cpp", "int api;\n")
        self.write("bundle/api/api.hpp", f"#include <{PROJECT}/bundle/api/facade.hpp>\n")

        for declared, compiled in ((False, True), (True, False), (True, True)):
            with self.subTest(declared=declared, compiled=compiled):
                header = " api.hpp" if declared else ""
                self.write("bundle/api/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
SRCS(api.cpp{header})
END()
""")
                include = f"#include <{PROJECT}/bundle/api/api.hpp>\n" if compiled else ""
                self.write("bundle/use.cpp", include + "int use;\n")
                graph = self.graph("--target-platform=default-linux-x86_64")
                output = f"$(B)/{PROJECT}/bundle/api"
                source, facade, spare = (f"{output}/{name}" for name in ("generated.cpp", "facade.hpp", "spare.hpp"))
                producer = self.node(graph, "bundle/api/facade.hpp")
                self.assertEqual(producer["outputs"], [source, facade, spare])
                obj = self.node(graph, "bundle/use.cpp.o")
                self.assertEqual(facade in obj["inputs"], compiled)
                self.assertEqual(producer["uid"] in obj["deps"], compiled)

                link = self.node(graph, "driver")
                included = declared and compiled
                self.assertEqual(
                    (source in link["inputs"], facade in link["inputs"], producer["uid"] in link["deps"]),
                    (included, included, included),
                )
                self.assertNotIn(spare, link["inputs"])
                for command in link["cmds"]:
                    args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
                    self.assertFalse(any(source in arg or facade in arg for arg in args))

    @xfail_on_ay(LINK_HEADERS)
    def test_udf_build_from_uses_the_peer_proto_producer(self):
        self.write("ya.make", f"""\
YQL_UDF(driver)
YQL_ABI_VERSION(2 38 0)
PEERDIR({PROJECT}/sdk)
SRCS(driver.cpp)
END()
""")
        self.write("driver.cpp", 'extern "C" int driver() { return 0; }\n')
        self.write("types/ya.make", "PROTO_LIBRARY()\nSRCS(token.proto)\nEND()\n")
        self.write("types/token.proto", 'syntax = "proto3";\nmessage Token {}\n')
        self.write("sdk/sdk.cpp", '#include "sdk.hpp"\nint sdk;\n')
        self.write("sdk/sdk.hpp", f"#include <{PROJECT}/types/token.pb.h>\n")

        header = f"$(B)/{PROJECT}/types/token.pb.h"
        source = f"$(B)/{PROJECT}/types/token.pb.cc"
        for declared in (False, True):
            with self.subTest(declared=declared):
                sdk_header = " sdk.hpp" if declared else ""
                self.write("sdk/ya.make", f"""\
LIBRARY()
PEERDIR({PROJECT}/types)
SRCS(sdk.cpp{sdk_header})
END()
""")
                graph = self.graph("--target-platform=default-linux-x86_64")
                compiled = self.node(graph, "sdk/sdk.cpp.pic.o")
                self.assertIn(header, compiled["inputs"])
                producers = {node["uid"] for node in graph["graph"] if header in node["outputs"]}
                selected = producers.intersection(compiled["deps"])
                self.assertEqual(len(selected), 1)

                link = self.node(graph, "libdriver.so")
                self.assertEqual(header in link["inputs"], declared)
                self.assertEqual(producers.intersection(link["deps"]), selected if declared else set())
                self.assertNotIn(source, link["inputs"])
