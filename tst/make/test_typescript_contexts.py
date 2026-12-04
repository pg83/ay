import ast
import functools
import json
import os
import sys
from types import SimpleNamespace
from unittest.mock import Mock, patch

from tst.make.lib import MakeTest, PROJECT, nodejs_version
from tst.make.nots_lockfile import accepts_v6


def proto_workspace_errors(root, project):
    plugin = root / "build/plugins/nots.py"
    # Run the registered entry points and their file predicate. Preparation
    # and node_modules configuration continue in separate routines.
    names = {"_with_report_configure_error", "_is_real_file", "_is_ts_proto_auto",
             "_TS_PROTO_CONFIGURE", "_PREPARE_DEPS_CONFIGURE"}
    functions = [node for node in ast.parse(plugin.read_bytes()).body
                 if isinstance(node, ast.FunctionDef) and node.name in names]
    registered, errors = {}, []

    def register(function):
        registered[function.__name__] = function
        return function

    ymake = SimpleNamespace(Unit=object, macro=register, report_configure_error=errors.append)
    logger = Mock()
    logger.get_state.return_value = ()
    namespace = dict(ymake=ymake, logger=logger, os=os, functools=functools, _prepare_deps_configure=Mock())
    exec(compile(ast.Module(body=functions, type_ignores=[]), str(plugin), "exec"), namespace)
    utils = SimpleNamespace(build_pj_path=lambda path: os.path.join(path, "package.json"))
    result = {}
    with patch.dict(sys.modules, {"lib.nots.package_manager.utils": utils}):
        for mode, name in (("TS_PROTO", "_TS_PROTO_CONFIGURE"), ("TS_PROTO_PREPARE_DEPS", "_PREPARE_DEPS_CONFIGURE")):
            flags = {mode: "yes", "_TS_PROTO_NON_RECURSIVE": "yes"}
            unit = Mock(path=lambda: str(project), resolve=lambda path: path)
            unit.get = unit.get_subst = lambda key: flags.get(key, "")
            registered[name](unit)
            result[mode] = errors.pop() if errors else None
    return result


