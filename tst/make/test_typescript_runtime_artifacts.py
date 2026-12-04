import json

from tst.make.lib import MakeTest, nodejs_catalog
from tst.make.test_typescript_base_args import graph_arg


LINUX = "default-linux-x86_64"
DARWIN = "default-darwin-arm64"
WINDOWS = "default-win-x86_64"
TS_CONF = "build/conf/ts/ts.conf"
PREPARE_CONF = "build/conf/ts/node_modules.conf"
FS_TOOLS = "$(S)/build/scripts/fs_tools.py"
COMMAND_FILES = "$(S)/build/scripts/process_command_files.py"
RUNTIME_DIR = ".nots-runtime"


def graph_path(path):
    return path.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")


class TypescriptRuntimeArtifactsTest(MakeTest):
    def package(self, *macros, module="TS_PACKAGE", version=None, directory=""):
        manifest = {"name": "@e2e/artifacts", "version": "1.0.0", "files": ["index.js"]}
        if version is not None:
            manifest["engines"] = {"node": version}
        if module == "TS_LIBRARY":
            macros = ("TS_BUILD_SCRIPT(nots:build node index.js)", "TS_BUILD_OUTPUTS(dist)", *macros)
            manifest["files"].append("dist")
        self.write(f"{directory}ya.make", "\n".join((f"{module}()", *macros, "END()", "")))
        self.write(f"{directory}package.json", json.dumps(manifest))
        self.write(f"{directory}index.js", "export const answer = 42;\n")

    def runtime_version(self, *, libatomic=True):
        conf = (self.root / TS_CONF).read_text()
        if "macro WITH_NODEJS_BIN(" not in conf or "macro WITH_BUN_BIN(" not in conf:
            self.skipTest("this configuration has no TypeScript runtime output macros")
        versions = nodejs_catalog(self.root)["versions"]
        for version in versions:
            major = int(version.split(".")[0])
            if major >= 22 and (major >= 25) == libatomic:
                return version
        self.skipTest("the Node.js catalog has no version for this libatomic case")

    def build_graph(self, *flags, target=LINUX, host=LINUX):
        return self.graph(f"--target-platform={target}", f"--host-platform={host}", *flags)

    def assert_runtime_copies(self, graph, version, files, *, target=LINUX, directory="", action="build-package",
                              copy_mode="copy"):
        archive = self.node(graph, f"{directory}output.tar")
        base = f"$(B)/{self.project_name}/{directory}{RUNTIME_DIR}/"
        outputs = [base + name for name in files]
        self.assertEqual([path for path in archive["outputs"] if path.startswith(base)], outputs)
        build, = [i for i, cmd in enumerate(archive["cmds"]) if action in cmd["cmd_args"]]
        copies = [cmd["cmd_args"] for cmd in archive["cmds"][build + 1:]]
        self.assertEqual([graph_path(args[-1]) for args in copies], outputs)
        self.assertNotIn(FS_TOOLS, list(map(graph_path, archive["cmds"][build]["cmd_args"])))
        self.assertTrue({FS_TOOLS, COMMAND_FILES} <= set(archive["inputs"]))

        node_resource = "WITH_NODEJS_" + version.replace(".", "_")
        os_arch = target.removeprefix("default-")
        sources = {
            "node": (node_resource, "node", f"build/platform/nodejs/v{version.split('.')[0]}/v{version}/nodejs.json"),
            "libatomic.so.1": (node_resource, "libs/libatomic.so.1",
                              f"build/platform/nodejs/v{version.split('.')[0]}/v{version}/nodejs.json"),
            "bun": ("WITH_BUN", "bun", "build/platform/bun/bun.sbr.json"),
        }
        for args, name, output in zip(copies, files, outputs, strict=True):
            with self.subTest(runtime=name):
                resource, source, catalog = sources[name]
                self.assertEqual(list(map(graph_arg, args[:2])), ["$(B)/resources/YMAKE_PYTHON3/bin/python3", FS_TOOLS])
                platforms = json.loads((self.root / catalog).read_text())["by_platform"]
                entry = platforms.get(os_arch) or platforms.get(os_arch.removesuffix("-x86_64"))
                if entry is None:
                    self.assertEqual(list(map(graph_path, args[2:])), [copy_mode, "/" + source, output])
                    continue
                self.assertEqual(list(map(graph_arg, args[2:])), [copy_mode, f"$(B)/resources/{resource}/{source}", output])
                uri = entry["uri"]
                resource_root = graph_path(args[3]).removesuffix("/" + source)
                if resource_root.startswith("$(B)/"):
                    fetch, = [node for node in graph["graph"] if resource_root in node["outputs"]]
                    self.assertIn(fetch["uid"], archive["deps"])
                    self.assertIn(uri, fetch["cmds"][0]["cmd_args"])
                else:
                    self.assertIn({"pattern": resource_root[2:-1], "resource": uri}, graph["conf"]["resources"])

    def assert_prepare_platform(self, graph, platform=()):
        prepared = self.node(graph, "pnpm-workspace.yaml")
        args, = [cmd["cmd_args"] for cmd in prepared["cmds"] if "prepare-deps" in cmd["cmd_args"]]
        expected = ["prepare-deps", "--tarballs-store", "__tarballs__"]
        if platform:
            expected += ["--tarballs-platform", *platform, "unknown"]
        self.assertEqual(args[args.index("prepare-deps"):], expected)
        archive = self.node(graph, "output.tar")
        self.assertFalse(any("--tarballs-platform" in cmd["cmd_args"] for cmd in archive["cmds"]))

    def test_linux_package_copies_all_requested_runtime_files(self):
        version = self.runtime_version()
        self.package("WITH_NODEJS_BIN()", "WITH_BUN_BIN()", version=version)
        self.assert_runtime_copies(self.build_graph(), version, ("node", "libatomic.so.1", "bun"))

    def test_darwin_library_copies_target_resources(self):
        version = self.runtime_version()
        self.package("WITH_NODEJS_BIN()", "WITH_BUN_BIN()", module="TS_LIBRARY", version=version)
        self.assert_runtime_copies(self.build_graph(target=DARWIN), version, ("node", "bun"),
                                   target=DARWIN, action="build-library")

    def test_windows_package_declares_outputs_with_unavailable_target_resources(self):
        version = self.runtime_version()
        self.package("WITH_NODEJS_BIN()", "WITH_BUN_BIN()", version=version)
        self.assert_runtime_copies(self.build_graph(target=WINDOWS), version, ("node", "bun"), target=WINDOWS)

    def test_older_node_copies_only_node(self):
        version = self.runtime_version(libatomic=False)
        self.package("WITH_NODEJS_BIN()", version=version)
        self.assert_runtime_copies(self.build_graph(), version, ("node",))

    def test_bun_output_is_available_to_an_explicit_peer_consumer(self):
        version = self.runtime_version()
        self.write("ya.make", "RECURSE(pkg consumer)\n")
        self.package("WITH_BUN_BIN()", version=version, directory="pkg/")
        self.write("consumer/ya.make", f"PACKAGE(runtime)\nPEERDIR({self.project_name}/pkg)\n"
                   f"COPY_FILE(${{ARCADIA_BUILD_ROOT}}/{self.project_name}/pkg/{RUNTIME_DIR}/bun runtime-bun)\nEND()\n")
        graph = self.build_graph()
        self.assert_runtime_copies(graph, version, ("bun",), directory="pkg/")
        archive = self.node(graph, "pkg/output.tar")
        copy, = [node for node in graph["graph"] if node["kv"].get("p") == "CP"
                 and f"$(B)/{self.project_name}/consumer/runtime-bun" in node["outputs"]]
        self.assertIn(f"$(B)/{self.project_name}/pkg/{RUNTIME_DIR}/bun", copy["inputs"])
        self.assertIn(archive["uid"], copy["deps"])

    def test_runtime_copies_use_configured_copy_command(self):
        version = self.runtime_version(libatomic=False)
        self.package("WITH_NODEJS_BIN()", "SET(COPY_CMD $LINK_OR_COPY_CMD)", version=version)
        self.assert_runtime_copies(self.build_graph(), version, ("node",), copy_mode="link_or_copy")

    def test_runtime_reserves_source_namespace_only_when_requested(self):
        version = self.runtime_version()
        self.write(f"{RUNTIME_DIR}/file", "user source\n")
        self.package(version=version)
        archive = self.node(self.build_graph(), "output.tar")
        self.assertIn(f"$(S)/{self.project_name}/{RUNTIME_DIR}/file", archive["inputs"])
        self.package("WITH_BUN_BIN()", version=version)
        result = self.make(f"--target-platform={LINUX}", f"--host-platform={LINUX}")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(".nots-runtime is reserved for WITH_NODEJS_BIN/WITH_BUN_BIN outputs", result.stderr)

    def test_runtime_accepts_a_source_tree_output_symlink(self):
        version = self.runtime_version(libatomic=False)
        self.package("WITH_NODEJS_BIN()", version=version)
        self.write("existing/file", "file\n")
        (self.project / RUNTIME_DIR).symlink_to("existing")
        self.assert_runtime_copies(self.build_graph(), version, ("node",))

    def test_prepare_platform_uses_host_os_and_cpu(self):
        if "$_PREPARE_DEPS_PLATFORM_ARG" not in (self.root / PREPARE_CONF).read_text():
            self.skipTest("prepare-deps has no configured tarball platform argument")
        self.package()
        for host, platform, flags in ((LINUX, ("linux", "x64"), ("-DMUSL=yes",)),
                                      (DARWIN, ("darwin", "arm64"), ())):
            with self.subTest(host=host):
                self.assert_prepare_platform(self.build_graph(*flags, host=host), platform)

    def test_prepare_omits_platform_with_unknown_host_architecture(self):
        self.package()
        self.assert_prepare_platform(self.build_graph("-DHOST_ARCH_X86_64=no"))

    def test_prepare_obeys_command_without_platform_argument(self):
        conf = (self.root / PREPARE_CONF).read_text()
        self.write_tree(PREPARE_CONF, conf.replace(" $_PREPARE_DEPS_PLATFORM_ARG", ""))
        self.package()
        self.assert_prepare_platform(self.build_graph())

    def test_historical_python_builder_keeps_runtime_copies_and_prepare_platform(self):
        if "TS_NOTS_BUILDER_IMPL=" not in (self.root / TS_CONF).read_text():
            self.skipTest("this configuration no longer supports the Python builder")
        version = self.runtime_version()
        self.package("WITH_NODEJS_BIN()", "WITH_BUN_BIN()", version=version)
        graph = self.build_graph("-DTS_NOTS_BUILDER_IMPL=python", "--host-platform-flag=TS_NOTS_BUILDER_IMPL=python")
        self.assert_runtime_copies(graph, version, ("node", "libatomic.so.1", "bun"))
        self.assert_prepare_platform(graph, ("linux", "x64"))
