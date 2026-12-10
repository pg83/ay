import re

from tst.make.lib import MakeTest, PROJECT, plain_stderr


LINUX = "--target-platform=default-linux-x86_64"


class RunConfiguredOutputsTest(MakeTest):
    def configure_command(self, name, replacements, extensions=""):
        config = "build/ymake.core.conf"
        text = (self.root / config).read_text()
        start = text.index("    .CMD=", text.index(f"macro {name}("))
        end = text.index("\n", start)
        command = text[start:end]
        for before, after in replacements:
            self.assertEqual(command.count(before), 1)
            command = command.replace(before, after)
        text = text[:start] + command + text[end:]
        if extensions:
            library = "module LIBRARY: _LIBRARY {"
            self.assertIn(library, text)
            text = text.replace(library, library + f"\n    .EXTS={extensions}", 1)
        self.write_tree(config, text)

    def library(self, body):
        self.write("ya.make", "LIBRARY(answer)\nNO_PLATFORM()\n" + body + "\nEND()\n")

    def tool(self, body):
        self.write("tool/ya.make", "PROGRAM(generator)\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        self.write("tool/main.cpp", "#include <fstream>\nint main(int argc, char** argv) {\n" + body + "\n}\n")
        return f"{PROJECT}/tool"

    def paths(self, *outputs):
        return [f"$(B)/{PROJECT}/{output}" for output in outputs]

    def rooted(self, text):
        return text.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")

    def assert_compiles(self, graph, producer, name):
        compiled = self.node(graph, name + ".o")
        self.assertIn(self.paths(name)[0], compiled["inputs"])
        self.assertIn(producer["uid"], compiled["deps"])

    def test_constant_output_without_output_keywords(self):
        self.configure_command("RUN_PYTHON3", [
            ("${hide;output:OUT}", '${hide;output:OUT} ${hide;output:"receipt.cpp"}'),
        ])
        self.library("RUN_PYTHON3(generate.py)")
        self.write("generate.py", 'from pathlib import Path\nPath("receipt.cpp").write_text("int receipt;\\n")\n')

        graph = self.graph(LINUX)
        action = self.node(graph, "receipt.cpp")
        self.assertEqual(action["outputs"], self.paths("receipt.cpp"))
        self.assert_compiles(graph, action, "receipt.cpp")

    def test_output_is_derived_from_the_input_name(self):
        self.configure_command("RUN_PYTHON3", [
            ("${hide;output:OUT}", "${hide;output;pre=generated-;suf=.cpp:IN} ${hide;output:OUT}"),
        ])
        self.library("RUN_PYTHON3(generate.py report.data IN report.data)")
        self.write("report.data", "int report;\n")
        self.write("generate.py", """\
import sys
from pathlib import Path
source = Path(sys.argv[1])
Path("generated-" + source.name + ".cpp").write_bytes(source.read_bytes())
""")

        graph = self.graph(LINUX)
        action = self.node(graph, "generated-report.data.cpp")
        self.assertEqual(action["outputs"], self.paths("generated-report.data.cpp"))
        self.assertIn(f"$(S)/{PROJECT}/report.data", action["inputs"])
        self.assert_compiles(graph, action, "generated-report.data.cpp")

    def test_main_output_from_a_module_variable_keeps_archive_order(self):
        self.configure_command("RUN_PROGRAM", [
            ("${hide;output:OUT}", '${hide;output:OUT} ${hide;main;output:RECEIPT} '
             '${hide;noauto;output:"quiet.cpp"} ${hide;main;output:"extra.member"}'),
        ], extensions=".a .o .member")
        tool = self.tool("""\
    for (auto file : {"first.member", "last.member", "audit.member", "extra.member", "quiet.cpp"}) {
        std::ofstream(file) << "int generated;\\n";
    }
""")
        self.library(f"""\
SET(RECEIPT audit.member)
RUN_PROGRAM({tool} OUT last.member quiet.cpp first.member quiet.cpp)
RESOURCE(quiet.cpp /quiet)
""")

        graph = self.graph(LINUX)
        action = self.node(graph, "audit.member")
        self.assertEqual(action["outputs"], self.paths("audit.member", "last.member", "quiet.cpp", "first.member", "extra.member"))
        archive = self.node(graph, "libanswer.a")
        args = list(map(self.rooted, archive["cmds"][0]["cmd_args"]))
        self.assertEqual(args[-4:], self.paths("last.member", "first.member", "audit.member", "extra.member"))
        self.assertIn(action["uid"], archive["deps"])
        resource, = [node for node in graph["graph"]
                     if any("/build/scripts/objcopy.py" in arg for cmd in node["cmds"] for arg in cmd["cmd_args"])
                     and self.paths("quiet.cpp")[0] in node["inputs"]]
        self.assertIn(action["uid"], resource["deps"])
        self.assertIn(self.paths("audit.member")[0], resource["inputs"])
        self.assertFalse(any(self.paths("quiet.cpp.o")[0] in node["outputs"] for node in graph["graph"]))

    def test_argument_outputs_precede_selected_recipe_outputs(self):
        self.configure_command("RUN_PYTHON3", [
            ("$Args", '${hide;output:"receipt.cpp"} $Args'),
            ("${hide;output:OUT} ${hide;noauto;output:OUT_NOAUTO}",
             "${hide;noauto;output:OUT_NOAUTO} $IF(${parse_bool:EXTRA_OUTPUTS} THEN ${hide;output:OUT})"),
        ])
        self.library("""\
SET(EXTRA_OUTPUTS no)
RUN_PYTHON3(generate.py west.cpp unlisted.cpp.raw east.cpp OUT east.cpp absent.cpp west.cpp unlisted.cpp
            OUT_NOAUTO quiet.cpp STDOUT console.cpp)
""")
        self.write("generate.py", """\
import sys
from pathlib import Path
for file in (sys.argv[1], sys.argv[3], "receipt.cpp", "quiet.cpp"):
    Path(file).write_text("static int generated;\\n")
print("int from_stdout;")
""")

        graph = self.graph(LINUX)
        action = self.node(graph, "console.cpp")
        self.assertEqual(action["outputs"], self.paths("west.cpp", "east.cpp", "receipt.cpp", "quiet.cpp", "console.cpp"))
        west, east = self.paths("west.cpp", "east.cpp")
        argv = action["cmds"][0]["cmd_args"]
        self.assertEqual(list(map(self.rooted, argv[2:])), [west, "unlisted.cpp.raw", east])

    def test_argument_outputs_follow_the_main_output_first_order(self):
        # An argument names an output by its coordinate, the place the output took when the
        # command collected it (TCommands::Preevaluate, devtools/ymake/command_store.cpp),
        # and the evaluator reads that place in OUTPUT (TCommands::EvalConst), which
        # TMakeCommand::MineInputsAndOutputs (devtools/ymake/mkcmd.cpp) fills with the node itself
        # first: the main output FindMainElemOrDefault (devtools/ymake/model/action_graph.cpp)
        # picks, then the other outputs in the order they were collected.
        self.configure_command("RUN_PYTHON3", [
            ("${hide;output:OUT}", "${hide;output:OUT} ${hide;main;output:RECEIPT}"),
        ])
        self.library("""\
SET(RECEIPT receipt.cpp)
RUN_PYTHON3(generate.py west.cpp east.cpp OUT west.cpp east.cpp)
""")
        self.write("generate.py", """\
import sys
from pathlib import Path
for file in (*sys.argv[1:], "receipt.cpp"):
    Path(file).write_text("static int generated;\\n")
""")

        graph = self.graph(LINUX)
        action = self.node(graph, "receipt.cpp")
        self.assertEqual(action["outputs"], self.paths("receipt.cpp", "west.cpp", "east.cpp"))
        argv = action["cmds"][0]["cmd_args"]
        self.assertEqual(list(map(self.rooted, argv[2:])), self.paths("receipt.cpp", "west.cpp"))

    def test_configured_secondary_collision_rejects_the_whole_group(self):
        self.configure_command("RUN_PYTHON3", [
            ("${hide;output:OUT}",
             "$IF(${parse_bool:DECLARE_OPTIONAL} THEN ${hide;output:OUT}) "
             "$IF(${parse_bool:DECLARE_RECEIPT} THEN ${hide;noauto;output:RECEIPT})"),
        ])
        self.library("""\
SET(DECLARE_OPTIONAL no)
SET(DECLARE_RECEIPT yes)
SET(RECEIPT reserved.cpp)
COPY_FILE(seed.in reserved.cpp AUTO)
COPY_FILE(seed.in unused.cpp AUTO)
RUN_PYTHON3(generate.py OUT unused.cpp absent.cpp STDOUT recovered.cpp)
COPY_FILE(seed.in recovered.cpp AUTO)
""")
        self.write("seed.in", "static int copied;\n")
        self.write("generate.py", "raise AssertionError('the colliding action must be skipped')\n")

        result = self.make(LINUX, "-k")
        errors = re.findall(r"\$B/[^\s]+ was already added in this project", plain_stderr(result))
        self.assertEqual(errors, [f"$B/{PROJECT}/reserved.cpp was already added in this project"])
        graph = self.read_graph(result)
        for path in ("reserved.cpp", "unused.cpp", "recovered.cpp"):
            with self.subTest(path=path):
                copied = self.node(graph, path)
                self.assertEqual(copied["outputs"], self.paths(path))
                self.assertIn(f"$(S)/{PROJECT}/seed.in", copied["inputs"])
                self.assert_compiles(graph, copied, path)
        self.assertFalse(any(self.paths("absent.cpp")[0] in node["outputs"] for node in graph["graph"]))

    def test_unselected_stdout_does_not_redirect_another_output(self):
        self.configure_command("RUN_PYTHON3", [
            ("${stdout;output:STDOUT}", "$IF(${parse_bool:REDIRECT} THEN ${stdout;output:STDOUT})"),
        ])
        self.library("""\
SET(REDIRECT no)
RUN_PYTHON3(generate.py OUT value.cpp STDOUT value.cpp)
""")
        self.write("generate.py", 'from pathlib import Path\nPath("value.cpp").write_text("int value;\\n")\n')

        graph = self.graph(LINUX)
        action = self.node(graph, "value.cpp")
        self.assertEqual(action["outputs"], self.paths("value.cpp"))
        self.assertFalse(action["cmds"][0].get("stdout"))
        self.assert_compiles(graph, action, "value.cpp")

    def test_standard_program_arguments_and_noauto_routes(self):
        tool = self.tool("""\
    std::ofstream(std::string(argv[1]).substr(8)) << "int first;\\n";
    std::ofstream(std::string(argv[2]).substr(6)) << "int second;\\n";
    std::ofstream(argv[3]) << "int skipped;\\n";
    std::ofstream(argv[4]) << "int explicit_path;\\n";
""")
        self.library(f"""\
RUN_PROGRAM({tool} --write=second.cpp label=first.cpp quiet.cpp ${{BINDIR}}/explicit.cpp
            OUT first.cpp second.cpp ${{BINDIR}}/explicit.cpp OUT_NOAUTO quiet.cpp)
""")

        graph = self.graph(LINUX)
        action = self.node(graph, "second.cpp")
        self.assertEqual(action["outputs"], self.paths("second.cpp", "first.cpp", "quiet.cpp", "explicit.cpp"))
        second, first, quiet, explicit = action["outputs"]
        self.assertEqual(list(map(self.rooted, action["cmds"][0]["cmd_args"][1:])),
                         [f"--write={second}", f"label={first}", quiet, explicit])
        for path in ("first.cpp", "second.cpp", "explicit.cpp"):
            self.assert_compiles(graph, action, path)
        self.assertFalse(any(self.paths("quiet.cpp.o")[0] in node["outputs"] for node in graph["graph"]))
