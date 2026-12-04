import json

from tst.make.lib import MakeTest, PROJECT


class ClangWarningContextTest(MakeTest):
    def warning_autoinclude(self):
        registry = "build/conf/autoincludes.json"
        roots = json.loads((self.root / registry).read_text())
        self.write_tree(registry, json.dumps([*roots, PROJECT]))
        self.write("linters.make.inc", f"""\
IF (MODULE_LANG == CPP AND MODDIR STARTS_WITH {PROJECT})
    CLANG_WARNINGS(-Wimplicit-fallthrough)
ENDIF()
IF (MODULE_TAG == CPP_COW_PROTO)
    CLANG_WARNINGS(-Wcomma)
ENDIF()
""")

    def require_cow_variant(self):
        config = self.root / "build/internal/conf/project_specific/apphost.conf"
        if not config.is_file() or "module CPP_COW_PROTO:" not in config.read_text():
            self.skipTest("the build configuration has no CPP_COW_PROTO variant")

    def proto(self, variants):
        self.warning_autoinclude()
        self.write("ya.make", f"""\
PROTO_LIBRARY()
{variants}
CLANG_WARNINGS(-Wfloat-conversion)
SRCS(answer.proto)
IF (MODULE_LANG == CPP)
    SRCS(handwritten.cpp handwritten.c)
    GENERATE_ENUM_SERIALIZATION(native.h)
    PEERDIR({PROJECT}/peer)
ENDIF()
GENERATE_ENUM_SERIALIZATION(answer.pb.h)
GENERATE_ENUM_SERIALIZATION_WITH_HEADER(shared.h)
END()
RECURSE(peer)
""")
        self.write("answer.proto", f'''syntax = "proto3";
package fixture;
import "{PROJECT}/peer/peer.proto";
enum Answer {{ UNKNOWN = 0; }}
message Model {{ Peer value = 1; }}
''')
        self.write("handwritten.cpp", "int answer() { return 42; }\n")
        self.write("handwritten.c", "int answer_c(void) { return 42; }\n")
        self.write("native.h", "enum Native { Yes, No };\n")
        self.write("shared.h", "enum Shared { On, Off };\n")
        self.write("peer/ya.make", "PROTO_LIBRARY()\nONLY_TAGS(CPP_PROTO)\nSRCS(peer.proto)\nEND()\n")
        self.write("peer/peer.proto", 'syntax = "proto3"; package fixture; message Peer {}\n')

    def compile_args(self, graph, output):
        commands = self.node(graph, output)["cmds"]
        return [arg for command in commands for arg in command["cmd_args"]]

    def assert_warnings(self, graph, output, *expected):
        warnings = {"-Wfloat-conversion", "-Wimplicit-fallthrough", "-Wcomma"}
        actual = [arg for arg in self.compile_args(graph, output) if arg in warnings]
        self.assertEqual(actual, list(expected), output)

    def test_shared_enum_outputs_use_the_later_variant(self):
        self.require_cow_variant()
        self.proto("EXCLUDE_TAGS(GO_PROTO)")
        graph = self.graph()
        for output in ("handwritten.cpp.o", "handwritten.c.o", "answer.pb.cc.o", "native.h_serialized.cpp.o"):
            self.assert_warnings(graph, output, "-Wfloat-conversion", "-Wimplicit-fallthrough")
        self.assert_warnings(graph, "peer/peer.pb.cc.o", "-Wimplicit-fallthrough")
        for output in ("answer.pb.h_serialized.cpp.o", "shared.h_serialized.cpp.o"):
            self.assert_warnings(graph, output, "-Wfloat-conversion", "-Wcomma")

    def test_native_only_proto_keeps_warnings_on_generated_sources(self):
        self.proto("ONLY_TAGS(CPP_PROTO)")
        graph = self.graph()
        for output in ("answer.pb.cc.o", "answer.pb.h_serialized.cpp.o", "shared.h_serialized.cpp.o"):
            self.assert_warnings(graph, output, "-Wfloat-conversion", "-Wimplicit-fallthrough")

    def test_proto_plugin_compile_keeps_its_producing_variant(self):
        config = self.root / "build/internal/conf/project_specific/apphost.conf"
        cow = config.is_file() and "module CPP_COW_PROTO:" in config.read_text()
        self.warning_autoinclude()
        self.write("ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO{" CPP_COW_PROTO" if cow else ""})
CLANG_WARNINGS(-Wfloat-conversion)
YAFF()
SRCS(answer.proto)
GENERATE_ENUM_SERIALIZATION(answer.pb.h)
END()
""")
        self.write("answer.proto", 'syntax = "proto3"; package fixture; enum Answer { UNKNOWN = 0; }\n')
        graph = self.graph()
        producer = self.node(graph, "answer.pb.h")
        for src in ("answer.pb.cc", "answer.yaff.cpp", "answer.pb.h_serialized.cpp"):
            with self.subTest(source=src):
                compile_node = self.node(graph, src + ".o")
                generated = self.node(graph, src)
                self.assertIn(generated["uid"], compile_node["deps"])
                self.assertIn(producer["uid"], compile_node["deps"])
                warning = "-Wcomma" if cow and src == "answer.pb.h_serialized.cpp" else "-Wimplicit-fallthrough"
                self.assert_warnings(graph, src + ".o", "-Wfloat-conversion", warning)

    def test_shared_run_python_output_uses_the_later_variant(self):
        self.require_cow_variant()
        self.warning_autoinclude()
        self.write("ya.make", """\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO CPP_COW_PROTO)
