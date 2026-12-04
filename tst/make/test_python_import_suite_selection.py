import ast
import re

from tst.make.lib import MakeTest, PROJECT


PYTHON_CONF = "build/conf/python.conf"
PYBUILD_PLUGIN = "build/plugins/pybuild.py"
YTEST_PLUGIN = "build/plugins/ytest.py"
IMPORT_PEER = "library/python/testing/import_test"
IMPORT_CHECK = "ADD_CHECK_PY_IMPORTS()"


def function(text, name):
    return next(node for node in ast.parse(text).body if isinstance(node, ast.FunctionDef) and node.name == name)


class PythonImportSuiteSelectionTest(MakeTest):
    def sources(self, name, module, extra="", *, py_srcs=False, test=False, python=3):
        statements = [f"{module}(probe)"]
        if module == "PROGRAM":
            statements.extend((f"USE_PYTHON{python}()", "SRCS(main.cpp)"))
            self.write(f"{name}/main.cpp", "int main() { return 0; }\n")
        if test:
            statements.append("TEST_SRCS(test_probe.py)")
            self.write(f"{name}/test_probe.py", "def test_probe():\n    assert True\n")
        if py_srcs:
            statements.append("PY_SRCS(probe.py)")
            self.write(f"{name}/probe.py", "value = 42\n")
        self.write(f"{name}/ya.make", "\n".join([*statements, extra, "END()", ""]))

    def recurse(self, names):
        self.write("ya.make", f"RECURSE({' '.join(names)})\n")

    def assert_import_check(self, graph, name, *, peer, suite):
        link = self.node(graph, f"{name}/probe")
        output = f"$(B)/{PROJECT}/{name}/test-results/import_test/meta.json"
        with self.subTest(name=name, effect="suite"):
            self.assertEqual(any(output in node["outputs"] for node in graph["graph"]), suite, output)
        with self.subTest(name=name, effect="link inputs"):
            self.assertEqual(any(path.startswith(f"$(B)/{IMPORT_PEER}/") for path in link["inputs"]), peer, name)
        with self.subTest(name=name, effect="link command"):
            self.assertEqual(any(f"{IMPORT_PEER}/" in arg for cmd in link["cmds"] for arg in cmd["cmd_args"]), peer, name)

    def graph_with_links(self, *flags):
        return self.graph("-t", "--add-modules-to-results", *flags, env={"YA_STRIP_IDLE_BUILD_RESULTS": "0"})

    def legacy_py_program_callback(self):
        plugin = (self.root / PYBUILD_PLUGIN).read_text()
        return any(isinstance(node, ast.Attribute) and node.attr == "onadd_check_py_imports"
                   for node in ast.walk(function(plugin, "py_program")))

    def allow_import_peer(self):
        config = (self.root / PYTHON_CONF).read_text()
        if "macro _PY_PROGRAM_PEERDIR_POLICY()" not in config:
            return ""
        config += f"\nmacro ALLOW_IMPORT_PEER_FOR_E2E() {{\n    _PEERDIR_TO_POLICY_OVERRIDE(ALLOW {IMPORT_PEER}$)\n}}\n"
        self.write_tree(PYTHON_CONF, config)
        return "ALLOW_IMPORT_PEER_FOR_E2E()\n"

    def test_program_and_pytest_imports_follow_the_installed_configuration(self):
        config = (self.root / PYTHON_CONF).read_text()
        py2_base = re.search(r"(?ms)^module _BASE_PY_PROGRAM: .*?^}", config).group()
        py2_check = IMPORT_CHECK in py2_base
        native_check = self.legacy_py_program_callback()
        cases = (
            ("py2_test", "PY2TEST", False, "pytest", py2_check),
            ("py2_test_sources", "PY2TEST", True, "pytest", py2_check),
            ("py2_program", "PY2_PROGRAM", False, None, py2_check),
            ("py2_program_sources", "PY2_PROGRAM", True, None, py2_check),
            ("py3_test", "PY3TEST", False, "py3test", True),
            ("py3_test_sources", "PY3TEST", True, "py3test", True),
            ("py3_program", "PY3_PROGRAM", False, None, True),
            ("py3_program_sources", "PY3_PROGRAM", True, None, True),
            ("native", "PROGRAM", False, None, False),
            ("native_sources", "PROGRAM", True, None, native_check),
        )
        self.recurse(name for name, *_ in cases)
        for name, module, sources, pytest, _ in cases:
            self.sources(name, module, py_srcs=sources, test=pytest is not None)

        graph = self.graph_with_links()
        for name, _, _, pytest, enabled in cases:
            if pytest:
                with self.subTest(name=name, effect="pytest"):
                    self.node(graph, f"{name}/test-results/{pytest}/meta.json")
            self.assert_import_check(graph, name, peer=enabled, suite=enabled)
        bytecode = self.node(graph, "py2_test/test_probe.py.yapyc")
        self.assertIn(f"$(S)/{PROJECT}/py2_test/test_probe.py", bytecode["inputs"])

    def test_inherited_macro_controls_import_checks_and_uses_the_final_mask(self):
        config = (self.root / PYTHON_CONF).read_text()
        # Exercise only the declarative Python program hooks in this graph.
        plugin = (self.root / PYBUILD_PLUGIN).read_text()
        if self.legacy_py_program_callback():
            self.write_tree(PYBUILD_PLUGIN, plugin.replace("unit.onadd_check_py_imports()", "pass"))
        config = config.replace(f"    {IMPORT_CHECK}\n", "")
        config = config.replace("module _BASE_PY_PROGRAM: _BASE_PROGRAM {\n",
                                "module _BASE_PY_PROGRAM: _BASE_PROGRAM {\n    _IMPORT_CHECK_FOR_E2E()\n")
        allow = f"    _PEERDIR_TO_POLICY_OVERRIDE(ALLOW {IMPORT_PEER}$)\n" if "macro _PY_PROGRAM_PEERDIR_POLICY()" in config else ""
        config += f"""
macro _IMPORT_CHECK_FOR_E2E() {{
{allow}    {IMPORT_CHECK}
}}
"""
        self.write_tree(PYTHON_CONF, config)
        self.recurse(("inherited", "masked", "no_invocation"))
        self.sources("inherited", "PY2_PROGRAM", "NO_CHECK_IMPORTS(optional.*)", py_srcs=True)
        self.sources("masked", "PY2_PROGRAM", "SET(NO_CHECK_IMPORTS_FOR_VALUE)", py_srcs=True)
        self.sources("no_invocation", "PY3_PROGRAM", py_srcs=True)

        graph = self.graph_with_links()
        self.assert_import_check(graph, "inherited", peer=True, suite=True)
        self.assert_import_check(graph, "masked", peer=False, suite=False)
        self.assert_import_check(graph, "no_invocation", peer=False, suite=False)
        if any(f"$(B)/{PROJECT}/inherited/test-results/import_test/meta.json" in node["outputs"] for node in graph["graph"]):
            node = self.node(graph, "inherited/test-results/import_test/meta.json")
            args = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]
            self.assertIn("--skip optional.*", args[args.index("--checker") + 1])

    def test_unregistered_handler_does_not_create_an_import_peer_or_suite(self):
        plugin = (self.root / YTEST_PLUGIN).read_text()
        handler = function(plugin, "ADD_CHECK_PY_IMPORTS")
        lines = plugin.splitlines(keepends=True)
        del lines[handler.decorator_list[0].lineno - 1:handler.decorator_list[0].end_lineno]
        unregistered = (
            "\n\n@ymake.macro\ndef onadd_check_py_imports(unit: ymake.Unit):\n"
            f"    unit.onpeerdir([{IMPORT_PEER!r}])\n"
        )
        self.write_tree(YTEST_PLUGIN, "".join(lines) + unregistered)
        self.recurse(("program",))
        self.sources("program", "PY3_PROGRAM", py_srcs=True)
        # ymake reports the unresolved module call, but can still dump the graph.
        self.assert_import_check(self.graph_with_links("-k"), "program", peer=False, suite=False)

    def test_import_plugin_guards_peer_and_suite_separately(self):
        self.recurse(("analysis", "external"))
        self.sources("analysis", "PY3_PROGRAM", "SET(CPP_ANALYSIS_MODE yes)")
        self.sources("external", "PY3_PROGRAM", "SET(EXTERNAL_PY_FILES yes)")

        graph = self.graph_with_links()
        self.assert_import_check(graph, "analysis", peer=False, suite=False)
        self.assert_import_check(graph, "external", peer=True, suite=False)

    def test_import_handler_uses_ordered_peer_dart_and_skip_guards(self):
        plugin = (self.root / YTEST_PLUGIN).read_text()
        handler = function(plugin, "ADD_CHECK_PY_IMPORTS")
        analysis, _, peer = handler.body[:3]
        lines = plugin.splitlines(keepends=True)
        lines[handler.body[-1].lineno - 1] = "    if data and not unit.get('OMIT_IMPORT_DART'):\n"
        lines[analysis.lineno - 1:peer.end_lineno] = [
            "    analysis = unit.get('CPP_ANALYSIS_MODE') == 'yes'\n",
            "    empty_mask = not unit.get('NO_CHECK_IMPORTS_FOR_VALUE').strip()\n",
            "    if (analysis or empty_mask) and not unit.get('KEEP_IMPORT_PEER'):\n",
            "        return\n",
            "    if not unit.get('OMIT_IMPORT_PEER') or unit.get('IMPORT_PEER_OVERRIDE') == 'yes':\n",
            *("    " + line for line in lines[peer.lineno - 1:peer.end_lineno]),
            "    if analysis or empty_mask or unit.get('IMPORT_DART_MODE') in ('off', 'peer_only'):\n",
            "        return\n",
        ]
        plugin = "".join(lines).replace(
            "if unit.get('EXTERNAL_PY_FILES'):\n        dart_record[df.SkipTest.KEY]",
            "if unit.get('SKIP_IMPORT_CHECK') and not unit.get('RUN_IMPORT_CHECK'):\n        dart_record[df.SkipTest.KEY]",
        )
        self.write_tree(YTEST_PLUGIN, plugin)
        allow = self.allow_import_peer()
        cases = (
            ("default", "", True, True),
            ("peer_only", "SET(IMPORT_DART_MODE peer_only)", True, False),
            ("no_peer", "SET(OMIT_IMPORT_PEER no)", False, True),
            ("override_peer", "SET(OMIT_IMPORT_PEER yes)\nSET(IMPORT_PEER_OVERRIDE yes)", True, True),
            ("analysis", "SET(KEEP_IMPORT_PEER yes)\nSET(CPP_ANALYSIS_MODE yes)", True, False),
            ("empty_mask", "SET(KEEP_IMPORT_PEER yes)\nSET(NO_CHECK_IMPORTS_FOR_VALUE)", True, False),
            ("no_dart", "SET(OMIT_IMPORT_DART yes)", True, False),
            ("skip", "SET(SKIP_IMPORT_CHECK yes)", True, False),
            ("run", "SET(SKIP_IMPORT_CHECK yes)\nSET(RUN_IMPORT_CHECK yes)", True, True),
        )
        self.recurse(name for name, *_ in cases)
        for name, body, _, _ in cases:
            self.sources(name, "PY3_PROGRAM", allow + body)
        graph = self.graph_with_links()
        for name, _, peer, suite in cases:
            self.assert_import_check(graph, name, peer=peer, suite=suite)

    def test_import_handler_uses_the_explicit_macro_registration(self):
        plugin = (self.root / YTEST_PLUGIN).read_text()
        handler = function(plugin, "ADD_CHECK_PY_IMPORTS")
        lines = plugin.splitlines(keepends=True)
        offset = handler.decorator_list[0].lineno - 1
        lines[offset] = lines[offset].replace("@ymake.macro", "@register_macro")
        lines[offset:offset] = ["from ymake import macro as register_macro\n", "\n"]
        self.write_tree(YTEST_PLUGIN, "".join(lines))
        self.sources("program", "PY3_PROGRAM")
        self.recurse(("program",))
        self.assert_import_check(self.graph_with_links(), "program", peer=True, suite=True)

    def test_native_source_callback_can_request_import_checks(self):
        plugin = (self.root / PYBUILD_PLUGIN).read_text()
        if not self.legacy_py_program_callback():
            lines = plugin.splitlines(keepends=True)
            end = function(plugin, "py_program").end_lineno
            lines[end:end] = ["\n    if unit.get('MODULE_TYPE') == 'PROGRAM':\n", "        unit.onadd_check_py_imports()\n"]
            self.write_tree(PYBUILD_PLUGIN, "".join(lines))
        allow = self.allow_import_peer()
        self.recurse(("sources", "legacy_sources", "main_only", "no_sources", "peer_only", "masked"))
        self.sources("sources", "PROGRAM", allow, py_srcs=True)
        self.sources("legacy_sources", "PROGRAM", allow, py_srcs=True, python=2)
        self.sources("main_only", "PROGRAM", f"{allow}PY_MAIN(probe:main)")
        self.sources("no_sources", "PROGRAM", allow)
        self.sources("peer_only", "PROGRAM", f"{allow}PEERDIR({IMPORT_PEER})")
        self.sources("masked", "PROGRAM", f"{allow}SET(NO_CHECK_IMPORTS_FOR_VALUE)", py_srcs=True)

        graph = self.graph_with_links()
        self.assert_import_check(graph, "sources", peer=True, suite=True)
        self.assert_import_check(graph, "legacy_sources", peer=True, suite=True)
        self.assert_import_check(graph, "main_only", peer=True, suite=True)
        self.assert_import_check(graph, "no_sources", peer=False, suite=False)
        self.assert_import_check(graph, "peer_only", peer=True, suite=False)
        self.assert_import_check(graph, "masked", peer=False, suite=False)
        link = self.node(graph, "legacy_sources/probe")
        self.assertIn("$(B)/library/python/import_tracing/lib/libpypython-import_tracing-lib.global.a", link["inputs"])

    def test_native_callbacks_respect_guards_before_requesting_import_checks(self):
        plugin = (self.root / PYBUILD_PLUGIN).read_text()
        lines = plugin.splitlines(keepends=True)
        sources = function(plugin, "PY_SRCS")
        callback = next(node for node in ast.walk(sources)
                        if isinstance(node, ast.Expr) and ast.unparse(node.value) == "py_program(unit, py3)")
        i = callback.lineno - 1
        lines[i:i + 1] = ["        if unit.get('USE_SOURCE_IMPORT_CALLBACK') == 'yes':\n", "    " + lines[i]]
        program = function(plugin, "py_program")
        if self.legacy_py_program_callback():
            end = program.body[-1].lineno - 1
        else:
            end = program.end_lineno
            lines[end:end] = ["\n    if unit.get('MODULE_TYPE') == 'PROGRAM':\n", "        unit.onadd_check_py_imports()\n"]
        lines[end:end] = ["\n    if unit.get('DISABLE_IMPORT_CALLBACK'):\n", "        return\n"]
        self.write_tree(PYBUILD_PLUGIN, "".join(lines))
        allow = self.allow_import_peer()
        cases = (
            ("sources", "SET(USE_SOURCE_IMPORT_CALLBACK yes)", True, True),
            ("sources_without_callback", "", True, False),
            ("main_only", "PY_MAIN(probe:main)", False, True),
            ("main_early_return", "SET(DISABLE_IMPORT_CALLBACK yes)\nPY_MAIN(probe:main)", False, False),
        )
        self.recurse(name for name, *_ in cases)
        for name, body, py_srcs, _ in cases:
            self.sources(name, "PROGRAM", allow + body, py_srcs=py_srcs)
        graph = self.graph_with_links()
        for name, _, _, enabled in cases:
            self.assert_import_check(graph, name, peer=enabled, suite=enabled)

    def test_legacy_autocheck_disables_python2_suite_but_keeps_its_peer(self):
        config = (self.root / PYTHON_CONF).read_text()
        if "DISABLE_PY2_CHECKS=no" not in config:
            self.skipTest("the build configuration has no Python 2 autocheck switch")
        self.recurse(("py2_test", "py3_test"))
        self.sources("py2_test", "PY2TEST", test=True)
        self.sources("py3_test", "PY3TEST", test=True)

        graph = self.graph_with_links("-DAUTOCHECK=yes")
        self.node(graph, "py2_test/test-results/pytest/meta.json")
        self.assert_import_check(graph, "py2_test", peer=True, suite=False)
        self.assert_import_check(graph, "py3_test", peer=True, suite=True)
