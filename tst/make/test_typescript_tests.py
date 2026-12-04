import ast
import base64
import json
import shlex

from tst.make.lib import MakeTest, PROJECT, TS_CONFIG, nodejs_catalog, nodejs_version, ts_resource_paths


LINUX = ("--target-platform=default-linux-x86_64", "--host-platform=default-linux-x86_64")
CHECK_OUTPUTS = ("tests/test-results/ts_test_test/meta.json", "test-results/ts_lint_lint/meta.json")
DECLARED_ENV = 'ENV("E2E_MESSAGE=two words")\nENV(E2E_ANSWER=42)\nENV(E2E_EMPTY=)\nENV(E2E_MODE=strict)'
DECLARED_VALUES = {"E2E_MESSAGE": "two words", "E2E_ANSWER": "42", "E2E_EMPTY": "", "E2E_MODE": "strict"}
NOTS_PLUGIN = "build/plugins/nots.py"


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

    def script_checks(self, version, macros=""):
        self.package(f"TS_LINT(lint)\n{macros}")
        manifest = json.loads((self.project / "package.json").read_text())
        manifest.update(engines={"node": version}, scripts={"lint": "true", "test": "true"})
        self.write("package.json", json.dumps(manifest))
        self.write("tests/ya.make", f"TS_TEST_FOR({PROJECT})\nTS_TEST(test)\n{macros}\nEND()\n")

    def node_version(self, needs_libatomic):
        versions = [version for version in nodejs_catalog(self.root)["versions"]
                    if (int(version.split(".")[0]) >= 25) == needs_libatomic]
        if not versions:
            self.skipTest("no matching Node.js in the configured catalog")
        return max(versions, key=lambda version: tuple(map(int, version.split("."))))

    def plugin_function(self, name):
        plugin = (self.root / NOTS_PLUGIN).read_text()
        function = next(node for node in ast.parse(plugin).body
                        if isinstance(node, ast.FunctionDef) and node.name == name)
        return plugin, function

    def check_plugin_calls(self):
        _, configure = self.plugin_function("_TS_CHECK_CONFIGURE")
        return {ast.unparse(node.func) for node in ast.walk(configure) if isinstance(node, ast.Call)}

    def suite_args(self, graph, output):
        return [arg for command in self.node(graph, output)["cmds"] for arg in command["cmd_args"]]

    def suite_env(self, graph, output):
        args = self.suite_args(graph, output)
        entries = [args[i + 1].split("=", 1) for i, arg in enumerate(args) if arg == "--env"]
        self.assertEqual(len(entries), len({key for key, _ in entries}))
        return dict(entries)

    def suite_recipes(self, graph, output):
        args = self.suite_args(graph, output)
        recipes = base64.b64decode(args[args.index("--recipes") + 1]).decode()
        return [shlex.split(line) for line in recipes.splitlines() if line.strip()]

    def related_paths(self, graph, output):
        args = self.suite_args(graph, output)
        return {arg.replace("$(SOURCE_ROOT)", "$(S)") for i, arg in enumerate(args) if i and args[i - 1] == "--test-related-path"}

    def edit_plugin_function(self, name, edit):
        plugin, function = self.plugin_function(name)
        body = ast.get_source_segment(plugin, function)
        updated = edit(body)
        self.assertNotEqual(body, updated)
        self.write_tree(NOTS_PLUGIN, plugin.replace(body, updated, 1))

    def user_recipe(self, directory="recipe"):
        self.write(f"{directory}/ya.make", f"PREBUILT_PROGRAM(recipe)\nPRIMARY_OUTPUT(${{ARCADIA_ROOT}}/{PROJECT}/{directory}/setup.sh)\nEND()\n")
        self.write(f"{directory}/setup.sh", "#!/bin/sh\nexit 0\n")
        (self.project / directory / "setup.sh").chmod(0o755)
        return f"{PROJECT}/{directory}/recipe"

    def test_check_quoted_env_without_libatomic(self):
        self.stub_nots_builder()
        self.script_checks(self.node_version(needs_libatomic=False), DECLARED_ENV)
        graph = self.graph("-k", "-t", *LINUX)
        self.assertEqual(self.suite_env(graph, CHECK_OUTPUTS[0]), DECLARED_VALUES)
        self.assertEqual(self.suite_env(graph, CHECK_OUTPUTS[1]), {})

    def test_libatomic_check_env(self):
        self.stub_nots_builder()
        version = self.node_version(needs_libatomic=True)
        preserves_env = "df.prepare_env" in self.check_plugin_calls()
        bundled = "NODEJS_CATALOG_PATH" in ts_resource_paths(self.root)
        name, suffix = ("NODEJS_" + version.replace(".", "_"), "/libs") if bundled else ("LIBATOMIC_1_2_0", "")
        for declared in (False, True):
            with self.subTest(declared=declared):
                self.script_checks(version, DECLARED_ENV if declared else "")
                graph = self.graph("-k", "-t", *LINUX)
                for output in CHECK_OUTPUTS:
                    with self.subTest(output=output):
                        env = self.suite_env(graph, output)
                        self.assertRegex(env.pop("LD_LIBRARY_PATH", ""), rf"^\$(?:\({name}-\d+\)|\(B\)/resources/{name}){suffix}$")
                        self.assertEqual(env, DECLARED_VALUES if declared and preserves_env else {})

    def test_check_recipe_order(self):
        self.stub_nots_builder()
        setup_first = "__set_append" in self.check_plugin_calls()
        recipe = self.user_recipe()
        for flags, operation in (((), "install-node-modules"), (("-DAUTOCHECK=yes",), "extract-node-modules")):
            with self.subTest(operation=operation):
                self.script_checks(self.node_version(needs_libatomic=False), f"DEPENDS({PROJECT}/recipe)\nUSE_RECIPE({recipe} first)\nUSE_RECIPE({recipe} second)")
                graph = self.graph("-k", "-t", *LINUX, *flags)
                for output in CHECK_OUTPUTS:
                    with self.subTest(output=output):
                        commands = [args[1] for args in self.suite_recipes(graph, output)]
                        setup = [operation, "extract-output-tars"]
                        self.assertEqual(commands, setup + ["first", "second"] if setup_first else ["first", "second"] + setup)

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

    def test_equivalent_recipe_variable_assignment(self):
        plugin, configure = self.plugin_function("_TS_CHECK_CONFIGURE")
        assignment = 'unit.set(["TEST_RECIPES_VALUE", ""])'
        if assignment not in ast.get_source_segment(plugin, configure):
            self.skipTest("the check plugin does not save and reset user recipes")
        self.stub_nots_builder()
        recipe = self.user_recipe()
        self.script_checks(self.node_version(needs_libatomic=False), f"DEPENDS({PROJECT}/recipe)\nUSE_RECIPE({recipe} user)")
        self.edit_plugin_function("_TS_CHECK_CONFIGURE", lambda body: body.replace(
            assignment,
            'recipes_var = "TEST_RECIPES_VALUE"\n    empty = ""\n    unit.set([recipes_var, empty])',
        ))
        graph = self.graph("-k", "-t", *LINUX)
        for output in CHECK_OUTPUTS:
            self.assertEqual([args[1] for args in self.suite_recipes(graph, output)],
                             ["install-node-modules", "extract-output-tars", "user"])

    def test_plugin_calls_follow_module_branch_and_order(self):
        self.stub_nots_builder()
        self.script_checks(self.node_version(needs_libatomic=False))

        def change_order(body):
            output_recipe = "unit.on_setup_extract_output_tars_recipe(pm.module_path)"
            in_test_module = 'unit.get("MODDIR").endswith("/tests")'
            body = body.replace(output_recipe, f'if not {in_test_module}:\n        {output_recipe}')
            return body.replace("if _use_hermetic_node_modules(unit):", f'''if {in_test_module}:
        {output_recipe}
    if False:
        {output_recipe}
    if _use_hermetic_node_modules(unit):''')

        self.edit_plugin_function("_TS_CHECK_CONFIGURE", change_order)
        graph = self.graph("-k", "-t", *LINUX)
        self.assertEqual([args[1] for args in self.suite_recipes(graph, CHECK_OUTPUTS[0])],
                         ["extract-output-tars", "install-node-modules"])
        self.assertEqual([args[1] for args in self.suite_recipes(graph, CHECK_OUTPUTS[1])],
                         ["install-node-modules", "extract-output-tars"])

    def test_loader_env_uses_reachable_value_assignment(self):
        self.stub_nots_builder()
        self.script_checks(self.node_version(needs_libatomic=True), DECLARED_ENV)

        def replace_loader_env(body):
            configure = ast.parse(body).body[0]
            branch = next(node for node in configure.body if isinstance(node, ast.If)
                          and ast.unparse(node.test) == "unit.get('_LD_LIBRARY_PATH_ARGS')")
            return body.replace(ast.get_source_segment(body, branch), '''if unit.get("_LD_LIBRARY_PATH_ARGS"):
        env_var = "TEST_ENV_VALUE"
        saved = unit.get_subst(env_var)
        if False:
            test_env_value = df.prepare_env(saved)
        unit.set([env_var, '"CHECK_LOADER=library override"'])
        test_env_value = df.TestEnv.value(unit, (), {})
        unit.set([env_var, saved])''')

        self.edit_plugin_function("_TS_CHECK_CONFIGURE", replace_loader_env)
        graph = self.graph("-k", "-t", *LINUX)
        for output in CHECK_OUTPUTS:
            self.assertEqual(self.suite_env(graph, output), {"CHECK_LOADER": "library override"})

    def test_runtime_config_data_requires_reachable_ondata(self):
        self.stub_nots_builder()
        self.write("ya.make", "RECURSE(app)\n")
        self.package_checks_with_runtime_config()
        self.write("app/runtime.json", "{}\n")

        def change_data(body):
            calls = [node for node in ast.walk(ast.parse(body)) if isinstance(node, ast.Expr)
                     and isinstance(node.value, ast.Call) and ast.unparse(node.value.func) == "unit.ondata"]
            if not calls:
                self.skipTest("the check plugin does not add runtime configuration data")
            call = ast.get_source_segment(body, calls[0])
            return body.replace(call, f'''if False:
            {call}
        data_prefix = "arcadia/" + pm.module_path
        unit.ondata([data_prefix + "/runtime.json"])''')

        self.edit_plugin_function("_TS_CHECK_CONFIGURE", change_data)
        graph = self.graph("-k", "-t", *LINUX)
        for output in CHECK_OUTPUTS:
            related = self.related_paths(graph, "app/" + output)
            self.assertIn(f"$(S)/{PROJECT}/app/runtime.json", related)
            self.assertNotIn(f"$(S)/{PROJECT}/config/hooks.mjs", related)

    def test_equivalent_tool_recipe_assignment(self):
        self.stub_nots_builder()
        self.script_checks(self.node_version(needs_libatomic=False))
        baseline = self.graph("-k", "-t", *LINUX)
        plugin = (self.root / NOTS_PLUGIN).read_text()
        if 'unit.set(["_NOTS_RECIPE", tool_path + "/nots-recipe"])' not in plugin:
            self.skipTest("the tool plugin does not assign the standalone recipe path")
        self.edit_plugin_function("_NOTS_TOOL_CONFIGURE", lambda body: body.replace(
            'unit.set(["_NOTS_RECIPE", tool_path + "/nots-recipe"])',
            '''recipe = f"{tool_path}/nots-recipe"
    unit.set(["_NOTS_RECIPE", recipe])
    if False:
        unit.set(["_NOTS_RECIPE", tool_path + "/inactive"])''',
        ))
        graph = self.graph("-k", "-t", *LINUX)
        for output in CHECK_OUTPUTS:
            self.assertEqual(self.suite_recipes(graph, output), self.suite_recipes(baseline, output))

    def test_check_dart_fields_follow_aliases(self):
        self.stub_nots_builder()
        self.script_checks(self.node_version(needs_libatomic=False), DECLARED_ENV)
        plugin = (self.root / NOTS_PLUGIN).read_text()
        fields = next(node for node in ast.parse(plugin).body if isinstance(node, ast.Assign)
                      and isinstance(node.targets[0], ast.Name) and node.targets[0].id == "TS_LINT_DART_FIELDS")
        old_fields = ast.get_source_segment(plugin, fields)
        self.write_tree(NOTS_PLUGIN, plugin.replace(old_fields, f'''{old_fields}
shared_env_field = df.TestEnv.value
TS_LINT_DART_FIELDS += (shared_env_field,)''', 1))
        graph = self.graph("-k", "-t", *LINUX)
        for output in CHECK_OUTPUTS:
            self.assertEqual(self.suite_env(graph, output), DECLARED_VALUES)

    def test_check_recipe_setup_calls_configured_macros(self):
        self.stub_nots_builder()
        self.script_checks(self.node_version(needs_libatomic=False))
        recipe = self.user_recipe()
        self.user_recipe("support")
        self.write("private/runtime.txt", "settings\n")
        conf_path = "build/conf/ts/ts_check.conf"
        conf = (self.root / conf_path).read_text()
        signature = "macro _SETUP_INSTALL_NODE_MODULES_RECIPE(FOR_PATH) {"
        if signature not in conf:
            self.skipTest("the check configuration does not own the install recipe macro")
        start = conf.index(signature)
        end = conf.index("\n}", start) + len("\n}")
        replacement = f'''{signature}
    _CHECK_RUNTIME_RECIPE($FOR_PATH {recipe} {PROJECT}/recipe {PROJECT}/support)
}}

macro _CHECK_RUNTIME_RECIPE(TARGET, SCRIPT, SUPPORT...) {{
    USE_RECIPE($SCRIPT install-node-modules --for-path $TARGET --mode "configured mode")
    DATA(arcadia/$TARGET/private/runtime.txt)
    DEPENDS($SUPPORT)
}}'''
        self.write_tree(conf_path, conf[:start] + replacement + conf[end:])
        graph = self.graph("-k", "-t", *LINUX)
        support = self.node(graph, "support/recipe")
        for output in CHECK_OUTPUTS:
            recipes = self.suite_recipes(graph, output)
            self.assertEqual(recipes[0], [recipe, "install-node-modules", "--for-path", PROJECT, "--mode", "configured mode"])
            self.assertEqual(recipes[1][1:], ["extract-output-tars", PROJECT])
            self.assertNotEqual(recipes[1][0], recipe)
            self.assertIn(f"$(S)/{PROJECT}/private/runtime.txt", self.related_paths(graph, output))
            self.assertIn(support["uid"], self.node(graph, output)["deps"])

    def package_checks_with_runtime_config(self):
        self.write("app/ya.make", "TS_PACKAGE()\nTS_LINT(lint)\nEND()\nRECURSE_FOR_TESTS(tests)\n")
        self.write("app/tests/ya.make", f"TS_TEST_FOR({PROJECT}/app)\nTS_TEST(test)\nEND()\n")
        self.write("app/package.json", json.dumps({"name": "@e2e/app", "version": "1.0.0", "scripts": {"lint": "true", "test": "true"}}))
        self.write("app/pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write("app/src/answer.ts", "export const answer = 42;\n")
        self.write("app/nots.yaml", "nots:\n  commonConfigPath: ../config/common.yaml\n")
        self.write("config/common.yaml", "pnpmfile: [hooks.mjs]\n")
        self.write("config/hooks.mjs", "export default {};\n")

    def test_check_recipe_runtime_inputs(self):
        if "common_config_inputs" not in self.check_plugin_calls():
            self.skipTest("the check plugin does not add package manager configuration as test data")
        self.stub_nots_builder()
        self.write("ya.make", "RECURSE(app)\n")
        self.package_checks_with_runtime_config()
        cases = (
            ((), "install-node-modules"),
            (("-DAUTOCHECK=yes",), "extract-node-modules"),
            (("-DTS_HERMETIC=yes",), "extract-node-modules"),
            (("-DAUTOCHECK=yes", "-DTS_HERMETIC_NODE_MODULES=no"), "install-node-modules"),
        )
        for flags, operation in cases:
            with self.subTest(flags=flags):
                graph = self.graph("-k", "-t", *LINUX, *flags)
                for check_output in CHECK_OUTPUTS:
                    output = "app/" + check_output
                    with self.subTest(output=output):
                        recipes = self.suite_recipes(graph, output)
                        self.assertEqual([args[1] for args in recipes], [operation, "extract-output-tars"])
                        if operation == "extract-node-modules":
                            self.assertIn("node_modules.layer", recipes[0])
                            self.assertIn("--squashfs-tools-path", recipes[0])
                        else:
                            related = self.related_paths(graph, output)
                            expected = {f"$(S)/{PROJECT}/config/common.yaml", f"$(S)/{PROJECT}/config/hooks.mjs", f"$(S)/{PROJECT}/app/nots.yaml"}
                            expected.update("$(S)/devtools/frontend_build_platform/nots/tier0-settings/src/" + name
                                            for name in ("settings.yaml", "settings.schema.json", "pnpmfile.mjs"))
                            self.assertLessEqual(expected, related)

    def test_check_recipe_only_loads_patches_supported_by_pnpm_settings(self):
        if "common_config_inputs" not in self.check_plugin_calls():
            self.skipTest("the check plugin does not add package manager configuration as test data")
        policy_path = "devtools/frontend_build_platform/nots/tier0-settings/src/settings.yaml"
        policy = (self.root / policy_path).read_text()
        if "patchedDependencies: patch-map" not in policy:
            self.skipTest("the configured policy does not declare the patch setting")
        self.write_tree(policy_path, "\n".join(line for line in policy.splitlines()
                                               if line.strip() != "patchedDependencies: patch-map") + "\n")
        self.stub_nots_builder()
        self.write("ya.make", "RECURSE(app)\n")
        self.package_checks_with_runtime_config()
        self.write("app/nots.yaml", (self.project / "app/nots.yaml").read_text() +
                   "patchedDependencies: {answer@1.0.0: ../config/fix.patch}\n")
        self.write("config/fix.patch", "diff --git a/index.js b/index.js\n")
        self.write("app/tests/ya.make", f"TS_TEST_FOR({PROJECT}/app)\n"
                   "DISABLE_HERMETIC_NODE_MODULES()\nTS_TEST(test)\nEND()\n")
        graph = self.graph("-k", "-t", *LINUX, "-DAUTOCHECK=yes")
        patch = f"$(S)/{PROJECT}/config/fix.patch"
        self.assertIn(patch, self.node(graph, "app/pnpm-workspace.yaml")["inputs"])
        output = "app/tests/test-results/ts_test_test/meta.json"
        self.assertEqual(self.suite_recipes(graph, output)[0][1], "install-node-modules")
        related = self.related_paths(graph, output)
        self.assertIn(f"$(S)/{PROJECT}/config/hooks.mjs", related)
        self.assertNotIn(patch, related)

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
