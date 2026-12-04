import ast
import json

from tst.make.lib import MakeTest, nodejs_version, ts_resource_paths


TIER0 = "devtools/frontend_build_platform/nots/tier0-settings/src"
TS_CONF = "build/conf/ts/ts.conf"
NOTS_PLUGIN = "build/plugins/nots.py"
NOTS = "devtools/frontend_build_platform/nots"


class TypescriptRuntimeInputsTest(MakeTest):
    def package(self, *, nested=False):
        directory = "pkg/" if nested else ""
        if nested:
            self.write("ya.make", "RECURSE(pkg)\n")
        self.write(f"{directory}ya.make", "TS_PACKAGE()\nEND()\n")
        self.write(f"{directory}package.json", json.dumps({
            "name": "@e2e/runtime-inputs", "version": "1.0.0",
            "engines": {"node": nodejs_version()}, "files": ["index.js"],
        }))
        self.write(f"{directory}pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write(f"{directory}index.js", "export const answer = 42;\n")

    def supports_pnpmfile(self):
        return "pnpmfile: string-list" in (self.root / TIER0 / "settings.yaml").read_text()

    def actions(self, graph, directory=""):
        for output, action in (("pnpm-workspace.yaml", "prepare-deps"), ("output.tar", "build-package")):
            node = self.node(graph, directory + output)
            command, = [cmd for cmd in node["cmds"] if action in cmd["cmd_args"]]
            yield action, node, command

    def assert_tool(self, node, command, tool):
        executable = command["cmd_args"][0].replace("$(BUILD_ROOT)", "$(B)")
        self.assertEqual(executable, f"$(B)/{NOTS}/{tool}")
        self.assertIn(executable, node["inputs"])

    def assert_action_environment(self, node, command, name, value):
        self.assertEqual(node["env"].get(name), value)
        for other in node["cmds"]:
            self.assertEqual(other["env"].get(name), value if other is command else None)

    def require_current_tool_plugin(self):
        conf = (self.root / TS_CONF).read_text()
        if "TS_NOTS_BUILDER_IMPL=" in conf or "_NOTS_TOOL_CONFIGURE()" not in conf:
            self.skipTest("requires the unified nots tool configuration")

    def extend_tool_plugin(self, statements):
        plugin = (self.root / NOTS_PLUGIN).read_text()
        configure = next(node for node in ast.parse(plugin).body
                         if isinstance(node, ast.FunctionDef) and node.name == "_NOTS_TOOL_CONFIGURE")
        lines = plugin.splitlines(keepends=True)
        lines.insert(configure.end_lineno, "\n".join("    " + line for line in statements.splitlines()) + "\n")
        self.write_tree(NOTS_PLUGIN, "".join(lines))

    def test_archiver_environment_is_declared_on_nots_nodes(self):
        self.require_current_tool_plugin()
        self.package(nested=True)
        self.write("ya.make", "RECURSE(pkg lib schema)\n")
        self.write("lib/ya.make", "TS_LIBRARY()\nTS_BUILD_SCRIPT(nots:build)\nTS_BUILD_OUTPUTS(dist)\nEND()\n")
        manifest = json.loads((self.project / "pkg/package.json").read_text())
        manifest.update(name="@e2e/runtime-library", files=["dist"], scripts={"nots:build": "node index.js"})
        self.write("lib/package.json", json.dumps(manifest))
        self.write("lib/index.js", "console.log(42);\n")
        self.write("schema/ya.make", "PROTO_LIBRARY()\nONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)\n"
                   "TS_PROTO_PACKAGE_NAME(@e2e/runtime-schema)\nSRCS(answer.proto)\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3"; message Answer { int32 value = 1; }\n')

        graph = self.graph()
        actions = [(directory + "/pnpm-workspace.yaml", "prepare-deps") for directory in ("pkg", "lib", "schema")]
        actions += [("pkg/output.tar", "build-package"), ("lib/output.tar", "build-library"),
                    ("schema/output.tar", "build-ts-proto")]
        for output, action in actions:
            with self.subTest(output=output):
                node = self.node(graph, output)
                command, = [cmd for cmd in node["cmds"] if action in cmd["cmd_args"]]
                name = "NOTS_BSDTAR_PATH"
                archiver = command["env"].get(name, "")
                self.assertRegex(archiver, r"^\$(?:\(BSDTAR(?:-[^)]+)?\)|\((?:B|BUILD_ROOT)\)/resources/BSDTAR)/bsdtar$")
                self.assert_action_environment(node, command, name, archiver)

    def test_node_environment_follows_the_configured_archiver_assignment(self):
        self.require_current_tool_plugin()
        self.package()
        self.extend_tool_plugin('''if unit.get("E2E_ARCHIVER_ENV") == "override":
    unit.set(["_NOTS_BSDTAR_ENV", "NOTS_BSDTAR_PATH=$BSDTAR_RESOURCE_GLOBAL/custom-archive"])
else:
    unit.set(["_NOTS_BSDTAR_ENV", ""])''')

        for mode in ("override", "empty"):
            graph = self.graph(f"-DE2E_ARCHIVER_ENV={mode}")
            for action, node, command in self.actions(graph):
                with self.subTest(mode=mode, action=action):
                    name = "NOTS_BSDTAR_PATH"
                    if mode == "override":
                        value = command["env"].get(name, "")
                        self.assertTrue(value.endswith("/custom-archive"), value)
                    else:
                        value = None
                    self.assert_action_environment(node, command, name, value)

    def test_static_tool_environment_comes_from_its_command(self):
        conf = (self.root / TS_CONF).read_text()
        definition = next((line for line in conf.splitlines() if line.startswith("NOTS_TOOL=${tool:")), None)
        if definition is None:
            self.skipTest("requires a static NOTS_TOOL declaration")
        self.package()
        for action, node, command in self.actions(self.graph()):
            with self.subTest(action=action, configured=False):
                self.assert_action_environment(node, command, "NOTS_BSDTAR_PATH", None)
        self.write_tree(TS_CONF, conf.replace(definition, definition + ' ${env:"E2E_COMMAND_ENV=static"}', 1))
        for action, node, command in self.actions(self.graph()):
            with self.subTest(action=action, configured=True):
                self.assert_action_environment(node, command, "E2E_COMMAND_ENV", "static")
                self.assert_action_environment(node, command, "NOTS_BSDTAR_PATH", None)

    def test_tier0_runtime_files_are_inputs_to_both_actions(self):
        self.package()
        files = ["settings.yaml", "settings.schema.json"]
        if self.supports_pnpmfile():
            files.append("pnpmfile.mjs")
        configure_only = [f"$(S)/{path}" for path in ts_resource_paths(self.root).values()]
        for action, node, command in self.actions(self.graph()):
            for name in files:
                with self.subTest(action=action, file=name):
                    source = f"$(S)/{TIER0}/{name}"
                    self.assertIn(source, node["inputs"])
                    self.assertFalse(any(arg.endswith(f"/{TIER0}/{name}") for arg in command["cmd_args"]))
            with self.subTest(action=action, inputs="configure-only"):
                self.assertEqual(set(configure_only).intersection(node["inputs"]), set())

    def test_tier0_settings_path_uses_the_module_configuration(self):
        self.package(nested=True)
        override = f"{self.project_name}/policy/override.yaml"
        self.write("policy/override.yaml", (self.root / TIER0 / "settings.yaml").read_text())
        graph = self.graph(f"-DT0_SETTINGS_PATH={override}")
        for action, node, _ in self.actions(graph, "pkg/"):
            with self.subTest(action=action):
                self.assertIn(f"$(S)/{override}", node["inputs"])
                self.assertNotIn(f"$(S)/{TIER0}/settings.yaml", node["inputs"])

    def test_nots_actions_receive_the_archiver_resource(self):
        self.package()
        graph = self.graph()
        for action, node, command in self.actions(graph):
            with self.subTest(action=action):
                self.assertIn("NOTS_BSDTAR_PATH", command["env"])
                executable = command["env"]["NOTS_BSDTAR_PATH"]
                self.assertTrue(executable.endswith("/bsdtar"), executable)
                root = executable.removesuffix("/bsdtar")
                if root.startswith("$(B)/"):
                    producer, = [n for n in graph["graph"] if root in n["outputs"]]
                    self.assertIn(producer["uid"], node["deps"])
                else:
                    self.assertRegex(root, r"^\$\(BSDTAR-[^)]+\)$")
                    self.assertIn(root[2:-1], {r["pattern"] for r in graph["conf"]["resources"]})
                for other in node["cmds"]:
                    if other is not command:
                        self.assertNotIn("NOTS_BSDTAR_PATH", other["env"])

    def test_retired_builder_flags_do_not_change_the_tool(self):
        self.require_current_tool_plugin()
        self.package()
        for impl in ("python", "typescript"):
            with self.subTest(implementation=impl):
                graph = self.graph(f"-DTS_NOTS_BUILDER_IMPL={impl}", f"--host-platform-flag=TS_NOTS_BUILDER_IMPL={impl}")
                for action, node, command in self.actions(graph):
                    with self.subTest(action=action):
                        self.assert_tool(node, command, "builder/builder")
                        for file in ("settings.yaml", "settings.schema.json", "pnpmfile.mjs"):
                            self.assertIn(f"$(S)/{TIER0}/{file}", node["inputs"])
                        self.assertIn("NOTS_BSDTAR_PATH", command["env"])

    def test_current_bootstrap_uses_the_configured_module(self):
        self.require_current_tool_plugin()
        self.package()
        graph = self.graph("-DTS_USE_PREBUILT_NOTS_TOOL=no", f"-D_NOTS_BOOTSTRAP_MODULES={self.project_name}")
        for action, node, command in self.actions(graph):
            with self.subTest(action=action):
                self.assert_tool(node, command, "bootstrap/builder")
                self.assertIn(f"$(S)/{TIER0}/pnpmfile.mjs", node["inputs"])
                self.assertIn("NOTS_BSDTAR_PATH", command["env"])

    def test_configured_macro_supplies_the_tool_without_plugin_peers(self):
        if "TS_NOTS_BUILDER_IMPL=" not in (self.root / TS_CONF).read_text():
            self.skipTest("requires the legacy configuration with a static tool command")
        definitions = (TS_CONF, "build/conf/ts/node_modules.conf")
        for definition in definitions:
            if "\n    _NOTS_TOOL_CONFIGURE()\n" not in (self.root / definition).read_text():
                self.skipTest("requires the shared tool configuration calls")
        self.package(nested=True)
        tool = f"{NOTS}/bootstrap"
        for definition in definitions:
            config = (self.root / definition).read_text()
            config = config.replace("\n    _NOTS_TOOL_CONFIGURE()\n", "\n    _E2E_NOOP_TOOL_CONFIGURE()\n", 1)
            if definition == TS_CONF:
                tool_definition, = [line for line in config.splitlines() if line.startswith("NOTS_TOOL=")]
                config = config.replace(tool_definition, f'NOTS_TOOL=${{tool:"{tool}"}}', 1)
                config = "macro _E2E_NOOP_TOOL_CONFIGURE() {\n    ENABLE(_E2E_TOOL_CONFIGURED)\n}\n" + config
            self.write_tree(definition, config)

        graph = self.graph("--host-platform-flag=_NOTS_BOOTSTRAP_TYPESCRIPT=yes")
        executable = f"$(B)/{tool}/builder"
        producer, = [node for node in graph["graph"] if executable in node["outputs"]]
        for action, node, command in self.actions(graph, "pkg/"):
            with self.subTest(action=action):
                args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
                self.assertEqual(args[0], executable)
                self.assertIn(executable, node["inputs"])
                self.assertIn(producer["uid"], node["deps"])
                self.assertNotIn("NOTS_BSDTAR_PATH", command["env"])
                self.assertNotIn(f"$(S)/{TIER0}/settings.yaml", node["inputs"])
                if "--bun-bin" in args:
                    self.assertEqual(args[args.index("--bun-bin") + 1], "/bun")

    def test_bun_resource_requires_the_configured_peer(self):
        self.require_current_tool_plugin()
        self.package()
        plugin = (self.root / NOTS_PLUGIN).read_text()
        changed = plugin.replace('"build/platform/bun", "devtools/frontend_build_platform/nots/bsdtar"',
                                 '"devtools/frontend_build_platform/nots/bsdtar"', 1)
        self.assertNotEqual(plugin, changed)
        self.write_tree(NOTS_PLUGIN, changed)
        for action, node, command in self.actions(self.graph()):
            with self.subTest(action=action):
                args = command["cmd_args"]
                self.assertEqual(args[args.index("--bun-bin") + 1], "/bun")
                self.assertIn("NOTS_BSDTAR_PATH", command["env"])

    def test_nested_configure_call_reads_final_module_variables(self):
        self.require_current_tool_plugin()
        self.package()
        self.write("ya.make", "TS_PACKAGE()\nSET(_E2E_TOOL_CONTEXT project)\nEND()\n")
        for definition in (TS_CONF, "build/conf/ts/node_modules.conf"):
            config = (self.root / definition).read_text()
            config = config.replace("\n    _NOTS_TOOL_CONFIGURE()\n", "\n    _E2E_CONFIGURE_NOTS()\n", 1)
            if definition == TS_CONF:
                config = '''macro _E2E_CONFIGURE_NOTS() {
    SET(_E2E_TOOL_CONTEXT before)
    _NOTS_TOOL_CONFIGURE()
    SET(_E2E_TOOL_CONTEXT after)
}
''' + config
            self.write_tree(definition, config)
        self.extend_tool_plugin('''unit.set(["_E2E_TOOL_ENV", "E2E_TOOL_CONTEXT=" + unit.get("_E2E_TOOL_CONTEXT")])
unit.set(["NOTS_TOOL", tool + ' ${env:_E2E_TOOL_ENV}'])''')
        for action, node, command in self.actions(self.graph()):
            with self.subTest(action=action):
                self.assert_tool(node, command, "builder/builder")
                self.assertEqual(command["env"].get("E2E_TOOL_CONTEXT"), "project")

    def test_tool_plugin_adds_reachable_quoted_inputs(self):
        self.require_current_tool_plugin()
        self.package(nested=True)
        extra = f"{self.project_name}/policy/runtime settings.yaml"
        self.write("policy/runtime settings.yaml", "{}\n")
        self.extend_tool_plugin('''if unit.get("MODDIR") == unit.get("E2E_NOTS_MODULE"):
    filename = unit.get_subst("E2E_NOTS_INPUT")
    extra = f'${{hide;context=TEXT;input=TEXT:"$S/{filename}"}}'
    unit.set(["NOTS_TOOL", tool + " " + extra])''')

        for active in (True, False):
            with self.subTest(active=active):
                module = f"{self.project_name}/pkg" if active else self.project_name
                graph = self.graph(f"-DE2E_NOTS_MODULE={module}", f"-DE2E_NOTS_INPUT={extra}")
                for action, node, command in self.actions(graph, "pkg/"):
                    with self.subTest(action=action):
                        self.assertEqual(f"$(S)/{extra}" in node["inputs"], active)
                        self.assertFalse(any(arg.endswith("/" + extra) for arg in command["cmd_args"]))

    def test_tool_plugin_resources_use_the_host_platform(self):
        self.require_current_tool_plugin()
        self.package(nested=True)
        self.write("tools/ya.make", "RESOURCES_LIBRARY()\n"
                   "DECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE_BY_JSON(E2E_ARCHIVER archiver.sbr.json)\nEND()\n")
        manifest = json.loads((self.root / NOTS / "bsdtar/bsdtar.sbr.json").read_text())
        host_uri = manifest["by_platform"]["linux-x86_64"]["uri"]
        self.write("tools/archiver.sbr.json", json.dumps(manifest))
        self.extend_tool_plugin('''unit.onpeerdir([unit.get("E2E_NOTS_PEER")])
unit.set(["E2E_NOTS_TOOL_ENV", "E2E_ARCHIVER_PATH=$E2E_ARCHIVER_RESOURCE_GLOBAL/bsdtar"])
unit.set(["NOTS_TOOL", tool + ' ${env:E2E_NOTS_TOOL_ENV}'])''')
        graph = self.graph("--host-platform=default-linux-x86_64", "--target-platform=default-linux-aarch64",
                           f"-DE2E_NOTS_PEER={self.project_name}/tools")
        for action, node, command in self.actions(graph, "pkg/"):
            with self.subTest(action=action):
                self.assertIn("E2E_ARCHIVER_PATH", command["env"])
                executable = command["env"]["E2E_ARCHIVER_PATH"]
                self.assertTrue(executable.endswith("/bsdtar"), executable)
                root = executable.removesuffix("/bsdtar").replace("$(BUILD_ROOT)", "$(B)")
                if root.startswith("$(B)/"):
                    fetch, = [n for n in graph["graph"] if root in n["outputs"]]
                    self.assertIn(fetch["uid"], node["deps"])
                    args, = [cmd["cmd_args"] for cmd in fetch["cmds"] if "--resource-json" in cmd["cmd_args"]]
                    self.assertEqual(args[args.index("--host-platform") + 1], "linux-x86_64")
                    descriptor = json.loads(args[args.index("--resource-json") + 1])
                else:
                    self.assertRegex(root, r"^\$\(E2E_ARCHIVER-[^)]+\)$")
                    descriptor, = [r for r in graph["conf"]["resources"] if r["pattern"] == root[2:-1]]
                self.assertIn(host_uri, {r["resource"] for r in descriptor["resources"]})
                self.assert_action_environment(node, command, "E2E_ARCHIVER_PATH", executable)

    def test_python_builder_keeps_its_configured_tool_inputs(self):
        if "TS_NOTS_BUILDER_IMPL=" not in (self.root / TS_CONF).read_text():
            self.skipTest("this configuration no longer supports the Python builder")
        self.package()
        graph = self.graph("-DTS_NOTS_BUILDER_IMPL=python", "--host-platform-flag=TS_NOTS_BUILDER_IMPL=python")
        for action, node, command in self.actions(graph):
            with self.subTest(action=action):
                self.assert_tool(node, command, "builder/builder")
                self.assertIn(f"$(S)/{TIER0}/settings.yaml", node["inputs"])
                self.assertNotIn(f"$(S)/{TIER0}/settings.schema.json", node["inputs"])
                self.assertNotIn(f"$(S)/{TIER0}/pnpmfile.mjs", node["inputs"])
                self.assertNotIn("NOTS_BSDTAR_PATH", command["env"])

    def test_legacy_typescript_builder_and_bootstrap_keep_their_own_settings(self):
        conf = (self.root / TS_CONF).read_text()
        if "TS_NOTS_BUILDER_IMPL=" not in conf or "_NOTS_BOOTSTRAP_TYPESCRIPT=" not in conf:
            self.skipTest("requires the configuration that selects separate TypeScript and Python builders")
        self.package()
        for bootstrap in ("off", "typescript", "python"):
            with self.subTest(bootstrap=bootstrap):
                flags = ["-DTS_NOTS_BUILDER_IMPL=typescript", "--host-platform-flag=TS_NOTS_BUILDER_IMPL=typescript"]
                if bootstrap != "off":
                    mode = "yes" if bootstrap == "typescript" else "no"
                    flags += ["-DTS_USE_PREBUILT_NOTS_TOOL=no", f"-D_NOTS_BOOTSTRAP_MODULES={self.project_name}",
                              f"-D_NOTS_BOOTSTRAP_TYPESCRIPT={mode}", f"--host-platform-flag=_NOTS_BOOTSTRAP_TYPESCRIPT={mode}"]
                for action, node, command in self.actions(self.graph(*flags)):
                    with self.subTest(action=action):
                        tool = {"off": "builder/typescript/builder", "typescript": "bootstrap/builder",
                                "python": "bootstrap/bootstrap"}[bootstrap]
                        self.assert_tool(node, command, tool)
                        self.assertIn(f"$(S)/{TIER0}/settings.yaml", node["inputs"])
                        self.assertEqual(f"$(S)/{TIER0}/settings.schema.json" in node["inputs"], bootstrap != "python")
                        self.assertNotIn(f"$(S)/{TIER0}/pnpmfile.mjs", node["inputs"])
                        self.assertEqual("NOTS_BSDTAR_PATH" in command["env"], bootstrap != "python")

    def test_python_builder_reads_quoted_tool_inputs(self):
        conf = (self.root / TS_CONF).read_text()
        if "TS_NOTS_BUILDER_IMPL=" not in conf:
            self.skipTest("this configuration no longer supports the Python builder")
        self.package(nested=True)
        source = f"{self.project_name}/policy/extra.yaml"
        self.write("policy/extra.yaml", "{}\n")
        definition, = [line for line in conf.splitlines() if line.startswith("NOTS_TOOL=")]
        self.write_tree(TS_CONF, conf.replace(definition, definition + f' ${{hide;input:"$S/{source}"}}', 1))
        graph = self.graph("-DTS_NOTS_BUILDER_IMPL=python", "--host-platform-flag=TS_NOTS_BUILDER_IMPL=python")
        for action, node, _ in self.actions(graph, "pkg/"):
            with self.subTest(action=action):
                self.assertIn(f"$(S)/{source}", node["inputs"])

    def test_prepare_reads_common_configuration_without_build_hooks(self):
        self.package(nested=True)
        self.write("pkg/nots.yaml", "nots: {commonConfigPath: ../policy/common.yaml}\n")
        self.write("policy/common.yaml", "strictPeerDependencies: false\n")
        graph = self.graph()
        prepared, archive = [node for _, node, _ in self.actions(graph, "pkg/")]
        self.assertIn(f"$(S)/{self.project_name}/pkg/nots.yaml", prepared["inputs"])
        common = f"$(S)/{self.project_name}/policy/common.yaml"
        self.assertIn(common, prepared["inputs"])
        self.assertNotIn(common, archive["inputs"])

    def test_effective_pnpm_hooks_and_patches_are_runtime_inputs(self):
        self.package(nested=True)
        self.write("pkg/nots.yaml", """nots: {commonConfigPath: ../policy/common.yaml}
pnpmfile: [../hooks/local.mjs]
patchedDependencies: {answer@1.0.0: ../hooks/winning.patch}
""")
        self.write("policy/common.yaml", """pnpmfile: [./shared.mjs]
patchedDependencies: {answer@1.0.0: ./overridden.patch, other@1.0.0: ./shared.patch}
""")
        for hook in ("hooks/local.mjs", "policy/shared.mjs"):
            self.write(hook, "export default {};\n")
        for patch in ("hooks/winning.patch", "policy/overridden.patch", "policy/shared.patch"):
            self.write(patch, "diff --git a/index.js b/index.js\n")

        hooks = self.supports_pnpmfile()
        for action, node, _ in self.actions(self.graph(), "pkg/"):
            with self.subTest(action=action):
                configs = {f"$(S)/{self.project_name}/{source}" for source in (
                    "policy/common.yaml", "hooks/winning.patch", "policy/shared.patch",
                )}
                scripts = {f"$(S)/{self.project_name}/{source}" for source in ("hooks/local.mjs", "policy/shared.mjs")}
                self.assertIn(f"$(S)/{self.project_name}/pkg/nots.yaml", node["inputs"])
                self.assertEqual(configs.intersection(node["inputs"]), configs if hooks or action == "prepare-deps" else set())
                self.assertEqual(scripts.intersection(node["inputs"]), scripts if hooks else set())
                self.assertNotIn(f"$(S)/{self.project_name}/policy/overridden.patch", node["inputs"])
