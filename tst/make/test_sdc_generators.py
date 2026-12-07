import re

from tst.make.lib import MakeTest, PROJECT


DIAG_UPDATER = "sdg/sdc/ros/monitorings/diag_updater"
DESCRIPTIONS = f"{DIAG_UPDATER}/etc/Descriptions"
DIAG_PLUGIN = "build/internal/plugins/sdc_diagnostics.py"
FIXTURE = "AyE2e"
MANIFEST = "name: null\nmeta: {}\n"
DIAGNOSTIC = """\
description:
    ru: Проверка готовности датчика
    en: Sensor readiness check
messages:
    Ready:
        level: OK
        text:
            en: Sensor is ready
messenger_chat: 'SDC e2e fixture|e2e-fixture'
"""


def args(node):
    return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for command in node["cmds"] for arg in command["cmd_args"]]


class SdcDiagnosticsFixture(MakeTest):
    def supports_v3(self):
        plugin = (self.root / DIAG_PLUGIN).read_text(encoding="utf-8")
        return re.search(r"(?m)^def SDC_DIAGS_SPLIT_GENERATOR_V3\(", plugin) is not None

    def write_diagnostics(self, *diagnostics):
        self.write_tree(f"{DESCRIPTIONS}/{FIXTURE}/_manifest_.yaml", MANIFEST)
        for name in diagnostics:
            self.write_tree(f"{DESCRIPTIONS}/{name}.yaml", DIAGNOSTIC)

    def write_v4_module(self, tag, diagnostics, peer=None):
        paths = "\n".join(f"    ${{ARCADIA_ROOT}}/{DESCRIPTIONS}/{name}.yaml" for name in diagnostics)
        peerdir = f"PEERDIR({peer})\n" if peer else ""
        self.write("ya.make", (
            f"SDC_DIAGS_LIBRARY()\nONLY_TAGS({tag})\n{peerdir}"
            f"SDC_DIAGS_SPLIT_GENERATOR_V4(\n{paths}\n)\nEND()\n"
        ))

    def producer(self, graph, output):
        matches = [node for node in graph["graph"] if output in node["outputs"]]
        self.assertEqual(len(matches), 1, f"expected one producer of {output}")
        return matches[0]

    def assert_v4_generation(self, graph, tag, diagnostics, manifests):
        inputs = [f"$(S)/{DESCRIPTIONS}/{name}.yaml" for name in diagnostics]
        inputs.extend(f"$(S)/{DESCRIPTIONS}/{manifest}/_manifest_.yaml" for manifest in manifests)
        if tag == "CPP_DIAG":
            tool = "diags_split_gen"
            out_dir = f"$(B)/{DIAG_UPDATER}/generated"
            outputs = [f"{out_dir}/{name}.{ext}" for name in diagnostics for ext in ("h", "cpp")]
            options = []
        else:
            tool = "diags_go_gen"
            out_dir = f"$(B)/{self.project_name}"
            outputs = [f"{out_dir}/{name.rsplit('/', 1)[-1]}.go" for name in diagnostics]
            options = ["--package", self.project.name]
        executable = f"$(B)/{DIAG_UPDATER}/gen_utils/{tool}/{tool}"
        node = self.producer(graph, outputs[0])
        self.assertCountEqual(node["outputs"], outputs)
        self.assertCountEqual(node["inputs"], [executable, *inputs])
        self.assertEqual(args(node), [executable, "--description_files", *inputs, "--out_dir", out_dir, *options])


