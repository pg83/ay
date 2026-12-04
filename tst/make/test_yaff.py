import re

from tst.make.lib import MakeTest, PROJECT


CONF = "build/internal/conf/project_specific/yabs.conf"
CPP_WKT = "library/cpp/yaff/proto/well_known_types"
JAVA_WKT = "library/java/yaff/well_known_types"
CPP_TOOL = "library/cpp/yaff/tools/protoc_plugin/protoc_plugin"
JAVA_TOOL = "library/cpp/yaff/tools/protoc_plugin_java/protoc_plugin_java"
JAVA_RUNTIME_JAR = "library/java/yaff/yaff-java-interface.jar"
JAVA_WKT_JAR = JAVA_WKT + "/yaff-java-well-known-types-interface.jar"


class YaffTest(MakeTest):
    def language_config(self):
        config = (self.root / CONF).read_text()
        if not re.search(r"^macro YAFF\([^\n]*CPP\?[^\n]*JAVA\?", config, re.MULTILINE):
            self.skipTest("the configured YAFF signature has no language flags")
        return config

    def proto(self, name, macros, *, header=None, java=False, extra_include=None):
        folder = f"{PROJECT}/{name}/proto"
        self.write(f"{name}/proto/ya.make", f"PROTO_LIBRARY()\n{macros}\nSRCS(first.proto second.proto)\nEND()\n")
        for stem in ("first", "second"):
            self.write(f"{name}/proto/{stem}.proto", f'''syntax = "proto3";
package e2e;
import "google/protobuf/timestamp.proto";
message {stem.title()} {{ google.protobuf.Timestamp value = 1; }}
''')
        targets = []
        if header is not None:
            self.write(f"{name}/native/ya.make", f"LIBRARY()\nPEERDIR({folder})\nSRCS(use.cpp)\nEND()\n")
            source = f'#include "{folder}/first{header}"\n#include "{folder}/second.pb.h"\n'
            if extra_include:
                source += f'#include "{extra_include}"\n'
            self.write(f"{name}/native/use.cpp", source)
            targets.append(f"{name}/native")
        if java:
            self.write(f"{name}/jvm/ya.make", f"JAVA_LIBRARY(consumer)\nJDK_VERSION(17)\nPEERDIR({folder})\nJAVA_SRCS(FILES Use.java)\nEND()\n")
            self.write(f"{name}/jvm/Use.java", "class Use {}\n")
            targets.append(f"{name}/jvm")
        return targets

    def graph_for(self, targets):
        self.write("ya.make", "RECURSE(" + " ".join(targets) + ")\n")
        return self.graph()

    @staticmethod
    def args(node):
        return [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
                for cmd in node["cmds"] for arg in cmd["cmd_args"]]

    def output(self, graph, rel):
        output = f"$(B)/{rel}"
        nodes = [node for node in graph["graph"] if output in node["outputs"]]
        self.assertEqual(len(nodes), 1, output)
        return nodes[0]

    def check_plugin(self, graph, node, plugin, tool, output, options):
        args = self.args(node)
        self.assertEqual(args.count(f"--plugin=protoc-gen-{plugin}=$(B)/{tool}"), 1)
        self.assertEqual(args.count(f"--{plugin}_out={output}"), 1)
        self.assertEqual([arg for arg in args if arg.startswith(f"--{plugin}_opt=")],
                         [f"--{plugin}_opt={option}" for option in options])
        self.assertIn(f"$(B)/{tool}", node["inputs"])
        self.assertIn(self.output(graph, tool)["uid"], node["deps"])

    def check_cpp(self, graph, name, plugin, suffix, options, tool=CPP_TOOL):
        for stem in ("first", "second"):
            base = f"{name}/proto/{stem}"
            pb = self.node(graph, base + ".pb.h")
            if plugin:
                for ext in (".h", ".cpp"):
                    self.assertIn(f"$(B)/{PROJECT}/{base}{suffix}{ext}", pb["outputs"])
                self.check_plugin(graph, pb, plugin, tool, "$(B)/", options)
            else:
                self.assertFalse(any("yaff" in arg for arg in self.args(pb)))
                self.assertFalse(any(path.endswith((".yaff.h", ".yaff.cpp")) for path in pb["outputs"]))
        consumer = self.node(graph, f"{name}/native/use.cpp.o")
        pb = self.node(graph, f"{name}/proto/first.pb.h")
        self.assertIn(pb["uid"], consumer["deps"])
        self.assertIn(f"$(B)/{PROJECT}/{name}/proto/first.pb.h", consumer["inputs"])
        if plugin:
            self.assertIn(f"$(B)/{PROJECT}/{name}/proto/first{suffix}.h", consumer["inputs"])
        return consumer

    def check_cpp_wkt(self, graph, consumer):
        header = CPP_WKT + "/google/protobuf/timestamp.yaff.h"
        self.assertIn(f"-I$(B)/{CPP_WKT}", self.args(consumer))
        self.assertIn(f"$(B)/{header}", consumer["inputs"])
        self.assertIn(self.output(graph, header)["uid"], consumer["deps"])

    def check_java(self, graph, name, plugin, options, tool=JAVA_TOOL):
        for stem in ("first", "second"):
            node = self.node(graph, f"{name}/proto/{stem}.jsrc")
            if plugin:
                self.check_plugin(graph, node, plugin, tool, "$(B)/java_out", options)
            else:
                self.assertFalse(any("yaff" in arg for arg in self.args(node)))
        return self.node(graph, f"{name}/jvm/consumer.jar")

    def test_cpp_defaults_and_schema_in_both_configurations(self):
        cases = (
            ("default", "YAFF()", "yaff", ".yaff", ("namespace=NProtoYaFF",)),
            ("named", "YAFF(NAMESPACE NE2E FILES first.proto EXPERIMENTAL second.proto)",
             "yaff", ".yaff", ("namespace=NE2E", "file=first.proto", "experimental=second.proto")),
            ("schema", "YAFF_SCHEMA(light NE2E FILES first.proto EXPERIMENTAL second.proto)",
             "yaff_light", "_light.yaff", ("tag=light", "namespace=NE2E", "file=first.proto", "experimental=second.proto")),
        )
        targets = []
        for name, macro, _, suffix, _ in cases:
            targets.extend(self.proto(name, macro, header=suffix + ".h", extra_include="google/protobuf/timestamp.yaff.h"))
        graph = self.graph_for(targets)
        for name, _, plugin, suffix, options in cases:
            with self.subTest(case=name):
                self.check_cpp_wkt(graph, self.check_cpp(graph, name, plugin, suffix, options))

    def test_cpp_language_selection_and_file_lists(self):
        self.language_config()
        cases = (
            ("cpp", "YAFF(CPP NAMESPACE NE2E FILES first.proto EXPERIMENTAL second.proto)",
             "yaff", ".yaff", ("namespace=NE2E", "file=first.proto", "experimental=second.proto")),
            ("java", "YAFF(JAVA FILES second.proto)", None, ".pb", ()),
            ("both", "YAFF(CPP JAVA FILES first.proto second.proto)",
             "yaff", ".yaff", ("namespace=NProtoYaFF", "file=first.proto", "file=second.proto")),
            ("split", "YAFF(CPP FILES first.proto)\nYAFF(JAVA FILES second.proto)",
             "yaff", ".yaff", ("namespace=NProtoYaFF", "file=first.proto")),
            ("schema", "YAFF_SCHEMA(light_view NE2E CPP JAVA FILES second.proto)",
             "yaff_light_view", "_light_view.yaff", ("tag=light_view", "namespace=NE2E", "file=second.proto")),
            ("schema_java", "YAFF_SCHEMA(light NE2E JAVA FILES first.proto)", None, ".pb", ()),
        )
        targets = []
        for name, macro, plugin, suffix, _ in cases:
            include = "google/protobuf/timestamp.yaff.h" if plugin else None
            targets.extend(self.proto(name, macro, header=suffix + ".h", extra_include=include))
        graph = self.graph_for(targets)
        for name, _, plugin, suffix, options in cases:
            with self.subTest(case=name):
                consumer = self.check_cpp(graph, name, plugin, suffix, options)
                if plugin:
                    self.check_cpp_wkt(graph, consumer)
                else:
                    self.assertNotIn(f"-I$(B)/{CPP_WKT}", self.args(consumer))
                    self.assertFalse(any(f"/{CPP_WKT}/" in path for path in consumer["inputs"]))

    def test_java_language_selection_and_runtime_peers(self):
        self.language_config()
        cases = (
            ("default", "YAFF()", None, ()),
            ("cpp", "YAFF(CPP FILES first.proto)", None, ()),
            ("java", "YAFF(JAVA FILES second.proto EXPERIMENTAL first.proto)", "yaff_java", ("file=second.proto",)),
            ("both", "YAFF(CPP JAVA FILES first.proto second.proto)", "yaff_java", ("file=first.proto", "file=second.proto")),
            ("split", "YAFF(CPP FILES first.proto)\nYAFF(JAVA FILES second.proto)", "yaff_java", ("file=second.proto",)),
            ("schema", "YAFF_SCHEMA(light_view NE2E CPP JAVA FILES second.proto EXPERIMENTAL first.proto)",
             "yaff_java_light_view", ("tag=light_view", "file=second.proto")),
            ("schema_java", "YAFF_SCHEMA(light NE2E JAVA FILES first.proto)",
             "yaff_java_light", ("tag=light", "file=first.proto")),
        )
        targets = []
        for name, macro, _, _ in cases:
            targets.extend(self.proto(name, macro, java=True))
        graph = self.graph_for(targets)
        for name, _, plugin, options in cases:
            with self.subTest(case=name):
                consumer = self.check_java(graph, name, plugin, options)
                for peer in (JAVA_RUNTIME_JAR, JAVA_WKT_JAR):
                    self.assertEqual(self.output(graph, peer)["uid"] in consumer["deps"], bool(plugin), peer)
        self.assertFalse(any(f"$(B)/{CPP_WKT}/google/protobuf/timestamp.yaff.h" in node["outputs"]
                             for node in graph["graph"]))

    def test_java_well_known_generated_sources(self):
        self.language_config()
        self.write("ya.make", "LIBRARY()\nSRCS(anchor.cpp)\nEND()\n")
        self.write("anchor.cpp", "int anchor() { return 0; }\n")
        graph = self.graph(JAVA_WKT)
        java = JAVA_WKT + "/java/com/google/protobuf/TimestampYaff.java"
        descriptors = JAVA_WKT + "/well_known_types.protodesc"
        generator = self.output(graph, java)
        self.assertIn(f"$(B)/{descriptors}", generator["inputs"])
        self.assertIn(self.output(graph, descriptors)["uid"], generator["deps"])
        self.assertIn(self.output(graph, JAVA_TOOL)["uid"], generator["deps"])
        jar = self.output(graph, JAVA_WKT_JAR.replace("-interface.jar", ".jar"))
        sources = {out for out in generator["outputs"] if out.endswith(".java")}
        self.assertEqual(len(sources), 26)
        self.assertTrue(sources <= set(jar["inputs"]), sources - set(jar["inputs"]))
        self.assertIn(generator["uid"], jar["deps"])

    def test_edited_specialization_selects_configured_outputs_tools_and_peers(self):
        config = self.language_config()
        config, count = re.subn(
            r'(macro _YAFF_CPP\("yesyes", [^\n]+\{\n)[^\n]+',
            r'\g<1>    CPP_PROTO_PLUGIN2($Plugin $E2E_CPP_TOOL .view.h .view.cpp DEPS $E2E_CPP_RUNTIME EXTRA_OUT_FLAG $OutFlag)',
            config,
        )
        self.assertEqual(count, 1)
        config = config.replace(
            "JAVA_PROTO_PLUGIN($Plugin $YAFF_JAVA_PLUGIN_PATH DEPS library/java/yaff library/java/yaff/well_known_types)",
            "JAVA_PROTO_PLUGIN($Plugin $E2E_JAVA_TOOL DEPS $E2E_JAVA_RUNTIME)",
        ).replace(
            "SET_APPEND(JAVA_PROTO_ARGS ${pre=--${Plugin}_opt=:Options})",
            "SET_APPEND(JAVA_PROTO_ARGS ${pre=--${Plugin}_opt=:Options} --${Plugin}_opt=edited=true)",
        )
        self.write_tree(CONF, config + f"""
E2E_CPP_TOOL={PROJECT}/cpp_generator
E2E_CPP_RUNTIME={PROJECT}/cpp_runtime
E2E_JAVA_TOOL={PROJECT}/java_generator
E2E_JAVA_RUNTIME={PROJECT}/java_runtime
""")
        for tool in ("cpp_generator", "java_generator"):
            self.write(f"{tool}/ya.make", "PROGRAM()\nSRCS(main.cpp)\nEND()\n")
            self.write(f"{tool}/main.cpp", "int main() { return 0; }\n")
        self.write("cpp_runtime/ya.make", """LIBRARY()
ADDINCL(GLOBAL ${ARCADIA_BUILD_ROOT}/${MODDIR}/include)
COPY_FILE(runtime.h include/runtime.h)
SRCS(runtime.cpp)
END()
""")
        self.write("cpp_runtime/runtime.h", "#pragma once\n")
        self.write("cpp_runtime/runtime.cpp", "int runtime() { return 0; }\n")
        self.write("java_runtime/ya.make", "JAVA_LIBRARY(edited-runtime)\nJDK_VERSION(17)\nJAVA_SRCS(FILES Runtime.java)\nEND()\n")
        self.write("java_runtime/Runtime.java", "class Runtime {}\n")

        targets = self.proto("edited", "YAFF(CPP JAVA FILES first.proto)", header=".view.h", java=True, extra_include="runtime.h")
        graph = self.graph_for(targets)
        consumer = self.check_cpp(graph, "edited", "yaff", ".view", ("namespace=NProtoYaFF", "file=first.proto"),
                                  f"{PROJECT}/cpp_generator/cpp_generator")
        self.assertIn(f"-I$(B)/{PROJECT}/cpp_runtime/include", self.args(consumer))
        self.assertIn(f"$(B)/{PROJECT}/cpp_runtime/include/runtime.h", consumer["inputs"])
        self.assertIn(self.node(graph, "cpp_runtime/include/runtime.h")["uid"], consumer["deps"])
        self.assertNotIn(f"-I$(B)/{CPP_WKT}", self.args(consumer))
        consumer = self.check_java(graph, "edited", "yaff_java", ("file=first.proto", "edited=true"),
                                   f"{PROJECT}/java_generator/java_generator")
        self.assertIn(self.node(graph, "java_runtime/edited-runtime-interface.jar")["uid"], consumer["deps"])
