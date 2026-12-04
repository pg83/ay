import ast
import base64
import json
import shlex

from tst.make.lib import MakeTest, PROJECT, TS_CONFIG, nodejs_catalog, nodejs_version, ts_resource_paths


class TypescriptTests(MakeTest):
    def package(self, macros=""):
        self.write("ya.make", f"TS_PACKAGE()\n{macros}\nEND()\nRECURSE_FOR_TESTS(tests)\n")
        self.write("package.json", json.dumps({"name": "@e2e/answer", "version": "1.0.0", "engines": {"node": nodejs_version(self.root)}}))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write("tsconfig.json", json.dumps({"compilerOptions": {"target": "ES2022"}, "include": ["src/**/*.ts"]}))
        self.write("src/answer.ts", "export const answer = 42;\n")

    def test_jest(self):
        self.require_legacy_ts_module("TS_TEST_JEST_FOR")
        self.package()
        self.write("jest.config.js", "module.exports = {};\n")
        self.write("tests/ya.make", f"TS_TEST_JEST_FOR({PROJECT})\nTS_TEST_SRCS(../src)\nTS_TEST_CONFIG(../jest.config.js)\nTS_TEST_DATA(data/*.txt)\nEND()\n")
        self.write("src/answer.test.ts", 'import {answer} from "./answer";\ntest("answer", () => expect(answer).toBe(42));\n')
        self.write("src/__mocks__/mock.ts", "export default 17;\n")
        self.write("tests/data/value.txt", "42\n")
        suite = self.node(self.graph("-t"), "tests/test-results/jest/meta.json")
        self.assertTrue(any("run_jest" in command["cmd_args"] for command in suite["cmds"]))

    def test_test_data_globs_keep_exact_files_and_matching_subdirectories(self):
        self.require_legacy_ts_module("TS_TEST_JEST_FOR")
        self.package()
        self.write("jest.config.js", "module.exports = {};\n")
        self.write("tests/ya.make", f"TS_TEST_JEST_FOR({PROJECT})\nTS_TEST_SRCS(../src)\nTS_TEST_CONFIG(../jest.config.js)\nTS_TEST_DATA(data/exact.txt data/group*/nested.txt data/trailing*)\nEND()\n")
        self.write("src/answer.test.ts", 'test("answer", () => expect(6 * 7).toBe(42));\n')
        for name in ("exact.txt", "group1/nested.txt", "group2/nested.txt", "trailing"):
            self.write("tests/data/" + name, "42\n")
        suite = self.node(self.graph("-t"), "tests/test-results/jest/meta.json")
        args = [arg for command in suite["cmds"] for arg in command["cmd_args"]]
        start = args.index("--test-data-dirs") + 1
        dirs = {arg.removeprefix("$(SOURCE_ROOT)/").removeprefix("$(S)/")
                for arg in args[start:args.index("--config", start)]}
        self.assertEqual(dirs, {f"{PROJECT}/tests/data" + suffix for suffix in ("", "/group1", "/group2")})

    def test_vitest_imports(self):
        self.require_legacy_ts_module("TS_TEST_VITEST_FOR")
        self.package()
        self.write("vitest.config.ts", "export default {};\n")
        self.write("tests/ya.make", f"TS_TEST_VITEST_FOR({PROJECT})\nTS_TEST_SRCS(../src)\nTS_TEST_CONFIG(../vitest.config.ts)\nTS_CONFIG(../tsconfig.json)\nEND()\n")
        self.write("src/answer.spec.ts", 'import {answer} from "./answer.js";\nexport {value} from "./nested";\nconst other = require("./other.ts");\n')
        self.write("src/nested/index.ts", "export const value = 17;\n")
        self.write("src/other.ts", "export const other = 12;\n")
        suite = self.node(self.graph("-t"), "tests/test-results/vitest/meta.json")
        self.assertTrue(any("run_vitest" in command["cmd_args"] for command in suite["cmds"]))

    def test_style_configs(self):
        checks = {
            "eslint": "eslint --config eslint.config.js src/answer.ts",
            "stylelint": "stylelint --config stylelint.config.js src/style.css",
            "biome": "biome check --config-path=biome.json src",
        }
        self.package("\n".join(f"TS_LINT({script} {command})" for script, command in checks.items()))
        self.write("eslint.config.js", "export default [];\n")
        self.write("stylelint.config.js", "module.exports = {};\n")
        self.write("biome.json", "{}\n")
        self.write("src/style.css", "body { color: blue; }\n")
        self.write("tests/ya.make", f"TS_TEST_FOR({PROJECT})\nTS_TEST(test node --test)\nEND()\n")
        graph = self.graph("-t")
        for script, command in checks.items():
            with self.subTest(script=script):
                self.assert_script_command(graph, f"test-results/ts_lint_{script}/meta.json", command)
        self.assert_script_command(graph, "tests/test-results/ts_test_test/meta.json", "node --test")

    def test_jest_and_vitest_script_checks(self):
        self.package()
        self.write("jest.config.js", "module.exports = {};\n")
        self.write("vitest.config.ts", "export default {};\n")
        self.write("src/answer.test.ts", 'test("answer", () => expect(6 * 7).toBe(42));\n')
        checks = {"jest": "jest --config jest.config.js", "vitest": "vitest run --config vitest.config.ts"}
        body = "\n".join(f"TS_TEST({script} {command})" for script, command in checks.items())
        self.write("tests/ya.make", f"TS_TEST_FOR({PROJECT})\n{body}\nEND()\n")
        graph = self.graph("-t")
        for script, command in checks.items():
            with self.subTest(script=script):
                self.assert_script_command(graph, f"tests/test-results/ts_test_{script}/meta.json", command)

    def assert_script_command(self, graph, output, command):
        suite = self.node(graph, output)
        args = next(cmd["cmd_args"] for cmd in suite["cmds"] if "run_ts_check" in cmd["cmd_args"])
        self.assertEqual(args[args.index("--command") + 1], command)

    def script_checks(self, node_version, macros):
        self.package(f"TS_LINT(lint)\n{macros}")
        manifest = json.loads((self.project / "package.json").read_text())
        manifest.update(engines={"node": node_version}, scripts={"lint": "true", "test": "true"})
        self.write("package.json", json.dumps(manifest))
        self.write("tests/ya.make", f"TS_TEST_FOR({PROJECT})\nTS_TEST(test)\n{macros}\nEND()\n")

    def check_plugin_calls(self):
        plugin = ast.parse((self.root / "build/plugins/nots.py").read_text(encoding="utf-8"))
        configure = next(node for node in plugin.body if isinstance(node, ast.FunctionDef) and node.name == "_TS_CHECK_CONFIGURE")
        return {ast.unparse(node.func) for node in ast.walk(configure) if isinstance(node, ast.Call)}

    def suite_args(self, graph, output):
        return [arg for command in self.node(graph, output)["cmds"] for arg in command["cmd_args"]]

    def suite_recipes(self, graph, output):
        args = self.suite_args(graph, output)
        recipes = base64.b64decode(args[args.index("--recipes") + 1]).decode()
        return [shlex.split(line) for line in recipes.splitlines() if line.strip()]

    def test_libatomic_check_env(self):
        versions = [version for version in nodejs_catalog(self.root)["versions"] if int(version.split(".")[0]) >= 25]
        if not versions:
            self.skipTest("the configured catalog has no Node.js 25 or later")
        version = max(versions, key=lambda version: tuple(map(int, version.split("."))))
        if "NODEJS_CATALOG_PATH" in ts_resource_paths(self.root):
            resource, suffix = "NODEJS_" + version.replace(".", "_"), "/libs"
        else:
            resource, suffix = "LIBATOMIC_1_2_0", ""
        declared_env = ["E2E_ANSWER=42"] if "df.prepare_env" in self.check_plugin_calls() else []

        self.script_checks(version, "ENV(E2E_ANSWER=42)")
        graph = self.graph("-t", "--target-platform=default-linux-x86_64", "--host-platform=default-linux-x86_64")
        for output in ("test-results/ts_lint_lint/meta.json", "tests/test-results/ts_test_test/meta.json"):
            with self.subTest(output=output):
                args = self.suite_args(graph, output)
                env = [args[i + 1] for i, arg in enumerate(args) if arg == "--env"]
                lib_paths = [value for value in env if value.startswith("LD_LIBRARY_PATH=")]
                self.assertEqual(len(lib_paths), 1, env)
                self.assertRegex(lib_paths[0], rf"^LD_LIBRARY_PATH=\$(?:\({resource}-\d+\)|\(B\)/resources/{resource}){suffix}$")
                self.assertEqual([value for value in env if value not in lib_paths], declared_env)

    def user_recipe(self):
        self.write("recipe/ya.make", f"PREBUILT_PROGRAM(recipe)\nPRIMARY_OUTPUT(${{ARCADIA_ROOT}}/{PROJECT}/recipe/recipe.sh)\nEND()\n")
        self.write("recipe/recipe.sh", "#!/bin/sh\nexit 0\n")
        (self.project / "recipe/recipe.sh").chmod(0o755)
        return f"{PROJECT}/recipe/recipe"

    def test_check_recipes_follow_module_recipes(self):
        recipe = self.user_recipe()
        self.script_checks(nodejs_version(self.root), f"DEPENDS({PROJECT}/recipe)\nUSE_RECIPE({recipe} --answer 42)")
        # The plugin appends saved user recipes after its setup in the newer configuration.
        setup_first = "__set_append" in self.check_plugin_calls()
        setup = ["install-node-modules", "extract-output-tars"]
        expected = setup + ["--answer"] if setup_first else ["--answer"] + setup

        graph = self.graph("-t")
        for output in ("test-results/ts_lint_lint/meta.json", "tests/test-results/ts_test_test/meta.json"):
            with self.subTest(output=output):
                recipes = self.suite_recipes(graph, output)
                self.assertEqual([args[1] for args in recipes], expected)
                self.assertEqual(recipes[-1 if setup_first else 0], [recipe, "--answer", "42"])

    def test_build_and_check_share_the_configured_bootstrap(self):
        config = (self.root / TS_CONFIG).read_text()
        if "TS_NOTS_BUILDER_IMPL=" in config or "_NOTS_BOOTSTRAP_MODULES=" not in config:
            self.skipTest("requires the unified nots bootstrap configuration")
        flags = ("-DTS_USE_PREBUILT_NOTS_TOOL=no", f"-D_NOTS_BOOTSTRAP_MODULES={PROJECT} {PROJECT}/tests")
        self.script_checks(nodejs_version(self.root), "")
        graph = self.graph(*flags)
        bootstrap = "devtools/frontend_build_platform/nots/bootstrap"
        for output, action in (("pnpm-workspace.yaml", "prepare-deps"), ("output.tar", "build-package")):
            with self.subTest(action=action):
                node = self.node(graph, output)
                command, = [c["cmd_args"] for c in node["cmds"] if action in c["cmd_args"]]
                self.assertEqual(command[0].replace("$(BUILD_ROOT)", "$(B)"), f"$(B)/{bootstrap}/builder")
        graph = self.graph("-t", *flags)
        producer, = [node for node in graph["graph"] if f"$(B)/{bootstrap}/nots-recipe" in node["outputs"]]
        for output in ("test-results/ts_lint_lint/meta.json", "tests/test-results/ts_test_test/meta.json"):
            with self.subTest(output=output):
                recipes = self.suite_recipes(graph, output)
                self.assertEqual([(script, action) for script, action, *_ in recipes],
                                 [(f"{bootstrap}/nots-recipe", action) for action in ("install-node-modules", "extract-output-tars")])
                self.assertIn(producer["uid"], self.node(graph, output)["deps"])

    def test_legacy_jest_recipes_run_after_setup(self):
        self.require_legacy_ts_module("TS_TEST_JEST_FOR")
        self.package()
        recipe = self.user_recipe()
        self.write("jest.config.js", "module.exports = {};\n")
        self.write("src/answer.test.ts", 'test("answer", () => expect(6 * 7).toBe(42));\n')
        self.write("tests/ya.make", f"TS_TEST_JEST_FOR({PROJECT})\nTS_TEST_SRCS(../src)\nTS_TEST_CONFIG(../jest.config.js)\nDEPENDS({PROJECT}/recipe)\nUSE_RECIPE({recipe} --answer 42)\nEND()\n")
        recipes = self.suite_recipes(self.graph("-t"), "tests/test-results/jest/meta.json")
        self.assertEqual(recipes[-1], [recipe, "--answer", "42"])

    def test_legacy_typecheck_recipes_run_before_setup(self):
        self.require_legacy_ts_module("TS_TSC")
        self.package()
        recipe = self.user_recipe()
        self.write("ya.make", f"TS_TSC()\nTS_BUILD_OUTPUTS(dist)\nTS_TYPECHECK(tsconfig.json)\nDEPENDS({PROJECT}/recipe)\nUSE_RECIPE({recipe} --answer 42)\nEND()\n")
        self.write(".eslintrc.js", "module.exports = {};\n")
        manifest = json.loads((self.project / "package.json").read_text())
        manifest["files"] = ["src", "dist"]
        self.write("package.json", json.dumps(manifest))
        recipes = self.suite_recipes(self.graph("-t"), "test-results/tsc_typecheck/meta.json")
        self.assertEqual(recipes[0], [recipe, "--answer", "42"])

    def test_import_scan_string_ends(self):
        self.require_legacy_ts_module("TS_TEST_VITEST_FOR")
        # The import scanner closes a string at a quote that follows a
        # non-backslash character of its body: an empty string or one ending
        # in an escaped backslash runs on to the next quote, hiding imports.
        self.package()
        self.write("vitest.config.ts", "export default {};\n")
        self.write("tests/ya.make", f"TS_TEST_VITEST_FOR({PROJECT})\nTS_TEST_SRCS(../src)\nTS_TEST_CONFIG(../vitest.config.ts)\nEND()\n")
        self.write("src/first.ts", "export const first = 1;\n")
        self.write("src/later.ts", "export const later = 2;\n")
        for literal in ("''", "'\\\\'", '""'):
            with self.subTest(literal=literal):
                self.write("src/answer.spec.ts", f'const first = await import("./first");\nlet value = {literal};\nconst later = await import("./later");\n')
                graph = self.graph("-t")
                nodes = [node for node in graph["graph"] if any(path.endswith(".ts_test.fake") for path in node["outputs"])]
                self.assertEqual(len(nodes), 1)
                self.assertIn(f"$(S)/{PROJECT}/src/first.ts", nodes[0]["inputs"])
                self.assertNotIn(f"$(S)/{PROJECT}/src/later.ts", nodes[0]["inputs"])