class SdcDiagnosticGroupsTest(SdcDiagnosticsFixture):
    project_name = f"{DIAG_UPDATER}/{PROJECT}"

    def test_diagnostics_files_groups_and_nested_groups(self):
        group = FIXTURE
        nested = f"{group}/Sensor"
        diagnostics = (f"{nested}/Heartbeat", f"{group}/Ready")
        self.write_tree(f"{DESCRIPTIONS}/{nested}/_manifest_.yaml", "name: ${sensor_id}\nmeta: {}\n")
        self.write_diagnostics(*diagnostics)

        if self.supports_v3():
            self.assert_v3_generation(group, nested, diagnostics)
        else:
            self.write_v4_module("CPP_DIAG", diagnostics)
            self.assert_v4_generation(self.graph(), "CPP_DIAG", diagnostics, (nested, group))

    def assert_v3_generation(self, group, nested, diagnostics):
        generated = f"{DIAG_UPDATER}/gen_diags"
        commands = [
            "LIBRARY()",
            f"ADDINCL({DIAG_UPDATER}/include sdg/sdc ${{ARCADIA_BUILD_ROOT}}/{generated})",
            "PEERDIR(contrib/restricted/boost/hana sdg/sdc/ros/misc/protocol/msg/diagnostic)",
            "SRCS(consumer.cpp)",
        ]
        for path in (group, nested, *(f"{name}.yaml" for name in diagnostics)):
            commands.append(f"SDC_DIAGS_SPLIT_GENERATOR_V3(${{ARCADIA_ROOT}}/{DESCRIPTIONS}/{path})")
        self.write("ya.make", "\n".join((*commands, "END()", "")))
        self.write("consumer.cpp", "".join(f"#include <diagnostics/v3/{name}.h>\n" for name in diagnostics))

        graph = self.graph()
        consumer = self.node(graph, "consumer.cpp.o")
        tool = f"$(B)/{DIAG_UPDATER}/utils/diags_split_generator/diags_split_generator"
        cases = (
            (group, "--group-manifest", "/_manifest_.yaml", "/_group.h", None),
            (nested, "--group-manifest", "/_manifest_.yaml", "/_group.h", group),
            (diagnostics[0], "--diag-file", ".yaml", ".h", nested),
            (diagnostics[1], "--diag-file", ".yaml", ".h", group),
        )
        for name, kind, source_suffix, header_suffix, parent in cases:
            with self.subTest(diagnostic=name):
                input_path = f"$(S)/{DESCRIPTIONS}/{name}{source_suffix}"
                output = f"$(B)/{generated}/diagnostics/v3/{name}{header_suffix}"
                node = self.producer(graph, output)
                namespace = "yandex::sdc::diagnostics::v3::" + name.replace("/", "::")
                parent_option = ["--group-include-file", f"diagnostics/v3/{parent}/_group.h"] if parent else []
                command = [kind, input_path, "--cpp", output, "--cpp-namespace", namespace]
                if kind == "--group-manifest":
                    command.extend(parent_option)
                else:
                    command = parent_option + command
                self.assertEqual(args(node), [tool, *command])
                self.assertIn(input_path, node["inputs"])
                self.assertIn(output, consumer["inputs"])
                self.assertIn(node["uid"], consumer["deps"])


