import re

from tst.make.lib import MakeTest, PROJECT


class ProtoPluginInducedIncludesTest(MakeTest):
    def tool(self, name, declarations=""):
        self.write(f"tools/{name}/ya.make", f"PROGRAM({name})\nSRCS(main.cpp)\n{declarations}\nEND()\n")
        self.write(f"tools/{name}/main.cpp", "int main() { return 0; }\n")

    def library(self, declarations=""):
        self.write("ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
ADDINCL(${{ARCADIA_BUILD_ROOT}}/{PROJECT})
CPP_PROTO_PLUGIN2(writer {PROJECT}/tools/writer .writer.hpp .writer.cc)
{declarations}
SRCS(answer.proto use_writer.cpp use_base.cpp plain.cpp)
END()
""")
        self.write("use_writer.cpp", '#include "answer.writer.hpp"\n')
        self.write("use_base.cpp", '#include "answer.pb.h"\n')
        self.write("plain.cpp", "int plain;\n")

    def schema(self, imports=""):
        self.write("answer.proto", f'syntax = "proto3";\n{imports}\nmessage Answer {{}}\n')

    def headers(self, *names):
        for name in names:
            self.write(f"includes/{name}.h", f'#include "{name}_leaf.h"\n')
            self.write(f"includes/{name}_leaf.h", "#pragma once\n")

    @staticmethod
    def paths(root, *paths):
        return {f"$({root})/{PROJECT}/{path}" for path in paths}

    def header_inputs(self, *names):
        return self.paths("S", *(f"includes/{name}{suffix}.h" for name in names for suffix in ("", "_leaf")))

    def check_inputs(self, node, expected):
        roots = (f"$(S)/{PROJECT}/", f"$(B)/{PROJECT}/")
        self.assertEqual({path for path in node["inputs"] if path.startswith(roots)}, expected)

    def check_compile_pair(self, graph):
        producer = self.node(graph, "answer.pb.h")
        native = self.node(graph, "answer.pb.cc.o")
        extra = self.node(graph, "answer.writer.cc.o")
        for node in (native, extra):
            self.assertIn(producer["uid"], node["deps"])
        native_inputs = set(native["inputs"]) - self.paths("B", "answer.pb.cc")
        extra_inputs = set(extra["inputs"]) - self.paths("B", "answer.writer.cc")
        self.assertEqual(sorted(native_inputs - extra_inputs)[:8], [])
        self.assertEqual(sorted(extra_inputs - native_inputs)[:8], [])

    def test_extra_source_has_the_native_protobuf_input_closure(self):
        self.tool("writer")
        self.library()
        self.schema()
        graph = self.graph()

        self.check_compile_pair(graph)
        for filename, outputs in (
            ("answer.pb.cc", ("answer.pb.h", "answer.pb.cc")),
            ("answer.writer.cc", ("answer.pb.h", "answer.writer.cc")),
        ):
            self.check_inputs(self.node(graph, filename + ".o"), self.paths("B", *outputs))
        self.check_inputs(self.node(graph, "plain.cpp.o"), self.paths("S", "plain.cpp"))

    def test_compiler_tool_declarations_supply_the_headers(self):
        self.tool("writer")
        self.library()
        self.schema()
        self.headers("manifest")
        self.write_tree(
            "contrib/tools/protoc/ya.make.induced_deps",
            f"INDUCED_DEPS(cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/manifest.h)\n",
        )
        self.write_tree("build/prebuilt/contrib/tools/protoc/plugins/cpp_styleguide/ya.make.induced_deps", "")
        graph = self.graph()
        compiler_inputs = set(self.node(graph, "plain.cpp.o")["inputs"]) - self.paths("S", "plain.cpp")

        for filename in ("answer.pb.cc", "answer.writer.cc"):
            with self.subTest(source=filename):
                node = self.node(graph, filename + ".o")
                self.assertCountEqual(
                    node["inputs"],
                    compiler_inputs | self.paths("B", filename, "answer.pb.h") | self.header_inputs("manifest"),
                )

    def test_tool_properties_follow_output_types_and_include_closure(self):
        self.tool("writer", f"""\
INDUCED_DEPS(h ${{ARCADIA_ROOT}}/{PROJECT}/includes/header_only.h)
INDUCED_DEPS(cpp ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/generated/for_source.h)
INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/shared.h)
INDUCED_DEPS(xscpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/xs_only.h)
INDUCED_DEPS(pyx ${{ARCADIA_ROOT}}/{PROJECT}/includes/pyx_only.h)
""")
        self.tool("annotator", f"INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/annotation.h)")
        self.library(f"""\
