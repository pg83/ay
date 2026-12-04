from tst.make.lib import MakeTest, PROJECT


class ConfMacroSpecializationTest(MakeTest):
    def compile_args(self, declaration):
        self.write("answer.cpp", "int answer() { return 42; }\n")
        self.write("ya.make", f"LIBRARY()\n{declaration}\nEND()\n")
        compiled = self.node(self.graph("-k", "--target-platform=default-linux-x86_64"), "answer.cpp.o")
        return [arg.replace("$(SOURCE_ROOT)", "$(S)") for cmd in compiled["cmds"] for arg in cmd["cmd_args"]]

    def peer_includes(self, declaration, peers):
        for i, peer in enumerate(peers):
            self.write(f"{peer}/ya.make", f"""LIBRARY(peer{i})
ADDINCL(GLOBAL {PROJECT}/{peer})
SRCS(peer.cpp)
END()
""")
            self.write(f"{peer}/peer.cpp", f"int peer{i}() {{ return {i}; }}\n")
        prefix = f"-I$(S)/{PROJECT}/"
        return [arg.removeprefix(prefix) for arg in self.compile_args(declaration) if arg.startswith(prefix)]

    def cpp_source_includes(self, declaration):
        core = "build/ymake.core.conf"
        config = (self.root / core).read_text()
        header = 'macro _SRC("cpp", SRC, SRCFLAGS...) {\n'
        before, found, after = config.partition(header)
        self.assertEqual(found, header)
        body, end, rest = after.partition("\n}")
        self.assertIn(".PEERDIR=", body)
        body = body.replace(".PEERDIR=", ".PEERDIR=$E2E_CPP_PEER ", 1)
        self.write_tree(core, before + header + f"    PEERDIR({PROJECT}/$EXT/$SRC)\n" + body + end + rest)
        declaration = f"SET(E2E_CPP_PEER {PROJECT}/command_peer)\n{declaration}"
        return self.peer_includes(declaration, ("cpp/answer.cpp", "command_peer"))

    def test_src_calls_the_configured_cpp_specialization_body(self):
        self.assertEqual(self.cpp_source_includes("SRC(answer.cpp)"), ["cpp/answer.cpp", "command_peer"])

    def test_srcs_uses_only_the_cpp_command_property(self):
        self.assertEqual(self.cpp_source_includes("SRCS(answer.cpp)"), ["command_peer"])

    def test_selected_body_runs_nested_guards(self):
        core = "build/ymake.core.conf"
        config = (self.root / core).read_text()
        header = 'macro _SRC("cpp", SRC, SRCFLAGS...) {\n'
        self.assertIn(header, config)
        config = config.replace(header, header + '''    E2E_NESTED_GUARD()
    when ($OS_LINUX == "yes") {
        CFLAGS+=-DE2E_GUARD_SPECIALIZATION
    }
''', 1)
        self.write_tree(core, config + '''
macro E2E_NESTED_GUARD() {
    when ($OS_LINUX == "yes") {
        CFLAGS+=-DE2E_GUARD_NESTED
    }
}
''')
        for declaration, expected in (("SRC", ["-DE2E_GUARD_NESTED"]), ("SRCS", [])):
            with self.subTest(declaration=declaration):
                args = self.compile_args(f"{declaration}(answer.cpp)")
                self.assertEqual([arg for arg in args if arg.startswith("-DE2E_GUARD_")], expected)

    def imported_macro_includes(self, selector):
        core = "build/ymake.core.conf"
        self.write_tree(core, (self.root / core).read_text() + '\n@import "${CONF_ROOT}/conf/ay_e2e_select.conf"\n')
        self.write_tree("build/conf/ay_e2e_select.conf", f'''
macro E2E_PICK(SELECTOR, NAME, EXTRA...) {{
    PEERDIR({PROJECT}/fallback/$SELECTOR)
}}
@import "${{CONF_ROOT}}/conf/ay_e2e_selection.conf"
macro E2E_SELECT(SELECTOR) {{
    E2E_PICK($SELECTOR entry extra)
}}
''')
        self.write_tree("build/conf/ay_e2e_selection.conf", f'''
macro E2E_PICK("chosen", NAME, EXTRA...) {{
    PEERDIR({PROJECT}/$SELECTOR/$NAME/$EXTRA)
}}
macro E2E_PICK("empty", NAME, EXTRA...) {{
}}
''')
        peers = ("chosen/entry/extra", "fallback/chosen", "fallback/empty", "fallback/other")
        return self.peer_includes(f"SRCS(answer.cpp)\nE2E_SELECT({selector})", peers)

    def test_imported_specialization_binds_the_generic_formals(self):
        self.assertEqual(self.imported_macro_includes("chosen"), ["chosen/entry/extra"])

    def test_unmatched_selector_uses_the_generic_body(self):
        self.assertEqual(self.imported_macro_includes("other"), ["fallback/other"])

    def test_empty_specialization_shadows_the_generic_body(self):
        self.assertEqual(self.imported_macro_includes("empty"), [])
