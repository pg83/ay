import ast
import json
from types import SimpleNamespace

from tst.backends import ay_only
from tst.make.lib import MakeTest, PROJECT, nodejs_version


BUILD_METHOD = "devtools/ya/build/build_opts/distbs/__init__.py"
LINUX_TARGET = ("--target-platform=default-linux-x86_64",)
TEST_ENV = {"YA_TEST_DISABLE_FLAKE8_MIGRATIONS": "0"}


def upstream_dist_flags(source):
    module = ast.parse(source, BUILD_METHOD)
    options = next(node for node in module.body if isinstance(node, ast.ClassDef) and node.name == "BuildMethodOptions")
    namespace = {"yarg": SimpleNamespace(Options=object)}
    exec(compile(ast.Module(body=[options], type_ignores=[]), BUILD_METHOD, "exec"), namespace)
    params = SimpleNamespace(flags={}, use_json_cache=False)
    namespace["BuildMethodOptions"](use_distbuild=True).postprocess2(params)
    return params.flags


class DistbuildFlagsTest(MakeTest):
    def dist_flags(self):
        source = (self.root / BUILD_METHOD).read_text()
        return upstream_dist_flags(source)

    def python_test(self):
        self.write("ya.make", "PY3TEST()\nTEST_SRCS(test_answer.py)\nEND()\n")
        self.write("test_answer.py", "def test_answer(): assert True\n")

    def runner_flags(self, *flags):
        graph = self.graph("-t", *flags, env=TEST_ENV)
        node = self.node(graph, "test-results/py3test/meta.json")
        args, = [command["cmd_args"] for command in node["cmds"] if "--flags" in command["cmd_args"]]
        return [args[i + 1] for i, arg in enumerate(args) if arg == "--flags"]

    def expected_runner_flags(self, **flags):
        defaults = {"FAKEID": "sandboxing", "SANDBOXING": "yes", "TESTS_REQUESTED": "yes"}
        return sorted(f"{key}={value}" for key, value in (defaults | flags).items() if key != "CONSISTENT_DEBUG")

    def test_distbuild_flags_reach_a_python_test_runner(self):
        self.python_test()
        self.assertEqual(self.runner_flags(), self.expected_runner_flags())
        self.assertEqual(self.runner_flags("--dist"), self.expected_runner_flags(**self.dist_flags()))

    def test_distbuild_postprocessing_overrides_global_defines(self):
        self.python_test()
        flags = {"CONSISTENT_DEBUG": "no", "TS_HERMETIC": "no"}
        options = [f"-D{key}={value}" for key, value in flags.items()]
        self.assertEqual(self.runner_flags(*options), self.expected_runner_flags(**flags))
        self.assertEqual(self.runner_flags(*options, "--dist"), self.expected_runner_flags(**(flags | self.dist_flags())))

    def test_runner_global_flags_take_precedence_over_target_flags(self):
        self.python_test()
        conf = (self.root / "ya.conf").read_text()
        options = (*LINUX_TARGET, "-DTS_HERMETIC=no", "--target-platform-flag=TS_HERMETIC=yes",
                   "--target-platform-flag=TARGET_ONLY=yes", "--host-platform-flag=HOST_ONLY=yes")
        flags = {"TS_HERMETIC": "no", "TARGET_ONLY": "yes"}
        with self.subTest(source="command line"):
            self.assertEqual(self.runner_flags(*options), self.expected_runner_flags(**flags))
            self.assertEqual(self.runner_flags("--dist", *options), self.expected_runner_flags(**(flags | self.dist_flags())))
        self.write_tree("ya.conf", conf + '\n[make.flags]\nCONFIG_ONLY = "config"\nTS_HERMETIC = "config"\n')
        with self.subTest(source="configuration"):
            self.assertEqual(self.runner_flags(*options, "--target-platform-flag=CONFIG_ONLY=platform"),
                             self.expected_runner_flags(**flags, CONFIG_ONLY="config"))

    def native_program(self, directory="", macros=""):
        self.write(directory + "ya.make", f"PROGRAM(answer)\n{macros}SRCS(answer.cpp)\nEND()\n")
        self.write(directory + "answer.cpp", "int main() { return 0; }\n")

    def compiler_args(self, graph):
        node = self.node(graph, "answer.cpp.o")
        return [arg.replace("$(SOURCE_ROOT)", "$(S)") for command in node["cmds"] for arg in command["cmd_args"]]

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

    def test_make_config_can_select_distbuild(self):
        self.native_program(macros="""IF (CONSISTENT_DEBUG == yes)
    CFLAGS(-DCONFIGURED_DIST_FLAG)
ENDIF()
""")
        conf = (self.root / "ya.conf").read_text()
        if "\n[make]\n" not in conf:
            conf += "\n[make]\n"
        self.write_tree("ya.conf", "use_distbuild = false\n" + conf.replace("\n[make]\n", "\n[make]\nuse_distbuild = true\n", 1))
        args = self.compiler_args(self.graph("-DCONSISTENT_DEBUG=no"))
        self.assertIn("-DCONFIGURED_DIST_FLAG", args)
        self.assertIn("-fdebug-prefix-map=$(S)=/-S", args)

    def test_distbuild_typescript_commands_respect_target_and_host_scopes(self):
        self.write("ya.make", "RECURSE(web native)\n")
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

        cases = (
            ((), False, "-DHOST_LOCAL"),
            (("--dist",), self.dist_flags().get("TS_HERMETIC") == "yes", "-DHOST_LOCAL"),
            (("--dist", *LINUX_TARGET, "--target-platform-flag=TS_HERMETIC=no",
              "--host-platform-flag=TS_HERMETIC=yes"), False, "-DHOST_HERMETIC"),
        )
        for flags, hermetic, host_define in cases:
            graph = self.graph(*flags)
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

    @ay_only("ya executes the frontend embedded in its launcher binary")
    def test_distbuild_reads_assignments_from_the_build_method(self):
        self.python_test()
        source = """class BuildMethodOptions(yarg.Options):
    def __init__(self, use_distbuild=False):
        self.use_distbuild = use_distbuild

    def postprocess2(self, params):
        \"\"\"if self.use_distbuild:
            params.flags['DOCUMENTATION'] = 'ignored'
        \"\"\"
        if self.use_distbuild:
            params.flags[
                'E2E_ACTIVE_FLAG'
            ] = ('configured-' 'value')
        else:
            params.flags['OTHER_MODE'] = 'ignored'

    def unrelated(self, params):
        if self.use_distbuild:
            params.flags['OTHER_METHOD'] = 'ignored'
"""
        self.write_tree(BUILD_METHOD, source)
        self.assertEqual(self.runner_flags("--dist"), self.expected_runner_flags(**upstream_dist_flags(source)))
