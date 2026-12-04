from tst.make.lib import PROJECT
from tst.make.test_target_selection import MakeTargetTest


class PeerStyleReachabilityTest(MakeTargetTest):
    parent = f"{PROJECT}/parent"
    provider = f"{parent}/provider"
    enable_py3 = "-DE2E_ALLOW_PY3_PEER=yes"
    graph_flags = ("--dist", "-k", "--no-yt-store", "--no-src-links", "--add-modules-to-results")
    test_flags = (
        *graph_flags, "--output-only-tests", "-DAUTOCHECK=yes",
        "--target-platform", "default-linux-x86_64", "--target-platform-build-type", "relwithdebinfo",
        "--target-platform-tests", "--target-platform-flag", "ADD_PEERDIRS_GEN_TESTS=yes", "--test-size", "small",
    )
    reached = {"direct/clang_format", "transitive/clang_format"}
    python_checks = {"parent/provider/flake8", "leaf/flake8"}

    def setUp(self):
        super().setUp()
        self.write("parent/ya.make", f"""PY2_LIBRARY()
SRCS(parent.cpp)
PEERDIR({PROJECT}/direct {PROJECT}/bridge)
END()
""")
        self.write("parent/parent.cpp", "int parent() { return 42; }\n")
        self.write("bridge/ya.make", f"""PY23_LIBRARY()
IF (E2E_ALLOW_PY3_PEER)
    SET_APPEND(PEERDIR_TAGS PY3)
ENDIF()
PEERDIR({PROJECT}/transitive {self.provider})
END()
""")
        for directory in ("direct", "transitive"):
            self.write(f"{directory}/ya.make", f"""LIBRARY()
ADDINCL(GLOBAL ${{ARCADIA_ROOT}}/{PROJECT}/{directory})
SRCS(value.cpp)
STYLE_CPP()
END()
""")
            self.write(f"{directory}/value.cpp", f"int {directory}() {{ return 42; }}\n")
        self.write("parent/provider/ya.make", f"""PY3_LIBRARY()
ADDINCL(GLOBAL ${{ARCADIA_ROOT}}/{self.provider})
IF (E2E_RETAG_PY3_PEER)
    SET(MODULE_TAG PY2)
ENDIF()
PY_SRCS(provider.py)
PEERDIR({PROJECT}/leaf)
END()
""")
        self.write("parent/provider/provider.py", "VALUE = 42\n")
        self.write("leaf/ya.make", "PY23_LIBRARY()\nPY_SRCS(leaf.py)\nEND()\n")
        self.write("leaf/leaf.py", "VALUE = 42\n")
        self.write("untagged/ya.make", f"""LIBRARY()
SET(PEERDIR_TAGS __EMPTY__)
PEERDIR({self.provider})
END()
""")

    def suites(self, *targets, flags=()):
        graph = self.read_graph(self.make_targets(*targets, flags=(*self.test_flags, *flags)))
        return {
            output.removeprefix(f"$(B)/{PROJECT}/").removesuffix("/meta.json").replace("/test-results/", "/")
            for node in graph["graph"]
            for output in node["outputs"]
            if output.startswith(f"$(B)/{PROJECT}/") and output.endswith("/meta.json") and "/test-results/" in output
        }

    def test_suites_follow_selected_peer_variants(self):
        missing = f"{self.parent}/missing"
        direct = f"{PROJECT}/direct"
        for targets in ((self.parent,), (missing, direct), (self.parent, missing, direct)):
            with self.subTest(targets=targets):
                self.assertEqual(self.suites(*targets), self.reached)

        self.assertEqual(self.suites(self.provider), self.python_checks)
        self.assertEqual(self.suites(f"{PROJECT}/untagged"), self.python_checks)
        self.assertEqual(self.suites(self.parent, self.provider), self.reached | self.python_checks)
        for flag in (self.enable_py3, "-DE2E_RETAG_PY3_PEER=yes"):
            with self.subTest(flag=flag):
                self.assertEqual(self.suites(self.parent, flags=(flag,)), self.reached | self.python_checks)

    def test_global_includes_follow_selected_peer_variants(self):
        for targets, flags, directories in (
            ((self.parent,), (), ["direct", "transitive"]),
            ((self.provider, self.parent), (), ["direct", "transitive"]),
            ((self.parent,), (self.enable_py3,), ["direct", "transitive", "parent/provider"]),
        ):
            with self.subTest(targets=targets, flags=flags):
                graph = self.read_graph(self.make_targets(*targets, flags=(*self.graph_flags, *flags)))
                compile_node = self.node(graph, "parent/parent.cpp.o")
                includes = [
                    arg.replace("$(SOURCE_ROOT)", "$(S)")
                    for command in compile_node["cmds"]
                    for arg in command["cmd_args"]
                    if arg.startswith("-I") and f"/{PROJECT}/" in arg
                ]
                self.assertEqual(includes, [f"-I$(S)/{PROJECT}/{directory}" for directory in directories])
