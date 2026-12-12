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

    def test_descriptor_peers_are_dependencies_of_the_module(self):
        # ymake makes the node of every input a dependency, the descriptors of the DESC_PROTO
        # peers in the PEERS of _TS_PROTO_IMPL (build/conf/ts/ts_proto.conf) among them.
        self.write("cloud/ya.make", "PROTO_LIBRARY()\nEXCLUDE_TAGS(GO_PROTO JAVA_PROTO PY_PROTO PY3_PROTO)\nSRCS(cloud.proto)\nEND()\n")
        self.write("cloud/cloud.proto", 'syntax = "proto3"; package e2e; message Cloud { int32 value = 1; }\n')
        self.write("base/ya.make", "PROTO_LIBRARY()\nINCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)\n"
                   f"EXCLUDE_TAGS(GO_PROTO JAVA_PROTO PY_PROTO PY3_PROTO)\nPEERDIR({PROJECT}/cloud)\nSRCS(base.proto)\nEND()\n")
        self.write("base/base.proto", 'syntax = "proto3"; package e2e; message Base { int32 value = 1; }\n')
        self.schema("INCLUDE_TAGS(TS_PROTO TS_PREPARE_DEPS)\nEXCLUDE_TAGS(GO_PROTO JAVA_PROTO PY_PROTO PY3_PROTO)",
                    f"PEERDIR({PROJECT}/base)")
        self.write("ya.make", "RECURSE(schema)\n")
        graph = self.graph()
        outputs = {node["uid"]: node["outputs"][0] for node in graph["graph"]}
        node = self.node(graph, "schema/output.tar")
        descriptors = [path for path in node["inputs"] if path.endswith(".self.protodesc")]
        self.assertIn(f"$(B)/{PROJECT}/cloud/{PROJECT}-cloud.self.protodesc", descriptors)
        self.assertEqual(sorted(outputs[uid] for uid in node["deps"] if outputs[uid] in descriptors), sorted(descriptors))

    def test_raw_proto_peer_brings_the_descriptor_peers_of_its_own(self):
        # TS_PROTO resolves a raw proto peer to its DESC_PROTO variant (PEERDIR_TAGS of
        # _TS_PROTO_IMPL, build/conf/ts/ts_proto.conf), which peers the builtin descriptors
        # (_DESC_PROTO with NEED_GOOGLE_PROTO_PEERDIRS, build/conf/proto.conf): all of them
        # are PEERS of the module.
        self.write("base/ya.make", "PROTO_LIBRARY()\nEXCLUDE_TAGS(GO_PROTO JAVA_PROTO PY_PROTO PY3_PROTO)\nSRCS(base.proto)\nEND()\n")
        self.write("base/base.proto", 'syntax = "proto3"; package e2e; message Base { int32 value = 1; }\n')
        self.schema("ONLY_TAGS(TS_PROTO TS_PREPARE_DEPS)", f"PEERDIR({PROJECT}/base)")
        self.write("ya.make", "RECURSE(schema)\n")
        inputs = self.node(self.graph(), "schema/output.tar")["inputs"]
        self.assertIn(f"$(B)/{PROJECT}/base/{PROJECT}-base.self.protodesc", inputs)
        for name in ("protos_from_protoc", "protos_from_protobuf"):
            with self.subTest(peer=name):
                self.assertIn(f"$(B)/contrib/libs/protobuf/builtin_proto/{name}/protobuf-builtin_proto-{name}.self.protodesc", inputs)
