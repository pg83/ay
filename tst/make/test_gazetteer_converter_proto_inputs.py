from tst.make.lib import MakeTest


class GazetteerConverterProtoInputsTest(MakeTest):
    def test_converter_dependencies_reach_the_generated_proto_by_type(self):
        relative = "dict/gazetteer/converter/ya.make"
        original = (self.root / relative).read_text()
        self.assertEqual(original.count("\nEND()"), 1)
        declarations = "".join(
            f"\nINDUCED_DEPS({kind} ${{ARCADIA_ROOT}}/{self.project_name}/{name})\n"
            for kind, name in (("proto", "extra.proto"), ("h", "header_only.h"), ("h+cpp", "shared.h"))
        )
        self.write_tree(relative, original.replace("\nEND()", declarations + "\nEND()"))
        self.write("ya.make", "LIBRARY()\nSRCS(answer.gztproto extra.proto use.cpp)\nEND()\n")
        self.write("answer.gztproto", "package e2e; message Answer {}\n")
        self.write("extra.proto", 'syntax = "proto2"; package e2e; message Extra {}\n')
        self.write("use.cpp", f"#include <{self.project_name}/answer.pb.h>\n")
        self.write("header_only.h", "#pragma once\n")
        self.write("shared.h", "#pragma once\n")
        graph = self.graph()
        paths = {
            "extra.proto": f"$(S)/{self.project_name}/extra.proto",
            "extra.pb.h": f"$(B)/{self.project_name}/extra.pb.h",
            "header_only.h": f"$(S)/{self.project_name}/header_only.h",
            "shared.h": f"$(S)/{self.project_name}/shared.h",
        }
        # The .proto takes the proto type as an import of protoc, but not the header of that
        # import, and passes the C types on to the outputs of protoc by their kind.
        for output, expected in (
            ("answer.proto", set()),
            ("answer.pb.h", {"extra.proto"}),
            ("answer.pb.cc.o", {"shared.h"}),
            ("use.cpp.o", {"header_only.h", "shared.h"}),
        ):
            with self.subTest(output=output):
                inputs = self.node(graph, output)["inputs"]
                self.assertEqual({name for name, path in paths.items() if path in inputs}, expected)

    def test_unrooted_converter_proto_dependencies_are_rejected_as_ambiguous(self):
        relative = "dict/gazetteer/converter/ya.make"
        original = (self.root / relative).read_text()
        self.assertEqual(original.count("\nEND()"), 1)
        extra = f"{self.project_name}/extra.proto"
        header = f"{self.project_name}/native.h"
        declaration = f"\nINDUCED_DEPS(proto {extra} {header} {extra})\n"
        self.write_tree(relative, original.replace("\nEND()", declaration + "\nEND()"))
        self.write("ya.make", f"LIBRARY()\nADDINCL({self.project_name})\nSRCS(answer.gztproto extra.proto)\nEND()\n")
        self.write("answer.gztproto", "package e2e; message Answer {}\n")
        self.write("extra.proto", 'syntax = "proto2"; package e2e; message Extra {}\n')
        self.write("native.h", "#pragma once\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("INDUCED_DEPS", result.stderr)
        self.assertIn(extra, result.stderr)
