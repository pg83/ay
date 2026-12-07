from tst.make import upstream_rust
from tst.make.lib import MakeTest


class RustTest(MakeTest):
    project_name = upstream_rust.PROJECT
    templates = ("config.h.in", "MANIFEST.in")

    def setUp(self):
        super().setUp()
        upstream_rust.install(self)

    def consumer(self, directory):
        self.write("ya.make", f"PROGRAM()\nSRCS(main.cpp)\nPEERDIR({self.project_name}/{directory})\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")

    def crate(self, directory, name, macros="", module="CRATE"):
        self.write(f"{directory}/ya.make", f"{module}({name})\n{macros}\nEND()\n")
        self.write(f"{directory}/src/lib.rs", "pub fn answer() -> u32 { 42 }\n")

    def crate_with_text_inputs(self):
        self.crate("leaf", "leaf", "CRATE_INPUTS(config.h.in MANIFEST.in data.txt)")
        self.write("leaf/config.h.in", '#include "private.h"\n#define ANSWER @ANSWER@\n')
        self.write("leaf/private.h", "#define PRIVATE 1\n")
        self.write("leaf/MANIFEST.in", "include *.toml\n")
        self.write("leaf/data.txt", "42\n")

    def assert_leaf_inputs(self, node, *files):
        prefix = f"$(S)/{self.project_name}/leaf/"
        inputs = {path.removeprefix(prefix) for path in node["inputs"] if path.startswith(prefix)}
        self.assertEqual(inputs, set(files), node["outputs"][0])

    def args(self, node):
        return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
                for command in node["cmds"] for arg in command["cmd_args"]]

    def section(self, node, option):
        args = self.args(node)
        start = args.index(option) + 1
        end = next((i for i in range(start, len(args)) if args[i].startswith("--")), len(args))
        return args[start:end]

    def test_root_modules(self):
        for module, output, kind in (("CRATE", "libanswer.a", "rlib"),
                                     ("RUST_RUNTIME", "libanswer.a", "runtime"),
                                     ("RUST_BUILD_SCRIPT", "answer", "bin"),
                                     ("CRATE_PROC_MACRO", "libanswer.so", "proc-macro")):
            with self.subTest(module=module):
                self.crate(".", "answer", module=module)
                graph = self.graph()
                node = self.node(graph, output)
                self.assertIn(node["uid"], graph["result"])
                self.assertEqual(self.section(node, "--kind"), [kind])
                self.assertEqual(self.section(node, "--version"), ["0.0.0"])
                self.assertEqual(self.section(node, "--edition"), ["2021"])
                self.assertEqual(self.section(node, "--opt-level"), ["0"])
                self.assertEqual(self.section(node, "--debuginfo"), ["2"])

    def test_crate_macros(self):
        self.consumer("pkg")
        self.crate("pkg", "answer", """
CRATE_ROOT(source.rs)
CRATE_VERSION(1.2.3)
CRATE_EDITION(2024)
CRATE_MANIFEST(Cargo.toml)
CRATE_MANIFEST_DIR(..)
CRATE_SOURCES(extra.rs)
SRCS(alias.rs)
CRATE_INPUTS(data.txt)
CRATE_FEATURES(first)
CRATE_FEATURES(second)
CRATE_FLAGS(-Copt-level=1 --cfg=e2e)
CRATE_ENV(FIRST=1)
CRATE_ENV(SECOND=2)
""")
        for file in ("source.rs", "extra.rs", "alias.rs"):
            self.write(f"pkg/{file}", "pub fn answer() -> u32 { 42 }\n")
        self.write("pkg/data.txt", "42\n")
        self.write("pkg/Cargo.toml", '[package]\nname = "answer"\nversion = "1.2.3"\n')
        graph = self.graph("-r")
        node = self.node(graph, "pkg/libanswer.a")
        self.assertEqual(set(node["outputs"]), {
            f"$(B)/{self.project_name}/pkg/libanswer{suffix}" for suffix in (".a", ".rlib", ".build.tar")})
        for file in ("source.rs", "extra.rs", "alias.rs", "data.txt", "Cargo.toml"):
            self.assertIn(f"$(S)/{self.project_name}/pkg/{file}", node["inputs"])
        for option, value in (("--version", "1.2.3"), ("--edition", "2024"),
                              ("--manifest-dir", f"$(S)/{self.project_name}/pkg/.."),
                              ("--opt-level", "3"), ("--debuginfo", "0"),
                              ("--kind", "rlib"), ("--mode", "target")):
            self.assertEqual(self.section(node, option), [value])
        self.assertEqual(self.section(node, "--features"), ["first", "second"])
        self.assertEqual(self.section(node, "--env"), ["FIRST=1", "SECOND=2"])
        self.assertIn("--flag=-Copt-level=1", self.args(node))
        self.assertIn("--flag=--cfg=e2e", self.args(node))
        self.assertFalse(any("-host.a" in output for n in graph["graph"] for output in n["outputs"]))

    def host_fixture(self):
        self.consumer("api")
        self.crate("common", "common")
        self.crate("macros", "derive_answer", f"PEERDIR({self.project_name}/common)", "CRATE_PROC_MACRO")
        self.crate("script", "build_answer", f"CRATE_BUILD_DEPS({self.project_name}/common)", "RUST_BUILD_SCRIPT")
        self.crate("tool", "helper", module="RUST_BUILD_SCRIPT")
        self.crate("api", "answer", f"""
PEERDIR({self.project_name}/common)
CRATE_DEPENDENCY_ALIAS(renamed {self.project_name}/common)
CRATE_BUILD_SCRIPT({self.project_name}/script)
CRATE_PROC_MACROS({self.project_name}/macros)
CRATE_BUILD_TOOL(HELPER {self.project_name}/tool)
""")

    def test_host_tools_and_target_peers(self):
        self.host_fixture()
        graph = self.graph()
        api = self.node(graph, "api/libanswer.a")
        common = self.node(graph, "common/libcommon.a")
        host = self.node(graph, "common/libcommon-host.a")
        script = self.node(graph, "script/build_answer")
        macro = self.node(graph, "macros/libderive_answer.so")
        tool = self.node(graph, "tool/helper")
        self.assertEqual(self.section(api, "--direct"), [common["outputs"][0]])
        self.assertEqual(self.section(api, "--aliases"), [f"renamed={self.project_name}/common"])
        self.assertEqual(self.section(api, "--proc-macros"), [macro["outputs"][0]])
        self.assertEqual(self.section(api, "--build-script-program"), [script["outputs"][0]])
        self.assertIn(f"HELPER={tool['outputs'][0]}", self.section(api, "--env"))
        for node in (script, macro):
            self.assertEqual(self.section(node, "--direct"), [host["outputs"][0]])
        for node in (script, macro, tool, host):
            self.assertEqual(self.section(node, "--mode"), ["host"])
        for node in (script, macro, tool, common):
            self.assertIn(node["uid"], api["deps"])
        runtime = [n for n in graph["graph"] if "--kind" in self.args(n) and self.section(n, "--kind") == ["runtime"]]
        self.assertEqual(len(runtime), 1)
        self.assertEqual(len(runtime[0]["outputs"]), 1)

    def test_cross_target_and_musl_host(self):
        self.host_fixture()
        graph = self.graph("--target-platform", "default-linux-aarch64", "--musl",
                           "--host-platform", "default-linux-x86_64", "--host-platform-flag=MUSL=yes")
        for output in ("api/libanswer.a", "common/libcommon.a"):
            self.assertEqual(self.section(self.node(graph, output), "--target"), ["aarch64-unknown-linux-musl"])
        for output in ("common/libcommon-host.a", "script/build_answer", "macros/libderive_answer.so", "tool/helper"):
            self.assertEqual(self.section(self.node(graph, output), "--target"), ["x86_64-unknown-linux-gnu"])

    def test_direct_template_inputs(self):
        self.consumer("top")
        self.crate_with_text_inputs()
        self.crate("middle", "middle", f"PEERDIR({self.project_name}/leaf)")
        self.crate("top", "top", f"PEERDIR({self.project_name}/middle)")
        graph = self.graph()
        leaf = self.node(graph, "leaf/libleaf.a")
        middle = self.node(graph, "middle/libmiddle.a")
        top = self.node(graph, "top/libtop.a")
        self.assert_leaf_inputs(leaf, "src/lib.rs", "data.txt", *self.templates)
        self.assert_leaf_inputs(middle, *self.templates)
        self.assert_leaf_inputs(top)
        self.assertIn(leaf["uid"], top["deps"])

    def test_native_link_inputs_from_rust_peers(self):
        self.crate_with_text_inputs()
        self.write("ya.make", "RECURSE(direct indirect rust_indirect)\n")
        self.write("bridge/ya.make", f"LIBRARY(bridge)\nSRCS(bridge.cpp)\nPEERDIR({self.project_name}/leaf)\nEND()\n")
        self.write("bridge/bridge.cpp", "int answer() { return 42; }\n")
        for directory, peer in (("direct", "leaf"), ("indirect", "bridge")):
            self.write(f"{directory}/ya.make",
                       f"PROGRAM({directory})\nSRCS(main.cpp)\nPEERDIR({self.project_name}/{peer})\nEND()\n")
            self.write(f"{directory}/main.cpp", "int main() { return 0; }\n")
        self.crate("rust_indirect", "indirect", f"PEERDIR({self.project_name}/bridge)")
        graph = self.graph()
        leaf = self.node(graph, "leaf/libleaf.a")
        self.assert_leaf_inputs(self.node(graph, "bridge/libbridge.a"))
        for output, files in (("direct/direct", self.templates), ("indirect/indirect", ()),
                              ("rust_indirect/libindirect.a", ())):
            with self.subTest(output=output):
                node = self.node(graph, output)
                self.assertIn(leaf["uid"], node["deps"])
                self.assert_leaf_inputs(node, *files)

    def rust_peers_with_assets(self, copies):
        project = self.project_name
        self.crate("middle", "middle", f"PEERDIR({project}/leaf)")
        self.crate("leaf", "leaf", f"PEERDIR({project}/assets)")
        self.write("assets/ya.make", f"GEN_LIBRARY(assets)\n{copies}\nEND()\n")
        self.write("assets/seed.in", "42\n")

    def test_native_link_keeps_transitive_asset_producers(self):
        self.consumer("middle")
        self.rust_peers_with_assets("COPY_FILE(seed.in generated.in)")

        graph = self.graph()
        producer = self.node(graph, "assets/generated.in")
        assets = self.node(graph, "assets/assets.pkg.fake")
        leaf = self.node(graph, "leaf/libleaf.a")
        middle = self.node(graph, "middle/libmiddle.a")
        link = self.node(graph, self.project_name.rsplit("/", 1)[-1])
        seed = f"$(S)/{self.project_name}/assets/seed.in"

        for node, expected in ((link, False), (middle, False), (leaf, True), (assets, True), (producer, True)):
            with self.subTest(output=node["outputs"][0]):
                self.assertEqual(seed in node["inputs"], expected, seed)
        for node in (assets, leaf, middle, link):
            self.assertIn(producer["uid"], node["deps"], node["outputs"][0])
            self.assertIn(producer["outputs"][0], node["inputs"], node["outputs"][0])
        for peer in (assets, leaf, middle):
            self.assertIn(peer["uid"], link["deps"])
            self.assertIn(peer["outputs"][0], link["inputs"])

    def test_native_link_keeps_direct_asset_and_explicit_linker_inputs(self):
        project = self.project_name
        self.rust_peers_with_assets("""COPY_FILE(seed.in step.in)
COPY_FILE(${BINDIR}/step.in generated.in)
COPY_FILE(ordinary.txt ordinary.in)
COPY_FILE(script.in link.ld)""")
        self.write("assets/ordinary.txt", "42\n")
        self.write("assets/script.in", "SECTIONS {}\n")
        self.write("sibling/ya.make", "GEN_LIBRARY(sibling)\nCOPY_FILE(seed.in generated.in)\nEND()\n")
        self.write("sibling/seed.in", "42\n")
        self.write("ya.make", f"""PROGRAM(consumer)
SRCS(main.cpp)
PEERDIR({project}/middle {project}/sibling)
LINKER_SCRIPT(${{ARCADIA_BUILD_ROOT}}/{project}/assets/link.ld)
END()
""")
        self.write("main.cpp", "int main() { return 0; }\n")

        graph = self.graph()
        link = self.node(graph, "consumer")
        for output in ("sibling/generated.in", "assets/link.ld", "assets/generated.in", "assets/step.in", "assets/ordinary.in"):
            producer = self.node(graph, output)
            self.assertIn(producer["uid"], link["deps"], output)
            self.assertIn(producer["outputs"][0], link["inputs"], output)
        prefix = f"$(S)/{project}/"
        inputs = {path.removeprefix(prefix) for path in link["inputs"] if path.startswith(prefix)}
        self.assertEqual(inputs, {"assets/script.in", "sibling/seed.in"})

    def test_explicit_copies_of_a_generated_library_keep_template_inputs(self):
        project = self.project_name
        assets = f"${{ARCADIA_BUILD_ROOT}}/{project}/assets/assets.pkg.fake"
        self.write("ya.make", f"""GEN_LIBRARY(consumer)
PEERDIR({project}/assets)
COPY_FILE({assets} copied.in)
COPY_FILE_WITH_CONTEXT({assets} contextual.in)
END()
""")
        self.write("assets/ya.make", "GEN_LIBRARY(assets)\nCOPY_FILE(seed.in generated.in)\nEND()\n")
        self.write("assets/seed.in", "42\n")

        graph = self.graph()
        seed = f"$(S)/{project}/assets/seed.in"
        producer = self.node(graph, "assets/generated.in")
        consumer = self.node(graph, "consumer.pkg.fake")
        self.assertIn(producer["uid"], consumer["deps"])
        self.assertNotIn(seed, consumer["inputs"])
        for output in ("copied.in", "contextual.in"):
            with self.subTest(output=output):
                copy = self.node(graph, output)
                self.assertIn(seed, copy["inputs"])
                self.assertIn(producer["uid"], copy["deps"])
                self.assertIn(producer["outputs"][0], copy["inputs"])

    def test_python_peers_do_not_export_rust_template_inputs(self):
        self.crate_with_text_inputs()
        self.write("binding/ya.make", f"PY3_LIBRARY()\nPY_REGISTER(test_binding)\nPEERDIR({self.project_name}/leaf)\nEND()\n")
        self.write("facade/ya.make", f"PY3_LIBRARY()\nPY_SRCS(facade.py)\nPEERDIR({self.project_name}/binding)\nEND()\n")
        self.write("facade/facade.py", "VALUE = 42\n")
        self.write("ya.make", f"PY3_PROGRAM(consumer)\nPY_SRCS(MAIN main.py)\nPEERDIR({self.project_name}/facade)\nEND()\n")
        self.write("main.py", "print(42)\n")
        graph = self.graph()
        leaf = self.node(graph, "leaf/libleaf.a")
        link = self.node(graph, "consumer")
        self.assertIn(leaf["uid"], link["deps"])
        self.assert_leaf_inputs(link)

    def test_metadata_merge_preserves_rust_template_input_selection(self):
        project = self.project_name
        self.crate_with_text_inputs()
        self.write("binding/ya.make", f"PY3_LIBRARY()\nPY_REGISTER(test_binding)\nPEERDIR({project}/leaf)\nEND()\n")
        self.write("ya.make", f"""PY3_PROGRAM(consumer)
PY_SRCS(MAIN main.py)
PEERDIR({project}/binding)
USE_SDC_META()
END()
""")
        self.write("main.py", "print(42)\n")

        graph = self.graph("--target-platform=default-linux-x86_64")
        leaf = self.node(graph, "leaf/libleaf.a")
        link = self.node(graph, "consumer")
        self.assertIn(f"$(B)/{project}/consumer.sdcmeta", link["outputs"])
        self.assertIn(leaf["uid"], link["deps"])
        self.assert_leaf_inputs(leaf, "src/lib.rs", "data.txt", *self.templates)
        self.assert_leaf_inputs(link)

    def test_generator_inputs_from_rust_archive(self):
        self.crate_with_text_inputs()
        archive = f"${{ARCADIA_BUILD_ROOT}}/{self.project_name}/leaf/libleaf.a"
        self.write("ya.make", f"""PROGRAM(consumer)
RUN_PYTHON3(generate.py {archive} generated.cpp IN {archive} OUT generated.cpp)
PEERDIR({self.project_name}/leaf)
END()
""")
        self.write("generate.py", """from pathlib import Path
import sys

with open(sys.argv[1], 'rb') as archive:
    assert archive.read(8) == b'!<arch>\\n'
Path(sys.argv[2]).write_text('int main() { return 0; }\\n')
""")
        graph = self.graph()
        leaf = self.node(graph, "leaf/libleaf.a")
        generated = self.node(graph, "generated.cpp")
        compiled = self.node(graph, "generated.cpp.o")
        self.assertIn(leaf["uid"], generated["deps"])
        self.assertIn(generated["uid"], compiled["deps"])
        self.assert_leaf_inputs(compiled)
        self.assert_leaf_inputs(generated, *self.templates)

    def test_generated_text_inputs_across_build_from_edges(self):
        project = self.project_name
        archive = f"${{ARCADIA_BUILD_ROOT}}/{project}/leaf/libleaf.a"
        middle_archive = f"${{ARCADIA_BUILD_ROOT}}/{project}/middle/libmiddle.a"
        self.write("ya.make", f"""PROGRAM(consumer)
RUN_PYTHON3(generate.py {archive} ${{BINDIR}}/generated.cpp main IN {archive} OUT generated.cpp)
RUN_PYTHON3(generate.py {middle_archive} ${{BINDIR}}/indirect.cpp helper IN {middle_archive} OUT indirect.cpp)
PEERDIR({project}/top {project}/leaf)
END()
""")
        self.write("generate.py", """from pathlib import Path
import sys

with open(sys.argv[1], 'rb') as archive:
    assert archive.read(8) == b'!<arch>\\n'
Path(sys.argv[2]).write_text(f'int {sys.argv[3]}() {{ return 0; }}\\n')
""")
        self.crate("top", "top", f"PEERDIR({project}/middle)")
        self.crate("middle", "middle", f"PEERDIR({project}/leaf)")
        self.crate("leaf", "leaf", """CRATE_INPUTS(generated.in config.h.in payload.txt)
COPY_FILE(seed.in step.in)
COPY_FILE(${BINDIR}/step.in generated.in)
COPY_FILE(seed.txt payload.txt)""")
        self.write("leaf/seed.in", '#include "private.h"\n')
        self.write("leaf/config.h.in", '#include "private.h"\n')
        self.write("leaf/private.h", "#pragma once\n")
        self.write("leaf/seed.txt", "42\n")

        graph = self.graph()
        leaf = self.node(graph, "leaf/libleaf.a")
        middle = self.node(graph, "middle/libmiddle.a")
        top = self.node(graph, "top/libtop.a")
        generator = self.node(graph, "generated.cpp")
        indirect = self.node(graph, "indirect.cpp")
        template = self.node(graph, "leaf/generated.in")
        step = self.node(graph, "leaf/step.in")
        payload = self.node(graph, "leaf/payload.txt")
        self.assertIn(step["uid"], template["deps"])
        self.assertIn(payload["uid"], leaf["deps"])
        self.assertIn(payload["outputs"][0], leaf["inputs"])
        self.assertIn(leaf["uid"], generator["deps"])
        self.assertIn(leaf["outputs"][0], generator["inputs"])
        for crate in (middle, leaf):
            self.assertIn(crate["uid"], indirect["deps"])
            self.assertIn(crate["outputs"][0], indirect["inputs"])

        for node, sources in ((leaf, ("src/lib.rs", "config.h.in", "seed.in")),
                              (middle, ("config.h.in", "seed.in")), (top, ()),
                              (generator, ("config.h.in", "seed.in")), (indirect, ())):
            self.assert_leaf_inputs(node, *sources)
            for producer in (template, step):
                self.assertIn(producer["uid"], node["deps"], node["outputs"][0])
                self.assertIn(producer["outputs"][0], node["inputs"], node["outputs"][0])
            if node is not leaf:
                self.assertNotIn(payload["uid"], node["deps"], node["outputs"][0])
                self.assertNotIn(payload["outputs"][0], node["inputs"], node["outputs"][0])

    def test_generated_text_input_from_peer_producer(self):
        project = self.project_name
        self.consumer("middle")
        self.crate("middle", "middle", f"PEERDIR({project}/leaf)")
        self.crate("leaf", "leaf", f"""PEERDIR({project}/assets)
CRATE_INPUTS(${{ARCADIA_BUILD_ROOT}}/{project}/assets/generated.in ordinary.txt)""")
        self.write("leaf/ordinary.txt", "42\n")
        self.write("assets/ya.make", """GEN_LIBRARY(assets)
RUN_PYTHON3(render.py ${CURDIR}/seed.in ${BINDIR}/generated.in IN seed.in OUT generated.in)
END()
""")
        self.write("assets/render.py", """from pathlib import Path
import sys

Path(sys.argv[2]).write_bytes(Path(sys.argv[1]).read_bytes())
""")
        self.write("assets/seed.in", '#include "private.h"\n')
        self.write("assets/private.h", "#pragma once\n")

        graph = self.graph()
        producer = self.node(graph, "assets/generated.in")
        leaf = self.node(graph, "leaf/libleaf.a")
        middle = self.node(graph, "middle/libmiddle.a")
        self.assert_leaf_inputs(leaf, "ordinary.txt", "src/lib.rs")
        self.assert_leaf_inputs(middle)
        prefix = f"$(S)/{project}/assets/"
        for node in (leaf, middle):
            self.assertIn(producer["uid"], node["deps"], node["outputs"][0])
            self.assertIn(producer["outputs"][0], node["inputs"], node["outputs"][0])
            self.assertEqual({p for p in node["inputs"] if p.startswith(prefix)}, {prefix + "seed.in"})

    def test_build_script_tool_keeps_its_archive_dependencies(self):
        project = self.project_name
        self.consumer("api")
        self.crate("api", "api", f"CRATE_PROC_MACROS({project}/macros)")
        self.crate("macros", "macro", f"CRATE_BUILD_SCRIPT({project}/script)", "CRATE_PROC_MACRO")
        self.crate("script", "build_answer", f"CRATE_BUILD_DEPS({project}/leaf)", "RUST_BUILD_SCRIPT")
        self.crate("leaf", "leaf", "CRATE_INPUTS(generated.in)\nCOPY_FILE(seed.in generated.in)")
        self.write("leaf/seed.in", "42\n")

        graph = self.graph()
        macro = self.node(graph, "macros/libmacro.so")
        script = self.node(graph, "script/build_answer")
        leaf = self.node(graph, "leaf/libleaf-host.a")
        template = self.node(graph, "leaf/generated.in")
        self.assertIn(script["uid"], macro["deps"])
        for node in (leaf, template):
            self.assertIn(node["uid"], script["deps"])
            self.assertNotIn(node["uid"], macro["deps"])
            self.assertNotIn(node["outputs"][0], macro["inputs"])

    def test_rejects_text_input_without_a_producer(self):
        project = self.project_name
        self.write("assets/ya.make", "GEN_LIBRARY(assets)\nEND()\n")
        for operand, file in (("${BINDIR}/missing.in", "missing.in"),
                              (f"${{ARCADIA_BUILD_ROOT}}/{project}/assets/missing.txt", "assets/missing.txt")):
            with self.subTest(input=file):
                self.crate(".", "answer", f"PEERDIR({project}/assets)\nCRATE_INPUTS({operand})")
                result = self.make()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(f"cannot find source file: $B/{project}/{file}", result.stderr)

    def test_memory_sanitizer_runtime_peer(self):
        self.host_fixture()
        graph = self.graph("-DSANITIZER_TYPE=memory")
        api = self.node(graph, "api/libanswer.a")
        host = self.node(graph, "common/libcommon-host.a")
        self.assertIn("--sanitizer=memory", self.args(api))
        self.assertTrue(any("/contrib/restricted/rust_msan/" in path for path in self.section(api, "--native")))
        self.assertFalse(any("/contrib/restricted/rust_msan/" in path for path in host["inputs"]))

    def test_native_link_and_shared_runtime(self):
        self.write("ya.make", f"PROGRAM(answer)\nSRCS(main.cpp)\nPEERDIR({self.project_name}/first {self.project_name}/second)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.write("native/ya.make", "LIBRARY(native)\nSRCS(native.cpp)\nEND()\n")
        self.write("native/native.cpp", "int answer() { return 42; }\n")
        self.crate("first", "first", f"PEERDIR({self.project_name}/native)")
        self.crate("second", "second")
        graph = self.graph()
        link = self.node(graph, "answer")
        args = self.args(link)
        for output in ("first/libfirst.a", "second/libsecond.a", "native/libnative.a"):
            self.assertIn(f"{self.project_name}/{output}", args)
        self.assertEqual(args.count("build/rust/staticlib/libarcadia_rust_runtime.a"), 1)
        self.assertFalse(any(arg.endswith((".rlib", ".build.tar")) for arg in args))
        native = self.node(graph, "native/libnative.a")
        self.assertIn(native["outputs"][0], self.section(self.node(graph, "first/libfirst.a"), "--native"))


if __name__ == "__main__":
    import unittest
    unittest.main()
