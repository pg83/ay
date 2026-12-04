import re

from tst.make.lib import MakeTest, PROJECT


DESCRIPTIONS = "sdg/sdc/ros/monitorings/diag_updater/etc/Descriptions"


def args(node):
    return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for command in node["cmds"] for arg in command["cmd_args"]]


class SdcV3GeneratorsTest(MakeTest):
    project_name = "sdg/sdc/ros/monitorings/diag_updater/__ay_e2e__"

    def test_diagnostics_v3_files_groups_and_nested_groups(self):
        cases = (
            ("e2e_direct.yaml", "e2e_direct.h", "--diag-file", "e2e_direct"),
            ("E2E_fixture", "E2E_fixture/_group.h", "--group-manifest", "E2E_fixture"),
            ("E2E_fixture/child", "E2E_fixture/child/_group.h", "--group-manifest", "E2E_fixture::child"),
            ("E2E_fixture/child/diag.yaml", "E2E_fixture/child/diag.h", "--diag-file", "E2E_fixture::child::diag"),
        )
        for file, _, kind, _ in cases:
            self.write_tree(f"{DESCRIPTIONS}/{file}" + ("/_manifest_.yaml" if kind == "--group-manifest" else ""), "{}\n")
        commands = ["LIBRARY()", "ADDINCL(sdg/sdc/ros/monitorings/diag_updater/include)",
                    "PEERDIR(contrib/restricted/boost/hana sdg/sdc/ros/misc/protocol/msg/diagnostic)"]
        generated_root = "sdg/sdc/ros/monitorings/diag_updater/gen_diags/diagnostics/v3/"
        for index, (file, output, _, _) in enumerate(cases):
            commands.extend((f"SDC_DIAGS_SPLIT_GENERATOR_V3({DESCRIPTIONS}/{file})",
                             f"RESOURCE(${{ARCADIA_BUILD_ROOT}}/{generated_root}{output} /diagnostic{index})"))
        self.write("ya.make", "\n".join((*commands, "END()", "")))
        graph = self.graph()
        for file, output, kind, namespace in cases:
            with self.subTest(diagnostic=file):
                matches = [node for node in graph["graph"] if f"$(B)/{generated_root}{output}" in node["outputs"]]
                self.assertEqual(len(matches), 1)
                command = args(matches[0])
                self.assertIn(kind, command)
                self.assertIn("yandex::sdc::diagnostics::v3::" + namespace, command)
                self.assertTrue(any(value.endswith(f"{DESCRIPTIONS}/{file}" + ("/_manifest_.yaml" if kind == "--group-manifest" else "")) for value in command))
                self.assertEqual("--group-include-file" in command, "/" in file)


class SdcGeneratorsTest(MakeTest):
    def test_diagnostic_inputs_must_be_inside_the_descriptions_tree(self):
        self.write("local.yaml", "{}\n")
        (self.project / "local").mkdir()
        self.write("ya.make", "LIBRARY()\nEND()\n")
        for macro, file in (("SDC_DIAGS_SPLIT_GENERATOR_V3", "local.yaml"),
                            ("SDC_DIAGS_SPLIT_GENERATOR_V3", "local"),
                            ("SDC_DIAGS_SPLIT_GENERATOR_V3", DESCRIPTIONS),
                            ("SDC_DIAGS_SPLIT_GENERATOR_V4", "local.yaml")):
            with self.subTest(macro=macro, file=file):
                self.write("ya.make", f"LIBRARY()\n{macro}({file})\nEND()\n")
                self.assertNotEqual(self.make().returncode, 0)

    def diagnostic(self):
        """A diagnostic description of the tree; their set changes with it."""
        return min(entry.stem for entry in (self.root / DESCRIPTIONS / "Diagnostics").glob("*.yaml") if not entry.stem.startswith("_"))

    def test_diagnostics_v4(self):
        name = self.diagnostic()
        for tag in ("CPP_DIAG", "GO_DIAG"):
            with self.subTest(tag=tag):
                self.write("ya.make", f"SDC_DIAGS_LIBRARY()\nONLY_TAGS({tag})\nSDC_DIAGS_SPLIT_GENERATOR_V4({DESCRIPTIONS}/Diagnostics/{name}.yaml)\nEND()\n")
                graph = self.graph()
                self.assertTrue(any(path.endswith((f"{name}.cpp", f"{name}.go")) for node in graph["graph"] for path in node["outputs"]))

    def test_diagnostics_v3_restricted_peer(self):
        name = self.diagnostic()
        output = f"${{ARCADIA_BUILD_ROOT}}/sdg/sdc/ros/monitorings/diag_updater/gen_diags/diagnostics/v3/Diagnostics/{name}.h"
        self.write("ya.make", f"LIBRARY()\nADDINCL(sdg/sdc/ros/monitorings/diag_updater/include)\nPEERDIR(contrib/restricted/boost/hana sdg/sdc/ros/misc/protocol/msg/diagnostic)\nSDC_DIAGS_SPLIT_GENERATOR_V3({DESCRIPTIONS}/Diagnostics)\nSDC_DIAGS_SPLIT_GENERATOR_V3({DESCRIPTIONS}/Diagnostics/{name}.yaml)\nRESOURCE({output} /diagnostic)\nEND()\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("peerdir policy", result.stderr)
        self.assertIn("contrib/restricted/boost/hana", result.stderr)

    def test_tasklet_registration(self):
        for macro, args in (("TASKLET_REG", "answer cpp e2e::Answer"), ("TASKLET_REG_EXT", "answer cpp e2e::Answer e2e::Wrapper")):
            with self.subTest(macro=macro):
                self.write("ya.make", f"LIBRARY()\n{macro}({args} {PROJECT}/answer.h)\nEND()\n")
                self.write("answer.h", "#pragma once\nnamespace e2e { class Answer {}; class Wrapper {}; }\n")
                self.node(self.graph(), "answer.task.cpp")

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
