import json

from tst.make.lib import MakeTest

LINUX = "--target-platform=default-linux-x86_64"


class UsrvUnpackGroupsTest(MakeTest):
    """_PROCESS_USRV_FILES (build/internal/plugins/uservices.py) groups the files of one
    USRV_BUILD into a single _USRV_UNPACK_TAR call when the module is a small configuration
    variable or a client, so one unpack action produces them all."""

    project_name = "taxi/uservices/gen/taxi_config/variables/answer__ay_e2e__"

    def library(self, directory, body, deps, headers=()):
        path = f"{self.project_name}/{directory}" if directory else self.project_name
        prefix = f"{directory}/" if directory else ""
        use = "".join(f'#include "{header}"\n' for header in headers)

        self.write(f"{prefix}ya.make", f"""\
LIBRARY()
NO_PLATFORM()
ADDINCL(${{ARCADIA_ROOT}}/{path} ${{ARCADIA_BUILD_ROOT}}/{path})
{body}
SRCS(use.cpp)
END()
""")
        self.write(f"{prefix}use.cpp", use + "int use() { return 42; }\n")
        self.write(f"{prefix}inputs.tar", "")
        self.write(f"{prefix}deps.json", json.dumps(deps))

        for name, includes in deps.items():
            if name.endswith((".cpp", ".hpp", ".ipp")):
                for include in includes:
                    self.write(f"{prefix}{include}", "#pragma once\n")

    def unpack_groups(self, graph, directory):
        prefix = f"$(B)/{self.project_name}/{directory}/" if directory else f"$(B)/{self.project_name}/"

        return sorted(
            sorted(output.removeprefix(prefix) for output in node["outputs"])
            for node in graph["graph"]
            if node.get("kv", {}).get("p") == "UT" and node["outputs"][0].startswith(prefix)
        )

    def unpack_node(self, graph, directory, output):
        prefix = f"$(B)/{self.project_name}/{directory}/" if directory else f"$(B)/{self.project_name}/"
        node, = (n for n in graph["graph"]
                 if n.get("kv", {}).get("p") == "UT" and prefix + output in n["outputs"])

        return node

    def test_small_variable_unpacks_its_sources_in_one_action(self):
        self.write("ya.make", "RECURSE(small large)\n")
        # A variable's facade, types and implementation share one unpack.
        self.library("small", "USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json answer.cpp answer.hpp answer.ipp)", {
            "answer.cpp": ["from_cpp.h"], "answer.hpp": ["from_hpp.h"], "answer.ipp": [],
        }, ("answer.hpp", "answer.ipp"))
        # Six documented files are not a small variable any more: every file keeps its action.
        self.library("large", "USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json answer.cpp answer.hpp)", {
            "answer.cpp": [], "answer.hpp": [], "a.hpp": [], "b.hpp": [], "c.hpp": [], "d.hpp": [],
        }, ("answer.hpp",))

        graph = self.graph(LINUX, "-k")
        self.assertEqual(self.unpack_groups(graph, "small"), [["answer.cpp", "answer.hpp", "answer.ipp"]])
        self.assertEqual(self.unpack_groups(graph, "large"), [["answer.cpp"], ["answer.hpp"]])

    def test_grouped_action_induces_the_headers_of_every_file(self):
        self.library("", "USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json answer.cpp answer.hpp)", {
            "answer.cpp": ["from_cpp.h"], "answer.hpp": ["from_hpp.h"],
        }, ("answer.hpp",))

        graph = self.graph(LINUX, "-k")
        self.assertEqual(self.unpack_groups(graph, ""), [["answer.cpp", "answer.hpp"]])
        node = self.unpack_node(graph, "", "answer.cpp")
        compiled = self.node(graph, "answer.cpp.o")
        self.assertIn(node["uid"], compiled["deps"])
        self.assertEqual(sorted(path for path in compiled["inputs"] if path.endswith(".h")), [
            f"$(S)/{self.project_name}/from_cpp.h", f"$(S)/{self.project_name}/from_hpp.h",
        ])

    def test_noauto_files_keep_an_action_of_their_own(self):
        self.library("", "USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json answer.cpp answer.hpp OUT_NOAUTO extra.hpp)", {
            "answer.cpp": [], "answer.hpp": [], "extra.hpp": [],
        }, ("answer.hpp", "extra.hpp"))

        graph = self.graph(LINUX, "-k")
        self.assertEqual(self.unpack_groups(graph, ""), [["answer.cpp", "answer.hpp"], ["extra.hpp"]])


    def test_generated_header_of_the_group_reaches_the_compile(self):
        # The documented dependencies are include paths, resolved through the include roots
        # of the module: a generated neighbour is found under ${ARCADIA_BUILD_ROOT}.
        project = self.project_name
        self.write("ya.make", f"""\
LIBRARY()
NO_PLATFORM()
ADDINCL(${{ARCADIA_BUILD_ROOT}}/{project}/src)
USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json src/answer/component.cpp src/answer/definitions.hpp)
END()
""")
        self.write("inputs.tar", "")
        self.write("deps.json", json.dumps({
            "src/answer/component.cpp": ["answer/definitions.hpp"],
            "src/answer/definitions.hpp": [],
        }))

        graph = self.graph(LINUX, "-k")
        compiled = self.node(graph, "_/src/answer/component.cpp.o")
        header = f"$(B)/{project}/src/answer/definitions.hpp"
        self.assertIn(header, compiled["inputs"])


    def test_generated_sources_of_a_client_module_shape(self):
        # The shape a generated client has: arcadia-relative file names, so the unpack lays
        # them under the build directory of the module twice, and the include roots and the
        # source directory point at that path.
        project = self.project_name
        files = [f"{project}/src/answer/{name}" for name in
                 ("component.cpp", "component.hpp", "definitions.hpp", "all_definitions_fwd.hpp")]

        self.write("ya.make", f"""\
LIBRARY()
NO_PLATFORM()
USRV_BUILD(
    FROM inputs.tar
    DEPS_FILE deps.json
{chr(10).join('    ' + file for file in files)}
)
ADDINCL(
    ${{CMAKE_CURRENT_BINARY_DIR}}/{project}/src
    GLOBAL ${{CMAKE_CURRENT_BINARY_DIR}}/{project}/src
)
SRCDIR(
    ${{CMAKE_CURRENT_BINARY_DIR}}/{project}/src
)
END()
""")
        self.write("inputs.tar", "")
        self.write("deps.json", json.dumps({
            files[0]: ["answer/component.hpp", "answer/definitions.hpp"],
            files[1]: ["answer/all_definitions_fwd.hpp"],
            files[2]: [],
            files[3]: [],
        }))

        graph = self.graph(LINUX, "-k")
        compiled = self.node(graph, f"_/{project}/src/answer/component.cpp.o")
        generated = [f"$(B)/{project}/{project}/src/answer/{name}"
                     for name in ("all_definitions_fwd.hpp", "component.hpp", "definitions.hpp")]
        self.assertEqual(sorted(path for path in compiled["inputs"] if path.endswith(".hpp")), generated)

    def test_declared_header_of_a_peer_puts_the_variable_parsers_on_the_link(self):
        # One unpack makes every file of the variable, and the union of their documented
        # dependencies is induced by each of its outputs, so a header of a peer that
        # includes the facade takes the parsers along: ya puts them on the link of the
        # consumer, through the declared header of the peer (EDT_Search).
        project = self.project_name
        var = f"{project}/var"
        names = ("V.hpp", "V.types.hpp", "V.types_parsers.ipp")
        files = [f"{var}/include/taxi_config/variables/{name}" for name in names] + [f"{var}/src/taxi_config/variables/V.cpp"]
        deps = {file: [] for file in files}
        deps[files[0]] = ["taxi_config/variables/V.types.hpp"]
        deps[files[3]] = ["taxi_config/variables/V.hpp", "taxi_config/variables/V.types_parsers.ipp"]
        self.write("var/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
USRV_BUILD(
    FROM inputs.tar
    DEPS_FILE deps.json
{chr(10).join('    ' + file for file in files)}
)
ADDINCL(
    GLOBAL ${{CMAKE_CURRENT_BINARY_DIR}}/{var}/include
)
SRCDIR(
    ${{CMAKE_CURRENT_BINARY_DIR}}/{var}/src
)
END()
""")
        self.write("var/inputs.tar", "")
        self.write("var/deps.json", json.dumps(deps))
        self.write("lib/ya.make", f"LIBRARY()\nNO_PLATFORM()\nPEERDIR({var})\nSRCS(lib.cpp lib.hpp)\nEND()\n")
        self.write("lib/lib.hpp", "#include <taxi_config/variables/V.hpp>\n")
        self.write("lib/lib.cpp", "int lib;\n")
        self.write("ya.make", f"PROGRAM(driver)\nNO_PLATFORM()\nSRCS(main.cpp)\nPEERDIR({project}/lib)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")

        graph = self.graph(LINUX, "-k")
        parsers = f"$(B)/{var}/{files[2]}"
        unpack = self.node(graph, f"var/{files[2]}")
        link = self.node(graph, "driver")
        self.assertIn(parsers, link["inputs"])
        self.assertIn(unpack["uid"], link["deps"])
        archive = self.node(graph, f"lib/libvariables-answer__ay_e2e__-lib.a")
        self.assertNotIn(parsers, archive["inputs"])


class UsrvClientUnpackGroupsTest(UsrvUnpackGroupsTest):
    """A client groups its headers by the dependencies the document gives them."""

    project_name = "taxi/uservices/gen/clients/answer__ay_e2e__"

    def test_client_headers_group_by_their_documented_dependencies(self):
        self.library("", "USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json first.hpp second.hpp other.hpp answer.cpp)", {
            "first.hpp": ["shared.h"], "second.hpp": ["shared.h"], "other.hpp": ["own.h"],
            "answer.cpp": [], "sixth.hpp": [],
        }, ("first.hpp", "second.hpp", "other.hpp"))

        graph = self.graph(LINUX, "-k")
        self.assertEqual(self.unpack_groups(graph, ""),
                         [["answer.cpp"], ["first.hpp", "second.hpp"], ["other.hpp"]])

    def test_small_variable_unpacks_its_sources_in_one_action(self):
        self.skipTest("the grouping of a small variable belongs to the taxi_config path")

    def test_grouped_action_induces_the_headers_of_every_file(self):
        self.skipTest("a client groups its headers by their dependencies, not all of them")

    def test_noauto_files_keep_an_action_of_their_own(self):
        self.skipTest("checked for a small variable")

    def test_generated_header_of_the_group_reaches_the_compile(self):
        self.skipTest("checked for a small variable")

    def test_generated_sources_of_a_client_module_shape(self):
        self.skipTest("checked for a small variable")

    def test_declared_header_of_a_peer_puts_the_variable_parsers_on_the_link(self):
        self.skipTest("checked for a small variable")
