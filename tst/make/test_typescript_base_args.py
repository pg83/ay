import base64
import json
import re
import shlex

from tst.make.lib import MakeTest, nodejs_catalog, nodejs_version, ts_resource_paths


TS_CONF = "build/conf/ts/ts.conf"
PM_ROOT_LINE = "  --pm-root $PNPM_ROOT \\\n"
HOST = "--host-platform=default-linux-x86_64"
NATIVE = "--target-platform=default-linux-x86_64"
CROSS = "--target-platform=default-linux-aarch64"


def graph_arg(arg):
    arg = arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
    return re.sub(r"\$\(([A-Z0-9_]+)-(?:sbr:)?\d+\)", r"$(B)/resources/\1", arg)


class TypescriptBaseArgsTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.config = (self.root / TS_CONF).read_text()
        if PM_ROOT_LINE not in self.config or "--bun-bin $BUN_RESOURCE_GLOBAL/bun" not in self.config:
            self.skipTest("these fixtures use the TypeScript config with a default Bun executable and pnpm root")
        # Only the builder's output path is needed for these graph assertions.
        self.stub_nots_builder()

    def library(self, version=None, *, prebuilder=False, tests=False):
        makefile = "TS_LIBRARY()\nTS_BUILD_SCRIPT(nots:build node build.js)\nTS_BUILD_OUTPUTS(dist)\n"
        manifest = {"name": "@e2e/runtime", "version": "1.0.0", "files": ["dist"]}
        if version:
            manifest["engines"] = {"node": version}
        lock = {"lockfileVersion": "9.0", "importers": {".": {}}}
        if prebuilder:
            makefile += "WITH_NODE_MODULES()\n"
            manifest.update(usePrebuilder=True, dependencies={"left-pad": "1.3.0"})
            lock["importers"]["."]["dependencies"] = {"left-pad": {"specifier": "1.3.0", "version": "1.3.0"}}
            integrity = "sha512-" + base64.b64encode(bytes(64)).decode()
            lock["packages"] = {"left-pad@1.3.0": {"resolution": {
                "integrity": integrity,
                "tarball": "https://npm.yandex-team.ru/left-pad/-/left-pad-1.3.0.tgz",
            }}}
            lock["snapshots"] = {"left-pad@1.3.0": {}}
        self.write("ya.make", makefile + "END()\n" + ("RECURSE_FOR_TESTS(checks)\n" if tests else ""))
        self.write("package.json", json.dumps(manifest))
        self.write("pnpm-lock.yaml", json.dumps(lock))
        self.write("build.js", "console.log(42);\n")
        if tests:
            self.write("checks/ya.make", f"TS_TEST_FOR({self.project_name})\n"
                       "TS_TEST(runtime node --check build.js)\nTS_TEST_DEPENDS_ON_BUILD()\nEND()\n")

    def base_args(self, *, version=None, pm_first=False, pm_script=False, local_cli="yes"):
        version = version or nodejs_version()
        node = "$(B)/resources/NODEJS_" + version.replace(".", "_")
        pm = ["--pm-root", "$(B)/resources/PNPM"]
        if pm_script:
            pm = ["--pm-script", "$(B)/resources/PNPM/node_modules/pnpm/dist/pnpm.cjs"]
        args = ["--arcadia-root", "$(S)", "--arcadia-build-root", "$(B)", "--moddir", self.project_name,
                "--local-cli", local_cli]
        runtimes = ["--nodejs-bin", f"{node}/node", "--bun-bin", "$(B)/resources/BUN/bun"]
        args += pm + runtimes if pm_first else runtimes + pm
        args += ["--pm-type", "pnpm"]
        if int(version.split(".")[0]) >= 25:
            args += ["--ld-library-path", f"{node}/libs"]
        return args

    def assert_bun_host_resource(self, graph, consumer, bun):
        manifest = json.loads((self.root / "build/platform/bun/bun.sbr.json").read_text())["by_platform"]
        uri = (manifest.get("linux") or manifest["linux-x86_64"])["uri"]
        root = bun.removesuffix("/bun")
        if root.startswith("$(B)/"):
            fetch, = [node for node in graph["graph"] if root in node["outputs"]]
            self.assertIn(fetch["uid"], consumer["deps"])
            args, = [cmd["cmd_args"] for cmd in fetch["cmds"] if "--resource-json" in cmd["cmd_args"]]
            self.assertEqual(args[args.index("--host-platform") + 1], "linux-x86_64")
            descriptor = json.loads(args[args.index("--resource-json") + 1])
        else:
            self.assertRegex(root, r"^\$\(BUN-\d+\)$")
            descriptor, = [r for r in graph["conf"]["resources"] if r["pattern"] == root[2:-1]]
        self.assertIn({"platform": "LINUX", "resource": uri},
                      [{k: r[k] for k in ("platform", "resource")} for r in descriptor["resources"]])

    def assert_build_base(self, graph, expected, platform, build="build-library", bundle=False):
        for output, stage in (("pnpm-workspace.yaml", "prepare-deps"), ("output.tar", build)):
            with self.subTest(stage=stage):
                node = self.node(graph, output)
                self.assertEqual(node["platform"], platform)
                commands = [cmd["cmd_args"] for cmd in node["cmds"] if stage in cmd["cmd_args"]]
                self.assertEqual(len(commands), 1)
                args = commands[0]
                base = expected + ["--nm-bundle", "yes"] if bundle and stage == build else expected
                self.assertEqual(list(map(graph_arg, args[1:args.index(stage)])), base)
                for flag in base[::2]:
                    self.assertEqual(args.count(flag), 1, args)
                self.assert_bun_host_resource(graph, node, args[args.index("--bun-bin") + 1])

    def assert_test_base(self, graph, expected):
        node = self.node(graph, "checks/test-results/ts_test_runtime/meta.json")
        args, = [cmd["cmd_args"] for cmd in node["cmds"] if "--recipes" in cmd["cmd_args"]]
        recipes = base64.b64decode(args[args.index("--recipes") + 1]).decode().splitlines()
        installs = [shlex.split(recipe) for recipe in recipes if " install-node-modules " in recipe]
        self.assertEqual(len(installs), 1)
        install = installs[0]
        variables = {"ARCADIA_ROOT": "$(S)", "ARCADIA_BUILD_ROOT": "$(B)"}
        variables.update(dict(args[i + 1].split("::", 1) for i, arg in enumerate(args) if arg == "--global-resource"))
        base = [re.sub(r"\$([A-Z0-9_]+)", lambda match: variables[match[1]], arg)
                for arg in install[2:install.index("--nm-bundle")]]
        expected = expected.copy()
        expected[expected.index("--moddir") + 1] += "/checks"
        self.assertEqual(list(map(graph_arg, base)), expected)
        for flag in expected[::2]:
            self.assertEqual(install.count(flag), 1, install)
        self.assert_bun_host_resource(graph, node, base[base.index("--bun-bin") + 1])

    def test_default_runtime_arguments_use_host_resources(self):
        self.library()
        graph = self.graph("-k", HOST, CROSS)
        self.assert_build_base(graph, self.base_args(), CROSS.split("=", 1)[1])

    def test_configured_package_manager_arguments_reach_prepare_build_and_test(self):
        self.library(tests=True)
        for pm_script in (False, True):
            with self.subTest(pm_script=pm_script):
                binding = "--pm-script $PM_SCRIPT" if pm_script else "--pm-root $PNPM_ROOT"
                config = "PM_SCRIPT=$PNPM_ROOT/node_modules/pnpm/dist/pnpm.cjs\n"
                config += "_E2E_PM_RUNTIME_ARG=" + binding + "\n_E2E_BUN_BIN=$BUN_RESOURCE_GLOBAL/bun\n"
                config += self.config.replace(PM_ROOT_LINE, "", 1).replace(
                    "  --nodejs-bin ", "  $_E2E_PM_RUNTIME_ARG \\\n  --nodejs-bin ", 1,
                ).replace(
                    "--bun-bin $BUN_RESOURCE_GLOBAL/bun", "--bun-bin $_E2E_BUN_BIN", 1,
                )
                self.write_tree(TS_CONF, config)
                graph = self.graph("-k", "-t", HOST, NATIVE)
                expected = self.base_args(pm_first=True, pm_script=pm_script)
                self.assert_build_base(graph, expected, NATIVE.split("=", 1)[1])
                self.assert_test_base(graph, expected)

    def test_optional_runtime_arguments_keep_their_configured_order(self):
        versions = nodejs_catalog(self.root)["versions"]
        version = next((v for v in versions if int(v.split(".")[0]) >= 25), None)
        if version is None:
            self.skipTest("the Node.js catalog has no version that needs a loader path")
        self.library(version, prebuilder=True)
        graph = self.graph("-k", "-DAUTOCHECK=yes", HOST, CROSS)
        erm_path = ts_resource_paths(self.root)["ERM_PACKAGES_PATH"]
        prebuilder = json.loads((self.root / erm_path).read_text())["@yatool/prebuilder"]["default"]
        expected = self.base_args(version=version, local_cli="no")
        expected += ["--hermetic-node-modules", "yes", "--yatool-prebuilder-path",
                     "$(B)/resources/YATOOL_PREBUILDER_" + prebuilder.replace(".", "_") + "/node_modules/@yatool/prebuilder"]
        self.assert_build_base(graph, expected, CROSS.split("=", 1)[1], bundle=True)

    def test_proto_commands_expand_the_same_runtime_arguments(self):
        self.write("ya.make", "PROTO_LIBRARY()\nONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)\n"
                   "TS_PROTO_PACKAGE_NAME(@e2e/answer)\nSRCS(answer.proto)\nEND()\n")
        self.write("answer.proto", 'syntax = "proto3"; message Answer { int32 value = 1; }\n')
        graph = self.graph("-k", HOST, NATIVE)
        self.assert_build_base(graph, self.base_args(), NATIVE.split("=", 1)[1], build="build-ts-proto")
