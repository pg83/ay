import re

from tst.make.lib import MakeTest, PROJECT


class PeerIncludeLinkInputsTest(MakeTest):
    def write_peers(self):
        self.write("middle/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
PEERDIR({PROJECT}/api)
SRCS(middle.cpp)
END()
""")
        self.write("middle/middle.cpp", "int middle;\n")
        self.write("api/api.cpp", '#include "api.hpp"\nint api;\n')
        self.write("api/api.hpp", '#include "facade.hpp"\n')
        self.write("bundle/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
PEERDIR({PROJECT}/bundle/gen)
ADDINCL(GLOBAL ${{CMAKE_CURRENT_BINARY_DIR}})
PREPARE_INDUCED_DEPS(DEPS h+cpp ${{CMAKE_CURRENT_BINARY_DIR}}/selected.inl)
RUN_PYTHON3(unpack.py IN ${{ARCADIA_BUILD_ROOT}}/{PROJECT}/bundle/gen/data.tar
    OUT facade.hpp generated.cpp OUT_NOAUTO selected.inl spare.inl INDUCED_DEPS $DEPS)
END()
""")
        self.write("bundle/unpack.py", "# Graph-only extraction fixture\n")
        self.write("bundle/gen/ya.make", "GEN_LIBRARY()\nRUN_PYTHON3(pack.py OUT_NOAUTO manifest data.tar)\nEND()\n")
        self.write("bundle/gen/pack.py", "# Graph-only archive fixture\n")

    def write_api(self, declared):
        header = " api.hpp" if declared else ""
        self.write("api/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
PEERDIR({PROJECT}/bundle)
SRCS(api.cpp{header})
END()
""")

    def test_declared_peer_header_passes_generated_includes_to_link(self):
        build = f"$(B)/{PROJECT}"
        self.write_peers()
        self.write("ya.make", f"""\
PROGRAM(driver)
NO_PLATFORM()
PEERDIR({PROJECT}/middle)
SRCS(driver.cpp)
END()
""")
        self.write("driver.cpp", "int main() { return 0; }\n")

        for declared in (False, True):
            with self.subTest(declared=declared):
                self.write_api(declared)
                graph = self.graph("--target-platform=default-linux-x86_64")
                facade, selected, spare, implementation = (f"{build}/bundle/{name}" for name in (
                    "facade.hpp", "selected.inl", "spare.inl", "generated.cpp",
                ))
                unpack = self.node(graph, "bundle/selected.inl")
                self.assertEqual(unpack["outputs"][0], facade)
                self.assertCountEqual(unpack["outputs"], [facade, selected, spare, implementation])
                pack = self.node(graph, "bundle/gen/data.tar")
                self.assertEqual(pack["outputs"], [f"{build}/bundle/gen/manifest", f"{build}/bundle/gen/data.tar"])
                self.assertIn(pack["outputs"][1], unpack["inputs"])
                self.assertIn(pack["uid"], unpack["deps"])

                compiled = self.node(graph, "api/api.cpp.o")
                self.assertIn(selected, compiled["inputs"])
                self.assertIn(unpack["uid"], compiled["deps"])
                self.assertNotIn(spare, compiled["inputs"])

                api_archive = next(node for node in graph["graph"] if node["kv"]["p"] == "AR" and compiled["uid"] in node["deps"])
                self.assertNotIn(selected, api_archive["inputs"])
                self.assertNotIn(unpack["uid"], api_archive["deps"])

                link = self.node(graph, "driver")
                actual = (facade in link["inputs"], selected in link["inputs"], unpack["uid"] in link["deps"])
                self.assertEqual(actual, (declared, declared, declared))
                self.assertNotIn(spare, link["inputs"])
                self.assertNotIn(implementation, link["inputs"])
                for command in link["cmds"]:
                    args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
                    self.assertFalse(any(selected in arg for arg in args))

    def test_build_from_search_inputs_follow_the_configured_module_command(self):
        config_path = "build/conf/project_specific/yql_udf.conf"
        source = self.root / config_path
        config = source.read_text() if source.is_file() else ""
        if not re.search(r"(?m)^[ \t]*module[ \t]+YQL_INTERNALIZED_LIBRARY_FAT\b", config):
            self.skipTest("requires the configured YQL_INTERNALIZED_LIBRARY_FAT module")

        display = r'(?m)^([ \t]*LINK_FAT_OBJECT[ \t]*=(?:.*\\[ \t]*\n)*.*\bkv:[ \t]*"p[ \t]+)LD(?=")'
        config, changed = re.subn(display, r"\g<1>AR", config)
        self.assertEqual(changed, 1, "expected an LD display label on the configured LINK_FAT_OBJECT command")
        self.write_tree(config_path, config)
        self.write_peers()
        self.write_api(declared=True)
        self.write("ya.make", f"""\
YQL_INTERNALIZED_LIBRARY_FAT(driver)
YQL_EXPORT_SYMBOLS(driver)
PEERDIR({PROJECT}/middle)
SRCS(driver.cpp)
END()
""")
        self.write("driver.cpp", 'extern "C" int driver() { return 0; }\n')

        graph = self.graph("--target-platform=default-linux-x86_64")
        archive = self.node(graph, "driver.a")
        self.assertIs(archive, self.node(graph, "driver_internalized.a"))
        self.assertCountEqual(archive["outputs"], [f"$(B)/{PROJECT}/driver.a", f"$(B)/{PROJECT}/driver_internalized.a"])
        self.assertEqual(archive["kv"]["p"], "AR")

        compiled = self.node(graph, "driver.cpp.pic.o")
        self.assertIn(compiled["outputs"][0], archive["inputs"])
        self.assertIn(compiled["uid"], archive["deps"])
        unpack = self.node(graph, "bundle/selected.inl")
        self.assertIn(unpack["uid"], archive["deps"])
        self.assertNotIn(unpack["uid"], compiled["deps"])
        for name in ("facade.hpp", "selected.inl"):
            included = f"$(B)/{PROJECT}/bundle/{name}"
            self.assertIn(included, archive["inputs"])
            self.assertNotIn(included, compiled["inputs"])
