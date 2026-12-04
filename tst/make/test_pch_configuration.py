import re

from tst.make.lib import MakeTest, PROJECT


PCH_CONF = "build/internal/conf/project_specific/sdc/sdc.conf"
LD_CONF = "build/conf/linkers/ld.conf"
CROSS = ("--target-platform=default-linux-aarch64", "--host-platform=default-linux-x86_64")


class PchConfigurationTest(MakeTest):
    def command(self, node):
        command, = node["cmds"]
        return [
            arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
            for arg in command["cmd_args"]
        ]

    def tool(self, directory, name):
        self.write(f"{directory}/ya.make", f"PROGRAM({name})\nSRCS(main.cpp)\nEND()\n")
        self.write(f"{directory}/main.cpp", "int main() { return 0; }\n")

    def pch_library(self, directory, before="", after="", sources=False, output="cache.pch"):
        declarations = f"ADDINCL(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/{directory})\nSRCS(anchor.cpp)" if sources else ""
        self.write(f"{directory}/ya.make", f"""LIBRARY(prefix)
{before}
GEN_PCH_FILE(prefix.h {output})
{after}
{declarations}
END()
""")
        self.write(f"{directory}/prefix.h", '#include "detail.h"\n')
        self.write(f"{directory}/detail.h", "#pragma once\n")
        if sources:
            self.write(f"{directory}/anchor.cpp", '#if 0\n#include "cache.pch"\n#endif\nint anchor;\n')

    def test_header_only_archive_depends_on_its_declared_pch(self):
        self.write("ya.make", f"PROGRAM(app)\nPEERDIR({PROJECT}/prefix)\nSRCS(main.cpp)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.pch_library("prefix")
        graph = self.graph()

        pch = self.node(graph, "prefix/cache.pch")
        archive = self.node(graph, "prefix/libprefix.a")
        self.assertIn(archive["uid"], self.node(graph, "app")["deps"])
        self.assertIn(pch["uid"], archive["deps"])
        self.assertIn(f"$(B)/{PROJECT}/prefix/cache.pch", archive["inputs"])
        self.assertNotIn(f"$(B)/{PROJECT}/prefix/cache.pch", self.command(archive))
        self.assertIn(f"$(S)/{PROJECT}/prefix/detail.h", pch["inputs"])

    def multiple_pch_library(self):
        self.write("ya.make", f"""LIBRARY(prefix)
ADDINCL(${{ARCADIA_BUILD_ROOT}}/{PROJECT})
GEN_PCH_FILE({PROJECT}/first.h ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/first.h.pch)
GEN_PCH_FILE({PROJECT}/second.h ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/second.h.pch)
SRCS(anchor.cpp)
END()
""")
        for header in ("first.h", "second.h"):
            self.write(header, "#pragma once\n")
        self.write("anchor.cpp", '#if 0\n#include "second.h.pch"\n#endif\nint anchor;\n')

    def test_archive_has_a_direct_input_for_each_declared_pch(self):
        self.multiple_pch_library()
        graph = self.graph("--dist")
        archive = self.node(graph, "libprefix.a")
        obj = self.node(graph, "anchor.cpp.o")
        first = self.node(graph, "first.h.pch")
        second = self.node(graph, "second.h.pch")

        project_nodes = {node["uid"] for node in graph["graph"]
                         if any(path.startswith(f"$(B)/{PROJECT}/") for path in node["outputs"])}
        self.assertCountEqual([uid for uid in archive["deps"] if uid in project_nodes],
                              [obj["uid"], first["uid"], second["uid"]])
        self.assertCountEqual(archive["inputs"], [
            "$(S)/build/scripts/link_lib.py", obj["outputs"][0], first["outputs"][0], second["outputs"][0],
        ])
        args = self.command(archive)
        self.assertEqual(args[args.index(archive["outputs"][0]) + 1:], obj["outputs"])
        self.assertNotIn(first["uid"], obj["deps"])
        self.assertIn(second["uid"], obj["deps"])

    def test_archive_deduplicates_a_repeated_pch_input(self):
        config = (self.root / PCH_CONF).read_text()
        original = "SET_APPEND(_SDC_PCH_INPUTS $PCHFile)"
        self.assertIn(original, config)
        self.write_tree(PCH_CONF, config.replace(original, "SET_APPEND(_SDC_PCH_INPUTS $PCHFile $PCHFile)", 1))
        self.write("ya.make", "RECURSE(prefix)\n")
        self.pch_library("prefix", output=f"${{ARCADIA_BUILD_ROOT}}/{PROJECT}/prefix/cache.pch")
        graph = self.graph("--dist")

        archive = self.node(graph, "prefix/libprefix.a")
        pch = self.node(graph, "prefix/cache.pch")
        self.assertEqual(archive["inputs"].count(pch["outputs"][0]), 1)
        self.assertEqual(archive["deps"].count(pch["uid"]), 1)
        self.assertNotIn(pch["outputs"][0], self.command(archive))

    def test_older_recipe_without_archive_inputs_only_keeps_the_consumed_pch(self):
        config = (self.root / PCH_CONF).read_text()
        # Older GEN_PCH_FILE exports the compiler flag and declares the producer.
        config = re.sub(
            r"(?m)^[ \t]*(?:SET\(NEED_ADD_FAKE_SRC \$_SDC_PCH_ALLOW_FAKE_MODULE\)"
            r"|SET_APPEND\(_SDC_PCH_INPUTS \$PCHFile\)"
            r"|SET_APPEND\(_LD_LINK_LIB_EXTRA_INPUT .*_SDC_PCH_MODULE_INPUT\))\n",
            "",
            config,
        )
        self.write_tree(PCH_CONF, config)
        self.multiple_pch_library()
        graph = self.graph("--dist")
        archive = self.node(graph, "libprefix.a")
        obj = self.node(graph, "anchor.cpp.o")
        second = self.node(graph, "second.h.pch")

        self.assertIn(obj["uid"], archive["deps"])
        self.assertNotIn(second["uid"], archive["deps"])
        self.assertCountEqual(archive["inputs"], ["$(S)/build/scripts/link_lib.py", obj["outputs"][0]])
        self.assertIn(second["uid"], obj["deps"])
        self.assertFalse(any(f"$(B)/{PROJECT}/first.h.pch" in node["outputs"] for node in graph["graph"]))

    def test_pch_extra_input_follows_the_selected_archive_recipe(self):
        config = (self.root / LD_CONF).read_text()
        common_tail = "_LD_TAIL_LINK_LIB=$AUTO_INPUT $_LD_LINK_LIB_EXTRA_INPUT"
        global_archive = "GLOBAL_LINK_LIB=$_LD_ARCHIVER $GLOBAL_TARGET $_LD_TAIL_LINK_LIB"
        self.assertIn(common_tail, config)
        self.assertIn(global_archive, config)
        self.write_tree(LD_CONF, config.replace(common_tail, "_LD_TAIL_LINK_LIB=$AUTO_INPUT").replace(
            global_archive, global_archive + " $_LD_LINK_LIB_EXTRA_INPUT",
        ))
        self.write("ya.make", "RECURSE(prefix)\n")
        self.pch_library("prefix", after="SET(_PCH_FLAGS_GLOBAL)\nSRCS(anchor.cpp GLOBAL registration.cpp)")
        self.write("prefix/anchor.cpp", "int anchor;\n")
        self.write("prefix/registration.cpp", "int registration;\n")
        graph = self.graph()

        pch = self.node(graph, "prefix/cache.pch")
        for output, consumes in (("libprefix.a", False), ("libprefix.global.a", True)):
            with self.subTest(output=output):
                archive = self.node(graph, f"prefix/{output}")
                self.assertEqual(pch["uid"] in archive["deps"], consumes)
                self.assertEqual(pch["outputs"][0] in archive["inputs"], consumes)
                self.assertNotIn(pch["outputs"][0], self.command(archive))

    def test_pch_resources_follow_the_configured_recipe(self):
        config = (self.root / PCH_CONF).read_text()
        recipe = (
            f'${{tool:"{PROJECT}/generator"}} '
            '${env:"PCH_DATA=${E2E_PCH_DATA_RESOURCE_GLOBAL}/payload"} '
            '${input:PrivateFile} ${noauto;output:PCHFile} $_SDC_PCH_KV'
        )
        config, count = re.subn(r"(?m)^(    \.CMD=)\$SDC_PCH_GENERATOR\b.*$", lambda m: m[1] + recipe, config)
        self.assertEqual(count, 1)
        self.write_tree(PCH_CONF, config)
        self.write("ya.make", "RECURSE(prefix)\n")
        self.tool("generator", "builder")
        self.write("data/ya.make", "RESOURCES_LIBRARY()\nDECLARE_EXTERNAL_RESOURCE(E2E_PCH_DATA sbr:123456789)\nEND()\n")
        self.pch_library("prefix", before=f"PEERDIR({PROJECT}/data)")
        graph = self.graph()

        pch = self.node(graph, "prefix/cache.pch")
        tool = self.node(graph, "generator/builder")
        self.assertEqual(self.command(pch), [
            f"$(B)/{PROJECT}/generator/builder", f"$(S)/{PROJECT}/prefix/prefix.h", f"$(B)/{PROJECT}/prefix/cache.pch",
        ])
        self.assertEqual(pch["cmds"][0]["env"], pch["env"])
        data = pch["env"]["PCH_DATA"].replace("$(BUILD_ROOT)", "$(B)").removesuffix("/payload")
        if data.startswith("$(B)/"):
            self.assertEqual(data, "$(B)/resources/E2E_PCH_DATA")
            fetch, = [node for node in graph["graph"] if data in node["outputs"]]
            self.assertCountEqual(pch["deps"], [tool["uid"], fetch["uid"]])
        else:
            self.assertIn(data[2:-1], {item["pattern"] for item in graph["conf"]["resources"]})
            self.assertEqual(pch["deps"], [tool["uid"]])

    def test_pch_uses_the_configured_generator_and_command(self):
        config = (self.root / PCH_CONF).read_text()
        config, count = re.subn(r"(?m)^SDC_PCH_GENERATOR=.*$", f'SDC_PCH_GENERATOR=${{tool:"{PROJECT}/generator"}} --configured', config)
        self.assertEqual(count, 1)
        config, count = re.subn(r"(?m)^(    \.CMD=\$SDC_PCH_GENERATOR\b.*) \$_SDC_PCH_KV$", r"\1 --template $_SDC_PCH_KV", config)
        self.assertEqual(count, 1)
        self.write_tree(PCH_CONF, config)
        self.write("ya.make", "RECURSE(prefix)\n")
        self.tool("generator", "builder")
        self.pch_library("prefix", sources=True)
        graph = self.graph()

        pch = self.node(graph, "prefix/cache.pch")
        tool = self.node(graph, "generator/builder")
        args = self.command(pch)
        self.assertEqual(args[:2], [f"$(B)/{PROJECT}/generator/builder", "--configured"])
        self.assertEqual(args[-1], "--template")
        self.assertIn(tool["uid"], pch["deps"])
        self.assertIn(f"$(B)/{PROJECT}/generator/builder", pch["inputs"])

    def test_module_generator_uses_the_target_compiler_and_a_host_tool(self):
        self.write("ya.make", "RECURSE(prefix)\n")
        self.tool("driver", "pch_driver")
        self.pch_library(
            "prefix",
            before=rf'SET(SDC_PCH_GENERATOR \${{tool:"{PROJECT}/driver"}} generate ${{CXX_COMPILER}} \${{TOOLCHAIN_ENV}})',
            sources=True,
        )
        graph = self.graph(*CROSS)

        pch = self.node(graph, "prefix/cache.pch")
        tool = self.node(graph, "driver/pch_driver")
        args = self.command(pch)
        self.assertEqual(args[:2], [f"$(B)/{PROJECT}/driver/pch_driver", "generate"])
        self.assertTrue(args[2].endswith("/bin/clang++"), args[2])
        self.assertIn("--target=aarch64-linux-gnu", args)
        self.assertEqual(pch["platform"], "default-linux-aarch64")
        self.assertEqual(tool["platform"], "default-linux-x86_64")
        self.assertIn(tool["uid"], pch["deps"])
        self.assertIn(f"$(B)/{PROJECT}/driver/pch_driver", pch["inputs"])
        self.assertEqual(pch["cmds"][0]["env"], pch["env"])
        self.assertRegex(pch["env"]["DYLD_LIBRARY_PATH"], r"/lib:.+/usr/lib/x86_64-linux-gnu$")

    def test_native_wrapper_binds_declared_inputs_for_each_source(self):
        self.tool("adapter", "wrapper")
        self.pch_library("prefix", after="SET(_PCH_FLAGS_GLOBAL)", output="cache.bin")
        self.write("ya.make", rf"""LIBRARY(client)
SRCS(one.cpp nested/excluded.cc source.c)
PEERDIR({PROJECT}/prefix)
SET(E2E_PCH ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/prefix/cache.bin)
SET(E2E_HEADER ${{ARCADIA_ROOT}}/{PROJECT}/prefix/prefix.h)
SET(E2E_COMPILER ${{CXX_COMPILER}})
SET(E2E_NATIVE ${{_C_CPP_WRAPPER}})
SET(_C_CPP_WRAPPER \${{tool:"{PROJECT}/adapter"}} compile --compiler ${{E2E_COMPILER}} --pch \${{input:"${{E2E_PCH}}"}} --prefix-header \${{input:"${{E2E_HEADER}}"}} --module-root ${{ARCADIA_ROOT}}/${{MODDIR}} --source \${{input:SRC}} --exclude=\${{E2E_EXCLUDE}} -- \${{E2E_NATIVE}})
SET(E2E_EXCLUDE nested/excluded.cc,source.c)
END()
""")
        sources = {"one.cpp": "one.cpp.o", "nested/excluded.cc": "_/nested/excluded.cc.o", "source.c": "source.c.o"}
        for i, source in enumerate(sources):
            self.write(source, f"int value_{i};\n")
        graph = self.graph()

        pch_path = f"$(B)/{PROJECT}/prefix/cache.bin"
        header_path = f"$(S)/{PROJECT}/prefix/prefix.h"
        for source, output in sources.items():
            node = self.node(graph, output)
            args = self.command(node)
            self.assertEqual(args[:3], [f"$(B)/{PROJECT}/adapter/wrapper", "compile", "--compiler"])
            self.assertTrue(args[3].endswith("/bin/clang++"), args[3])
            self.assertEqual(args[4:14], [
                "--pch", pch_path, "--prefix-header", header_path, "--module-root", f"$(S)/{PROJECT}",
                "--source", f"$(S)/{PROJECT}/{source}", "--exclude=nested/excluded.cc,source.c",
                "--",
            ])
            self.assertTrue(args[14].endswith("/bin/python3"), args[14])
            self.assertEqual(args[15:18], ["$(S)/build/scripts/wrapcc.py", "--source-file", f"$(S)/{PROJECT}/{source}"])
            compiler = "/bin/clang" if source == "source.c" else "/bin/clang++"
            self.assertTrue(args[args.index("--wrapcc-end") + 1].endswith(compiler))
            self.assertIn(f"$(B)/{PROJECT}/adapter/wrapper", node["inputs"])
            self.assertIn(pch_path, node["inputs"])
            self.assertIn(header_path, node["inputs"])
            self.assertIn(f"$(S)/{PROJECT}/prefix/detail.h", node["inputs"])
        tool = self.node(graph, "adapter/wrapper")
        pch = self.node(graph, "prefix/cache.bin")
        for output in sources.values():
            deps = self.node(graph, output)["deps"]
            self.assertIn(pch["uid"], deps)
            self.assertIn(tool["uid"], deps)

    def test_clearing_pch_flags_preserves_other_peers_and_the_default_tool(self):
        normal_path = f"${{ARCADIA_BUILD_ROOT}}/{PROJECT}/normal/cache.pch"
        cleared_path = f"${{ARCADIA_BUILD_ROOT}}/{PROJECT}/cleared/cache.pch"
        self.pch_library("normal", sources=True, output=normal_path)
        self.pch_library("cleared", after="SET(_PCH_FLAGS_GLOBAL)", sources=True, output=cleared_path)
        self.write("ya.make", f"LIBRARY(client)\nPEERDIR({PROJECT}/normal {PROJECT}/cleared)\nSRCS(client.cpp)\nEND()\nRECURSE(normal cleared)\n")
        self.write("client.cpp", "int client;\n")
        graph = self.graph("-DENABLE_UNSHARE_WRAPPER=yes")

        normal_flag = f"--include-pch=$(B)/{PROJECT}/normal/cache.pch"
        cleared_flag = f"--include-pch=$(B)/{PROJECT}/cleared/cache.pch"
        args = self.command(self.node(graph, "client.cpp.o"))
        self.assertIn(normal_flag, args)
        self.assertNotIn(cleared_flag, args)
        self.assertIn(normal_flag, self.command(self.node(graph, "normal/anchor.cpp.o")))
        self.assertNotIn(cleared_flag, self.command(self.node(graph, "cleared/anchor.cpp.o")))
        for directory in ("normal", "cleared"):
            pch = self.node(graph, f"{directory}/cache.pch")
            self.assertEqual(
                self.command(pch)[0],
                "$(B)/sdg/tier0/tools/make_pch_wrapper/make_pch_wrapper",
            )
            self.assertNotIn("DYLD_LIBRARY_PATH", pch["env"])