SRCS(answer.proto)
RUN_PYTHON3(generate.py shared.cpp OUT shared.cpp)
IF (MODULE_LANG == CPP)
    RUN_PYTHON3(generate.py native.cpp OUT native.cpp)
    CFLAGS(-DNATIVE_VARIANT)
ENDIF()
IF (MODULE_TAG == CPP_COW_PROTO)
    CFLAGS(-DCOW_VARIANT)
ENDIF()
END()
""")
        self.write("answer.proto", 'syntax = "proto3"; package fixture; message Answer {}\n')
        self.write("generate.py", 'import sys\nfrom pathlib import Path\nPath(sys.argv[1]).write_text("int answer() { return 42; }\\n")\n')
        graph = self.graph()
        self.assert_warnings(graph, "native.cpp.o", "-Wimplicit-fallthrough")
        self.assertIn("-DNATIVE_VARIANT", self.compile_args(graph, "native.cpp.o"))
        self.assert_warnings(graph, "shared.cpp.o", "-Wcomma")
        args = self.compile_args(graph, "shared.cpp.o")
        self.assertIn("-DCOW_VARIANT", args)
        self.assertNotIn("-DNATIVE_VARIANT", args)

    def test_run_python_output_uses_the_selected_automatic_output_flag(self):
        self.require_cow_variant()
        config = "build/ymake.core.conf"
        prefix, run_python = (self.root / config).read_text().split("macro RUN_PYTHON3(", 1)
        operand = "${hide;output:OUT}"
        self.assertIn(operand, run_python)
        self.write_tree(config, prefix + "macro RUN_PYTHON3(" + run_python.replace(
            operand,
            "$IF(${parse_bool:SHARED_PYTHON_NO_AUTO} THEN ${hide;noauto;output:OUT} ELSE " + operand + ")",
            1,
        ))
        self.write("ya.make", "RECURSE(automatic noauto)\n")
        for directory in ("automatic", "noauto"):
            flag = "yes" if directory == "noauto" else "no"
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO CPP_COW_PROTO)
SET(SHARED_PYTHON_NO_AUTO no)
RUN_PYTHON3(generate.py shared.cpp OUT shared.cpp)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == CPP_COW_PROTO)
    SET(SHARED_PYTHON_NO_AUTO {flag})
    CFLAGS(-DCOW_OWNER)
ENDIF()
END()
""")
            self.write(f"{directory}/answer.proto", 'syntax = "proto3"; message Answer {}\n')
            self.write(f"{directory}/generate.py", 'import sys\nopen(sys.argv[1], "w").write("int answer;\\n")\n')

        graph = self.graph()
        for directory, expected in (("automatic", "-DCOW_OWNER"), ("noauto", "-DNATIVE_OWNER")):
            with self.subTest(directory=directory):
                generated = self.node(graph, f"{directory}/shared.cpp")
                compiled = self.node(graph, f"{directory}/shared.cpp.o")
                self.assertIn(generated["uid"], compiled["deps"])
                args = [arg for cmd in compiled["cmds"] for arg in cmd["cmd_args"]
                        if arg in {"-DNATIVE_OWNER", "-DCOW_OWNER"}]
                self.assertEqual(args, [expected])

    def test_non_clang_mode_omits_clang_warnings(self):
        self.write("ya.make", """\
LIBRARY()
CLANG_WARNINGS(-Wimplicit-fallthrough)
CFLAGS(-Wfloat-conversion)
SRCS(native.cpp native.c)
END()
""")
        self.write("native.cpp", "int answer() { return 42; }\n")
        self.write("native.c", "int answer_c(void) { return 42; }\n")
        graph = self.graph("-DCLANG=no")
        for output in ("native.cpp.o", "native.c.o"):
            self.assert_warnings(graph, output, "-Wfloat-conversion")
