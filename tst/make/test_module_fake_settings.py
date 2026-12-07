import json

from tst.make.lib import MakeTest, PROJECT


class ModuleFakeSettingsTest(MakeTest):
    def fixture(self, setting):
        self.write("ya.make", f"LIBRARY(answer)\n{setting}\nHEADERS(.)\nSRCS(answer.cpp)\nEND()\n")
        self.write("answer.cpp", '#include "value.h"\nint answer() { return VALUE; }\n')
        self.write("value.h", "#pragma once\n#define VALUE 42\n")

    def test_fake_modules_have_no_build_roots(self):
        self.fixture("SET(_FAKE_MODULE yes)")
        result = self.make()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(json.loads(result.stdout)["result"], [])

    def test_disabling_fake_sources_keeps_declared_source_headers(self):
        self.fixture("SET(NEED_ADD_FAKE_SRC no)")
        node = self.node(self.graph(), "answer.cpp.o")
        self.assertIn(f"$(S)/{PROJECT}/value.h", node["inputs"])

    def test_configured_archive_retention_precedes_binding_hidden_inputs(self):
        linker_conf = "build/conf/linkers/ld.conf"
        config = (self.root / linker_conf).read_text()
        recipe = "_LD_TAIL_LINK_LIB=$AUTO_INPUT"
        self.assertIn(recipe, config)
        self.write_tree(linker_conf, config.replace(recipe, recipe + " $E2E_ARCHIVE_INPUT", 1))
        self.write("ya.make", "RECURSE(empty generated compiled default)\n")
        self.write("tool/ya.make", "PROGRAM()\nSRCS(main.cpp)\nEND()\n")
        self.write("tool/main.cpp", "int main() { return 0; }\n")
        retention = "SET(NEED_ADD_FAKE_SRC ${E2E_ALLOW_FAKE})\n"
        for name, body in (
            ("empty", retention),
            ("generated", retention + (
                "DECLARE_IN_DIRS(DATA *.txt DIRS data)\n"
                f"RUN_PROGRAM({PROJECT}/tool OUT_NOAUTO payload.data IN ${{DATA_FILES}})\n"
                r'SET_APPEND(E2E_ARCHIVE_INPUT \${hide;input:"payload.data"})' + "\n"
            )),
            ("compiled", retention + "SRCS(compiled.cpp)\n"),
            ("default", ""),
        ):
            self.write(f"{name}/ya.make", f"LIBRARY({name})\n{body}END()\n")
        self.write("generated/data/descriptor.txt", "input\n")
        self.write("compiled/compiled.cpp", "int compiled;\n")

        for allow_fake in ("no", "yes"):
            with self.subTest(allow_fake=allow_fake):
                graph = self.graph("--dist", f"-DE2E_ALLOW_FAKE={allow_fake}")
                project_roots = [
                    path for node in graph["graph"] if node["uid"] in graph["result"]
                    for path in node["outputs"] if path.startswith(f"$(B)/{PROJECT}/")
                ]
                expected = [f"$(B)/{PROJECT}/compiled/libcompiled.a"]
                if allow_fake == "no":
                    expected += [f"$(B)/{PROJECT}/{name}/lib{name}.a" for name in ("empty", "generated")]
                    project_nodes = {node["uid"] for node in graph["graph"]
                                     if any(path.startswith(f"$(B)/{PROJECT}/") for path in node["outputs"])}
                    empty = self.node(graph, "empty/libempty.a")
                    self.assertFalse(project_nodes.intersection(empty["deps"]))
                    archive = self.node(graph, "generated/libgenerated.a")
                    producer = self.node(graph, "generated/payload.data")
                    self.assertEqual([uid for uid in archive["deps"] if uid in project_nodes], [producer["uid"]])
                    output, = producer["outputs"]
                    self.assertIn(output, archive["inputs"])
                    self.assertNotIn(output, [arg for cmd in archive["cmds"] for arg in cmd["cmd_args"]])
                else:
                    self.assertFalse(any(f"$(B)/{PROJECT}/generated/payload.data" in node["outputs"] for node in graph["graph"]))
                self.assertCountEqual(project_roots, expected)
