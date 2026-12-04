from tst.make.lib import PROJECT
from tst.make.test_target_selection import MakeTargetTest


class ProtoPeerScopeTest(MakeTargetTest):
    flags = ("--dist", "--target-platform=default-linux-x86_64", "--no-yt-store")

    def setUp(self):
        super().setUp()
        for version in (2, 3):
            self.write(f"python{version}/ya.make", f"""PY{version}_LIBRARY()
PEERDIR({PROJECT}/variants)
PY_SRCS(value.py)
END()
""")
            self.write(f"python{version}/value.py", "VALUE = 1\n")
        self.write("variants/ya.make", f"""PY23_LIBRARY()
IF (PYTHON3)
    PEERDIR({PROJECT}/early)
ENDIF()
PY_SRCS(variants.py)
END()
""")
        self.write("variants/variants.py", "VALUE = 2\n")
        self.write("early/ya.make", f"""LIBRARY()
ADDINCL(FOR proto {PROJECT}/early_includes)
SRCS(exported.h early.cpp)
END()
""")
        self.write("early/early.cpp", "int early();\n")
        self.write("early_includes/.keep", "")
        self.write("early/exported.h", f"#include <{PROJECT}/consumer/shared.h>\n")
        for name in ("shared", "first", "second"):
            self.write(f"includes/{name}/.keep", "")
        self.write("first/ya.make", f"""LIBRARY()
SET(MODULE_TAG CPP_PROTO)
ADDINCL(GLOBAL FOR proto {PROJECT}/includes/first GLOBAL FOR proto {PROJECT}/includes/shared)
END()
""")
        self.write("second/ya.make", f"""LIBRARY()
SET(MODULE_TAG CPP_PROTO)
ADDINCL(GLOBAL FOR proto {PROJECT}/includes/second)
END()
""")
        self.write("schema/ya.make", f"""PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
PEERDIR({PROJECT}/first {PROJECT}/second)
ADDINCL(FOR proto {PROJECT}/includes/shared)
SRCS(answer.proto)
END()
""")
        self.write("schema/answer.proto", 'syntax = "proto3"; message Answer {}\n')
        self.write("consumer/ya.make", f"""LIBRARY()
PEERDIR({PROJECT}/schema)
SRCS(direct.cpp indirect.cpp)
END()
""")
        self.write("consumer/shared.h", f"#include <{PROJECT}/schema/answer.pb.h>\n")
        self.write("consumer/direct.cpp", f"#include <{PROJECT}/schema/answer.pb.h>\nint direct();\n")
        self.write("consumer/indirect.cpp", '#include "shared.h"\nint indirect();\n')

    def test_native_producer_uses_the_selected_peer_scope(self):
        native = ["includes/shared", "includes/first", "includes/shared", "includes/second"]
        for roots, expected in (
            (("schema",), native),
            (("python2",), native),
            (("python3",), ["early_includes"]),
            (("python2", "python3"), ["early_includes"]),
        ):
            with self.subTest(roots=roots):
                targets = [f"{PROJECT}/{root}" for root in (*roots, "consumer")]
                graph = self.read_graph(self.make_targets(*targets, flags=self.flags))
                producer = self.node(graph, "schema/answer.pb.h")
                self.assertEqual(self.node(graph, "schema/answer.pb.cc")["uid"], producer["uid"])
                args = [
                    value.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
                    for value in producer["cmds"][0]["cmd_args"]
                ]
                prefix = f"-I=$(S)/{PROJECT}/"
                self.assertEqual([arg.removeprefix(prefix) for arg in args if arg.startswith(prefix)], expected)
                self.assertEqual(args.count("-I=$(B)"), 2)
                for source in ("consumer/direct.cpp.o", "consumer/indirect.cpp.o"):
                    compiled = self.node(graph, source)
                    self.assertIn(f"$(B)/{PROJECT}/schema/answer.pb.h", compiled["inputs"])
                    self.assertIn(producer["uid"], compiled["deps"])
