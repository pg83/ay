import json

from tst.make.lib import MakeTest, PROJECT, nodejs_version


NOTS_DIR = "devtools/frontend_build_platform/nots"
NOTS_HOST = "default-linux-x86_64"
NOTS_TARGET = "default-win-x86_64"


class TypescriptTest(MakeTest):
    def package(self, module, macros="", flags=(), prepare_only=False, files=("src", "dist")):
        self.write("ya.make", f"{module}()\n{macros}\nEND()\n")
        self.write("package.json", json.dumps({"name": "@e2e/answer", "version": "1.0.0", "engines": {"node": nodejs_version(self.root)}, "files": files, "scripts": {"nots:build": "tsc"}}))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nsettings:\n  autoInstallPeers: true\n  excludeLinksFromLockfile: false\nimporters:\n  .: {}\n")
        self.write("tsconfig.json", json.dumps({"compilerOptions": {"rootDir": "src", "outDir": "dist", "target": "ES2022"}, "include": ["src/**/*.ts"]}))
        self.write(".eslintrc.js", "module.exports = {};\n")
        self.write("build.js", "console.log(42);\n")
        self.write("src/answer.ts", "export const answer = 42;\n")
        if prepare_only:
            return
        graph = self.graph(*flags)
        if not flags:
            self.assertIn(self.node(graph, "output.tar")["uid"], graph["result"])
        return graph

    def test_package(self):
        self.package("TS_PACKAGE")

    def assert_nots_runner(self, runner, bundle):
        primary = runner["outputs"][0]
        directory, name = primary.rsplit("/", 1)
        self.assertEqual(name, "builder")
        siblings = {
            "--archiver": "nots-bsdtar",
            "--synchronizer": "nots-rsync",
            "--recipe": "nots-recipe",
            "--runtime": "nots-bun",
            "--module": "nots.mjs",
        }
        self.assertCountEqual(runner["outputs"][1:], [f"{directory}/{name}" for name in siblings.values()])
        self.assertEqual(runner["kv"]["p"], "NOTS")
        command, = runner["cmds"]
        args = [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
        script = f"$(S)/{NOTS_DIR}/builder/stage-runner.mjs"
        self.assertIn(script, runner["inputs"])
        self.assertEqual(args[1:6], ["--no-env-file", "--config=/dev/null", "--no-install", "--", script])
        options = dict(zip(args[6::2], args[7::2], strict=True))
        self.assertEqual(args[0], options["--bun"])
        for flag, resource, path in (("--bun", "BUN", "bun"), ("--bsdtar", "BSDTAR", "bsdtar"), ("--rsync", "NOTS_RSYNC", "bin/rsync")):
            self.assertRegex(options[flag], rf"^\$(?:\({resource}-[^)]+\)|\(B\)/resources/{resource})/{path}$")
        self.assertEqual(options["--builder"], primary)
        for flag, name in siblings.items():
            self.assertEqual(options[flag], f"{directory}/{name}")
        if bundle:
            self.assertRegex(options["--bundle"], r"^\$(?:\(NOTS_BUNDLE-[^)]+\)|\(B\)/resources/NOTS_BUNDLE)/build/nots\.mjs$")
            self.assertNotIn("--archive", options)
        else:
            archive = f"$(B)/{NOTS_DIR}/cli/output.tar"
            self.assertEqual(options["--archive"], archive)
            self.assertIn(archive, runner["inputs"])
            self.assertNotIn("--bundle", options)

    def test_nots_bundle_runner_host_and_target(self):
        self.package("TS_PACKAGE", prepare_only=True)
        for host_bundle, target_bundle in ((True, True), (True, False), (False, True)):
            with self.subTest(host_bundle=host_bundle, target_bundle=target_bundle):
                graph = self.graph(
                    f"--host-platform={NOTS_HOST}", f"--target-platform={NOTS_TARGET}",
                    f"--host-platform-flag=TS_USE_PREBUILT_NOTS_TOOL={'yes' if host_bundle else 'no'}",
                    f"-DTS_USE_PREBUILT_NOTS_TOOL={'yes' if target_bundle else 'no'}",
                    f"{NOTS_DIR}/builder",
                )
                nodes = {node["uid"]: node for node in graph["graph"]}
                package = self.node(graph, "output.tar")
                prepare = self.node(graph, "package.json")
                self.assertEqual(package["platform"], NOTS_TARGET)
                host_runner, = [nodes[dep] for dep in package["deps"] if nodes[dep]["kv"].get("p") == "NOTS"]
                self.assertEqual(host_runner["platform"], NOTS_HOST)
                target_runner, = [nodes[uid] for uid in graph["result"] if nodes[uid]["kv"].get("p") == "NOTS"]
                self.assertEqual(target_runner["platform"], NOTS_TARGET)
                for consumer, action in ((prepare, "prepare-deps"), (package, "build-package")):
                    args, = [cmd["cmd_args"] for cmd in consumer["cmds"] if action in cmd["cmd_args"]]
                    self.assertEqual(args[0].replace("$(BUILD_ROOT)", "$(B)"), host_runner["outputs"][0])
                    self.assertIn(host_runner["uid"], consumer["deps"])
                    self.assertNotIn(target_runner["uid"], consumer["deps"])
                for runner, bundle in ((host_runner, host_bundle), (target_runner, target_bundle)):
                    self.assert_nots_runner(runner, bundle)
                    if not bundle:
                        archive, = [nodes[dep] for dep in runner["deps"] if f"$(B)/{NOTS_DIR}/cli/output.tar" in nodes[dep]["outputs"]]
                        self.assertEqual(archive["platform"], runner["platform"])
                        self.assertIn(f"$(B)/{NOTS_DIR}/cli/pnpm-workspace.yaml", runner["inputs"])
                        bootstrap, = [nodes[dep] for dep in archive["deps"] if f"$(B)/{NOTS_DIR}/bootstrap/builder" in nodes[dep]["outputs"]]
                        self.assertEqual(bootstrap["platform"], NOTS_HOST)
                        self.assert_nots_runner(bootstrap, bundle=True)

    def test_package_source_exclusions(self):
        self.package("TS_PACKAGE", "\n".join((
            "TS_BUILD_OUTPUTS(dist)",
            "TS_EXCLUDE_FILES_GLOB(**/ignored.ts)",
            "TS_EXCLUDE_FILES_GLOB(**/ya.make)",
        )), prepare_only=True)
        files = {
            ".npmrc": "ignore-scripts=true\n",
            "src/.npmrc": "ignore-scripts=true\n",
            "a.yaml": "service: e2e\n",
            "src/a.yaml": "service: e2e\n",
            "cache.tsbuildinfo": "{}\n",
            "src/nested/cache.tsbuildinfo": "{}\n",
            "src/package.json": "{}\n",
            "src/pnpm-lock.yaml": "{}\n",
            "dist/nested/stale.js": "",
            "src/dist/ordinary.js": "",
            "ignored.ts": "",
            "src/nested/ignored.ts": "",
            "src/nested/ya.make": "",
        }
        for name, content in files.items():
            self.write(name, content)

        # Upstream ya at r22471117 includes root a.yaml and excludes incremental
        # state at every depth. The configuration at d02375f8 did the reverse
        # for root a.yaml and incremental state, and kept nested a.yaml.
        conf = (self.root / "build/conf/ts/ts_library.conf").read_text()
        base_excludes = conf.split("_SET_TS_INPUTS_BASE_EXCLUDES=", 1)[1].replace("\\\n", " ").splitlines()[0].split()
        expected = {"src/.npmrc", "src/a.yaml", "src/package.json", "src/pnpm-lock.yaml", "src/dist/ordinary.js"}
        if "a.yaml" not in base_excludes:
            expected.add("a.yaml")
        if "**/*.tsbuildinfo" not in base_excludes:
            expected.update(("cache.tsbuildinfo", "src/nested/cache.tsbuildinfo"))

        graph = self.graph()
        prefix = f"$(S)/{PROJECT}/"
        build_inputs = set(self.node(graph, "output.tar")["inputs"])
        self.assertEqual({name for name in files if prefix + name in build_inputs}, expected)
        self.assertTrue({prefix + "src/answer.ts", prefix + "ya.make", prefix + "package.json"} <= build_inputs)
        self.assertNotIn(prefix + "pnpm-lock.yaml", build_inputs)
        prepare_inputs = self.node(graph, "package.json")["inputs"]
        self.assertTrue({prefix + "package.json", prefix + "pnpm-lock.yaml"} <= set(prepare_inputs))

    def test_typescript_compiler(self):
        command = "tsc --project tsconfig.json"
        graph = self.package("TS_LIBRARY", f"TS_BUILD_SCRIPT(nots:build {command})\nTS_BUILD_OUTPUTS(dist)")
        self.assert_build_command(graph, command, ["dist"])

    def test_custom_build(self):
        command = "node build.js --mode=strict"
        graph = self.package("TS_LIBRARY", f"TS_BUILD_SCRIPT(nots:build {command})\nTS_BUILD_OUTPUTS(dist)")
        self.assert_build_command(graph, command, ["dist"])
        self.assertIn(f"$(S)/{PROJECT}/build.js", self.node(graph, "output.tar")["inputs"])

    def test_build_env(self):
        # Explicitly listed TS_BUILD_ENV names come first and override the
        # TS_BUILD_ENV() defaults of the same name.
        graph = self.package("TS_LIBRARY", "TS_BUILD_SCRIPT(nots:build)\nTS_BUILD_OUTPUTS(dist)\nTS_BUILD_ENV(SKIP_TRANSLATIONS_LOADING=1)\nTS_BUILD_ENV(MODE=default)\nSET(TS_BUILD_ENV MODE)\nSET(TS_ENV_MODE explicit)")
        args = [arg for command in self.node(graph, "output.tar")["cmds"] for arg in command["cmd_args"]]
        start = args.index("--vcs-info") + 2
        self.assertEqual(args[start:args.index("--outputs")], ["--env", "MODE=explicit", "--env", "SKIP_TRANSLATIONS_LOADING=1"])

    def test_typecheck_and_lint_graph(self):
        checks = {"typecheck": "tsc --noEmit --project tsconfig.json", "lint": "eslint src/answer.ts"}
        graph = self.package("TS_PACKAGE", "\n".join(f"TS_LINT({name} {command})" for name, command in checks.items()), ("-t",))
        for name, command in checks.items():
            with self.subTest(check=name):
                check = self.node(graph, f"test-results/ts_lint_{name}/meta.json")
                args = next(cmd["cmd_args"] for cmd in check["cmds"] if "run_ts_check" in cmd["cmd_args"])
                self.assertEqual(args[args.index("--command") + 1], command)

    def test_custom_checks(self):
        graph = self.package("TS_PACKAGE", "TS_LINT(check node --check src/answer.ts)", ("-t",))
        self.assertTrue(any("run_ts_check" in json.dumps(node.get("cmds", [])) for node in graph["graph"]))

    def test_test_for(self):
        self.package("TS_PACKAGE")
        self.write("ya.make", "TS_PACKAGE()\nEND()\nRECURSE_FOR_TESTS(tests)\n")
        self.write("tests/ya.make", f"TS_TEST_FOR({PROJECT})\nTS_TEST(test node --test)\nEND()\n")
        graph = self.graph("-t")
        self.assertTrue(any("run_ts_check" in json.dumps(node.get("cmds", [])) for node in graph["graph"]))

    def assert_build_command(self, graph, command, outputs):
        built = self.node(graph, "output.tar")
        args = next(cmd["cmd_args"] for cmd in built["cmds"] if "--build-command" in cmd["cmd_args"])
        start = args.index("--build-command") + 1
        self.assertEqual(" ".join(args[start:]), command)
        self.assertEqual(args[args.index("--outputs") + 1:args.index("--exclude-globs")], outputs)

    def test_build_variants(self):
        self.write("vite.config.ts", "export default {};\n")
        self.write("next.config.js", "module.exports = {};\n")
        self.write("rspack.config.js", "module.exports = {};\n")
        self.write("rspack.config.ts", "export default {};\n")
        for command, outputs in (
            ("vite build --config vite.config.ts", ["dist"]),
            ("next build --no-lint", [".next"]),
            ("rspack --config rspack.config.js", ["bundle"]),
            ("rspack --config rspack.config.ts", ["build", "extra"]),
        ):
            with self.subTest(command=command):
                graph = self.package("TS_LIBRARY", f"TS_BUILD_SCRIPT(nots:build {command})\nTS_BUILD_OUTPUTS({' '.join(outputs)})", files=("src", *outputs))
                self.assert_build_command(graph, command, outputs)

    def test_legacy_build_variants(self):
        self.write("vite.config.ts", "export default {};\n")
        self.write("next.config.js", "module.exports = {};\n")
        for module, macros, command, outputs in (
            ("TS_VITE", "TS_VITE_CONFIG(vite.config.ts)\nTS_VITE_OUTPUT(dist)", "vite build --config vite.config.ts", ["dist"]),
            ("TS_NEXT", "TS_NEXT_CONFIG(next.config.js)\nTS_NEXT_BUILD_OPTIONS(--no-lint)\nTS_NEXT_OUTPUT(.next)", "next build --no-lint", [".next"]),
            ("TS_TSC", "TS_BUILD_OUTPUTS(dist)\nRUN_JAVASCRIPT_AFTER_BUILD(build.js IN src/answer.ts OUTDIR extra)\nVCS_INFO_FILE(FILE version.json)\nTS_OUTPUT_PREFIX(generated)\nTS_EXCLUDE_FILES_GLOB(**/ignored.ts)",
             "tsc --project tsconfig.json --incremental false --composite false --pretty && node build.js", ["dist", "extra"]),
        ):
            with self.subTest(module=module):
                self.require_legacy_ts_module(module)
                graph = self.package(module, macros, files=("src", *outputs))
                self.assert_build_command(graph, command, outputs)

    def test_legacy_rspack(self):
        self.require_legacy_ts_module("TS_RSPACK")
        # TS_RSPACK defaults to rspack.config.js and the bundle output dir;
        # TS_RSPACK_CONFIG/TS_RSPACK_OUTPUT override them.
        self.write("rspack.config.js", "module.exports = {};\n")
        self.write("rspack.config.ts", "export default {};\n")
        for macros, build_command, outputs in (
            ("", "rspack --config rspack.config.js", ["bundle"]),
            ("TS_RSPACK_CONFIG(rspack.config.ts)\nTS_RSPACK_OUTPUT(build extra)", "rspack --config rspack.config.ts", ["build", "extra"]),
        ):
            with self.subTest(macros=macros):
                graph = self.package("TS_RSPACK", macros, files=("src", *outputs))
                self.assert_build_command(graph, build_command, outputs)

    def test_node_modules_bundle(self):
        self.package("TS_PACKAGE", "WITH_NODE_MODULES(PROD)", prepare_only=True)
        package = json.loads((self.project / "package.json").read_text())
        package["dependencies"] = {"typescript": "5.9.3"}
        self.write("package.json", json.dumps(package))
        self.write("pnpm-lock.yaml", """lockfileVersion: '9.0'
settings:
  autoInstallPeers: true
  excludeLinksFromLockfile: false
importers:
  .:
    dependencies:
      typescript:
        specifier: 5.9.3
        version: 5.9.3
packages:
  typescript@5.9.3:
    resolution: {integrity: sha512-jl1vZzPDinLr9eUt3J/t7V6FgNEw9QjvBPdysz9KfQDD41fQrC2Y4vKQdiaUpFT4bXlb1RHhLpp8wtm6M5TgSw==, tarball: https://npm.yandex-team.ru/typescript/-/typescript-5.9.3.tgz}
snapshots:
  typescript@5.9.3: {}
""")
        for flags in ((), ("-DAUTOCHECK=yes",), ("-DTS_LOCAL_CLI=yes",)):
            with self.subTest(flags=flags):
                self.node(self.graph(*flags), "output.tar")

    def test_workspace_dependency(self):
        self.package("TS_PACKAGE", prepare_only=True)
        package = json.loads((self.project / "package.json").read_text())
        package["dependencies"] = {"@e2e/lib": "workspace:./lib"}
        self.write("package.json", json.dumps(package))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      '@e2e/lib':\n        specifier: workspace:./lib\n        version: link:lib\n")
        self.write("lib/ya.make", "TS_PACKAGE()\nEND()\n")
        self.write("lib/package.json", json.dumps({"name": "@e2e/lib", "version": "1.0.0", "engines": {"node": nodejs_version()}}))
        self.write("lib/pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        graph = self.graph()
        self.node(graph, "lib/output.tar")

    def test_typescript_proto(self):
        self.write("ya.make", "PROTO_LIBRARY()\nONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)\nTS_PROTO_PACKAGE_NAME(@e2e/answer)\nTS_PROTO_OPT(outputJsonMethods=false)\nSRCS(answer.proto)\nEND()\n")
        self.write("answer.proto", 'syntax = "proto3"; package e2e; message Answer { int32 value = 1; }\n')
        graph = self.graph()
        self.assertEqual(graph["result"], [self.node(graph, "output.tar")["uid"]])
