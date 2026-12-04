import re

from tst.make.lib import MakeTest, PROJECT


GO_CONF = "build/conf/go.conf"
GO_PLUGIN = "build/plugins/gobuild.py"
LINT_CONFIGS = [
    ("-migration.config", "build/rules/go/migrations.yaml"),
    ("-scopelint.config", "build/rules/go/extended_lint.yaml"),
    ("-riskyimports.config", "build/rules/go/risky_imports.yaml"),
]
YOLINT = "$(B)/resources/YOLINT/yolint"
VENDOR = "vendor/ay_e2e/govet"
CONTRIB = "contrib/ay_e2e_govet"


class GoVetConfigurationTest(MakeTest):
    def library(self, path=PROJECT, options=""):
        self.write_tree(f"{path}/ya.make", f"""GO_LIBRARY(probe)
VERSION(1.0.0)
LICENSE(MIT)
{options}SRCS(probe.go)
END()
""")
        self.write_tree(f"{path}/probe.go", "package probe\n")

    def foreign_libraries(self):
        for path in (VENDOR, CONTRIB):
            self.library(path)
        self.library()

    def archive(self, graph, path):
        archive = f"$(B)/{path}/probe.a"
        nodes = [node for node in graph["graph"] if archive in node["outputs"]]
        self.assertEqual(len(nodes), 1, archive)
        return nodes[0]

    def vet_args(self, node):
        args, = [
            [
                re.sub(r"^\$\(YOLINT-\d+\)/", "$(B)/resources/YOLINT/",
                       arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)"))
                for arg in command["cmd_args"]
            ]
            for command in node["cmds"] if "++toolchain-root" in command["cmd_args"]
        ]
        return args[args.index("++output") + 2:args.index("++debug-root-map")]

    def assert_vet(self, node, tool, flags, present=(), absent=()):
        self.assertEqual(self.vet_args(node), ["++vet", *([tool] if tool else []), "++vet-flags", *flags])
        for path in present:
            self.assertEqual(node["inputs"].count("$(S)/" + path), 1)
        for path in absent:
            self.assertNotIn("$(S)/" + path, node["inputs"])

    def assert_vet_suite(self, graph, path, enabled):
        output = f"$(B)/{path}/test-results/govet/meta.json"
        self.assertEqual(any(output in node["outputs"] for node in graph["graph"]), enabled, output)

    def test_vet_suite_uses_module_boolean_values(self):
        cases = (
            ("default", "", True),
            ("on", "SET(_GO_VET_ADD_CHECK on)\n", True),
            ("words", "SET(_GO_VET_ADD_CHECK no extra)\n", True),
            ("no", "SET(_GO_VET_ADD_CHECK no)\n", False),
            ("zero", "SET(_GO_VET_ADD_CHECK 0)\n", False),
            ("net", "SET(_GO_VET_ADD_CHECK NeT)\n", False),
            ("empty", "SET(_GO_VET_ADD_CHECK)\n", False),
        )
        self.write("ya.make", "RECURSE(" + " ".join(name for name, _, _ in cases) + ")\n")
        for name, options, _ in cases:
            self.library(f"{PROJECT}/{name}", options)

        graph = self.graph("-t", "-DGO_VET=on")
        for name, _, enabled in cases:
            with self.subTest(name=name):
                self.node(graph, f"{name}/test-results/gofmt/meta.json")
                self.assert_vet_suite(graph, f"{PROJECT}/{name}", enabled)

    def test_configured_vet_suite_respects_the_go_lint_filter(self):
        self.foreign_libraries()
        self.write("app/ya.make", "GO_PROGRAM(probe)\nLICENSE(MIT)\nSRCS(main.go)\nEND()\n")
        self.write("app/main.go", "package main\nfunc main() {}\n")
        config = (self.root / GO_CONF).read_text()
        config, count = re.subn(r"(?m)^_GO_VET_ADD_CHECK[ \t]*=.*$", "_GO_VET_ADD_CHECK=checks-enabled", config)
        self.assertEqual(count, 1)
        self.write_tree(GO_CONF, config)

        app = f"{PROJECT}/app"
        flags = ("-DGO_VET=on", app, VENDOR, CONTRIB)
        build = self.graph(*flags)
        graph = self.graph("-t", *flags)
        for path in (PROJECT, VENDOR, CONTRIB):
            with self.subTest(path=path):
                self.archive(build, path)
                self.assert_vet_suite(graph, path, path == PROJECT)
        with self.subTest(path=app):
            self.node(build, "app/probe")
            self.assert_vet_suite(graph, app, True)

    def test_autocheck_vet_configs_follow_the_go_source_hook(self):
        self.foreign_libraries()
        has_filter = "unit.set(['_GO_VET_LINT_CONFIGS', ''])" in (self.root / GO_PLUGIN).read_text()
        graph = self.graph(
            "-DAUTOCHECK=yes", "--host-platform-flag", "AUTOCHECK=yes",
            "--target-platform", "default-linux-x86_64", "--target-platform-flag", "AUTOCHECK=yes",
            VENDOR, CONTRIB,
            env={"AUTOCHECK": "1"},
        )
        flags = [f"{flag}=$(S)/{path}" for flag, path in LINT_CONFIGS]
        paths = [path for _, path in LINT_CONFIGS]
        self.assert_vet(self.archive(graph, PROJECT), YOLINT, flags, present=paths)
        for path in (VENDOR, CONTRIB):
            with self.subTest(path=path):
                node = self.archive(graph, path)
                if has_filter:
                    self.assert_vet(node, YOLINT, [], absent=paths)
                else:
                    self.assert_vet(node, YOLINT, flags, present=paths)

    def test_configured_lint_inputs_follow_the_plugin_filter(self):
        original = (self.root / GO_PLUGIN).read_text()
        filter_clause = "not path.startswith('$S/contrib/')"
        if "unit.set(['_GO_VET_LINT_CONFIGS', ''])" not in original:
            self.skipTest("the configured Go source hook does not filter vet configs")
        self.assertIn(filter_clause, original)
        self.write_tree(GO_PLUGIN, original.replace(filter_clause, f"not path.startswith('$S/{PROJECT}/')"))

        self.foreign_libraries()
        self.library(f"{PROJECT}/filtered")
        for name in ("policy.yaml", "policy.dep", "extra.dep"):
            self.write(name, "{}\n")

        config = (self.root / GO_CONF).read_text()
        policy = '-policy=${input:"${ARCADIA_ROOT}/' + PROJECT + '/policy.yaml"}'
        hidden = '${hide;input:"${ARCADIA_ROOT}/' + PROJECT + '/policy.dep"}'
        extra = '${hide;input:"${ARCADIA_ROOT}/' + PROJECT + '/extra.dep"}'
        config, count = re.subn(r"(?m)^_GO_VET_LINT_CONFIGS=.*$", f"_GO_VET_LINT_CONFIGS={policy} {hidden}", config)
        self.assertEqual(count, 1)
        self.write_tree(GO_CONF, config.replace("GO_VET_EXTRA_FLAGS=\n", f"GO_VET_EXTRA_FLAGS=-extra {extra}\n", 1))

        graph = self.graph("-DGO_VET=local", VENDOR, CONTRIB, f"{PROJECT}/filtered")
        lint_inputs = [f"{PROJECT}/policy.yaml", f"{PROJECT}/policy.dep"]
        extra_inputs = [f"{PROJECT}/extra.dep"]
        old_inputs = [path for _, path in LINT_CONFIGS]
        for path in (PROJECT, f"{PROJECT}/filtered", VENDOR, CONTRIB):
            with self.subTest(path=path):
                node = self.archive(graph, path)
                if path in (VENDOR, f"{PROJECT}/filtered"):
                    self.assert_vet(node, None, ["-extra"], present=extra_inputs, absent=lint_inputs + old_inputs)
                else:
                    self.assert_vet(node, None, [f"-policy=$(S)/{PROJECT}/policy.yaml", "-extra"],
                                    present=lint_inputs + extra_inputs, absent=old_inputs)

    def test_cross_build_uses_target_override_and_host_vet_mode(self):
        self.library(options=f"""RUN_PROGRAM({PROJECT}/driver OUT generated.go)
COPY_FILE(policy.yaml generated-policy.yaml)
SET(AY_GO_VET_USE_GENERATED yes)
""")
        self.write("driver/ya.make", "GO_PROGRAM(driver)\nSRCS(main.go)\nEND()\n")
        self.write("driver/main.go", "package main\nfunc main() {}\n")
        self.write("policy.yaml", "{}\n")
        self.write("checker/ya.make", "PROGRAM(checker)\nNO_UTIL()\nSRCS(main.cpp)\nEND()\n")
        self.write("checker/main.cpp", "int main() { return 0; }\n")
        config = (self.root / GO_CONF).read_text()
        self.write_tree(GO_CONF, config + f"""
when ($AY_GO_VET_TEST == "target" && $ARCH_ARM64) {{
    GO_VET_TOOL=${{tool:"{PROJECT}/checker"}}
    GO_VET_FLAGS=-configured=${{input:"${{ARCADIA_ROOT}}/{PROJECT}/policy.yaml"}}
    GO_VET_EXTRA_FLAGS=-extra "-message=two words"
}}
when ($AY_GO_VET_USE_GENERATED == "yes") {{
    GO_VET_EXTRA_FLAGS+=${{hide;input:"${{BINDIR}}/generated-policy.yaml"}}
}}
""")
        graph = self.graph(
            "--target-platform", "default-linux-aarch64",
            "--target-platform-flag", "AY_GO_VET_TEST=target", "--host-platform-flag", "GO_VET=on",
        )
        target = self.archive(graph, PROJECT)
        tool = self.node(graph, "checker/checker")
        policy = self.node(graph, "generated-policy.yaml")
        self.assert_vet(target, f"$(B)/{PROJECT}/checker/checker",
                        [f"-configured=$(S)/{PROJECT}/policy.yaml", "-extra", "-message=two words"],
                        present=[f"{PROJECT}/policy.yaml"], absent=[path for _, path in LINT_CONFIGS])
        self.assertIn(tool["uid"], target["deps"])
        self.assertIn(f"$(B)/{PROJECT}/checker/checker", target["inputs"])
        self.assertIn(policy["uid"], target["deps"])
        self.assertIn(f"$(B)/{PROJECT}/generated-policy.yaml", target["inputs"])
        self.assert_vet(self.node(graph, "driver/driver"), None, ["-cgocall=false"],
                        absent=[f"{PROJECT}/policy.yaml", *[path for _, path in LINT_CONFIGS]])

    def test_disabled_vet_has_no_arguments_or_outputs(self):
        for flags, options in ((("-DGO_VET=no",), ""), ((), "SET(NO_GO_VET yes)\n")):
            with self.subTest(flags=flags, options=options):
                self.library(options=options)
                node = self.archive(self.graph(*flags), PROJECT)
                self.assertEqual(self.vet_args(node), [])
                self.assertEqual(node["outputs"], [f"$(B)/{PROJECT}/probe.a"])
                graph = self.graph("-t", *flags)
                self.assertFalse(any(output.startswith(f"$(B)/{PROJECT}/test-results/govet/")
                                     for entry in graph["graph"] for output in entry["outputs"]))
                for _, path in LINT_CONFIGS:
                    self.assertNotIn("$(S)/" + path, node["inputs"])
