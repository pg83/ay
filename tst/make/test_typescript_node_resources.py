import json

from tst.make.lib import MakeTest, nodejs_catalog, ts_resource_paths


class TypescriptNodeResourcesTest(MakeTest):
    def test_node_selection_and_builder_paths(self):
        self.stub_nots_builder()
        catalog = nodejs_catalog(self.root)
        default = catalog["default"]
        supported = sorted(catalog["versions"], key=lambda version: tuple(map(int, version.split("."))))
        explicit = next(version for version in reversed(supported) if version != default)
        cases = (
            ("default", None, default),
            ("explicit", explicit, explicit),
            ("range", f">= {supported[0]}", supported[0]),
        )
        self.write("ya.make", "RECURSE(default explicit range)\n")
        for directory, constraint, _ in cases:
            manifest = {"name": f"@e2e/{directory}", "version": "1.0.0", "files": ["dist"]}
            if constraint is not None:
                manifest["engines"] = {"node": constraint}
            self.write(f"{directory}/package.json", json.dumps(manifest))
            self.write(f"{directory}/ya.make", "TS_LIBRARY()\nTS_BUILD_SCRIPT(nots:build node build.js)\nTS_BUILD_OUTPUTS(dist)\nEND()\n")
            self.write(f"{directory}/pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
            self.write(f"{directory}/build.js", "console.log(42);\n")

        # Keep going past unrelated peer-policy errors so the resource assertions see the graph.
        result = self.make("-k", "--host-platform=default-linux-x86_64", "--target-platform=default-darwin-arm64")
        self.assertEqual(result.returncode, 0, result.stderr)
        graph = json.loads(result.stdout)
        separate_catalog = "NODEJS_CATALOG_PATH" in ts_resource_paths(self.root)
        pm_root = "--pm-root" in (self.root / "build/conf/ts/ts.conf").read_text(encoding="utf-8")

        for directory, constraint, version in cases:
            with self.subTest(constraint=constraint, version=version):
                resources = catalog["versions"][version]["resources"]
                host_id = next(resource["id"] for resource in resources if (resource["platform"], resource["arch"]) == ("linux", "x64"))
                self.assertRegex(result.stdout, rf"sbr:{host_id}\b", f"missing Node.js {version} host resource\n{result.stderr[-2000:]}")
                name = "NODEJS_" + version.replace(".", "_")
                commands = [
                    command["cmd_args"]
                    for node in graph["graph"]
                    if any(f"/{self.project_name}/{directory}/" in output for output in node["outputs"])
                    for command in node.get("cmds", [])
                    if "--nodejs-bin" in command["cmd_args"]
                ]
                for stage in ("prepare-deps", "build-library"):
                    consumers = [args for args in commands if stage in args]
                    self.assertEqual(len(consumers), 1, stage)
                    args = consumers[0]
                    node_bin = args[args.index("--nodejs-bin") + 1]
                    self.assertRegex(node_bin, rf"^\$(?:\({name}-\d+\)|\(B\)/resources/{name})/node$")
                    pm_flag = "--pm-root" if pm_root else "--pm-script"
                    pm_path = args[args.index(pm_flag) + 1]
                    suffix = "" if pm_root else "/node_modules/pnpm/dist/pnpm.cjs"
                    self.assertRegex(pm_path, rf"^\$(?:\(PNPM-\d+\)|\(B\)/resources/PNPM){suffix}$")
                    if separate_catalog and int(version.split(".")[0]) >= 25:
                        self.assertEqual(args[args.index("--ld-library-path") + 1], node_bin.removesuffix("/node") + "/libs")
                    else:
                        self.assertNotIn("--ld-library-path", args)
