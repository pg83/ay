import json

from tst.make.lib import MakeTest, nodejs_version, ts_resource_paths


TIER0 = "devtools/frontend_build_platform/nots/tier0-settings/src"
TS_CONF = "build/conf/ts/ts.conf"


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

    def test_python_builder_keeps_its_configured_tool_inputs(self):
        if "TS_NOTS_BUILDER_IMPL=" not in (self.root / TS_CONF).read_text():
            self.skipTest("this configuration no longer supports the Python builder")
        self.package()
        graph = self.graph("-DTS_NOTS_BUILDER_IMPL=python", "--host-platform-flag=TS_NOTS_BUILDER_IMPL=python")
        for action, node, command in self.actions(graph):
            with self.subTest(action=action):
                self.assertIn(f"$(S)/{TIER0}/settings.yaml", node["inputs"])
                self.assertNotIn(f"$(S)/{TIER0}/settings.schema.json", node["inputs"])
                self.assertNotIn(f"$(S)/{TIER0}/pnpmfile.mjs", node["inputs"])
                self.assertNotIn("NOTS_BSDTAR_PATH", command["env"])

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