class TypescriptContextsTest(MakeTest):
    def test_proto_tag_selection(self):
        self.write("answer.proto", 'syntax = "proto3"; package e2e; message Answer { int32 value = 1; }\n')
        for selectors, enabled in (
            ("ONLY_TAGS(DESC_PROTO TS_PROTO TS_PREPARE_DEPS)", True),
            ("ONLY_TAGS(DESC_PROTO)\nINCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)", True),
            ("ONLY_TAGS(DESC_PROTO TS_PROTO TS_PREPARE_DEPS)\nEXCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)", False),
            ("ONLY_TAGS(DESC_PROTO TS_PROTO TS_PREPARE_DEPS)\nONLY_TAGS(DESC_PROTO)", False),
        ):
            with self.subTest(selectors=selectors):
                self.write("ya.make", f"PROTO_LIBRARY()\n{selectors}\nSRCS(answer.proto)\nEND()\n")
                graph = self.graph()
                roots = [n for n in graph["graph"] if n["uid"] in graph["result"]]
                self.assertEqual(any(f"$(B)/{PROJECT}/output.tar" in n["outputs"] for n in roots), enabled)
                self.assertFalse(any(f"$(B)/{PROJECT}/package.json" in n["outputs"] for n in roots))

    def test_proto_non_recursive(self):
        self.write("ya.make", f"PROTO_LIBRARY()\nONLY_TAGS(DESC_PROTO TS_PROTO TS_PREPARE_DEPS)\nPEERDIR({PROJECT}/peer {PROJECT}/raw)\nTS_PROTO_NON_RECURSIVE()\nSRCS(answer.proto)\nEND()\n")
        self.write("answer.proto", f'syntax = "proto3";\npackage e2e;\nimport "{PROJECT}/peer/base.proto";\nimport "{PROJECT}/raw/base.proto";\nmessage Answer {{ Peer peer = 1; Raw raw = 2; }}\n')
        for directory, tags, name in (("peer", "DESC_PROTO TS_PROTO TS_PREPARE_DEPS", "Peer"), ("raw", "DESC_PROTO", "Raw")):
            self.write(f"{directory}/ya.make", f"PROTO_LIBRARY()\nONLY_TAGS({tags})\nSRCS(base.proto)\nEND()\n")
            self.write(f"{directory}/base.proto", f'syntax = "proto3"; package e2e; message {name} {{ int32 value = 1; }}\n')
        graph = self.graph()
        root = self.node(graph, "output.tar")
        peer = self.node(graph, "peer/output.tar")
        self.assertIn(peer["uid"], root["deps"])
        self.assertFalse(any(f"$(B)/{PROJECT}/raw/output.tar" in n["outputs"] for n in graph["graph"]))

    def test_proto_opt_in(self):
        self.write("ya.make", "PROTO_LIBRARY()\nINCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)\nONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)\nTS_PROTO_PACKAGE_NAME(@e2e/answer)\nTS_PROTO_OPT(outputJsonMethods=false)\nGRPC()\nUSE_COMMON_GOOGLE_APIS()\nSRCS(answer.proto)\nEND()\n")
        self.write("answer.proto", 'syntax = "proto3";\npackage e2e;\nmessage Answer { int32 value = 1; }\n')
        for flags in ((), ("-DAUTOCHECK=yes",)):
            with self.subTest(flags=flags):
                self.node(self.graph(*flags), "output.tar")

    def test_proto_workspace(self):
        self.write("package.json", json.dumps({"name": "@e2e/answer", "version": "1.0.0", "engines": {"node": nodejs_version()}, "dependencies": {"@e2e/peer": "workspace:./peer"}}))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      '@e2e/peer':\n        specifier: workspace:./peer\n        version: link:peer\n")
        self.write("tsconfig.json", '{"compilerOptions":{"outDir":"dist"}}\n')
        self.write("answer.proto", f'syntax = "proto3";\npackage e2e;\nimport "{PROJECT}/peer/base.proto";\nmessage Answer {{ Base base = 1; }}\n')
        self.write("peer/ya.make", "PROTO_LIBRARY()\nINCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)\nTS_PROTO_PACKAGE_NAME(@e2e/peer)\nSRCS(base.proto)\nEND()\n")
        self.write("peer/base.proto", 'syntax = "proto3";\npackage e2e;\nmessage Base { int32 value = 1; }\n')
        makefile = ("PROTO_LIBRARY()\nINCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)\nONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)\n"
                    f"{{}}PEERDIR({PROJECT}/peer)\nSRCS(answer.proto)\nEND()\n")
        self.write("ya.make", makefile.format(""))
        self.node(self.graph(), "output.tar")
        for mode, error in proto_workspace_errors(self.root, self.project).items():
            with self.subTest(mode=mode):
                self.write("ya.make", makefile.format(f"IF({mode})\nTS_PROTO_NON_RECURSIVE()\nENDIF()\n"))
                result = self.make()
                if error is None:
                    self.node(self.read_graph(result), "output.tar")
                else:
                    self.assertNotEqual(result.returncode, 0, error)
                    self.assertIn(error, result.stderr)

    def test_lockfile_v6(self):
        version = "5.9.3"
        integrity = "sha512-jl1vZzPDinLr9eUt3J/t7V6FgNEw9QjvBPdysz9KfQDD41fQrC2Y4vKQdiaUpFT4bXlb1RHhLpp8wtm6M5TgSw=="
        self.write("ya.make", "TS_PACKAGE()\nWITH_NODE_MODULES()\nDISABLE_HERMETIC_NODE_MODULES()\nEND()\n")
        self.write("package.json", json.dumps({
            "name": "@e2e/answer", "version": "1.0.0", "engines": {"node": nodejs_version()},
            "dependencies": {"typescript": version},
        }))
        package = f"typescript@{version}"
        dependencies = {"typescript": {"specifier": version, "version": version}}
        metadata = {"resolution": {"integrity": integrity}}
        reference = self.work / "pnpm-lock.yaml"
        reference.write_text(json.dumps({
            "lockfileVersion": "6.0",
            "dependencies": dependencies,
            "packages": {f"/{package}": metadata},
        }))
        self.write("pnpm-lock.yaml", f"""lockfileVersion: '6.0'
dependencies:
  typescript:
    specifier: {version}
    version: {version}
packages:
  /{package}:
    resolution:
      integrity: {integrity}
""")
        if not accepts_v6(self.root, reference):
            result = self.make()
            self.assertNotEqual(result.returncode, 0, result.stderr)
            self.assertRegex(result.stderr, r'pnpm-lock\.yaml[^\n]*\blockfileVersion:?[ \t]+"?6\.0\b')
            self.assertIn("ya tool nots --clean update-lockfile", result.stderr)
            self.write("pnpm-lock.yaml", json.dumps({
                "lockfileVersion": "9.0",
                "importers": {".": {"dependencies": dependencies}},
                "packages": {package: metadata},
                "snapshots": {package: {}},
            }))
        self.node(self.graph(), "output.tar")

    def test_test_depends_on_build(self):
        self.write("ya.make", "TS_LIBRARY()\nTS_BUILD_SCRIPT(nots:build)\nTS_BUILD_OUTPUTS(dist)\nEND()\nRECURSE_FOR_TESTS(tests)\n")
        self.write("package.json", json.dumps({"name": "@e2e/answer", "version": "1.0.0", "engines": {"node": nodejs_version()}, "files": ["src", "dist"], "scripts": {"nots:build": "tsc"}}))
        self.write("pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write("tsconfig.json", '{"compilerOptions":{"rootDir":"src","outDir":"dist"},"include":["src/**/*.ts"]}\n')
        self.write("src/answer.ts", "export const answer = 42;\n")
        self.write("tests/ya.make", f"TS_TEST_FOR({PROJECT})\nTS_TEST(test node --test)\nTS_TEST_DEPENDS_ON_BUILD()\nEND()\n")
        graph = self.graph("-t")
        built = self.node(graph, "output.tar")
        check = self.node(graph, "tests/test-results/ts_test_test/meta.json")
        self.assertIn(built["uid"], check["deps"])
