import json

from tst.make.lib import MakeTest, nodejs_version


class TypescriptPackageInputGlobTest(MakeTest):
    def test_package_uses_configured_source_glob(self):
        path = "build/conf/ts/ts_library.conf"
        conf = (self.root / path).read_text()
        original = "_GLOB(_TS_GLOB_FILES **/* EXCLUDE ${_SET_TS_INPUTS_EXCLUDES} RESTRICTIONS"
        configured = (
            "_GLOB(_TS_GLOB_FILES ${CURDIR}/src/**/* node_modules/**/* "
            "EXCLUDE src/private.ts ${_SET_TS_INPUTS_EXCLUDES} RESTRICTIONS"
        )
        self.assertIn(original, conf)
        self.write_tree(path, conf.replace(original, configured, 1))

        self.write("ya.make", """TS_PACKAGE()
SET(TS_EXCLUDE_DIR_GLOB src/node_modules/**/*)
TS_EXCLUDE_FILES_GLOB(**/ignored.ts)
END()
""")
        self.write("package.json", json.dumps({"name": "@e2e/inputs", "version": "1.0.0", "engines": {"node": nodejs_version()}, "files": ["src"]}))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        selected = {"src/nested/with space.ts", "node_modules/local/file.js"}
        excluded = {"outside.ts", "src/private.ts", "src/nested/ignored.ts", "src/node_modules/local/file.js"}
        for name in sorted(selected | excluded):
            self.write(name, "export {};\n")

        node = self.node(self.graph(), "output.tar")
        prefix = f"$(S)/{self.project_name}/"
        self.assertEqual({name for name in selected | excluded if prefix + name in node["inputs"]}, selected)
        args = next(cmd["cmd_args"] for cmd in node["cmds"] if "--exclude-globs" in cmd["cmd_args"])
        self.assertIn("src/node_modules/**/*", args)
        self.assertIn("**/ignored.ts", args)