PEERDIR({PROJECT}/schemas)
PROTO_ADDINCL({PROJECT}/schemas)
CPP_PROTO_PLUGIN0(annotator {PROJECT}/tools/annotator)
RUN_PYTHON3(generate.py OUT_NOAUTO generated/for_source.h OUTPUT_INCLUDES ${{ARCADIA_ROOT}}/{PROJECT}/includes/top.h)
""")
        self.schema('import "middle.proto";')
        self.write("generate.py", "pass\n")
        self.write("schemas/ya.make", f"PROTO_LIBRARY()\nONLY_TAGS(CPP_PROTO)\nPROTO_ADDINCL({PROJECT}/schemas)\nSRCS(middle.proto leaf.proto)\nEND()\n")
        self.write("schemas/middle.proto", 'syntax = "proto3";\nimport "leaf.proto";\nmessage Middle {}\n')
        self.write("schemas/leaf.proto", 'syntax = "proto3";\nmessage Leaf {}\n')
        self.headers("top", "header_only", "shared", "xs_only", "pyx_only", "annotation")
        graph = self.graph()

        imported = self.paths("B", "answer.pb.h", "schemas/middle.pb.h", "schemas/leaf.pb.h")
        common = imported | self.header_inputs("shared", "annotation")
        for filename in ("answer.pb.cc", "answer.writer.cc"):
            with self.subTest(source=filename):
                node = self.node(graph, filename + ".o")
                self.check_inputs(
                    node, common | self.paths("B", filename, "generated/for_source.h") | self.header_inputs("top", "xs_only"),
                )
                self.assertIn(self.node(graph, "generated/for_source.h")["uid"], node["deps"])
        for filename, outputs in (("use_base.cpp", ()), ("use_writer.cpp", ("answer.writer.hpp",))):
            with self.subTest(source=filename):
                node = self.node(graph, filename + ".o")
                self.check_inputs(node, common | self.paths("B", *outputs) | self.paths("S", filename) | self.header_inputs("header_only"))
                for header in ("answer.pb.h", "schemas/middle.pb.h", "schemas/leaf.pb.h"):
                    self.assertIn(self.node(graph, header)["uid"], node["deps"])
        self.check_inputs(self.node(graph, "plain.cpp.o"), self.paths("S", "plain.cpp"))

    def check_typed_includes(self, declaration, proto_input):
        self.tool("writer")
        self.library(f"""\
PREPARE_INDUCED_DEPS(TO_HEADER h ${{ARCADIA_ROOT}}/{PROJECT}/includes/header_only.h)
PREPARE_INDUCED_DEPS(TO_SOURCE cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/source_only.h)
PREPARE_INDUCED_DEPS(TO_BOTH h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/shared.h)
{declaration}
""")
        self.headers("header_only", "source_only", "shared")
        graph = self.graph()

        self.check_inputs(self.node(graph, "answer.pb.h"), {proto_input} | self.paths("B", "tools/writer/writer"))
        for filename in ("answer.pb.cc", "answer.writer.cc"):
            with self.subTest(source=filename):
                self.check_inputs(
                    self.node(graph, filename + ".o"),
                    self.paths("B", filename, "answer.pb.h") | self.header_inputs("source_only", "shared"),
                )
        for filename, outputs in (("use_base.cpp", ()), ("use_writer.cpp", ("answer.writer.hpp",))):
            with self.subTest(source=filename):
                self.check_inputs(
                    self.node(graph, filename + ".o"),
                    self.paths("B", "answer.pb.h", *outputs) | self.paths("S", filename) | self.header_inputs("header_only", "shared"),
                )
        self.check_inputs(self.node(graph, "plain.cpp.o"), self.paths("S", "plain.cpp"))

        return graph

    def test_protoc_action_output_includes_are_routed_by_type(self):
        self.schema()
        self.check_typed_includes(
            "SET_APPEND(CPP_PROTO_OPTS $TO_HEADER $TO_SOURCE $TO_BOTH)", f"$(S)/{PROJECT}/answer.proto",
        )

    def test_module_variable_in_protoc_output_includes(self):
        self.tool("writer")
        self.library(rf"""
