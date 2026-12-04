import base64
import json
import shlex

from tst.make.lib import MakeTest, TS_CONFIG, nodejs_version


LINUX = ("--host-platform=default-linux-x86_64", "--target-platform=default-linux-x86_64")
AUTOCHECK = ("--dist", "-DAUTOCHECK=yes")
SQUASHFS = "SQUASHFS_TOOLS_RESOURCE_GLOBAL"
SQUASHFS_MANIFEST = "devtools/frontend_build_platform/nots/squashfs/resources.json"


class TypescriptHermeticTest(MakeTest):
    def package(self, module, macros=""):
        build = "TS_BUILD_SCRIPT(nots:build)\nTS_LINT(check)\n" if module == "TS_LIBRARY" else ""
        self.write("ya.make", f"{module}()\n{build}TS_BUILD_OUTPUTS(dist)\n{macros}END()\n")
        self.write("package.json", json.dumps({
            "name": "@e2e/hermetic", "version": "1.0.0", "files": ["src", "dist"],
            "engines": {"node": nodejs_version(self.root)},
            "scripts": {"nots:build": "tsc", "check": "true"},
        }))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write("tsconfig.json", '{"compilerOptions":{"outDir":"dist"},"include":["src/**/*.ts"]}')
        self.write("src/answer.ts", "export const answer = 42;\n")
        self.write(".eslintrc.js", "module.exports = {};\n")

    def operands(self, args, flag):
        return [args[i + 1] for i, arg in enumerate(args) if arg == flag]

    def assert_squashfs_resource(self, graph, node, value):
        manifest = json.loads((self.root / SQUASHFS_MANIFEST).read_text())
        uri = manifest["by_platform"]["linux-x86_64"]["uri"]
        value = value.replace("$(BUILD_ROOT)", "$(B)")
        if value.startswith("$(B)/"):
            fetch, = [candidate for candidate in graph["graph"] if value in candidate["outputs"]]
            self.assertIn(fetch["uid"], node["deps"])
            descriptors = [json.loads(resource) for command in fetch["cmds"]
                           for resource in self.operands(command["cmd_args"], "--resource-json")]
            descriptor, = descriptors
        else:
            self.assertRegex(value, r"^\$\(SQUASHFS_TOOLS(?:-[^)]+)?\)$")
            descriptor, = [resource for resource in graph["conf"]["resources"] if resource["pattern"] == value[2:-1]]
        self.assertIn(uri, {resource["resource"] for resource in descriptor["resources"]})

    def assert_hermetic_actions(self, flags, *, hermetic, local_cli, build_hermetic=None):
        graph = self.graph(*LINUX, *flags)
        prepared = self.node(graph, "pnpm-workspace.yaml")
        built = self.node(graph, "output.tar")
        self.assertIn(prepared["uid"], built["deps"])
        if build_hermetic is None:
            build_hermetic = hermetic
        for node, kind, action, enabled in ((prepared, "TS_DEP", "prepare-deps", hermetic),
                                            (built, "TS_LIB", "build-library", build_hermetic)):
            with self.subTest(action=action):
                self.assertEqual(node["kv"]["p"], kind)
                args, = [cmd["cmd_args"] for cmd in node["cmds"] if action in cmd["cmd_args"]]
                self.assertEqual(self.operands(args, "--local-cli"), [local_cli])
                self.assertEqual(self.operands(args, "--hermetic-node-modules"), ["yes"] if enabled else [])
                squashfs = self.operands(args, "--squashfs-tools-path")
                self.assertEqual(len(squashfs), int(enabled))
                if enabled:
                    self.assert_squashfs_resource(graph, node, squashfs[0])
                self.assertEqual(node["requirements"].get("ram_disk", 0), 4 if enabled else 0)
        self.assertEqual(f"$(B)/{self.project_name}/node_modules.layer" in prepared["outputs"], hermetic)

    def assert_hermetic_check(self, flags, *, hermetic, legacy=False):
        graph = self.graph("-t", *LINUX, *flags)
        checked = self.node(graph, f"test-results/{'eslint' if legacy else 'ts_lint_check'}/meta.json")
        prepared = self.node(graph, "pnpm-workspace.yaml")
        self.assertIn(prepared["uid"], checked["deps"])
        args, = [cmd["cmd_args"] for cmd in checked["cmds"] if "--recipes" in cmd["cmd_args"]]
        recipes, = self.operands(args, "--recipes")
        recipe = shlex.split(base64.b64decode(recipes).decode().splitlines()[0])
        extract = hermetic and not legacy
        self.assertEqual(recipe[1], "extract-node-modules" if extract else "install-node-modules")
        self.assertEqual("node_modules.layer" in recipe, extract)
        self.assertEqual(self.operands(recipe, "--hermetic-node-modules"), ["yes"] if hermetic and legacy else [])
        self.assertEqual(self.operands(recipe, "--squashfs-tools-path"), ["$" + SQUASHFS] if hermetic else [])
        squashfs = [arg.split("::", 1)[1] for arg in self.operands(args, "--global-resource")
                    if arg.startswith(SQUASHFS + "::")]
        self.assertEqual(len(squashfs), int(hermetic))
        if hermetic:
            self.assert_squashfs_resource(graph, checked, squashfs[0])

    def test_legacy_tsc_prepares_and_builds_the_layer_in_autocheck(self):
        self.require_legacy_ts_module("TS_TSC")
        self.package("TS_TSC")
        for flags, hermetic in ((AUTOCHECK, True), (("--dist",), False)):
            with self.subTest(flags=flags):
                self.assert_hermetic_actions(flags, hermetic=hermetic, local_cli="no")

    def test_legacy_eslint_recipe_uses_the_configured_squashfs_resource(self):
        self.require_legacy_ts_module("TS_TSC")
        for macros, hermetic in (("", True), ("DISABLE_HERMETIC_NODE_MODULES()\n", False)):
            with self.subTest(macros=macros):
                self.package("TS_TSC", macros)
                self.assert_hermetic_check(AUTOCHECK, hermetic=hermetic, legacy=True)

    def test_module_opt_out_applies_to_prepare_build_and_check(self):
        self.package("TS_LIBRARY", "DISABLE_HERMETIC_NODE_MODULES()\n")
        self.assert_hermetic_actions(AUTOCHECK, hermetic=False, local_cli="no")
        self.assert_hermetic_check(AUTOCHECK, hermetic=False)

    def test_hermetic_predicate_is_evaluated_in_each_configured_sibling(self):
        declarations = "build/conf/ts/ts_library.conf"
        config = (self.root / declarations).read_text()
        for original, replacement, enabled in (
            ("module BUILD:", "module ARCHIVE:", "no"),
            ("module TS_PREPARE_DEPS:", "module PREPARE:", "yes"),
        ):
            body = config.index("\n", config.index(original))
            config = config[:body] + f"\n        SET(HERMETIC_IN_THIS_VARIANT {enabled})" + config[body:]
            config = config.replace(original, replacement, 1)
        config = config.replace(".PEERDIRSELF=TS_PREPARE_DEPS", ".PEERDIRSELF=PREPARE", 1)
        self.write_tree(declarations, config)

        plugin = "build/plugins/nots.py"
        source = (self.root / plugin).read_text()
        predicate = "def _use_hermetic_node_modules(unit: ymake.Unit) -> bool:\n"
        self.assertIn(predicate, source)
        self.write_tree(plugin, source.replace(predicate, predicate + """\
    if unit.get("HERMETIC_IN_THIS_VARIANT") != "yes":
        return False
""", 1))
        self.package("TS_LIBRARY")
        self.assert_hermetic_actions(AUTOCHECK, hermetic=True, build_hermetic=False, local_cli="no")

    def test_legacy_conditional_default_applies_to_command_line(self):
        if "TS_DISABLE_HERMETIC_NODE_MODULES=no" not in (self.root / TS_CONFIG).read_text():
            self.skipTest("requires the legacy conditional hermetic setting")
        self.package("TS_LIBRARY")
        for flags, hermetic in (
            (("-DTS_DISABLE_HERMETIC_NODE_MODULES=no",), False),
            ((*AUTOCHECK, "-DTS_DISABLE_HERMETIC_NODE_MODULES=no"), True),
            ((*AUTOCHECK, "-DTS_DISABLE_HERMETIC_NODE_MODULES=yes"), False),
        ):
            with self.subTest(flags=flags, graph="build"):
                self.assert_hermetic_actions(flags, hermetic=hermetic, local_cli="no")
            with self.subTest(flags=flags, graph="test"):
                self.assert_hermetic_check(flags, hermetic=hermetic)

    def test_current_dist_defaults_and_overrides(self):
        conf = (self.root / TS_CONFIG).read_text()
        if '_TS_HERMETIC_NODE_MODULES_DEFAULT' not in conf or '$TS_HERMETIC == "yes"' not in conf:
            self.skipTest("requires front-end hermetic defaults for distbuild")
        self.package("TS_LIBRARY")
        for flags, hermetic, local_cli in (
            ((), False, "yes"),
            (("--dist",), True, "no"),
            (("--dist", "-DTS_DISABLE_HERMETIC_NODE_MODULES=yes"), True, "no"),
            (("--dist", "--target-platform-flag=TS_HERMETIC_NODE_MODULES=no"), False, "no"),
            (("--dist", "-DTS_LOCAL_CLI=yes"), False, "yes"),
        ):
            with self.subTest(flags=flags):
                self.assert_hermetic_actions(flags, hermetic=hermetic, local_cli=local_cli)
                self.assert_hermetic_check(flags, hermetic=hermetic)
