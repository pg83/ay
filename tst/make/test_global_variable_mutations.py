from tst.make.lib import MakeTest, plain_stderr


class GlobalVariableMutationsTest(MakeTest):
    def compiler_flags(self, graph, output):
        return [arg for cmd in self.node(graph, output)["cmds"] for arg in cmd["cmd_args"] if arg.startswith("-DE2E_")]

    def assert_rejected_global_operands(self, result, variable, *operands, file="ya.make"):
        message = f"SET_APPEND with GLOBAL for {variable} is not applied in this kind of module."
        dump = f"Skip this options: vector of size {len(operands)}" + "".join(
            f"\n  {index}: {arg}" for index, arg in enumerate(operands)
        )
        self.assertIn(f"Syntax error in {self.project_name}/{file}:", plain_stderr(result))
        self.assertIn(f"{message} {dump}", plain_stderr(result).replace(r"\n", "\n"))

    def test_compiler_flags_reject_global_operands_in_a_program(self):
        self.write("ya.make", """PROGRAM(answer)
NO_PLATFORM()
CFLAGS(-DE2E_BEFORE GLOBAL -DE2E_REJECTED -DE2E_AFTER GLOBAL)
SET(EXPORT_OPERANDS GLOBAL -DE2E_REJECTED_CXX)
CXXFLAGS(${EXPORT_OPERANDS} -DE2E_CXX)
CONLYFLAGS(GLOBAL -DE2E_REJECTED_C -DE2E_C)
GLOBAL_CFLAGS(-DE2E_REJECTED_ALL)
CFLAGS(-DE2E_LATER)
SRCS(main.c other.cpp)
END()
""")
        self.write("main.c", "int main(void) { return 0; }\n")
        self.write("other.cpp", "int other() { return 0; }\n")
        rejected = (
            ("USER_CFLAGS", "-DE2E_REJECTED"),
            ("USER_CXXFLAGS", "-DE2E_REJECTED_CXX"),
            ("USER_CONLYFLAGS", "-DE2E_REJECTED_C"),
            ("USER_CFLAGS", "-DE2E_REJECTED_ALL"),
        )
        result = self.make()
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assert_rejected_global_operands(result, *rejected[0])

        kept = self.make("-k")
        for variable, flag in rejected:
            self.assert_rejected_global_operands(kept, variable, flag)
        graph = self.read_graph(kept)
        common = ["-DE2E_BEFORE", "-DE2E_AFTER", "-DE2E_LATER"]
        self.assertCountEqual(self.compiler_flags(graph, "main.c.o"), [*common, "-DE2E_C"])
        self.assertCountEqual(self.compiler_flags(graph, "other.cpp.o"), [*common, "-DE2E_CXX"])

    def test_library_inherits_permission_to_export_compiler_flags(self):
        self.write("ya.make", """LIBRARY(answer)
NO_RUNTIME()
CFLAGS(-DE2E_LOCAL GLOBAL -DE2E_EXPORTED)
SRCS(answer.c)
END()
""")
        self.write("answer.c", "int answer(void) { return 42; }\n")
        self.assertEqual(self.compiler_flags(self.graph(), "answer.c.o"), ["-DE2E_LOCAL", "-DE2E_EXPORTED"])

    def test_shared_include_uses_the_current_modules_global_declarations(self):
        self.write("flags.inc", "CFLAGS(-DE2E_LOCAL GLOBAL -DE2E_EXPORTED)\n")
        self.write("ya.make", f"""PROGRAM(answer)
NO_PLATFORM()
INCLUDE(flags.inc)
PEERDIR({self.project_name}/peer)
SRCS(main.c)
END()
""")
        self.write("main.c", "int main(void) { return 0; }\n")
        self.write("peer/ya.make", f"""LIBRARY(peer)
NO_PLATFORM()
INCLUDE(${{ARCADIA_ROOT}}/{self.project_name}/flags.inc)
SRCS(peer.c)
END()
""")
        self.write("peer/peer.c", "int peer(void) { return 1; }\n")
        result = self.make("-k")
        self.assert_rejected_global_operands(result, "USER_CFLAGS", "-DE2E_EXPORTED", file="flags.inc")
        self.assertEqual(plain_stderr(result).count("SET_APPEND with GLOBAL for USER_CFLAGS"), 1)
        graph = self.read_graph(result)
        for output in ("main.c.o", "peer/peer.c.o"):
            self.assertCountEqual(self.compiler_flags(graph, output), ["-DE2E_LOCAL", "-DE2E_EXPORTED"])

    def test_direct_append_rejects_global_operands_and_keeps_other_writes(self):
        self.write("ya.make", """LIBRARY(answer)
NO_RUNTIME()
SET(E2E_FLAGS initial)
SET(E2E_FLAGS_GLOBAL assigned)
SET_APPEND_WITH_GLOBAL(E2E_FLAGS before GLOBAL rejected after GLOBAL GLOBAL rejected_again GLOBAL)
SET_APPEND(E2E_FLAGS_GLOBAL appended)
IF (E2E_FLAGS == "initial before after" AND E2E_FLAGS_GLOBAL == "assigned appended")
    CFLAGS(-DE2E_WRITES_VISIBLE)
ENDIF()
SRCS(answer.c)
END()
""")
        self.write("answer.c", "int answer(void) { return 42; }\n")
        result = self.make()
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assert_rejected_global_operands(result, "E2E_FLAGS", "rejected", "rejected_again")

        kept = self.make("-k")
        self.assert_rejected_global_operands(kept, "E2E_FLAGS", "rejected", "rejected_again")
        self.assertEqual(self.compiler_flags(self.read_graph(kept), "answer.c.o"), ["-DE2E_WRITES_VISIBLE"])

    def test_direct_append_accepts_declared_global_variables(self):
        self.write("ya.make", """LIBRARY(answer)
NO_RUNTIME()
SET_APPEND_WITH_GLOBAL(RPATH local GLOBAL exported GLOBAL)
SET_APPEND_WITH_GLOBAL(E2E_LOCAL_VALUE local GLOBAL)
IF (RPATH == "local" AND RPATH_GLOBAL == "exported" AND E2E_LOCAL_VALUE == "local")
    CFLAGS(-DE2E_WRITES_VISIBLE)
ENDIF()
SET_APPEND_WITH_GLOBAL(USER_CFLAGS -DE2E_LOCAL GLOBAL -DE2E_EXPORTED)
SRCS(answer.c)
END()
""")
        self.write("answer.c", "int answer(void) { return 42; }\n")
        self.assertEqual(
            self.compiler_flags(self.graph(), "answer.c.o"),
            ["-DE2E_WRITES_VISIBLE", "-DE2E_LOCAL", "-DE2E_EXPORTED"],
        )

    def test_rejection_stops_the_current_configured_macro(self):
        path = "build/ymake.core.conf"
        self.write_tree(path, (self.root / path).read_text() + """
macro E2E_APPEND_FLAGS(Flags...) {
    SET_APPEND(E2E_STEPS before)
    SET_APPEND_WITH_GLOBAL(E2E_FLAGS $Flags)
    SET_APPEND(E2E_STEPS after)
}
""")
        self.write("ya.make", """LIBRARY(answer)
NO_RUNTIME()
E2E_APPEND_FLAGS(local GLOBAL rejected)
IF (E2E_FLAGS == "local" AND E2E_STEPS == "before")
    CFLAGS(-DE2E_WRITES_VISIBLE)
ENDIF()
SRCS(answer.c)
END()
""")
        self.write("answer.c", "int answer(void) { return 42; }\n")
        result = self.make("-k")
        self.assert_rejected_global_operands(result, "E2E_FLAGS", "rejected")
        self.assertEqual(self.compiler_flags(self.read_graph(result), "answer.c.o"), ["-DE2E_WRITES_VISIBLE"])

    def test_cgo_cflags_alias_rejects_unlisted_global_compiler_flags(self):
        self.write("ya.make", """GO_LIBRARY(answer)
CFLAGS(GLOBAL -DE2E_REJECTED)
CGO_CFLAGS(-DE2E_CGO)
CGO_SRCS(bridge.go)
SRCS(ordinary.c)
END()
""")
        self.write("bridge.go", 'package answer\nimport "C"\n')
        self.write("ordinary.c", "int ordinary(void) { return 42; }\n")
        result = self.make("--target-platform=default-linux-x86_64")
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assert_rejected_global_operands(result, "USER_CFLAGS", "-DE2E_REJECTED")