SET(HEADER_DEPS ${{ARCADIA_ROOT}}/{PROJECT}/includes/local.h ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/generated/extra.h)
SET_APPEND(CPP_PROTO_OPTS \${{hide;induced_deps=h:HEADER_DEPS}})
RUN_PYTHON3(generate.py OUT_NOAUTO generated/extra.h OUTPUT_INCLUDES ${{ARCADIA_ROOT}}/{PROJECT}/includes/extra.h)
GENERATE_ENUM_SERIALIZATION(answer.pb.h)
""")
        self.write("generate.py", "pass\n")
        self.schema()
        self.headers("local", "extra")
        graph = self.graph("-k")
        induced = self.header_inputs("local", "extra") | self.paths("B", "generated/extra.h")
        producer = self.node(graph, "answer.pb.h")
        generated = self.node(graph, "generated/extra.h")
        self.assertTrue(induced.isdisjoint(producer["inputs"]))
        self.assertNotIn(generated["uid"], producer["deps"])

        for output in ("use_base.cpp.o", "use_writer.cpp.o", "answer.pb.h_serialized.cpp"):
            with self.subTest(output=output):
                consumer = self.node(graph, output)
                self.assertIn(producer["uid"], consumer["deps"])
                self.assertIn(generated["uid"], consumer["deps"])
                self.assertEqual(induced - set(consumer["inputs"]), set())
        for output in ("answer.pb.cc.o", "answer.writer.cc.o", "plain.cpp.o"):
            with self.subTest(output=output):
                self.assertTrue(induced.isdisjoint(self.node(graph, output)["inputs"]))

    def test_imported_protoc_output_includes_follow_the_header(self):
        self.write("ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
PEERDIR({PROJECT}/schemas)
PROTO_ADDINCL({PROJECT}/schemas)
SRCS(answer.proto independent.proto)
END()
""")
        self.write("schemas/ya.make", rf"""
SET(UNUSED_HEADER ${{ARCADIA_ROOT}}/{PROJECT}/includes/unused.h)
SET_APPEND(UNUSED_PROTO_OPTS \${{hide;induced_deps=h:UNUSED_HEADER}})
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO PY3_PROTO)
SET(HEADER_DEPS ${{ARCADIA_ROOT}}/{PROJECT}/includes/imported.h)
IF(MODULE_TAG == PY3_PROTO)
    SET(OTHER_HEADER ${{ARCADIA_ROOT}}/{PROJECT}/includes/other_tag.h)
    SET_APPEND(CPP_PROTO_OPTS \${{hide;induced_deps=h:OTHER_HEADER}})
ENDIF()
SET_APPEND(CPP_PROTO_OPTS \${{hide;induced_deps=h:HEADER_DEPS}})
SRCS(dependency.proto)
END()
""")
        self.schema('import "dependency.proto";')
        self.write("independent.proto", 'syntax = "proto3";\nmessage Independent {}\n')
        self.write("schemas/dependency.proto", 'syntax = "proto3";\nmessage Dependency {}\n')
        self.headers("imported", "unused", "other_tag")
        graph = self.graph("-k")
        imported = self.node(graph, "schemas/dependency.pb.h")
        consumer = self.node(graph, "answer.pb.cc.o")
        independent = self.node(graph, "independent.pb.cc.o")
        self.assertIn(imported["uid"], consumer["deps"])
        self.assertIn(f"$(B)/{PROJECT}/schemas/dependency.pb.h", consumer["inputs"])
        self.assertEqual(self.header_inputs("imported") - set(consumer["inputs"]), set())
        inactive = self.header_inputs("unused", "other_tag")
        for node in (imported, consumer, independent):
            self.assertTrue(inactive.isdisjoint(node["inputs"]))
        self.assertTrue(self.header_inputs("imported").isdisjoint(independent["inputs"]))

    def test_generated_schema_passes_typed_includes_to_extra_outputs(self):
        self.write("generate.py", "pass\n")
        graph = self.check_typed_includes(
            "RUN_PYTHON3(generate.py OUT_NOAUTO answer.proto INDUCED_DEPS $TO_HEADER $TO_SOURCE $TO_BOTH)",
            f"$(B)/{PROJECT}/answer.proto",
        )
        self.check_inputs(self.node(graph, "answer.proto"), self.paths("S", "generate.py"))
        self.check_compile_pair(graph)

    def test_configured_plugin_action_owns_tool_options_and_properties(self):
        path = "build/conf/proto.conf"
        conf = (self.root / path).read_text()
        conf, count = re.subn(
            r"(?m)^    SET_APPEND\(CPP_PROTO_OPTS \$_PROTO_PLUGIN_ARGS_BASE\(\$NAME \$TOOL \$EXTRA_OUT_FLAG\)\)$",
            "    SET_APPEND(CPP_PROTO_OPTS $_E2E_CPP_PLUGIN_ACTION())",
            conf,
        )
        self.assertEqual(count, 1)
        self.write_tree(path, conf + rf"""
macro _E2E_CPP_PLUGIN_ACTION() {{
    .CMD=$_PROTO_PLUGIN_ARGS_BASE(configured {PROJECT}/tools/selected mode=configured level=2) \$_FMT_INDUCED_DEPS(cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/configured_source.h) \$_FMT_INDUCED_DEPS(h ${{ARCADIA_ROOT}}/{PROJECT}/includes/configured_header.h)
}}
""")
        self.tool("writer", f"INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/unused.h)")
        self.tool("selected", f"INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/includes/selected.h)")
        self.library()
        self.schema()
        self.headers("configured_source", "configured_header", "selected", "unused")
        graph = self.graph()

        producer = self.node(graph, "answer.writer.hpp")
        expected_tool = f"$(B)/{PROJECT}/tools/selected/selected"
        args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in producer["cmds"][0]["cmd_args"]]
        self.assertEqual([arg for arg in args if arg.startswith(("--plugin=protoc-gen-configured=", "--configured_"))], [
            f"--plugin=protoc-gen-configured={expected_tool}", "--configured_out=$(B)/",
            "--configured_opt=mode=configured", "--configured_opt=level=2",
        ])
        self.check_inputs(producer, self.paths("S", "answer.proto") | {expected_tool})
        self.assertIn(self.node(graph, "tools/selected/selected")["uid"], producer["deps"])

        for filename in ("answer.pb.cc", "answer.writer.cc"):
            with self.subTest(source=filename):
                self.check_inputs(
                    self.node(graph, filename + ".o"),
                    self.paths("B", filename, "answer.pb.h") | self.header_inputs("configured_source", "selected"),
                )
        for filename, outputs in (("use_base.cpp", ()), ("use_writer.cpp", ("answer.writer.hpp",))):
            with self.subTest(source=filename):
                self.check_inputs(
                    self.node(graph, filename + ".o"),
                    self.paths("B", "answer.pb.h", *outputs) | self.paths("S", filename) | self.header_inputs("configured_header", "selected"),
                )

    def test_configured_output_includes_apply_to_grouped_outputs(self):
        path = "build/conf/proto.conf"
        conf = (self.root / path).read_text()
        declaration = "SET_APPEND(CPP_PROTO_OPTS $_PROTO_PLUGIN_ARGS_BASE($NAME $TOOL $EXTRA_OUT_FLAG))"
        self.assertIn(declaration, conf)
        self.write_tree(path, conf.replace(
            declaration,
            declaration + "\n    SET_APPEND(CPP_PROTO_OPTS $_E2E_CPP_PLUGIN_HEADERS())",
            1,
        ) + rf"""
macro _E2E_CPP_PLUGIN_HEADERS() {{
    .CMD=\${{hide;output_include:"${{ARCADIA_ROOT}}/{PROJECT}/includes/action.h"}}
}}
""")
        self.tool("writer")
        self.library()
        self.schema()
        self.headers("action")
        graph = self.graph()
        producer = self.node(graph, "answer.pb.h")
        induced = self.header_inputs("action")
        self.assertTrue(induced.isdisjoint(producer["inputs"]))
        for filename in ("answer.pb.cc", "answer.writer.cc", "use_base.cpp", "use_writer.cpp"):
            with self.subTest(source=filename):
                node = self.node(graph, filename + ".o")
                self.assertIn(producer["uid"], node["deps"])
                self.assertTrue(induced.issubset(node["inputs"]), sorted(induced - set(node["inputs"])))
        self.assertTrue(induced.isdisjoint(self.node(graph, "plain.cpp.o")["inputs"]))
