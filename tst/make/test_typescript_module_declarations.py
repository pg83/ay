import json

from tst.make.lib import LEGACY_TS_IMPORTS, MakeTest, PROJECT, TS_CONFIG, TS_CONFIG_IMPORT, nodejs_version, plain_stderr


class TypescriptModuleDeclarationsTest(MakeTest):
    build_commands = {
        "TS_TSC": "tsc --project tsconfig.json --incremental false --composite false --pretty",
        "TS_VITE": "vite build --config vite.config.ts",
        "TS_NEXT": "next build --no-lint",
        "TS_RSPACK": "rspack --config rspack.config.js",
    }
    test_modules = ("TS_TEST_JEST_FOR", "TS_TEST_VITEST_FOR")

    def remove_legacy_imports(self):
        # Older trees import these definitions. Keep the rest of the tree's
        # TypeScript configuration active for both the positive and negative cases.
        config = (self.root / TS_CONFIG).read_text()
        imports = set(LEGACY_TS_IMPORTS.values())
        selected = TS_CONFIG_IMPORT.sub(lambda entry: "" if entry[1] in imports else entry[0], config)
        if selected != config:
            self.write_tree(TS_CONFIG, selected)

    def package(self, module, body=""):
        self.write("ya.make", f"{module}()\n{body}END()\n")
        self.write("package.json", json.dumps({
            "name": "@e2e/module-selection",
            "version": "1.0.0",
            "engines": {"node": nodejs_version(self.root)},
            "files": ["src", "dist", ".next", "bundle"],
            "scripts": {"nots:build": "tsc"},
        }))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write("tsconfig.json", '{"compilerOptions":{"rootDir":"src","outDir":"dist"},"include":["src/**/*.ts"]}\n')
        self.write("src/answer.ts", "export const answer = 42;\n")

    def write_test_module(self, module):
        self.write("ya.make", "TS_PACKAGE()\nEND()\nRECURSE(tests)\n")
        self.write("tests/ya.make", f"{module}({PROJECT})\nEND()\n")

    def assert_rejected(self, module, *flags):
        result = self.make(*flags)
        diagnostic = plain_stderr(result)
        self.assertIn(f"unexpected command {module} outside of a module", diagnostic, f"make exited {result.returncode}\n{diagnostic}")
        self.assertNotEqual(result.returncode, 0, diagnostic)

    def test_removed_modules_are_rejected(self):
        self.remove_legacy_imports()
        self.package("TS_PACKAGE")
        graph = self.graph()
        self.assertIn(self.node(graph, "output.tar")["uid"], graph["result"])

        for module in self.build_commands:
            with self.subTest(module=module):
                self.package(module)
                self.assert_rejected(module)
        for module in self.test_modules:
            with self.subTest(module=module):
                self.write_test_module(module)
                self.assert_rejected(module, "-t")

    def import_definitions_conditionally(self, definitions):
        self.remove_legacy_imports()
        self.write_tree("build/conf/ts/e2e_legacy.conf", definitions)
        script = "build/ymake_conf.py"
        self.write_tree(script, (self.root / script).read_text() + """
if opts().presets.get('E2E_LEGACY_TS') == 'yes':
    print('@import "${CONF_ROOT}/conf/ts/e2e_legacy.conf"')
""")

    def test_legacy_build_modules_can_be_enabled_by_generated_configuration(self):
        # This import adds module declarations without any top-level assignments.
        self.import_definitions_conditionally("".join(f"""\
multimodule {module} {{
    module BUILD: _TS_BASE_UNIT {{
        .CMD=$TS_LIBRARY_CMD
        .EPILOGUE=_TS_LIBRARY_EPILOGUE
        .PEERDIRSELF=TS_PREPARE_DEPS
        SET(REALPRJNAME output.tar)
        SET(MODULE_TAG TS)
        SET(_TS_MOD_NAME {module})
        DISABLE(TS_CONFIG_DEDUCE_OUT)
        _TS_ADD_NODE_MODULES_FOR_BUILDER()
    }}
    module TS_PREPARE_DEPS: _PREPARE_DEPS_BASE {{
        ENABLE(_SUPPORTS_HERMETIC_NODE_MODULES)
    }}
}}
""" for module in self.build_commands))

        for module, command in self.build_commands.items():
            with self.subTest(module=module):
                self.package(module, f"TS_BUILD_SCRIPT(nots:build {command})\nTS_BUILD_OUTPUTS(dist)\n")
                graph = self.graph("-DE2E_LEGACY_TS=yes")
                build = self.node(graph, "output.tar")
                self.assertIn(build["uid"], graph["result"])
                args = next(cmd["cmd_args"] for cmd in build["cmds"] if "build-library" in cmd["cmd_args"])
                self.assertEqual(" ".join(args[args.index("--build-command") + 1:]), command)
                self.assert_rejected(module, "-DE2E_LEGACY_TS=no")

    def test_legacy_test_modules_can_be_enabled_by_generated_configuration(self):
        # The old test runners use single modules with a touch output.
        self.import_definitions_conditionally("".join(f"""\
module {module}: _BARE_UNIT {{
    .CMD=$TOUCH_UNIT
    .ARGS_PARSER=Raw
    .NODE_TYPE=Bundle
    SET(MODULE_SUFFIX .ts_test.fake)
}}
""" for module in self.test_modules))
        self.package("TS_PACKAGE")
        for module in self.test_modules:
            with self.subTest(module=module):
                self.write_test_module(module)
                graph = self.graph("-DE2E_LEGACY_TS=yes")
                outputs = [output for node in graph["graph"] for output in node["outputs"]
                           if output.startswith(f"$(B)/{PROJECT}/tests/") and output.endswith(".ts_test.fake")]
                self.assertEqual(len(outputs), 1, outputs)
                self.assert_rejected(module, "-t", "-DE2E_LEGACY_TS=no")
