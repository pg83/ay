import json
import re

from tst.make.lib import MakeTest, nodejs_version, xfail_on_ay
from tst.make.test_nots_versions import INTEGRITY, REGISTRY


PREPARE_CONF = "build/conf/ts/node_modules.conf"
NOTS_PLUGIN = "build/plugins/nots.py"
MANIFEST = "package.json"
WORKSPACE = "pnpm-workspace.yaml"
LOCKFILE = "pnpm-lock.yaml"
ALIASED_PRIMARY = "prepare.index"


class TypescriptPrepareOutputsTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.config = (self.root / PREPARE_CONF).read_text()
        self.legacy = "SET(REALPRJNAME package.json)" in self.config
        self.primary = MANIFEST if self.legacy else WORKSPACE
        self.stub_nots_builder()

    def package(self, directory, module="TS_PACKAGE", deps=None, macros=()):
        build = []
        if module == "TS_LIBRARY":
            build = ["TS_BUILD_SCRIPT(nots:build node index.js)", "TS_BUILD_OUTPUTS(dist)"]
        self.write(f"{directory}/ya.make", "\n".join([f"{module}()", *build, *macros, "END()", ""]))
        manifest = {"name": f"@e2e/{directory}", "version": "1.0.0", "engines": {"node": nodejs_version(self.root)},
                    "files": ["index.js", "dist"]}
        lock = {"lockfileVersion": "9.0", "importers": {".": {}}}
        if deps:
            manifest["dependencies"] = deps
            locked = lock["importers"]["."]["dependencies"] = {}
            for name, spec in deps.items():
                protocol, _, relative = spec.partition(":")
                version = f"link:{relative}" if protocol in ("workspace", "file") else spec
                locked[name] = {"specifier": spec, "version": version}
                if version == spec:
                    key = f"{name}@{version}"
                    lock.setdefault("packages", {})[key] = {"resolution": {
                        "integrity": INTEGRITY, "tarball": f"{REGISTRY}/{name}/-/{name}-{version}.tgz",
                    }}
                    lock.setdefault("snapshots", {})[key] = {}
        self.write(f"{directory}/{MANIFEST}", json.dumps(manifest))
        self.write(f"{directory}/{LOCKFILE}", json.dumps(lock))
        self.write(f"{directory}/index.js", "export {};\n")

    def workspace(self):
        self.write("ya.make", "RECURSE(app lib aliased leaf control tests proto)\n")
        self.package("app", deps={"@e2e/lib": "workspace:../lib", "@e2e/alternate": "file:../aliased"})
        self.package("lib", "TS_LIBRARY", {"@e2e/leaf": "workspace:../leaf"})
        for directory in ("aliased", "leaf", "control"):
            self.package(directory)
        self.write("tests/ya.make", f"TS_TEST_FOR({self.project_name}/app)\nTS_TEST(smoke node --version)\nEND()\n")
        self.write("proto/ya.make", "PROTO_LIBRARY()\nONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)\n"
                   "TS_PROTO_PACKAGE_NAME(@e2e/proto)\nSRCS(answer.proto)\nEND()\n")
        self.write("proto/answer.proto", 'syntax = "proto3"; message Answer { int32 value = 1; }\n')

    def prepared(self, graph, directory):
        return self.node(graph, f"{directory}/{WORKSPACE}")

    def project_path(self, relative):
        return f"$(B)/{self.project_name}/{relative}"

    def assert_outputs(self, graph, directory, expected):
        node = self.prepared(graph, directory)
        self.assertEqual(node["kv"]["p"], "TS_DEP")
        self.assertEqual(node["outputs"], [self.project_path(f"{directory}/{name}") for name in expected])

    def assert_project_inputs(self, graph, node, expected):
        paths = {self.project_path(name) for name in expected}
        self.assertEqual({path for path in node["inputs"] if path.startswith(self.project_path(""))}, paths)
        producers = {producer["uid"] for producer in graph["graph"] if paths.intersection(producer["outputs"])}
        self.assertLessEqual(producers, set(node["deps"]))

    def assert_workspace_consumers(self, graph, primary):
        def peer_paths(*directories):
            return [f"{directory}/{name}" for directory in directories for name in (primary, "output.tar")]

        test = f"tests/{self.project_name}-tests"
        bridge = test + ".test_for.prepare_deps.fake"
        app_inputs = [f"app/{primary}", *peer_paths("aliased", "lib", "leaf")]
        for kind, output, inputs in (
            ("TS_PKG", "app/output.tar", app_inputs),
            ("TS_LIB", "lib/output.tar", [f"lib/{primary}", *peer_paths("leaf")]),
            ("TS_PRO", "proto/output.tar", [f"proto/{primary}"]),
            ("UN", bridge, app_inputs),
            ("TS_TST", test, [*app_inputs, bridge]),
            ("TS_PKG", "control/output.tar", [f"control/{primary}"]),
        ):
            with self.subTest(kind=kind, output=output):
                node = self.node(graph, output)
                self.assertEqual(node["kv"]["p"], kind)
                self.assert_project_inputs(graph, node, inputs)

    def assert_workspace_peers(self, graph, primary):
        for directory, direct, closure in (("app", ("aliased", "lib"), ("aliased", "lib", "leaf")),
                                           ("lib", ("leaf",), ("leaf",)), ("control", (), ())):
            with self.subTest(prepare=directory):
                inputs = [f"{peer}/{name}" for peer in closure for name in (primary, "output.tar")]
                if self.legacy:
                    inputs += [f"{peer}/{WORKSPACE}" for peer in direct]
                self.assert_project_inputs(graph, self.prepared(graph, directory), inputs)

    def alias_outputs(self):
        config, count = re.subn(r"^_PREPARE_DEPS_INOUTS=.*$", "\n".join((
            f"_FIXTURE_PREPARE_TARGET={ALIASED_PRIMARY}",
            f"_FIXTURE_WORKSPACE={WORKSPACE}",
            '_FIXTURE_PREPARE_FILES=${hide;output:_FIXTURE_WORKSPACE} ${hide;output:"package.json"} ${hide;output:"pnpm-lock.yaml"}',
            "_PREPARE_DEPS_INOUTS=$_FIXTURE_PREPARE_FILES",
        )), self.config, flags=re.MULTILINE)
        self.assertEqual(count, 1)
        config = config.replace(f"SET(REALPRJNAME {self.primary})", "SET(REALPRJNAME ${_FIXTURE_PREPARE_TARGET})", 1)
        config = config.replace("module _PREPARE_DEPS_BASE:",
                                '_FIXTURE_PREPARE_CMD=$_PREPARE_DEPS_CMD ${hide;output:"inventory.receipt"}\n'
                                '_FIXTURE_UNUSED=${hide;output:"unused.receipt"}\n\nmodule _PREPARE_DEPS_BASE:', 1)
        config = config.replace(".CMD=$_PREPARE_DEPS_CMD", ".CMD=$_FIXTURE_PREPARE_CMD", 1)
        self.write_tree(PREPARE_CONF, config)

    def configure_prepare_plugin(self, change, helper=""):
        plugin = (self.root / NOTS_PLUGIN).read_text()
        start = plugin.index("def _prepare_deps_configure(")
        end = plugin.index("\n\n@ymake.macro", start)
        prepare = re.sub(
            r"^        ins\.extend\(b_rooted\(build_ws_config_path\(peer\)\) for peer in local_peers\)\n",
            "",
            plugin[start:end],
            flags=re.MULTILINE,
        )
        self.write_tree(NOTS_PLUGIN, plugin[:start] + helper + change(prepare) + plugin[end:])

    def workspace_with_selection(self):
        self.write("ya.make", "RECURSE(selected other peer)\n")
        for directory, flag in (("selected", "yes"), ("other", "no")):
            self.package(directory, deps={"@e2e/peer": "workspace:../peer"},
                         macros=(f"SET(INCLUDE_WORKSPACE_CATALOG {flag})",))
        self.package("peer")

    def test_prepare_outputs_start_with_configured_module_target(self):
        self.write("ya.make", "RECURSE(control)\n")
        self.package("control")
        secondary = WORKSPACE if self.legacy else MANIFEST
        self.assert_outputs(self.graph(), "control", (self.primary, LOCKFILE, secondary))

    def test_prepare_primary_reaches_package_library_proto_and_test_actions(self):
        self.workspace()
        self.assert_workspace_consumers(self.graph(), self.primary)

    def test_prepare_consumes_workspace_peer_builds_and_their_prepare_outputs(self):
        self.workspace()
        self.assert_workspace_peers(self.graph(), self.primary)

    def test_aliased_declarations_flow_to_peer_and_test_inputs(self):
        self.alias_outputs()
        self.workspace()
        graph = self.graph()
        for directory in ("app", "lib", "aliased", "leaf", "control", "proto"):
            with self.subTest(outputs=directory):
                self.assert_outputs(graph, directory, (ALIASED_PRIMARY, WORKSPACE, MANIFEST, LOCKFILE, "inventory.receipt"))
        self.assert_workspace_consumers(graph, ALIASED_PRIMARY)
        self.assert_workspace_peers(graph, ALIASED_PRIMARY)

    def test_download_outputs_follow_plugin_order_at_the_configured_inouts(self):
        self.alias_outputs()
        self.write("ya.make", "RECURSE(app control)\n")
        self.package("app", deps={"left-pad": "1.3.0", "is-number": "7.0.0"})
        self.package("control")
        graph = self.graph("-DTS_LOCAL_CLI=no")
        base = (ALIASED_PRIMARY, WORKSPACE, MANIFEST, LOCKFILE)
        self.assert_outputs(graph, "app", (*base, "__tarballs__/is-number/-/is-number-7.0.0.tgz",
                                           "__tarballs__/left-pad/-/left-pad-1.3.0.tgz", "inventory.receipt"))
        self.assert_outputs(graph, "control", (*base, "inventory.receipt"))

    @xfail_on_ay("ay ports build/plugins/nots.py to Go by hand and does not read the plugin at run time")
    def test_prepare_directives_follow_executed_helper_and_module_values(self):
        self.alias_outputs()
        self.workspace_with_selection()

        def change(prepare):
            prepare = re.sub(r"\bins\b", "input_files", prepare)
            prepare = re.sub(r"\bouts\b", "output_files", prepare)
            return prepare.replace("        unit.onpeerdir(local_peers)\n", """\
        unit.onpeerdir(local_peers)
        inputs_alias, outputs_alias = input_files, output_files
        catalogs, receipt = _select_prepare_artifacts(unit, pm.module_path, local_peers)
        inputs_alias.extend(catalogs)
        outputs_alias.append(receipt)
""")

        self.configure_prepare_plugin(change, """\
def _select_prepare_artifacts(unit, directory, peers):
    from lib.nots.package_manager.utils import b_rooted as at_build_root, build_ws_config_path as catalog

    locate = catalog
    if unit.get("INCLUDE_WORKSPACE_CATALOG") == "yes":
        paths = (at_build_root(locate(peer)) for peer in peers)
        receipt = "selected/with-catalog.receipt"
    else:
        paths = []
        receipt = "other/without-catalog.receipt"
    return paths, at_build_root(os.path.join(directory, receipt))


""")
        graph = self.graph()
        for directory, receipt, catalogs in (
            ("selected", "selected/with-catalog.receipt", [f"peer/{WORKSPACE}"]),
            ("other", "other/without-catalog.receipt", []),
        ):
            with self.subTest(directory=directory):
                self.assert_outputs(graph, directory, (ALIASED_PRIMARY, WORKSPACE, MANIFEST, LOCKFILE,
                                                      receipt, "inventory.receipt"))
                self.assert_project_inputs(graph, self.prepared(graph, directory),
                                           [f"peer/{ALIASED_PRIMARY}", "peer/output.tar", *catalogs])

    def test_prepare_omits_catalogs_from_an_inactive_expression(self):
        self.alias_outputs()
        self.workspace_with_selection()

        def change(prepare):
            return prepare.replace("        unit.onpeerdir(local_peers)\n", """\
        unit.onpeerdir(local_peers)
        if False:
            from lib.nots.package_manager.utils import build_ws_config_path
            ins.extend(b_rooted(build_ws_config_path(peer)) for peer in local_peers)
""")

        self.configure_prepare_plugin(change)
        graph = self.graph()
        for directory in ("selected", "other"):
            with self.subTest(directory=directory):
                self.assert_project_inputs(graph, self.prepared(graph, directory),
                                           [f"peer/{ALIASED_PRIMARY}", "peer/output.tar"])
