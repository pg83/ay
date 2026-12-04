import base64
import json
import platform
import sys
from importlib import import_module
from types import ModuleType, SimpleNamespace
from unittest.mock import patch

from tst.make.lib import MakeTest, PROJECT, nodejs_catalog, nodejs_version, ts_resource_paths


DIST = "-DTS_LOCAL_CLI=no"
LOCAL = "-DTS_LOCAL_CLI=yes"
REGISTRY = "https://npm.yandex-team.ru"
INTEGRITY = "sha512-" + base64.b64encode(bytes(64)).decode()
LOCKFILE_PLUGIN = "build/plugins/lib/nots/package_manager/lockfile.py"


class NotsVersionsTest(MakeTest):
    def ts_conf(self):
        return (self.root / "build/conf/ts/ts.conf").read_text()

    def lockfile_plugin(self):
        return (self.root / LOCKFILE_PLUGIN).read_text()

    def lockfile_api(self):
        # Load the configured implementation for test expectations. The API
        # checks use JSON lockfiles, which need no external YAML dependency.
        package = ModuleType("_nots_lockfile_reference")
        package.__path__ = [str((self.root / LOCKFILE_PLUGIN).parent)]
        yaml = SimpleNamespace(CSafeLoader=None, load=lambda stream, **_: json.load(stream))
        with patch.dict(sys.modules, {package.__name__: package, "ymakeyaml": yaml}), patch.object(sys, "dont_write_bytecode", True):
            return import_module(f"{package.__name__}.lockfile").Lockfile

    def registry_only_tarballs(self):
        lockfile = self.lockfile_api()(str(self.project / "pnpm-lock.yaml"))
        archive = "archive/-/other.tgz"
        lockfile.data = {"packages": {"package@1.2": {"resolution": {"tarball": archive, "integrity": INTEGRITY}}}}
        try:
            metadata, = lockfile.get_packages_meta()
        except TypeError as error:
            self.assertIn("cannot infer tarball URL", str(error))
            return True
        self.assertEqual(metadata.tarball_path, archive)
        return False

    def prepared(self, *flags):
        graph = self.graph(*flags)
        self.node(graph, "output.tar")
        return self.node(graph, "pnpm-lock.yaml")

    def assert_tarball(self, prepared, name, version, *, integrity=INTEGRITY, url=None, archive=None):
        filename = f"{name.rsplit('/', 1)[-1]}-{version}.tgz"
        url = url or f"{REGISTRY}/{name.replace('/', '%2f')}/-/{filename}"
        archive = archive or f"{name}/-/{filename}"
        self.assertIn(f"$(B)/{PROJECT}/__tarballs__/{archive}", prepared["outputs"])
        self.assertIn({"uri": f"{url}#integrity={integrity}"}, prepared.get("resources", []))

    def assert_lockfile_error(self, message, *flags):
        result = self.make(*flags)
        self.assertNotEqual(result.returncode, 0, result.stderr)
        self.assertIn(message, result.stderr)

    def write_nodejs_catalog(self, **fields):
        paths = ts_resource_paths(self.root)
        nodejs = {**nodejs_catalog(self.root), **fields}
        if catalog := paths.get("NODEJS_CATALOG_PATH"):
            self.write_tree(catalog, json.dumps(nodejs))
        else:
            erm_path = paths["ERM_PACKAGES_PATH"]
            erm = json.loads((self.root / erm_path).read_text(encoding="utf-8"))
            erm["nodejs"] = nodejs
            self.write_tree(erm_path, json.dumps(erm))

    def test_node_versions_below_twenty_are_unsupported(self):
        self.package(node="18.20.8")
        versions = nodejs_catalog(self.root)["versions"]
        self.write_nodejs_catalog(versions={**versions, "18.20.8": versions[nodejs_version()]})
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("unsupported", result.stderr.lower())

    def package_with_patch(self):
        self.package({"package": "1.2.3"})
        package = json.loads((self.project / "package.json").read_text())
        package["pnpm"] = {"patchedDependencies": {"package@1.2.3": "patches/package.patch"}}
        self.write("package.json", json.dumps(package))
        self.write("patches/package.patch", "diff --git a/answer.js b/answer.js\n")

    def test_hermetic_patch_files_are_prepare_inputs(self):
        self.package_with_patch()
        prepared = self.prepared("-DAUTOCHECK=yes")
        self.assertIn(f"$(B)/{PROJECT}/node_modules.layer", prepared["outputs"])
        self.assertIn(f"$(S)/{PROJECT}/patches/package.patch", prepared["inputs"])
        self.assert_tarball(prepared, "package", "1.2.3")

    def test_patch_files_are_prepare_inputs_in_local_mode(self):
        self.package_with_patch()
        prepared = self.prepared(LOCAL)
        self.assertIn(f"$(S)/{PROJECT}/patches/package.patch", prepared["inputs"])
        self.assertNotIn(f"$(B)/{PROJECT}/node_modules.layer", prepared["outputs"])

    def test_missing_node_resource_does_not_prevent_graph_generation(self):
        self.package()
        self.stub_nots_builder()
        version = nodejs_version()
        directory = version
        if "NODEJS_CATALOG_PATH" in ts_resource_paths(self.root):
            directory = f"v{version.split('.')[0]}/v{version}"
        self.write_tree(f"build/platform/nodejs/{directory}/ya.make", "RESOURCES_LIBRARY()\nNO_YMAKE_PYTHON3()\nEND()\n")
        self.node(self.graph("-k"), "output.tar")

    def test_sibling_packages_share_the_registry_settings(self):
        self.package({"package": "1.2.3"})
        files = {name: (self.project / name).read_text() for name in ("ya.make", "package.json", "pnpm-lock.yaml", "answer.js")}
        for directory in ("first", "second"):
            for name, content in files.items():
                if name == "package.json":
                    package = json.loads(content)
                    package["name"] = f"@e2e/{directory}"
                    content = json.dumps(package)
                self.write(f"{directory}/{name}", content)
        self.write("ya.make", "RECURSE(first second)\n")
        graph = self.graph(DIST)
        for directory in ("first", "second"):
            self.node(graph, f"{directory}/output.tar")
            prepared = self.node(graph, f"{directory}/pnpm-lock.yaml")
            self.assertIn({"uri": f"{REGISTRY}/package/-/package-1.2.3.tgz#integrity={INTEGRITY}"}, prepared["resources"])

    def test_package_json_must_be_an_object(self):
        for content in ("null", "[]", "42"):
            with self.subTest(content=content):
                self.package()
                self.write("package.json", content)
                self.assertNotEqual(self.make().returncode, 0)

    def test_malformed_package_json_is_a_configuration_error(self):
        self.package()
        self.write("package.json", '{"name":')
        self.assertNotEqual(self.make().returncode, 0)

    def test_workspace_dependencies_require_relative_paths(self):
        for spec in ("workspace:package", "workspace:*"):
            with self.subTest(spec=spec):
                self.package({"package": "1.2.3"})
                package = json.loads((self.project / "package.json").read_text())
                package["dependencies"]["package"] = spec
                self.write("package.json", json.dumps(package))
                result = self.make()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("workspace", result.stderr.lower())

    def test_default_node_resource_version_cannot_be_empty(self):
        self.package()
        package = json.loads((self.project / "package.json").read_text())
        package.pop("engines")
        self.write("package.json", json.dumps(package))
        self.write_nodejs_catalog(default="")
        self.assertNotEqual(self.make().returncode, 0)

    def test_available_node_versions_must_be_stable_versions(self):
        self.package()
        versions = nodejs_catalog(self.root)["versions"]
        self.write_nodejs_catalog(versions={**versions, "e2e-invalid-version": next(iter(versions.values()))})
        self.assertNotEqual(self.make().returncode, 0)

    def lock_resolution(self, resolution):
        self.package({"package": "1.2.3"})
        lock = self.read_lock()
        lock["packages"]["package@1.2.3"]["resolution"].update(resolution)
        self.write("pnpm-lock.yaml", json.dumps(lock))

    def read_lock(self):
        return json.loads((self.project / "pnpm-lock.yaml").read_text())

    def test_unsupported_lockfile_versions_are_configuration_errors(self):
        for version in ("", "999.0"):
            self.package({"package": "1.2.3"})
            lock = self.read_lock()
            lock["lockfileVersion"] = version
            self.write("pnpm-lock.yaml", json.dumps(lock))
            for mode in (LOCAL, DIST):
                with self.subTest(version=version, mode=mode):
                    self.assert_lockfile_error("lockfileVersion", mode)

    def write_v6_lockfile(self):
        self.package({"package": "1.2.3"})
        self.write("pnpm-lock.yaml", json.dumps({
            "lockfileVersion": "6.0",
            "dependencies": {"package": {"specifier": "1.2.3", "version": "1.2.3"}},
            "packages": {"/package@1.2.3": {"resolution": {"integrity": INTEGRITY}}},
        }))

    def accepts_v6(self):
        try:
            lockfile = self.lockfile_api().load(str(self.project / "pnpm-lock.yaml"))
        except Exception as error:
            self.assertIn("lockfileVersion", str(error))
            return False
        self.assertEqual(lockfile.data["lockfileVersion"], "9.0")
        return True

    def test_legacy_lockfile_version_follows_the_package_manager(self):
        self.write_v6_lockfile()
        if self.accepts_v6():
            self.assert_tarball(self.prepared(DIST), "package", "1.2.3")
        else:
            self.assert_lockfile_error("lockfileVersion", DIST)

    def test_lockfile_version_follows_the_active_reader(self):
        self.write_v6_lockfile()
        plugin = self.lockfile_plugin()
        if self.accepts_v6():
            plugin = plugin.replace("ensure_v9", "normalize_lockfile").replace(
                "self.data = PnpmLockfileHelper.normalize_lockfile(data)",
                "normalize = PnpmLockfileHelper.normalize_lockfile\n            self.data = normalize(data)")
            plugin = plugin.replace('if lockfile_version != "6.0":',
                                    'convertible = ("6.0",)\n        if lockfile_version not in convertible:')
            self.write_tree(LOCKFILE_PLUGIN, plugin)
            self.assert_tarball(self.prepared(DIST), "package", "1.2.3")
        else:
            converter = '''
    @staticmethod
    def ensure_v9(data):
        version = str(data.get(LOCKFILE_VERSION))
        if version != "6.0":
            raise ValueError(version)
        return {**data, LOCKFILE_VERSION: "9.0"}
'''
            plugin = plugin.replace("\n\nclass Lockfile(", "\n" + converter + "\n\nclass Lockfile(", 1)
            validate = "self._validate_version()"
            for inactive in (
                "convert = False\n        if convert:\n            self.data = PnpmLockfileHelper.ensure_v9(self.data)\n        " + validate,
                validate + "\n        return\n        self.data = PnpmLockfileHelper.ensure_v9(self.data)",
            ):
                with self.subTest(inactive=inactive):
                    self.write_tree(LOCKFILE_PLUGIN, plugin.replace(validate, inactive, 1))
                    self.assert_lockfile_error("lockfileVersion", DIST)

    def test_empty_lockfiles_have_no_tarballs(self):
        self.package({"package": "1.2.3"})
        for contents in ("", "{}\n"):
            with self.subTest(contents=contents):
                self.write("pnpm-lock.yaml", contents)
                prepared = self.prepared(DIST)
                self.assertEqual(prepared.get("resources", []), [])
                self.assertFalse(any("/__tarballs__/" in output for output in prepared["outputs"]))

    def test_local_mode_does_not_read_tarball_metadata(self):
        self.package({"package": "1.2"})
        flags = () if "_TS_LOCAL_CLI_DEFAULT=yes" in self.ts_conf() else (LOCAL,)
        prepared = self.prepared(*flags)
        command, = (c["cmd_args"] for c in prepared["cmds"] if "prepare-deps" in c["cmd_args"])
        self.assertEqual(command[command.index("--local-cli") + 1], "yes")
        self.assertIn(f"$(S)/{PROJECT}/pnpm-lock.yaml", prepared["inputs"])
        self.assertEqual(prepared.get("resources", []), [])
        self.assertFalse(any("/__tarballs__/" in output for output in prepared["outputs"]))
        self.assert_lockfile_error("cannot infer tarball URL", DIST)

    def test_local_mode_still_validates_lockfile_importers(self):
        self.package({"package": "1.2.3"})
        lock = self.read_lock()
        lock["importers"]["../unreferenced"] = {}
        self.write("pnpm-lock.yaml", json.dumps(lock))
        self.assert_lockfile_error("Invalid importers in lockfile", LOCAL)
        lock["importers"]["."]["dependencies"]["package"]["specifier"] = "workspace:../unreferenced"
        self.write("pnpm-lock.yaml", json.dumps(lock))
        self.prepared(LOCAL)

    def test_lockfile_yaml_is_loaded_before_validation(self):
        self.package({"package": "1.2.3"})
        for settings in (
            "  autoInstallPeers: true\n   excludeLinksFromLockfile: false\n",
            "  metadata: [one, two\n",
            "  metadata: *undefined\n",
        ):
            self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nsettings:\n" + settings)
            for mode in (LOCAL, DIST):
                with self.subTest(settings=settings, mode=mode):
                    self.assert_lockfile_error("Failed to load YAML document", mode)

    def test_lockfile_flow_mappings_and_aliases(self):
        self.package({"package": "1.2.3"})
        self.write("pnpm-lock.yaml", "{lockfileVersion: '9.0', importers: {'.': {}}, settings: {labels: [one, two]}}\n")
        self.prepared(LOCAL)
        self.write("pnpm-lock.yaml", f"""lockfileVersion: '9.0'
settings:
  sharedSpecifier: &specifier 'workspace:../shared'
  archive: &archive {{integrity: {INTEGRITY}}}
importers:
  .: {{dependencies: {{package: {{specifier: *specifier, version: 'link:../shared'}}}}}}
  ../shared: {{}}
packages:
  package@1.2.3:
    resolution: *archive
""")
        self.prepared(LOCAL)
        self.assert_tarball(self.prepared(DIST), "package", "1.2.3")

    def test_tarball_resolution_follows_the_active_metadata_reader(self):
        self.lock_resolution({"tarball": "file:./package-1.2.3.tgz"})
        plugin = self.lockfile_plugin()
        if self.registry_only_tarballs():
            renamed = plugin.replace("_registry_tarball_from_package_key", "registry_archive")
            renamed = renamed.replace(
                "mapped = (_parse_package_meta(key, meta)",
                "parse = _parse_package_meta\n        mapped = (parse(key, meta)", 1)
            self.write_tree(LOCKFILE_PLUGIN, renamed.replace(
                "def registry_archive(key):", "def registry_archive (\n    key,\n):", 1))
            self.assert_tarball(self.prepared(DIST), "package", "1.2.3")
        else:
            unused = "\n\ndef _registry_tarball_from_package_key(key):\n    return key\n"
            plugin = plugin.replace('tarball = resolution["tarball"] if "tarball" in resolution else _tarball_url_from_package_key(key)',
                                    'fields = resolution\n        explicit = fields.get("tarball")\n'
                                    '        tarball = _tarball_url_from_package_key(key) if explicit is None else explicit')
            self.write_tree(LOCKFILE_PLUGIN, plugin + unused)
            self.assert_lockfile_error("tarball cannot point to a file", DIST)

    def test_inactive_explicit_tarball_values_do_not_reach_archives(self):
        self.lock_resolution({"tarball": "file:./package-1.2.3.tgz"})
        if not self.registry_only_tarballs():
            self.skipTest("uses the registry archive implementation")
        plugin = self.lockfile_plugin().replace("_registry_tarball_from_package_key", "registry_archive")
        select = "tarball_url, tarball_path = registry_archive(key)"
        construct = "return LockfilePackageMeta(key, tarball_url, tarball_path, integrity, integrity_algorithm)"
        for case, source in {
            "disabled": plugin.replace(select, select + '\n        use_explicit = False\n        if use_explicit:\n'
                                       '            tarball_url = resolution["tarball"]', 1),
            "after return": plugin.replace(construct, construct + '\n    tarball_url = resolution["tarball"]', 1),
            "unused": plugin.replace(select, 'ignored_url = resolution["tarball"]\n        ' + select, 1),
        }.items():
            with self.subTest(case=case):
                self.assertNotEqual(source, plugin)
                self.write_tree(LOCKFILE_PLUGIN, source)
                self.assert_tarball(self.prepared(DIST), "package", "1.2.3")

    def test_tarball_file_urls_follow_the_package_manager(self):
        self.lock_resolution({"tarball": "file:./package-1.2.3.tgz"})
        if self.registry_only_tarballs():
            self.assert_tarball(self.prepared(DIST), "package", "1.2.3")
        else:
            self.assert_lockfile_error("tarball cannot point to a file", DIST)

    def test_tarball_external_registry_urls_follow_the_package_manager(self):
        self.lock_resolution({"tarball": "https://registry.example.com/package/-/package-1.2.3.tgz"})
        if self.registry_only_tarballs():
            self.assert_tarball(self.prepared(DIST), "package", "1.2.3")
        else:
            self.assert_lockfile_error("tarball can only point to npm.yandex-team.ru", DIST)

    def test_invalid_tarball_integrities_are_configuration_errors(self):
        for integrity in ("invalid", "unknown-YQ==", "sha512-!notbase64"):
            with self.subTest(integrity=integrity):
                self.lock_resolution({"integrity": integrity})
                self.assert_lockfile_error("pnpm-lock.yaml", DIST)

    def test_integrity_decoding_keeps_the_original_base64(self):
        for integrity in ("sha1-Y!Q==", "sha512-YQ==\n", "sha512-"):
            with self.subTest(integrity=integrity):
                self.lock_resolution({"integrity": integrity})
                self.assert_tarball(self.prepared(DIST), "package", "1.2.3", integrity=integrity)

    def test_local_directory_entries_do_not_become_tarball_downloads(self):
        self.package({"package": "1.2.3"})
        lock = json.loads((self.project / "pnpm-lock.yaml").read_text())
        lock["packages"]["unused@file:local"] = {"resolution": {"type": "directory", "directory": "local"}}
        self.write("pnpm-lock.yaml", json.dumps(lock))
        prepared = self.prepared(DIST)
        self.assert_tarball(prepared, "package", "1.2.3")
        self.assertEqual(len(prepared["resources"]), 1)

    def test_tarball_urls_without_a_dash_directory_follow_the_package_manager(self):
        url = f"{REGISTRY}/legacy/archive/package-1.2.3.tgz"
        self.lock_resolution({"tarball": url})
        prepared = self.prepared(DIST)
        if self.registry_only_tarballs():
            self.assert_tarball(prepared, "package", "1.2.3")
        else:
            self.assert_tarball(prepared, "package", "1.2.3", url=url, archive="legacy/archive/package-1.2.3.tgz")

    def test_relative_and_nested_tarball_urls_follow_the_package_manager(self):
        for url in ("archive/-/other.tgz", f"{REGISTRY}/archive/-/nested/other.tgz"):
            with self.subTest(url=url):
                self.lock_resolution({"tarball": url})
                prepared = self.prepared(DIST)
                if self.registry_only_tarballs():
                    self.assert_tarball(prepared, "package", "1.2.3")
                else:
                    self.assert_tarball(prepared, "package", "1.2.3", url=f"{REGISTRY}/archive/-/other.tgz",
                                        archive="archive/-/other.tgz")

    def test_explicit_tarball_url_does_not_bypass_package_key_validation(self):
        self.package({"package": "1.2"})
        lock = self.read_lock()
        lock["packages"]["package@1.2"]["resolution"]["tarball"] = f"{REGISTRY}/archive/-/other.tgz"
        self.write("pnpm-lock.yaml", json.dumps(lock))
        if self.registry_only_tarballs():
            self.assert_lockfile_error("cannot infer tarball URL", DIST)
        else:
            self.assert_tarball(self.prepared(DIST), "package", "1.2", url=f"{REGISTRY}/archive/-/other.tgz",
                                archive="archive/-/other.tgz")

    def test_only_optional_packages_are_filtered_by_host_platform(self):
        packages = dict.fromkeys(("required", "optional-kept", "optional-filtered", "mixed"), "1.2.3")
        self.package(packages)
        lock = self.read_lock()
        host_os = {"Darwin": "darwin", "Windows": "win32"}.get(platform.system(), "linux")
        for name in ("required", "optional-filtered", "mixed"):
            lock["packages"][f"{name}@1.2.3"]["os"] = [f"!{host_os}"]
        lock["snapshots"].update({
            "optional-kept@1.2.3": {"optional": True},
            "optional-filtered@1.2.3(peer@2.0.0)": {"optional": True},
            "mixed@1.2.3": {"optional": True},
            "mixed@1.2.3(peer@2.0.0)": {},
        })
        del lock["snapshots"]["optional-filtered@1.2.3"]
        conf = (self.root / "build/conf/ts/node_modules.conf").read_text()
        yaml = ["lockfileVersion: '9.0'", "packages:"]
        for key, metadata in lock["packages"].items():
            yaml.extend((f"  {key}:", f"    resolution: {{integrity: {INTEGRITY}}}"))
            if "os" in metadata:
                yaml.append(f"    os: ['!{host_os}']")
        yaml.append("snapshots:")
        for key, snapshot in lock["snapshots"].items():
            if snapshot:
                yaml.extend((f"  {key}:", "    optional: true"))
            else:
                yaml.append(f"  {key}: {{}}")
        for contents in (json.dumps(lock), "\n".join(yaml) + "\n"):
            self.write("pnpm-lock.yaml", contents)
            prepared = self.prepared(DIST)
            for name in ("required", "optional-kept", "mixed"):
                self.assert_tarball(prepared, name, "1.2.3")
            if "_PREPARE_DEPS_PLATFORM_ARG=" in conf:
                self.assertEqual(len(prepared["resources"]), 3)
                self.assertNotIn(f"$(B)/{PROJECT}/__tarballs__/optional-filtered/-/optional-filtered-1.2.3.tgz",
                                 prepared["outputs"])
            else:
                self.assert_tarball(prepared, "optional-filtered", "1.2.3")

        package = json.loads((self.project / "package.json").read_text())
        package["pnpm"] = {"supportedArchitectures": {"os": ["freebsd"]}}
        self.write("package.json", json.dumps(package))
        self.assert_tarball(self.prepared(DIST), "optional-filtered", "1.2.3")

    def test_node_engine_whitespace_immediately_after_operators_and_versions(self):
        node = nodejs_version()
        for constraint in (f"=\t{node}\t", f"=\f{node}", f"=\r{node}\n"):
            with self.subTest(constraint=constraint):
                self.package(node=constraint)
                self.node(self.graph(), "output.tar")

    def test_single_space_before_an_invalid_node_engine_is_an_error(self):
        self.package(node=" x")
        self.assertNotEqual(self.make().returncode, 0)

    def test_scope_punctuation_survives_tarball_url_inference(self):
        names = ("@sc!ope/package", "@sc'ope/package")
        self.package({name: "1.2.3" for name in names})
        prepared = self.prepared(DIST)
        for name in names:
            self.assert_tarball(prepared, name, "1.2.3")

    def test_node_engine_whitespace_runs(self):
        whitespace = " \t\f\r\n"
        node = nodejs_version()
        for constraint in (whitespace + node + whitespace,
                           whitespace + "=" + whitespace + node + whitespace,
                           whitespace + ">=" + whitespace + node + whitespace):
            with self.subTest(constraint=constraint):
                self.package(node=constraint)
                self.node(self.graph(), "output.tar")

    def test_malformed_engine_prefixes_and_unavailable_patch_versions(self):
        major, minor, _ = nodejs_version().split(".")
        for constraint in (" \tbad", " \t", " 2", "2bad", " " + major, major + "x", "2.3.45", f"{major}.{minor}.100", " =\t\f\r\n"):
            with self.subTest(constraint=constraint):
                self.package(node=constraint)
                self.assertNotEqual(self.make().returncode, 0)

    def test_package_name_initial_character_classes(self):
        names = [prefix + "pkg" for prefix in ("!", "'", "-", "0", "A", "_", "~")]
        names += ["@" + prefix + "Scope/" + prefix + "pkg" for prefix in ("!", "'", "-", "0", "A", "_", "~")]
        self.package({name: "1.2.3" for name in names})
        prepared = self.prepared(DIST)
        for name in names:
            with self.subTest(package=name):
                self.assert_tarball(prepared, name, "1.2.3")

    def test_zero_patch_prerelease_and_build_character_classes(self):
        versions = ("1.2.0+0Aa-", "1.2.0-0", "1.2.0-0A", "1.2.0-00A", "1.2.0-00-",
                    "1.2.0-00a", "1.2.0-000A", "1.2.0-0-", "1.2.0-A", "1.2.0-a", "1.2.0--")
        packages = {f"package{index}": version for index, version in enumerate(versions)}
        self.package(packages)
        prepared = self.prepared(DIST)
        for name, version in packages.items():
            self.assert_tarball(prepared, name, version)

    def test_invalid_multi_digit_major_and_numeric_prerelease(self):
        for version in ("123", "123x.2.3", "1.2.3-000"):
            with self.subTest(version=version):
                self.package({"package": version})
                self.assert_lockfile_error("cannot infer tarball URL", DIST)

    def test_empty_and_embedded_nul_dependency_versions_are_rejected(self):
        for version in ("", "\0", "1.2.3\0", "1.2.3-alpha\0tail", "1.2.3+build\0"):
            with self.subTest(version=version):
                self.package({"package": version})
                self.assert_lockfile_error("cannot infer tarball URL", DIST)

    def test_empty_and_incomplete_scoped_dependency_names_are_rejected(self):
        for name in ("", "@", "@scope", "@scope//package", "package\0suffix", "@scope/pack\0age"):
            with self.subTest(name=name):
                self.package({name: "1.2.3"})
                self.assert_lockfile_error("cannot infer tarball URL", DIST)

    def package(self, packages=None, node=None):
        packages = packages or {}
        node = nodejs_version() if node is None else node
        self.write("ya.make", "TS_PACKAGE()\nWITH_NODE_MODULES()\nEND()\n")
        self.write("package.json", json.dumps({
            "name": "@e2e/versions", "version": "1.0.0", "engines": {"node": node},
            "dependencies": packages,
        }))
        self.write("pnpm-lock.yaml", json.dumps({
            "lockfileVersion": "9.0",
            "importers": {".": {"dependencies": {
                name: {"specifier": version, "version": version} for name, version in packages.items()
            }}},
            "packages": {name + "@" + version: {"resolution": {
                "integrity": INTEGRITY,
            }} for name, version in packages.items()},
            "snapshots": {name + "@" + version: {} for name, version in packages.items()},
        }))
        self.write("answer.js", "module.exports = 42;\n")

    def test_node_engine_exact_and_lower_bound(self):
        node = nodejs_version()
        for constraint in (node, f"={node}", f" = {node} ", f">={node}", f"\t>=\t{node}\r\n"):
            with self.subTest(constraint=constraint):
                self.package(node=constraint)
                self.node(self.graph(), "output.tar")

    def test_invalid_node_engine_ranges_are_configuration_errors(self):
        major, minor, _ = nodejs_version().split(".")
        for constraint in ("banana", f"{major}.{minor}", f"{major}..0", f"{major}.x.0", ">=", "= ", f"{nodejs_version()} extra", "9999.0.0"):
            with self.subTest(constraint=constraint):
                self.package(node=constraint)
                self.assertNotEqual(self.make().returncode, 0)

    def test_prerelease_build_and_scoped_dependency_keys(self):
        versions = ("0.0.0", "12.34.56", "1.2.3-0", "1.2.3-1.2", "1.2.3-01alpha.2beta-3",
                    "1.2.3-alpha.beta-1", "1.2.3+build.001", "1.2.3-0.alpha+build.001-2")
        packages = {(f"@Scope.pkg/package{index}" if index % 2 else f"legacy_~!'*-pkg{index}"): version
                    for index, version in enumerate(versions)}
        self.package(packages)
        prepared = self.prepared(DIST)
        for name, version in packages.items():
            with self.subTest(package=name):
                self.assert_tarball(prepared, name, version)

    def test_invalid_dependency_versions_are_configuration_errors(self):
        for version in ("1", "1.2", "01.2.3", "1.02.3", "1.2.03", "1.2.3-01", "1.2.3-", "1.2.3+", "1.2.3-alpha..1", "1.2.3+build..1"):
            with self.subTest(version=version):
                self.package({"package": version})
                self.assert_lockfile_error("cannot infer tarball URL", DIST)

    def test_invalid_dependency_names_are_configuration_errors(self):
        for name in ("/package", ".package", "@scope/", "@scope/package/nested", "package space", "package?query", "package#fragment"):
            with self.subTest(name=name):
                self.package({name: "1.2.3"})
                self.assert_lockfile_error("cannot infer tarball URL", DIST)

    def test_truncated_and_non_semver_dependency_versions(self):
        versions = ("0.", "0.0.", "12.", "12.34.", "12.34.x", "12.x.56", "x.34.56",
                    "1.2.3-alpha.", "1.2.3-1.", "1.2.3-1.02", "1.2.3-1.2.",
                    "1.2.3-alpha+", "1.2.3+build.", "1.2.3+build.1.",
                    "1.2.3+build?", "1.2.3-alpha?", "1.2.3.4", "1.2.3 extra")
        for version in versions:
            with self.subTest(version=version):
                self.package({"package": version})
                self.assert_lockfile_error("cannot infer tarball URL", DIST)

    def test_numeric_prerelease_prefixes_and_hyphen_identifiers(self):
        versions = ("1.2.3--", "1.2.3-123alpha", "1.2.3-alpha.0.20", "1.2.3-00alpha.-.0+build.12.-")
        packages = {f"package{index}": version for index, version in enumerate(versions)}
        self.package(packages)
        prepared = self.prepared(DIST)
        for name, version in packages.items():
            self.assert_tarball(prepared, name, version)

    def test_truncated_and_unsupported_node_engine_operators(self):
        node = nodejs_version()
        major, minor, _ = node.split(".")
        for constraint in (">", " >", ">= ", f"={major}.", f"={major}.{minor}.", f"{major}.", f"{major}.{minor}.", f"{major}.{minor}.x",
                           f"{major}.x.0", f">{node}", f"<={node}", f"=={node}"):
            with self.subTest(constraint=constraint):
                self.package(node=constraint)
                self.assertNotEqual(self.make().returncode, 0)
