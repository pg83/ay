import json

from tst.make import autocheck
from tst.make.arcmount import ArcMount
from tst.make.lib import MakeTest, PROJECT, xfail_on_ay
from tst.make.test_style_graphs import LINT_CONSTANTS, LINT_FIELDS, lint_option


CORE_CONF = "build/ymake.core.conf"
ALLOWLIST = "    _CUSTOM_CLANG_FORMAT_ALLOWED_PATHS = ("
CONFIG_TYPE_ERROR = (
    "Unexpected error while creating dart record TypeError('sequence item 0: expected str instance, tuple found'),"
    " field LINT-CONFIGS"
)


def mapping_entry(source, mapping, key, value):
    head, body = source.split(f"{mapping} = {{\n", 1)
    entries, tail = body.split("\n}", 1)
    lines = entries.splitlines()
    index, = [i for i, line in enumerate(lines) if line.startswith(f"    {key}: ")]
    lines[index] = f"    {key}: {value},"
    return head + f"{mapping} = {{\n" + "\n".join(lines) + "\n}" + tail


class CppStyleDeclarationsTest(MakeTest):
    def library(self, style, settings=""):
        self.write("ya.make", f"LIBRARY()\nSRCS(answer.cpp)\n{settings}{style}\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")

    def maps_library(self):
        self.library("STYLE_CPP_MAPS()", f"SET(CPP_LINTERS_DEFAULT_CONFIGS {PROJECT}/configs.json)\n")
        self.write("configs.json", json.dumps({"clang_format_18_vanilla": PROJECT + "/.clang-format"}))
        self.write(".clang-format", "BasedOnStyle: LLVM\n")

    def assert_maps_check(self):
        node = self.node(self.graph("-t"), "test-results/clang_format_18_vanilla/meta.json")
        self.assertEqual(lint_option(node, "--config"), [f"$(S)/{PROJECT}/.clang-format"])
        self.assertIn("custom_clang_format_bin=clang-format", lint_option(node, "--extra-param"))

    def assert_resources(self, graph, *names):
        node = self.node(graph, "test-results/clang_format/meta.json")
        self.assertEqual({value.split("::")[0] for value in lint_option(node, "--global-resource")}, set(names))

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/_dart_fields.py at run time")
    def test_allowlist_uses_python_string_literals(self):
        self.maps_library()
        original = (self.root / LINT_FIELDS).read_text()
        for expression in (f'r"{PROJECT}"', f'u"{PROJECT}"', f'"{PROJECT[:1]}" "\\N{{LOW LINE}}{PROJECT[2:]}"'):
            with self.subTest(expression=expression):
                self.write_tree(LINT_FIELDS, original.replace(ALLOWLIST, ALLOWLIST + f"\n        {expression},", 1))
                self.assert_maps_check()

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/_dart_fields.py at run time")
    def test_allowlist_resolves_normalized_names(self):
        self.maps_library()
        original = (self.root / LINT_FIELDS).read_text()
        source = original.replace("class LintExtraParams:", f"préfixe = {PROJECT!r}\n\n\nclass LintExtraParams:", 1)
        self.write_tree(LINT_FIELDS, source.replace(ALLOWLIST, ALLOWLIST + "\n        pre\u0301fixe,", 1))
        self.assert_maps_check()

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/_dart_fields.py at run time")
    def test_allowlist_resolves_names_in_the_class_body(self):
        self.maps_library()
        original = (self.root / LINT_FIELDS).read_text()
        source = original.replace("class LintExtraParams:", f"""_prefix = "unrelated"


class LintExtraParams:
    _prefix = {PROJECT!r}
""", 1)
        self.write_tree(LINT_FIELDS, source.replace(ALLOWLIST, ALLOWLIST + "\n        _prefix,", 1))
        self.assert_maps_check()

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/_dart_fields.py at run time")
    def test_allowlist_folds_shared_tuples_in_class_scope(self):
        self.maps_library()
        original = (self.root / LINT_FIELDS).read_text()
        source = original.replace("class LintExtraParams:", f"""_prefixes = ("unrelated",)


class SharedClangPaths:
    préfixes = ({PROJECT!r},)


class LintExtraParams:
    _prefixes = SharedClangPaths.préfixes
    _allowed = (*_prefixes,)
""", 1)
        self.write_tree(LINT_FIELDS, source.replace(ALLOWLIST, ALLOWLIST.replace("= (", "= _allowed + ("), 1))
        self.assert_maps_check()

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_config_types_follow_reused_tuples(self):
        self.library("STYLE_CPP(CONFIG_TYPE custom.format)", f"SET(MODULE_COMMON_CONFIGS_DIR {PROJECT}/config)\n")
        self.write("config/custom.format", "BasedOnStyle: LLVM\n")
        original = (self.root / LINT_CONSTANTS).read_text()
        source = mapping_entry(original, "LINTER_CONFIG_TYPES", "CppLinterName.ClangFormat", "_cpp_config_types")
        source = source.replace("LINTER_CONFIG_TYPES = {", """class CppFormatConfig:
    name = "custom.format"
    standalone = (name,)


_cpp_config_types = [CppFormatConfig.standalone]


LINTER_CONFIG_TYPES = {""", 1)
        self.write_tree(LINT_CONSTANTS, source)
        node = self.node(self.graph("-t"), "test-results/clang_format/meta.json")
        self.assertEqual(lint_option(node, "--config"), [f"$(S)/{PROJECT}/config/custom.format"])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_check_keeps_each_config_type_keyword(self):
        self.library("E2E_CPP_CHECK()", f"SET(MODULE_COMMON_CONFIGS_DIR {PROJECT}/config)\n")
        for name in ("first.format", "second.format"):
            self.write(f"config/{name}", "BasedOnStyle: LLVM\n")
        original = (self.root / LINT_CONSTANTS).read_text()
        self.write_tree(LINT_CONSTANTS, mapping_entry(
            original, "LINTER_CONFIG_TYPES", "CppLinterName.ClangFormat", "(('first.format', 'second.format'),)",
        ))
        core = (self.root / CORE_CONF).read_text()
        self.write_tree(CORE_CONF, core + """
macro E2E_CPP_CHECK() {
    _ADD_CPP_LINTER_CHECK(NAME clang_format WRAPPER_SCRIPT tools/cpp_style_checker/wrapper.py CONFIG_TYPE first.format CONFIG_TYPE second.format)
}
""")
        node = self.node(self.graph("-t"), "test-results/clang_format/meta.json")
        self.assertEqual(lint_option(node, "--config"), [
            f"$(S)/{PROJECT}/config/first.format", f"$(S)/{PROJECT}/config/second.format",
        ])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_resource_mapping_folds_reused_pairs(self):
        self.library("STYLE_CPP()")
        original = (self.root / LINT_CONSTANTS).read_text()
        source = mapping_entry(original, "LINTER_TO_GLOBAL_RESOURCES", "CppLinterName.ClangFormat", "_formatter_resources")
        source = source.replace("LINTER_TO_GLOBAL_RESOURCES = {", """class FormatterResources:
    black = ["build/external_resources/black", BLACK_RESOURCE]
    clang = ("build/platform/clang/clang-format", CLANG_FORMAT_RESOURCE)


_formatter_resources = [FormatterResources.black, FormatterResources.clang]


LINTER_TO_GLOBAL_RESOURCES = {""", 1)
        self.write_tree(LINT_CONSTANTS, source)
        self.assert_resources(self.graph("-t"), "BLACK_RESOURCE_GLOBAL", "CLANG_FORMAT_RESOURCE_GLOBAL")

    def test_cpp_style_ignores_unrelated_dictionary_values(self):
        self.library("STYLE_CPP()")
        original = (self.root / LINT_CONSTANTS).read_text()
        source = mapping_entry(
            original, "LINTER_TO_GLOBAL_RESOURCES", "PythonLinterName.Black",
            "tuple([('build/external_resources/black', BLACK_RESOURCE)])",
        )
        source = mapping_entry(source, "LINTER_CONFIG_TYPES", "PythonLinterName.Ruff", "tuple([('ruff.toml',)])")
        self.write_tree(LINT_CONSTANTS, source)
        self.assert_resources(self.graph("-t"), "CLANG_FORMAT_RESOURCE_GLOBAL")

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_warm_tree_index_picks_up_resource_mapping_updates(self):
        self.tree_index_compared = False
        self.library("STYLE_CPP()")
        original = (self.root / LINT_CONSTANTS).read_text()
        updated = original + """
LINTER_TO_GLOBAL_RESOURCES.update({
    CppLinterName.ClangFormat: [('build/external_resources/black', BLACK_RESOURCE)],
})
"""
        self.write_tree(LINT_CONSTANTS, original)
        flags = ["-t"]
        env = {}
        if self.backend == "ay":
            mount = ArcMount(self.root, self.work)
            mount.commit(self.project)
            mount.edit(self.root, self.root / LINT_CONSTANTS)
            flags += ["--tree-index", str(self.work / "index")]
            env = {**mount.environment, "AY_TREE_READS": "1"}

        for source, resource in (
            (original, "CLANG_FORMAT_RESOURCE_GLOBAL"),
            (updated, "BLACK_RESOURCE_GLOBAL"),
            (original, "CLANG_FORMAT_RESOURCE_GLOBAL"),
        ):
            with self.subTest(resource=resource):
                self.write_tree(LINT_CONSTANTS, source)
                if self.backend == "ay":
                    mount.edit(self.root, self.root / LINT_CONSTANTS)
                self.assert_resources(self.graph(*flags, env=env), resource)
                if self.backend == "ay":
                    warm = self.make(*flags, env=env)
                    self.assert_resources(self.read_graph(warm), resource)
                    self.assertNotIn(f"tree: read {LINT_CONSTANTS}", warm.stderr)


