import ast
import json
import typing
from types import SimpleNamespace

from tst.make.lib import MakeTest, PROJECT, nodejs_version


BUILD_METHOD = "devtools/ya/build/build_opts/distbs/__init__.py"
LINUX_TARGET = ("--target-platform=default-linux-x86_64",)
TEST_ENV = {"YA_TEST_DISABLE_FLAKE8_MIGRATIONS": "0"}
TEST_GLOBAL_FLAGS = {"TESTS_REQUESTED": "yes"}


def upstream_dist_flags(source, flags, *, use_json_cache=True):
    """Run the source-tree class with the options used for the CLI invocation."""
    module = ast.parse(source, BUILD_METHOD)
    options = next(node for node in module.body if isinstance(node, ast.ClassDef) and node.name == "BuildMethodOptions")
    constants = [node for node in module.body if isinstance(node, ast.Assign)
                 and isinstance(node.value, ast.Constant) and all(isinstance(t, ast.Name) for t in node.targets)]
    # Other classes and imports from the embedded launcher aren't needed by postprocess2.
    namespace = {"yarg": SimpleNamespace(Options=object), "typing": typing}
    exec(compile(ast.Module(body=[*constants, options], type_ignores=[]), BUILD_METHOD, "exec"), namespace)
    params = SimpleNamespace(flags=dict(flags), use_json_cache=use_json_cache, debug_options=[])
    namespace["BuildMethodOptions"](use_distbuild=True).postprocess2(params)
    return params.flags


