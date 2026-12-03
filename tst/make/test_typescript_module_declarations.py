import json

from tst.make.lib import MakeTest, nodejs_version, plain_stderr


class TypescriptModuleDeclarationsTest(MakeTest):
    legacy_modules = ("TS_TSC", "TS_VITE", "TS_NEXT", "TS_RSPACK")

    def remove_legacy_imports(self):
        # Older trees import these definitions. Keep the rest of the tree's
        # TypeScript configuration active for both the positive and negative cases.
        path = "build/conf/ts/ts.conf"
        config = (self.root / path).read_text()
        imports = {f'@import "${{CONF_ROOT}}/conf/ts/{module.lower()}.conf"' for module in self.legacy_modules}
        selected = "".join(line for line in config.splitlines(keepends=True) if line.strip() not in imports)
        if selected != config:
            self.write_tree(path, selected)

    def package(self, module, body=""):
        self.write("ya.make", f"{module}()\n{body}END()\n")
        self.write("package.json", json.dumps({
            "name": "@e2e/module-selection",
            "version": "1.0.0",
            "engines": {"node": nodejs_version()},
            "files": ["src", "dist", ".next", "bundle"],
            "scripts": {"nots:build": "tsc"},
        }))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write("tsconfig.json", '{"compilerOptions":{"rootDir":"src","outDir":"dist"},"include":["src/**/*.ts"]}\n')
        self.write("src/answer.ts", "export const answer = 42;\n")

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

        for module in self.legacy_modules:
            with self.subTest(module=module):
                self.package(module)
                self.assert_rejected(module)

    def test_legacy_module_can_be_enabled_by_generated_configuration(self):
        self.remove_legacy_imports()
        self.package("TS_TSC", "TS_BUILD_SCRIPT(nots:build tsc --project tsconfig.json)\nTS_BUILD_OUTPUTS(dist)\n")
        self.write_tree("build/conf/ts/e2e_legacy.conf", """\
multimodule TS_TSC {
    module BUILD: _TS_ARCHIVE_UNIT {
        .CMD=$TS_LIBRARY_CMD
        .EPILOGUE=_TS_LIBRARY_EPILOGUE
        .PEERDIRSELF=TS_PREPARE_DEPS
        SET(MODULE_TAG TS)
        SET(_TS_MOD_NAME TS_TSC)
        DISABLE(TS_CONFIG_DEDUCE_OUT)
        _TS_ADD_NODE_MODULES_FOR_BUILDER()
    }
    module TS_PREPARE_DEPS: _PREPARE_DEPS_BASE {
        ENABLE(_SUPPORTS_HERMETIC_NODE_MODULES)
    }
}
""")
        script = "build/ymake_conf.py"
        self.write_tree(script, (self.root / script).read_text() + """
if opts().presets.get('E2E_LEGACY_TS') == 'yes':
    print('@import "${CONF_ROOT}/conf/ts/e2e_legacy.conf"')
""")

        graph = self.graph("-DE2E_LEGACY_TS=yes")
        build = self.node(graph, "output.tar")
        self.assertIn(build["uid"], graph["result"])
        args = next(command["cmd_args"] for command in build["cmds"] if "build-library" in command["cmd_args"])
        self.assertRegex(" ".join(args[args.index("--build-command") + 1:]), r"^tsc --project tsconfig\.json(?:\s|$)")
        self.assert_rejected("TS_TSC", "-DE2E_LEGACY_TS=no")
