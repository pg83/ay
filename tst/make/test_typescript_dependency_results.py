import json

from tst.make.lib import MakeTest, PROJECT, nodejs_version, plain_stderr


KEEP_BUILD_RESULTS = {"YA_STRIP_IDLE_BUILD_RESULTS": "0"}
PEER_TESTS = "-DADD_PEERDIRS_GEN_TESTS=yes"


class TypescriptDependencyResultsTest(MakeTest):
    def schema(self, tags="INCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)", extra=""):
        self.write("schema/ya.make", f"PROTO_LIBRARY(schema)\n{tags}\n{extra}\nTS_PROTO_PACKAGE_NAME(@e2e/schema)\nSRCS(answer.proto)\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3"; package e2e; message Answer { int32 value = 1; }\n')

    def workspace(self, directory, declaration, peer, extra=""):
        prefix = f"{directory}/" if directory else ""
        self.write(prefix + "ya.make", f"{declaration}()\n{extra}\nEND()\n")
        manifest = {"name": "@e2e/app", "version": "1.0.0", "engines": {"node": nodejs_version(self.root)}}
        lockfile = "lockfileVersion: '9.0'\nimporters:\n  .: {}\n"
        if peer:
            manifest["dependencies"] = {"@e2e/schema": f"workspace:{peer}"}
            lockfile = ("lockfileVersion: '9.0'\nimporters:\n  .:\n    dependencies:\n      '@e2e/schema':\n"
                        f"        specifier: workspace:{peer}\n        version: link:{peer}\n")
        self.write(prefix + "package.json", json.dumps(manifest))
        self.write(prefix + "pnpm-lock.yaml", lockfile)
        self.write(prefix + "src/value.ts", "export const value = 42;\n")

    def schema_results(self, graph):
        prefix = f"$(B)/{PROJECT}/schema/"
        results = set(graph["result"])
        return {output.removeprefix(prefix) for node in graph["graph"] if node["uid"] in results
                for output in node["outputs"] if output.startswith(prefix)}

    def assert_no_cow(self, graph):
        self.assertFalse(any("/schema/" in output and ".cow." in output
                             for node in graph["graph"] for output in node["outputs"]))

    def depends(self, extra=""):
        self.write("ya.make", f"EXECTEST()\nDEPENDS({PROJECT}/schema)\nRUN(echo answer)\nEND()\n{extra}")

    def test_depends_keeps_native_extension_with_start_target_disabled(self):
        conf = self.root / "build/internal/conf/project_specific/apphost.conf"
        if not conf.is_file() or "module CPP_COW_PROTO:" not in conf.read_text():
            self.skipTest("the build configuration has no CPP_COW_PROTO variant")
        self.schema("IF (MODULE_TAG == CPP_PROTO)\nONLY_TAGS(CPP_PROTO CPP_COW_PROTO TS_PROTO TS_PREPARE_DEPS)\nENDIF()",
                    "IF (MODULE_TAG == CPP_COW_PROTO)\nEXCLUDE_TAGS(CPP_COW_PROTO)\nCFLAGS(-DE2E_VARIANT=1)\nENDIF()")
        self.depends()
        graph = self.graph("-t", env=KEEP_BUILD_RESULTS)
        self.assertTrue({"libschema.a", "libschema.cow.a", "output.tar"} <= self.schema_results(graph))
        archive = self.node(graph, "schema/libschema.cow.a")
        wrapper = self.node(graph, "schema/answer.cow.pb.h")
        self.assertEqual(wrapper["kv"]["p"], "COW")
        self.assertEqual(wrapper["outputs"], [f"$(B)/{PROJECT}/schema/answer.cow.pb.{ext}" for ext in ("h", "cpp")])
        variant = self.node(graph, "schema/answer.cow.pb.cpp.o")
        self.assertIn(variant["uid"], archive["deps"])
        self.assertIn(wrapper["uid"], variant["deps"])
        self.assertIn(f"$(B)/{PROJECT}/schema/answer.pb.h", variant["inputs"])
        self.assertIn("-DE2E_VARIANT=1", variant["cmds"][0]["cmd_args"])
        self.assertNotIn(archive["uid"], self.node(graph, "schema/output.tar")["deps"])

        graph = self.graph("-t", "-DEXCLUDE_SUBMODULES=CPP_COW_PROTO", env=KEEP_BUILD_RESULTS)
        self.assertTrue({"libschema.a", "output.tar"} <= self.schema_results(graph))
        self.assert_no_cow(graph)

        graph = self.graph("-t", "-k", "-DDISABLE_APPHOST_COW_PROTO_GEN=yes", env=KEEP_BUILD_RESULTS)
        self.assertTrue({"libschema.a", "output.tar"} <= self.schema_results(graph))
        self.assert_no_cow(graph)

    def test_dependency_selects_configured_siblings_in_their_own_contexts(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        if not (self.root / config).is_file():
            self.skipTest("the build configuration has no internal module declarations")
        original = (self.root / config).read_text()
        self.write_tree(config, original + """
multimodule PROTO_LIBRARY {
    module ZZZ_E2E_NATIVE: _CPP_PROTO {
        .INCLUDE_TAG=no
        .PEERDIRSELF=CPP_PROTO
        MODULE_SUFFIX=.extra$_CPP_PROTO_MODULE_SUFFIX
        OBJ_SUF=.extra
        DISABLE(START_TARGET)
    }
}
""")
        self.write("schema/ya.make", """\
PROTO_LIBRARY(schema)
IF (MODULE_TAG == CPP_PROTO)
    ONLY_TAGS(CPP_PROTO TS_PROTO TS_PREPARE_DEPS)
    INCLUDE_TAGS(ZZZ_E2E_NATIVE)
ENDIF()
IF (MODULE_TAG == ZZZ_E2E_NATIVE)
    CFLAGS(-DE2E_EXTRA=1)
    SRCS(extra.cpp)
ELSE()
    SRCS(answer.proto)
ENDIF()
TS_PROTO_PACKAGE_NAME(@e2e/schema)
END()
""")
        self.write("schema/answer.proto", 'syntax = "proto3"; message Answer {}\n')
        self.write("schema/extra.cpp", "int extra() { return 42; }\n")
        for recurse in ("", "RECURSE(schema)\n"):
            with self.subTest(recurse=bool(recurse)):
                self.depends(recurse)
                graph = self.graph("-t", env=KEEP_BUILD_RESULTS)
                self.assertIn("libschema.extra.a", self.schema_results(graph))
                extra = self.node(graph, "schema/extra.cpp.extra.o")
                self.assertIn("-DE2E_EXTRA=1", extra["cmds"][0]["cmd_args"])
                self.assertIn(extra["uid"], self.node(graph, "schema/libschema.extra.a")["deps"])

    def test_only_tags_filters_dependency_results(self):
        self.schema("ONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)")
        self.depends()
        graph = self.graph("-t", env=KEEP_BUILD_RESULTS)
        self.assertIn("output.tar", self.schema_results(graph))
        self.assertFalse(any(output.endswith((".a", ".jar", ".protodesc", ".pyres"))
                             for output in self.schema_results(graph)))
        self.assert_no_cow(graph)

    def test_depends_rejects_empty_configured_multimodule(self):
        self.schema("ONLY_TAGS()")
        self.depends()
        result = self.make("-t", env=KEEP_BUILD_RESULTS)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("DEPENDS", plain_stderr(result))
        self.assertIn(f"{PROJECT}/schema", plain_stderr(result))

    def test_explicit_and_recursed_proto_results_exclude_disabled_start_targets(self):
        self.schema("ONLY_TAGS(CPP_PROTO CPP_COW_PROTO TS_PROTO TS_PREPARE_DEPS)")
        self.write("ya.make", "RECURSE(schema)\n")
        recursed = self.graph()
        self.write("ya.make", "SET(E2E_VALUE 42)\n")
        explicit = self.graph(f"{PROJECT}/schema")
        self.assertEqual(self.schema_results(recursed), {"libschema.a", "output.tar", "output.tar.uuid"})
        self.assertEqual(self.schema_results(explicit), self.schema_results(recursed))
        self.assert_no_cow(recursed)
        self.assert_no_cow(explicit)

    def test_ordinary_workspace_peer_keeps_typescript_only(self):
        self.schema()
        self.workspace("", "TS_PACKAGE", "./schema", "DISABLE_HERMETIC_NODE_MODULES()")
        graph = self.graph("-t", PEER_TESTS, "--add-modules-to-results", env=KEEP_BUILD_RESULTS)
        self.node(graph, "schema/output.tar")
        prefix = f"$(B)/{PROJECT}/schema/"
        self.assertFalse(any(output.startswith(prefix) and output.endswith((".a", ".jar", ".protodesc", ".pyres"))
                             for node in graph["graph"] for output in node["outputs"]))

    def test_legacy_peer_check_adds_all_configured_proto_results(self):
        self.require_legacy_ts_module("TS_TSC")
        self.schema()
        self.workspace("linted", "TS_TSC", "../schema", "TS_ESLINT_CONFIG(.eslintrc.json)\nTS_BUILD_OUTPUTS(dist)")
        self.write("linted/.eslintrc.json", "{}\n")
        self.write("linted/tsconfig.json", '{"compilerOptions":{"outDir":"dist"},"include":["src/**/*.ts"]}\n')
        self.workspace("", "TS_PACKAGE", None, f"PEERDIR({PROJECT}/linted)")

        graph = self.graph("-t", PEER_TESTS, "--test-size=medium", env=KEEP_BUILD_RESULTS)
        results = self.schema_results(graph)
        expected = {"output.tar", "libschema.a", "schema.jar", "schema.a", "libpyschema.global.a",
                    "libpy3schema.global.a", "schema.self.protodesc"}
        self.assertEqual(expected - results, set())
        self.assertFalse(any(f"/{PROJECT}/linted/test-results/eslint/" in output
                             for node in graph["graph"] for output in node["outputs"]))