class CppStyleInvocationTest(MakeTest):
    def program(self, body):
        self.write("ya.make", f"PROGRAM(answer)\nSRCS(main.cpp)\n{body}\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")

    def peer(self):
        self.write("peer/ya.make", "LIBRARY(format-peer)\nNO_RUNTIME()\nNO_LINT()\nSET(NEED_PLATFORM_PEERDIRS no)\nSRCS(format.cpp)\nEND()\n")
        self.write("peer/format.cpp", "int format() { return 42; }\n")

    def autocheck_outputs(self):
        configure = self.autocheck_configure()
        graph = json.loads(autocheck.read_uc(self.work / f"autocheck-{self.calls}/result/graph.json.uc"))
        outputs = {
            output.replace("$(BUILD_ROOT)", "$(B)")
            for node in graph["graph"] for output in node.get("outputs", [])
            if f"/{PROJECT}/" in output
        }
        return configure["configure_errors"], outputs

    def test_configured_positional_wrapper_keeps_check_and_peer(self):
        self.program(f"SET(FORMATTER_PEER {PROJECT}/peer)\nSTYLE_CPP(mode=strict)")
        self.peer()
        core = (self.root / CORE_CONF).read_text()
        start = core.index('macro STYLE_CPP(CONFIG_TYPE="") {')
        end = core.index("\n}", start)
        wrapper = core[start:end].replace('CONFIG_TYPE=""', 'CONFIG_TYPE="", Params...')
        wrapper = wrapper.replace("    _ADD_CPP_LINTER_CHECK(", "    PEERDIR($FORMATTER_PEER)\n    _ADD_CPP_LINTER_CHECK(")
        wrapper = wrapper.replace("CONFIG_TYPE $CONFIG_TYPE)", "CONFIG_TYPE $CONFIG_TYPE EXTRA_PARAMS $Params)")
        self.write_tree(CORE_CONF, core[:start] + "FORMATTER_PEER=\n" + wrapper + core[end:])
        node = self.node(self.graph("-t"), "test-results/clang_format/meta.json")
        self.assertIn("mode=strict", lint_option(node, "--extra-param"))
        self.node(self.graph(), "peer/libformat-peer.a")

    def test_disabled_style_skips_config_diagnostic(self):
        self.program("NO_LINT()\nSTYLE_CPP(bogus)")
        errors, outputs = self.autocheck_outputs()
        self.assertTrue(all("LINT-CONFIGS" not in triple[0] for triple in errors.get(PROJECT, [])), errors)
        self.assertNotIn(f"$(B)/{PROJECT}/test-results/clang_format/meta.json", outputs)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_config_type_does_not_match_a_list(self):
        self.program(f"SET(MODULE_COMMON_CONFIGS_DIR {PROJECT}/config)\nSTYLE_CPP(CONFIG_TYPE .clang-format)")
        self.write("config/.clang-format", "BasedOnStyle: LLVM\n")
        original = (self.root / LINT_CONSTANTS).read_text()
        self.write_tree(LINT_CONSTANTS, mapping_entry(
            original, "LINTER_CONFIG_TYPES", "CppLinterName.ClangFormat", '[[".clang-format"]]',
        ))
        errors, outputs = self.autocheck_outputs()
        self.assertEqual(errors, {PROJECT: [[CONFIG_TYPE_ERROR.replace("tuple found", "list found"), 0, 0]]})
        self.assertNotIn(f"$(B)/{PROJECT}/test-results/clang_format/meta.json", outputs)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/lib/test_const/__init__.py at run time")
    def test_invalid_config_keeps_formatter_peer_and_other_check(self):
        self.peer()
        original = (self.root / LINT_CONSTANTS).read_text()
        self.write_tree(LINT_CONSTANTS, mapping_entry(
            original, "LINTER_TO_GLOBAL_RESOURCES", "CppLinterName.ClangFormat",
            f"(('{PROJECT}/peer', CLANG_FORMAT_RESOURCE),)",
        ))
        core = (self.root / CORE_CONF).read_text()
        self.write_tree(CORE_CONF, core + """
macro E2E_OTHER_CPP_CHECK() {
    _ADD_CPP_LINTER_CHECK(NAME clang_format_15 WRAPPER_SCRIPT tools/cpp_style_checker/wrapper.py)
}
""")
        for invalid in ("STYLE_CPP(bogus)", "STYLE_CPP(CONFIG_TYPE bogus)"):
            with self.subTest(invalid=invalid):
                self.program(f"NO_RUNTIME()\nSET(NEED_PLATFORM_PEERDIRS no)\n{invalid}\nE2E_OTHER_CPP_CHECK()")
                errors, outputs = self.autocheck_outputs()
                self.assertEqual(errors, {PROJECT: [[CONFIG_TYPE_ERROR, 0, 0]]})
                self.assertIn(f"$(B)/{PROJECT}/peer/libformat-peer.a", outputs)
                self.assertIn(f"$(B)/{PROJECT}/test-results/clang_format_15/meta.json", outputs)
                self.assertNotIn(f"$(B)/{PROJECT}/test-results/clang_format/meta.json", outputs)