class SdcGeneratorsTest(SdcDiagnosticsFixture):
    def test_diagnostic_inputs_must_be_inside_the_descriptions_tree(self):
        self.write("local.yaml", DIAGNOSTIC)
        (self.project / "local").mkdir()
        versions = {"V4": ("local.yaml", DESCRIPTIONS)}
        if self.supports_v3():
            versions["V3"] = ("local.yaml", "local", DESCRIPTIONS)
        for version, paths in versions.items():
            for path in paths:
                with self.subTest(version=version, path=path):
                    self.write("ya.make", f"LIBRARY()\nSDC_DIAGS_SPLIT_GENERATOR_{version}({path})\nEND()\n")
                    result = self.make()
                    self.assertNotEqual(result.returncode, 0)
                    self.assertRegex(result.stderr, r"path must be inside DESCRIPTIONS_ROOT|Invalid call: report_configure_error")

    def test_diagnostics_v4(self):
        diagnostics = (f"{FIXTURE}/Ready",)
        self.write_diagnostics(*diagnostics)
        for tag in ("CPP_DIAG", "GO_DIAG"):
            with self.subTest(tag=tag):
                self.write_v4_module(tag, diagnostics)
                self.assert_v4_generation(self.graph(), tag, diagnostics, (FIXTURE,))

    def test_diagnostics_restricted_peer(self):
        diagnostics = (f"{FIXTURE}/Ready",)
        self.write_diagnostics(*diagnostics)
        self.write_v4_module("CPP_DIAG", diagnostics)
        self.assert_v4_generation(self.graph(), "CPP_DIAG", diagnostics, (FIXTURE,))

        peer = "contrib/restricted/boost/hana"
        self.write_v4_module("CPP_DIAG", diagnostics, peer=peer)
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertRegex(result.stderr, rf"{re.escape(peer)}[^\n]*prohibited by peerdir policy")

    def test_tasklet_registration(self):
        for macro, args in (("TASKLET_REG", "answer cpp e2e::Answer"), ("TASKLET_REG_EXT", "answer cpp e2e::Answer e2e::Wrapper")):
            with self.subTest(macro=macro):
                self.write("ya.make", f"LIBRARY()\n{macro}({args} {PROJECT}/answer.h)\nEND()\n")
                self.write("answer.h", "#pragma once\nnamespace e2e { class Answer {}; class Wrapper {}; }\n")
                self.node(self.graph(), "answer.task.cpp")

    def test_header_only_archive_reaches_generated_pch_and_its_tool(self):
        header = f"'${{ARCADIA_BUILD_ROOT}}/{PROJECT}/generated/diagnostics_impl.h'"
        pch = header.removesuffix("'") + ".pch'"
        self.write("ya.make", (
            "LIBRARY(diagnostics)\n"
            "CFLAGS(-DDIAGNOSTICS_OWNER)\n"
            f"DECLARE_IN_DIRS(DESCRIPTOR *.yaml SRCDIR ${{ARCADIA_ROOT}}/{PROJECT} DIRS descriptions RECURSIVE)\n"
            f"RUN_PROGRAM({PROJECT}/generator --cpp {header} IN ${{DESCRIPTOR_FILES}} OUT {header})\n"
            f"GEN_PCH_FILE({header} {pch})\n"
            "END()\n"
        ))
        self.write("descriptions/nested/ready.yaml", "ready: true\n")
        self.write("generator/ya.make", "PROGRAM()\nSRCS(main.cpp)\nEND()\n")
        self.write("generator/main.cpp", "int main() { return 0; }\n")

        graph = self.graph("--dist", "-DUSE_PREBUILT_TOOLS=no")
        archive = self.node(graph, "libdiagnostics.a")
        header_path = f"$(B)/{PROJECT}/generated/diagnostics_impl.h"
        pch_path = header_path + ".pch"
        self.assertIn(archive["uid"], graph["result"])
        self.assertEqual(archive["inputs"].count(pch_path), 1)
        self.assertNotIn(pch_path, args(archive))

        pch = self.node(graph, "generated/diagnostics_impl.h.pch")
        header_node = self.node(graph, "generated/diagnostics_impl.h")
        generator = self.node(graph, "generator/generator")
        project_nodes = {node["uid"] for node in graph["graph"]
                         if any(path.startswith(f"$(B)/{PROJECT}/") for path in node["outputs"])}
        self.assertEqual([uid for uid in archive["deps"] if uid in project_nodes], [pch["uid"]])
        self.assertIn(header_node["uid"], pch["deps"])
        self.assertIn(header_path, pch["inputs"])
        self.assertIn("-DDIAGNOSTICS_OWNER", args(pch))
        self.assertEqual([uid for uid in header_node["deps"] if uid in project_nodes], [generator["uid"]])
        self.assertEqual(args(header_node), [f"$(B)/{PROJECT}/generator/generator", "--cpp", header_path])
        self.assertIn(f"$(S)/{PROJECT}/descriptions/nested/ready.yaml", header_node["inputs"])

    def test_gen_pch_file_first_consumer_context(self):
        self.write("lib/ya.make", f"LIBRARY()\nADDINCL(GLOBAL ${{ARCADIA_BUILD_ROOT}}/{PROJECT} {PROJECT}/lib/private)\nCFLAGS(-DLIB_FLAG GLOBAL -DLIB_GLOBAL)\nGEN_PCH_FILE({PROJECT}/lib/b_impl.h ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/lib/b_impl.h.pch)\nSRCS(lib.cpp)\nEND()\n")
        self.write("lib/private/p.h", "#pragma once\n")
        self.write("lib/b_impl.h", "#pragma once\nint b();\n")
        self.write("lib/b.h", "#pragma once\n#include \"b_impl.h\"\n#if 0\n    #include \"lib/b_impl.h.pch\"\n#endif\n")
        self.write("lib/lib.cpp", "int b() { return 1; }\n")
        self.write("ga/ya.make", "LIBRARY()\nCFLAGS(GLOBAL -DGA_GLOBAL)\nSRCS(ga.cpp)\nEND()\n")
        self.write("ga/ga.cpp", "int ga() { return 1; }\n")
        for name, peers in (("la", f"{PROJECT}/lib {PROJECT}/ga"), ("lb", f"{PROJECT}/lib")):
            self.write(f"{name}/ya.make", f"LIBRARY()\nADDINCL({PROJECT}/{name}/inc)\nCFLAGS(-D{name.upper()}_FLAG)\nPEERDIR({peers})\nSRCS({name}.cpp)\nEND()\n")
            self.write(f"{name}/inc/x.h", "#pragma once\n")
            self.write(f"{name}/{name}.cpp", f"#include <{PROJECT}/lib/b.h>\nint {name}() {{ return b(); }}\n")
        self.write("prog/ya.make", f"PROGRAM()\nPEERDIR({PROJECT}/la {PROJECT}/lb)\nSRCS(main.cpp)\nEND()\n")
        self.write("prog/main.cpp", f"#include <{PROJECT}/lib/b.h>\nint main() {{ return b(); }}\n")
        self.write("ya.make", "RECURSE(prog)\n")

        config_path = "build/internal/conf/project_specific/sdc/sdc.conf"
        config = (self.root / config_path).read_text()
        recipe = re.search(r"(?ms)^macro GEN_PCH_FILE\b[^{]+\{[ \t]*\n.*?^\}", config)
        self.assertIsNotNone(recipe, "expected the GEN_PCH_FILE recipe")
        archive_registration = r"SET_APPEND(_LD_LINK_LIB_EXTRA_INPUT \$_SDC_PCH_MODULE_INPUT)"
        registration = re.compile(rf"(?m)^[ \t]*{re.escape(archive_registration)}[ \t]*\n")
        native_archive_input = registration.search(recipe[0]) is not None
        if native_archive_input:
            alternate_recipe = registration.sub("", recipe[0])
        else:
            # Give the archive the same hidden input as the recipe that registers the PCH.
            header, body = recipe[0].split("\n", 1)
            alternate_recipe = (
                "_SDC_PCH_MODULE_INPUT=${hide;input:_SDC_PCH_INPUTS}\n\n"
                f"{header}\n"
                "    SET_APPEND(_SDC_PCH_INPUTS $PCHFile)\n"
                f"    {archive_registration}\n"
                f"{body}"
            )

        pch_path = f"$(B)/{PROJECT}/lib/b_impl.h.pch"
        build_include = f"-I$(B)/{PROJECT}"
        scopes = {
            True: ("lib/lib.cpp.o", [build_include, f"-I$(S)/{PROJECT}/lib/private"], ["-DLIB_FLAG", "-DLIB_GLOBAL"]),
            False: ("la/la.cpp.o", [f"-I$(S)/{PROJECT}/la/inc", build_include], ["-DLIB_FLAG", "-DLIB_GLOBAL", "-DGA_GLOBAL"]),
        }
        for archive_input in (native_archive_input, not native_archive_input):
            with self.subTest(archive_input=archive_input):
                if archive_input != native_archive_input:
                    self.write_tree(config_path, config[:recipe.start()] + alternate_recipe + config[recipe.end():])

                graph = self.graph()
                pch = self.node(graph, "lib/b_impl.h.pch")
                archive = self.node(graph, f"lib/lib{PROJECT}-lib.a")
                self.assertEqual(archive["inputs"].count(pch_path), int(archive_input))
                self.assertEqual(archive["deps"].count(pch["uid"]), int(archive_input))
                self.assertNotIn(pch_path, args(archive))
                owner = self.node(graph, "lib/lib.cpp.o")
                self.assertNotIn(pch_path, owner["inputs"])
                self.assertNotIn(pch["uid"], owner["deps"])
                for output in ("la/la.cpp.o", "lb/lb.cpp.o", "prog/main.cpp.o"):
                    consumer = self.node(graph, output)
                    self.assertEqual(consumer["inputs"].count(pch_path), 1, output)
                    self.assertEqual(consumer["deps"].count(pch["uid"]), 1, output)

                scope_object, project_includes, flags = scopes[archive_input]
                command = args(pch)
                includes = [arg for arg in command if arg.startswith("-I")]
                self.assertEqual(includes[:2], ["-I$(B)", "-I$(S)"])
                self.assertEqual([arg for arg in includes if f"/{PROJECT}" in arg], project_includes)
                scope = args(self.node(graph, scope_object))
                self.assertEqual(includes, [arg for arg in scope if arg.startswith("-I")])
                self.assertEqual([arg for arg in command if arg.endswith(("_FLAG", "_GLOBAL"))], flags)
