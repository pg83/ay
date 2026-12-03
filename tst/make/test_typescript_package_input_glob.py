import json

from tst.make.lib import MakeTest, nodejs_version


class TypescriptPackageInputGlobTest(MakeTest):
    library_conf = "build/conf/ts/ts_library.conf"
    input_macro = "macro _SET_TS_INPUTS() {"

    def package(self, module="TS_PACKAGE", macros=""):
        self.write("ya.make", f"{module}()\n{macros}\nEND()\n")
        self.write("package.json", json.dumps({
            "name": "@e2e/inputs", "version": "1.0.0", "engines": {"node": nodejs_version()},
            "files": ["src", "dist"], "scripts": {"nots:build": "tsc"},
        }))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")

    def configure(self, old, new):
        conf = (self.root / self.library_conf).read_text()
        self.assertIn(old, conf)
        self.write_tree(self.library_conf, conf.replace(old, new, 1))

    def configure_inputs(self, body):
        conf = (self.root / self.library_conf).read_text()
        start = conf.index(self.input_macro) + len(self.input_macro)
        end = conf.index("\n}", start)
        self.write_tree(self.library_conf, conf[:start] + "\n    " + "\n    ".join(body) + conf[end:])

    def selected_inputs(self, node, candidates):
        prefix = f"$(S)/{self.project_name}/"
        return [path.removeprefix(prefix) for path in node["inputs"]
                if path.startswith(prefix) and path.removeprefix(prefix) in candidates]

    def test_package_uses_configured_source_glob(self):
        self.configure(
            "_GLOB(_TS_GLOB_FILES **/* EXCLUDE ${_SET_TS_INPUTS_EXCLUDES} RESTRICTIONS",
            "_GLOB(_TS_GLOB_FILES ${CURDIR}/src/**/* node_modules/**/* "
            "EXCLUDE src/private.ts ${_SET_TS_INPUTS_EXCLUDES} RESTRICTIONS",
        )
        self.package(macros="SET(TS_EXCLUDE_DIR_GLOB src/node_modules/**/*)\nTS_EXCLUDE_FILES_GLOB(**/ignored.ts)")
        selected = {"src/nested/with space.ts", "node_modules/local/file.js"}
        excluded = {"outside.ts", "src/private.ts", "src/nested/ignored.ts", "src/node_modules/local/file.js"}
        for name in sorted(selected | excluded):
            self.write(name, "export {};\n")

        node = self.node(self.graph(), "output.tar")
        self.assertEqual(set(self.selected_inputs(node, selected | excluded)), selected)
        args = next(cmd["cmd_args"] for cmd in node["cmds"] if "--exclude-globs" in cmd["cmd_args"])
        self.assertIn("src/node_modules/**/*", args)
        self.assertIn("**/ignored.ts", args)

    def test_package_uses_glob_assigned_to_command_input(self):
        self.configure_inputs((
            "_GLOB(SOURCE_MATCHES src/z.ts src/**/*.ts EXCLUDE src/private.ts ${_SET_TS_INPUTS_EXCLUDES})",
            "SET(_TS_GLOB_FILES ${SOURCE_MATCHES})",
            "_ESCAPE_SPACES(_TS_GLOB_FILES)",
        ))
        self.package(macros="TS_EXCLUDE_FILES_GLOB(**/ignored.ts)")
        selected = ["src/z.ts", "src/nested/with space.ts", "src/a.ts"]
        excluded = ["outside.ts", "src/private.ts", "src/nested/ignored.ts"]
        for name in selected + excluded:
            self.write(name, "export {};\n")

        node = self.node(self.graph(), "output.tar")
        self.assertEqual(self.selected_inputs(node, set(selected + excluded)), selected)

    def test_package_uses_epilogue_override_before_escaping_spaces(self):
        self.configure(
            "    _SET_TS_INPUTS()",
            "    _SET_TS_INPUTS()\n"
            "    _GLOB(REPLACEMENTS node_modules/**/*.ts)\n"
            "    SET(_TS_GLOB_FILES ${REPLACEMENTS})",
        )
        self.package()
        selected = "node_modules/local/with space.ts"
        self.write(selected, "export {};\n")
        self.write("src/original.ts", "export {};\n")

        node = self.node(self.graph(), "output.tar")
        self.assertEqual(self.selected_inputs(node, {selected, "src/original.ts"}), [selected])

    def test_library_uses_configured_source_glob(self):
        self.configure(
            "_GLOB(_TS_GLOB_FILES **/* EXCLUDE ${_SET_TS_INPUTS_EXCLUDES} RESTRICTIONS",
            "_GLOB(_TS_GLOB_FILES src/**/* dist/**/* EXCLUDE src/private.ts ${_SET_TS_INPUTS_EXCLUDES} RESTRICTIONS",
        )
        self.package("TS_LIBRARY", "\n".join((
            "TS_BUILD_SCRIPT(nots:build)",
            "TS_BUILD_OUTPUTS(dist)",
            "SET(TS_EXCLUDE_DIR_GLOB src/private_dir/**/*)",
            "TS_EXCLUDE_FILES_GLOB(**/ignored.ts)",
        )))
        selected = "src/index.ts"
        excluded = {"outside.ts", "dist/stale.js", "src/private.ts", "src/private_dir/file.ts", "src/ignored.ts"}
        for name in sorted(excluded | {selected}):
            self.write(name, "export {};\n")

        # Older configurations give the archive the module name.
        build_prefix = f"$(B)/{self.project_name}/"
        node, = [node for node in self.graph()["graph"]
                 if any(path.startswith(build_prefix) for path in node["outputs"])
                 and any("build-library" in cmd["cmd_args"] for cmd in node["cmds"])]
        self.assertEqual(self.selected_inputs(node, excluded | {selected}), [selected])
        prefix = f"$(S)/{self.project_name}/"
        self.assertTrue({prefix + "ya.make", prefix + "package.json"} <= set(node["inputs"]))
        self.assertNotIn(prefix + "pnpm-lock.yaml", node["inputs"])
        args = next(cmd["cmd_args"] for cmd in node["cmds"] if "--exclude-globs" in cmd["cmd_args"])
        self.assertIn("src/private_dir/**/*", args)
        self.assertIn("**/ignored.ts", args)

    def test_package_binds_generated_command_input(self):
        self.configure_inputs((
            "_GLOB(_TS_GLOB_FILES **/* EXCLUDE ${_SET_TS_INPUTS_EXCLUDES})",
            "SET(_TS_GLOB_FILES src/index.ts ${BINDIR}/stage.txt)",
        ))
        self.package(macros="RUN_PYTHON3(generate.py OUT_NOAUTO stage.txt)")
        self.write("src/index.ts", "export {};\n")
        self.write("src/original.ts", "export {};\n")
        self.write("generate.py", "from pathlib import Path\nPath('stage.txt').write_text('generated')\n")

        graph = self.graph()
        node = self.node(graph, "output.tar")
        self.assertIn(f"$(B)/{self.project_name}/stage.txt", node["inputs"])
        self.assertIn(self.node(graph, "stage.txt")["uid"], node["deps"])
        self.assertEqual(self.selected_inputs(node, {"src/index.ts", "src/original.ts"}), ["src/index.ts"])

    def test_package_accepts_empty_command_input(self):
        self.configure_inputs((
            "_GLOB(_TS_GLOB_FILES src/**/* EXCLUDE ${_SET_TS_INPUTS_EXCLUDES})",
            "SET(_TS_GLOB_FILES)",
        ))
        self.package()
        self.write("src/index.ts", "export {};\n")

        node = self.node(self.graph(), "output.tar")
        prefix = f"$(S)/{self.project_name}/"
        self.assertNotIn(prefix + "src/index.ts", node["inputs"])
        self.assertTrue({prefix + "ya.make", prefix + "package.json"} <= set(node["inputs"]))

    def test_package_accepts_literal_file_with_spaces(self):
        selected = "src/with space.ts"
        unselected = "src/other.ts"
        self.configure_inputs((f'SET(_TS_GLOB_FILES "${{CURDIR}}/{selected}")',))
        self.package()
        self.write(selected, "export {};\n")
        self.write(unselected, "export {};\n")

        node = self.node(self.graph(), "output.tar")
        self.assertEqual(self.selected_inputs(node, {selected, unselected}), [selected])

    def assert_directory_command_rejected(self, path):
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"input dependency in [unspecified macro] $L/TEXT/{path} points to a directory", result.stderr)

        graph = self.graph("-k")
        node = self.node(graph, "output.tar")
        self.assertIn(node["uid"], graph["result"])
        self.assertEqual(len(node["cmds"]), 1, node["cmds"])
        self.assertTrue(any(arg.endswith("/build/scripts/fail_module_cmd.py") for arg in node["cmds"][0]["cmd_args"]))
        return node

    def test_package_rejects_directory_command_input(self):
        self.configure_inputs((
            "_GLOB(_TS_GLOB_FILES src/**/* EXCLUDE ${_SET_TS_INPUTS_EXCLUDES})",
            "SET(_TS_GLOB_FILES)",
            "_ESCAPE_SPACES(_TS_GLOB_FILES)",
        ))
        self.package()
        self.write("src/index.ts", "export {};\n")

        self.assert_directory_command_rejected("$S")

    def test_package_rejects_nested_directory_command_input(self):
        directory = "src/assets"
        file = f"{directory}/index.ts"
        self.configure_inputs((f"SET(_TS_GLOB_FILES {file} ${{CURDIR}}/{directory})",))
        self.package()
        self.write(file, "export {};\n")

        node = self.assert_directory_command_rejected(f"$S/{self.project_name}/{directory}")
        self.assertEqual(self.selected_inputs(node, {file, directory}), [])