class DistbuildFlagsTest(MakeTest):
    def dist_flags(self, flags=None):
        source = (self.root / BUILD_METHOD).read_text()
        return upstream_dist_flags(source, TEST_GLOBAL_FLAGS | (flags or {}))

    def python_test(self, directory="", macros=""):
        self.write(directory + "ya.make", f"PY3TEST()\nTEST_SRCS(test_answer.py)\n{macros}END()\n")
        self.write(directory + "test_answer.py", "def test_answer(): assert True\n")

    def graph_runner_flags(self, graph, directory=""):
        node = self.node(graph, directory + "test-results/py3test/meta.json")
        args, = [command["cmd_args"] for command in node["cmds"] if "--flags" in command["cmd_args"]]
        return [args[i + 1] for i, arg in enumerate(args) if arg == "--flags"]

    def runner_flags(self, *flags):
        return self.graph_runner_flags(self.graph("-t", *flags, env=TEST_ENV))

    def expected_runner_flags(self, global_flags, target_flags=None):
        sandbox_flags = {"FAKEID": "sandboxing", "SANDBOXING": "yes"}
        flags = sandbox_flags | (target_flags or {}) | global_flags
        return sorted(f"{key}={value}" for key, value in flags.items() if key != "CONSISTENT_DEBUG")

    def test_distbuild_flags_reach_a_python_test_runner(self):
        self.python_test()
        self.assertEqual(self.runner_flags(), self.expected_runner_flags(TEST_GLOBAL_FLAGS))
        self.assertEqual(self.runner_flags("--dist"), self.expected_runner_flags(self.dist_flags()))

    def test_distbuild_postprocessing_overrides_global_defines(self):
        self.python_test()
        flags = {"CONSISTENT_DEBUG": "no", "TS_HERMETIC": "no"}
        options = [f"-D{key}={value}" for key, value in flags.items()]
        self.assertEqual(self.runner_flags(*options), self.expected_runner_flags(TEST_GLOBAL_FLAGS | flags))
        self.assertEqual(self.runner_flags(*options, "--dist"), self.expected_runner_flags(self.dist_flags(flags)))

    def test_runner_global_flags_take_precedence_over_target_flags(self):
        self.python_test()
        conf = (self.root / "ya.conf").read_text()
        options = (*LINUX_TARGET, "-DTS_HERMETIC=no", "--target-platform-flag=TS_HERMETIC=yes",
                   "--target-platform-flag=TARGET_ONLY=yes", "--host-platform-flag=HOST_ONLY=yes")
        global_flags = {"TS_HERMETIC": "no"}
        target_flags = {"TS_HERMETIC": "yes", "TARGET_ONLY": "yes"}
        with self.subTest(source="command line"):
            self.assertEqual(self.runner_flags(*options), self.expected_runner_flags(TEST_GLOBAL_FLAGS | global_flags, target_flags))
            self.assertEqual(self.runner_flags("--dist", *options), self.expected_runner_flags(self.dist_flags(global_flags), target_flags))
        self.write_tree("ya.conf", conf + '\n[make.flags]\nCONFIG_ONLY = "config"\nTS_HERMETIC = "config"\n')
        with self.subTest(source="configuration"):
            self.assertEqual(self.runner_flags(*options, "--target-platform-flag=CONFIG_ONLY=platform"),
                             self.expected_runner_flags(TEST_GLOBAL_FLAGS | global_flags | {"CONFIG_ONLY": "config"}, target_flags))

    def native_program(self, directory="", macros=""):
        self.write(directory + "ya.make", f"PROGRAM(answer)\n{macros}SRCS(answer.cpp)\nEND()\n")
        self.write(directory + "answer.cpp", "int main() { return 0; }\n")

    def compiler_args(self, graph, directory=""):
        node = self.node(graph, directory + "answer.cpp.o")
        return [arg.replace("$(SOURCE_ROOT)", "$(S)") for command in node["cmds"] for arg in command["cmd_args"]]

    def set_make_config(self, value, root=""):
        conf = (self.root / "ya.conf").read_text()
        if "\n[make]\n" not in conf:
            conf += "\n[make]\n"
        self.write_tree("ya.conf", root + conf.replace("\n[make]\n", f"\n[make]\n{value}\n", 1))

    def test_distbuild_enables_consistent_debug_in_target_commands(self):
        self.native_program()
        option = "-DCONSISTENT_DEBUG=no"
        for flags, consistent in (
            ((option,), False),
            (("--dist", option), True),
            (("--dist", *LINUX_TARGET, "--target-platform-flag=CONSISTENT_DEBUG=no"), False),
        ):
            with self.subTest(flags=flags):
                args = self.compiler_args(self.graph(*flags))
                self.assertEqual("-fdebug-prefix-map=$(S)=/-S" in args, consistent)

    def test_go_modules_force_consistent_debug_in_their_c_commands(self):
        self.write("ya.make", "GO_LIBRARY(answer)\nCGO_SRCS(answer.go)\nSRCS(CGO_EXPORT native.c)\nEND()\n")
        self.write("answer.go", 'package answer\nimport "C"\n//export Answer\nfunc Answer() C.int { return 42 }\n')
        self.write("native.c", "int native_answer(void) { return 42; }\n")
        option = "-DCONSISTENT_DEBUG=no"
        for flags in ((), (option,), ("--dist", option)):
            with self.subTest(flags=flags):
                node = self.node(self.graph(*flags), "native.c.o")
                args = [arg.replace("$(SOURCE_ROOT)", "$(S)") for command in node["cmds"] for arg in command["cmd_args"]]
                # go.conf enables FORCE_CONSISTENT_DEBUG in the module; the global flag adds its own copy.
                self.assertEqual(args.count("-fdebug-prefix-map=$(S)=/-S"), 1 if flags == (option,) else 2)

    def test_make_config_can_select_distbuild(self):
        self.native_program(macros="""IF (CONSISTENT_DEBUG == yes)
    CFLAGS(-DCONFIGURED_DIST_FLAG)
ENDIF()
""")
        self.set_make_config("use_distbuild = true", root="use_distbuild = false\n")
        args = self.compiler_args(self.graph("-DCONSISTENT_DEBUG=no"))
        self.assertIn("-DCONFIGURED_DIST_FLAG", args)
        self.assertIn("-fdebug-prefix-map=$(S)=/-S", args)

    def test_distbuild_flags_in_a_joined_graph(self):
        self.write("ya.make", "RECURSE(py)\n")
        self.python_test("py/", f"DEPENDS({PROJECT}/web {PROJECT}/native)\n")
        self.write("web/ya.make", "TS_PACKAGE()\nEND()\n")
        self.write("web/package.json", json.dumps({
            "name": "@e2e/dist-flags", "version": "1.0.0", "files": ["src"],
            "engines": {"node": nodejs_version(self.root)},
        }))
        self.write("web/pnpm-lock.yaml", "lockfileVersion: '9.0'\nimporters:\n  .: {}\n")
        self.write("web/src/answer.ts", "export const answer = 42;\n")
        self.native_program("native/", f"RUN_PROGRAM({PROJECT}/generator OUT generated.cpp)\n")
        self.write("generator/ya.make", """PROGRAM(generator)
IF (TS_HERMETIC == yes)
    CFLAGS(-DHOST_HERMETIC)
ELSE()
    CFLAGS(-DHOST_LOCAL)
ENDIF()
SRCS(generator.cpp)
END()
""")
        self.write("generator/generator.cpp", "int main() { return 0; }\n")

        local_flags = {"CONSISTENT_DEBUG": "no"}
        dist_flags = self.dist_flags(local_flags)
        cases = (
            ((), TEST_GLOBAL_FLAGS | local_flags, {}, "-DHOST_LOCAL"),
            (("--dist",), dist_flags, {}, "-DHOST_LOCAL"),
            (("--dist", *LINUX_TARGET, "--target-platform-flag=TS_HERMETIC=no",
              "--target-platform-flag=CONSISTENT_DEBUG=no", "--host-platform-flag=TS_HERMETIC=yes"),
             dist_flags, {"TS_HERMETIC": "no", "CONSISTENT_DEBUG": "no"}, "-DHOST_HERMETIC"),
        )
        for flags, global_flags, target_flags, host_define in cases:
            graph = self.graph("-t", "-DCONSISTENT_DEBUG=no", *flags, env=TEST_ENV)
            module_flags = global_flags | target_flags
            with self.subTest(flags=flags, axis="runner"):
                self.assertEqual(self.graph_runner_flags(graph, "py/"), self.expected_runner_flags(global_flags, target_flags))
                runner = self.node(graph, "py/test-results/py3test/meta.json")
                for output in ("native/answer", "web/output.tar"):
                    self.assertIn(self.node(graph, output)["uid"], runner["deps"])
            with self.subTest(flags=flags, axis="target"):
                consistent = module_flags.get("CONSISTENT_DEBUG") == "yes"
                self.assertEqual("-fdebug-prefix-map=$(S)=/-S" in self.compiler_args(graph, "native/"), consistent)
            hermetic = module_flags.get("TS_HERMETIC") == "yes"
            for output, operation in (("pnpm-workspace.yaml", "prepare-deps"), ("output.tar", "build-package")):
                with self.subTest(flags=flags, operation=operation):
                    node = self.node(graph, "web/" + output)
                    args, = [command["cmd_args"] for command in node["cmds"] if operation in command["cmd_args"]]
                    self.assertEqual(args[args.index("--local-cli") + 1], "no" if hermetic else "yes")
                    hermetic_args = [args[i + 1] for i, arg in enumerate(args) if arg == "--hermetic-node-modules"]
                    self.assertEqual(hermetic_args, ["yes"] if hermetic else [])
            with self.subTest(flags=flags, axis="host"):
                generator = self.node(graph, "generator/generator")
                generated = self.node(graph, "native/generated.cpp")
                self.assertIn(generator["uid"], generated["deps"])
                obj = self.node(graph, "generator/generator.cpp.pic.o")
                defines = {arg for command in obj["cmds"] for arg in command["cmd_args"]
                           if arg in ("-DHOST_LOCAL", "-DHOST_HERMETIC")}
                self.assertEqual(defines, {host_define})
