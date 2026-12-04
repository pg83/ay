import json
import re
import tomllib

from tst.make.lib import MakeTest


JAVA_CONF = "build/conf/java.conf"
LATEST_VERSION = r"(?m)^JDK_LATEST_VERSION[ \t]*=[ \t]*([^\s#]+)"
LATEST_PEER = r"(?m)^JDK_LATEST_PEERDIR[ \t]*=.*$"


class JavaStyleJdkTest(MakeTest):
    maxDiff = None

    def library(self, directory="", extra=""):
        self.write(f"{directory}ya.make", f"JAVA_LIBRARY(answer)\nJDK_VERSION(21)\n{extra}JAVA_SRCS(Answer.java)\nEND()\n")
        self.write(f"{directory}Answer.java", "public class Answer {}\n")

    def configure_latest(self, version, peer=None):
        config = (self.root / JAVA_CONF).read_text()
        config, count = re.subn(LATEST_VERSION, f"JDK_LATEST_VERSION={version}", config)
        self.assertEqual(count, 1)
        if peer is not None:
            config, count = re.subn(LATEST_PEER, f"JDK_LATEST_PEERDIR={peer}", config)
            self.assertEqual(count, 1)
        self.write_tree(JAVA_CONF, config)

    def jdk_peer(self, directory, name):
        self.write(f"{directory}/ya.make", f"""RESOURCES_LIBRARY()
DECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE_BY_JSON({name} jdk.json)
SET_RESOURCE_URI_FROM_JSON(WITH_{name}_URI jdk.json)
IF (WITH_{name}_URI)
    DECLARE_EXTERNAL_RESOURCE(WITH_{name} ${{WITH_{name}_URI}})
ENDIF()
END()
""")
        self.write(f"{directory}/jdk.json", (self.root / "build/platform/java/jdk/jdk26/jdk.json").read_text())
        return f"{self.project_name}/{directory}"

    def graph_with_style(self, *flags):
        result = self.make("-t", "--add-modules-to-results", *flags)
        self.assertEqual(result.returncode, 0, result.stderr)
        graph = json.loads(result.stdout)
        self.assertTrue(graph["result"])
        return graph

    @property
    def build_root(self):
        return "$(BUILD_ROOT)" if self.backend == "ya" else "$(B)"

    @property
    def source_root(self):
        return "$(SOURCE_ROOT)" if self.backend == "ya" else "$(S)"

    def resource(self, graph, name, *, test_tool=False):
        if self.backend == "ay":
            return f"$({name})" if test_tool else f"$(B)/resources/{name}"
        patterns = [entry["pattern"] for entry in graph["conf"]["resources"] if entry["pattern"].startswith(name + "-")]
        self.assertEqual(len(patterns), 1, (name, patterns))
        return f"$({patterns[0]})"

    def producer(self, graph, output):
        producers = [node for node in graph["graph"] if output in node["outputs"]]
        self.assertEqual(len(producers), 1, output)
        return producers[0]

    def assert_compiler_jdk(self, graph, directory=""):
        jar = self.producer(graph, f"{self.build_root}/{self.project_name}/{directory}answer.jar")
        javacs = [arg for cmd in jar["cmds"] for arg in cmd["cmd_args"] if arg.endswith("/bin/javac")]
        self.assertEqual(javacs, [self.resource(graph, "JDK21") + "/bin/javac"])

    def assert_global_resources(self, graph, args, resources):
        self.assertEqual([args[i + 1] for i, arg in enumerate(args) if arg == "--global-resource"], sorted(
            f"{name}_RESOURCE_GLOBAL::{self.resource(graph, name)}" for name in resources
        ))

    def assert_style(self, graph, selected, *peers, directory="", system_jdk=None):
        project = f"{self.project_name}/{directory}".rstrip("/")
        build = f"{self.build_root}/{project}"
        work = build + "/test-results/java_style"
        srclist = build + "/lint-java.srclst"
        migrations = self.source_root + "/build/rules/jstyle/migrations.yaml"
        node = self.producer(graph, work + "/meta.json")
        commands = [cmd["cmd_args"] for cmd in node["cmds"] if "run_javastyle" in cmd["cmd_args"]]
        self.assertEqual(len(commands), 1)
        args = commands[0]
        jdk = system_jdk if system_jdk is not None else self.resource(graph, selected)
        runner = self.resource(graph, "TEST_TOOL_HOST", test_tool=True) + "/test_tool"
        runner_lib = self.resource(graph, "JSTYLE_LIB", test_tool=True)
        use_server = tomllib.loads((self.root / "ya.conf").read_text()).get("use_jstyle_server")
        with self.subTest(check="style argv"):
            self.assertEqual(args[args.index("run_javastyle") - 1:], [
                runner, "run_javastyle", "--source-root", self.source_root,
                "--trace-path", work + "/ytest.report.trace", "--out-path", work + "/testing_out_stuff",
                "--java", jdk + "/bin/java", "--runner-lib-path", runner_lib,
                "--config-xml", "/yandex_checks_extended.xml", "--verbose", "--modulo", "1", "--modulo-index", "0",
                *(["--use-jstyle-server"] if use_server else []),
                "--jstyle-migrations", migrations, srclist + "::" + self.source_root, "--ya-end-command-file",
            ])

        resources = ["YMAKE_PYTHON3"]
        if system_jdk is None:
            resources += ["JDK21", "WITH_JDK21", "JDK_DEFAULT", "WITH_JDK"]
        for name in peers:
            resources += [name, "WITH_" + name]
        with self.subTest(check="peer resources"):
            self.assert_global_resources(graph, args, resources)

        with self.subTest(check="runtime dependencies"):
            self.assertCountEqual(node["inputs"], [srclist, f"{self.source_root}/{project}", migrations])
            expected = [(self.build_root + "/common_test.context",), (build + "/answer.jar", build + "/answer-sources.jar", srclist)]
            if self.backend == "ay":
                expected += [(self.resource(graph, name),) for name in resources]
            outputs = {dep["uid"]: tuple(dep["outputs"]) for dep in graph["graph"]}
            self.assertCountEqual([outputs[uid] for uid in node["deps"]], expected)

    def generator(self):
        self.write("generator/ya.make", "JAVA_LIBRARY(generator)\nJDK_VERSION(11)\nNO_LINT()\nJAVA_SRCS(Generator.java)\nEND()\n")
        self.write("generator/Generator.java", "public class Generator {}\n")

    def generated_library(self, directory, before, after):
        self.write(f"{directory}/ya.make", f"""JAVA_LIBRARY(answer)
{before}RUN_JAVA_PROGRAM(Generator CLASSPATH {self.project_name}/generator OUT Generated.java)
JAVA_SRCS(Generated.java)
CHECK_JAVA_DEPS(yes)
{after}END()
""")

    def assert_generated_suites(self, graph, directory, version, latest, *extra_resources):
        project = f"{self.project_name}/{directory}"
        resources = {"JDK_DEFAULT", "WITH_JDK", "YMAKE_PYTHON3", *extra_resources}
        for jdk in (version, latest):
            resources.update((f"JDK{jdk}", f"WITH_JDK{jdk}"))
        for suite, command in (
            ("java_style", "run_javastyle"),
            (f"{self.project_name}-{directory}-dependencies", "run_classpath_clash"),
        ):
            with self.subTest(module=directory, suite=suite):
                node = self.producer(graph, f"{self.build_root}/{project}/test-results/{suite}/meta.json")
                commands = [cmd["cmd_args"] for cmd in node["cmds"] if command in cmd["cmd_args"]]
                self.assertEqual(len(commands), 1)
                args = commands[0]
                self.assert_global_resources(graph, args, resources)
                if command == "run_javastyle":
                    self.assertEqual(args[args.index("--java") + 1], self.resource(graph, f"JDK{latest}") + "/bin/java")

    def test_java_checks_use_the_final_generator_jdk_peers(self):
        latest = re.search(LATEST_VERSION, (self.root / JAVA_CONF).read_text())[1]
        self.write("ya.make", "RECURSE(early late explicit declared)\n")
        self.write("runtime.inc", "DEFAULT_JDK_VERSION(21)\n")
        self.generator()
        include = f"INCLUDE(${{ARCADIA_ROOT}}/{self.project_name}/runtime.inc)\n"
        self.generated_library("early", include, "")
        self.generated_library("late", "", include)
        self.generated_library("explicit", "", "JDK_VERSION(22)\n")
        self.generated_library("declared", "PEERDIR(build/platform/java/jdk/jdk17)\n", include)

        graph = self.graph_with_style()
        self.producer(graph, f"{self.build_root}/{self.project_name}/generator/generator.jar")
        self.assert_generated_suites(graph, "early", "21", latest)
        self.assert_generated_suites(graph, "late", "21", latest)
        self.assert_generated_suites(graph, "explicit", "22", latest)
        self.assert_generated_suites(graph, "declared", "21", latest, "JDK17", "WITH_JDK17")

    def test_java_checks_use_the_configured_generator_peer_with_legacy_style_jdk(self):
        self.configure_latest("26")
        config = (self.root / JAVA_CONF).read_text()
        start = config.index("macro _DO_2_RUN_JAR_PROGRAM(")
        command = config.index("\n    .PEERDIR=", start)
        end = config.index("\n", command + 1)
        self.write_tree(JAVA_CONF, config[:start] + "AY_GENERATOR_PEER=\n" + config[start:end] + " $AY_GENERATOR_PEER" + config[end:])
        self.write("ya.make", "RECURSE(client)\n")
        self.generator()
        for directory in ("initial", "selected"):
            self.write(f"{directory}/ya.make", f"""RESOURCES_LIBRARY()
DECLARE_EXTERNAL_RESOURCE(GENERATOR_{directory.upper()} sbr:12507891)
END()
""")
        self.generated_library(
            "client",
            f"SET(AY_GENERATOR_PEER {self.project_name}/initial)\n",
            f"DEFAULT_JDK_VERSION(21)\nSET(AY_GENERATOR_PEER {self.project_name}/selected)\n",
        )

        graph = self.graph_with_style()
        self.assert_generated_suites(graph, "client", "21", "26", "GENERATOR_SELECTED")

    def test_active_configuration(self):
        version = re.search(LATEST_VERSION, (self.root / JAVA_CONF).read_text())[1]
        self.library()
        graph = self.graph_with_style()
        self.assert_compiler_jdk(graph)
        self.assert_style(graph, "JDK" + version, "JDK" + version)

    def test_legacy_configuration(self):
        self.configure_latest("26")
        self.library()
        graph = self.graph_with_style()
        self.assert_compiler_jdk(graph)
        self.assert_style(graph, "JDK26", "JDK26")

    def test_conditional_latest_configuration(self):
        config = (self.root / JAVA_CONF).read_text()
        config, count = re.subn(LATEST_VERSION, r'''\g<0>
when ($AY_LEGACY_STYLE_JDK == "yes") {
    JDK_LATEST_VERSION=26
}''', config)
        self.assertEqual(count, 1)
        self.write_tree(JAVA_CONF, config)
        self.library()
        graph = self.graph_with_style("-DAY_LEGACY_STYLE_JDK=yes")
        self.assert_style(graph, "JDK26", "JDK26")

    def test_global_and_module_latest_version(self):
        self.write("ya.make", "RECURSE(global module)\n")
        self.library("global/")
        self.library("module/", "SET(JDK_LATEST_VERSION 24)\nPEERDIR(build/platform/java/jdk/jdk24)\n")
        graph = self.graph_with_style("-DJDK_LATEST_VERSION=25")
        with self.subTest(module="global"):
            self.assert_compiler_jdk(graph, "global/")
            self.assert_style(graph, "JDK25", "JDK25", directory="global/")
        with self.subTest(module="module"):
            self.assert_compiler_jdk(graph, "module/")
            self.assert_style(graph, "JDK24", "JDK24", "JDK25", directory="module/")

    def test_configured_peer_supplies_style_executable(self):
        peer = self.jdk_peer("style-jdk", "JDK26_CUSTOM")
        self.configure_latest("26", peer)
        self.library()
        graph = self.graph_with_style()
        self.assert_compiler_jdk(graph)
        self.assert_style(graph, "JDK26_CUSTOM", "JDK26_CUSTOM")

    def test_global_and_module_peerdir_overrides(self):
        global_peer = self.jdk_peer("flag-jdk", "JDK26_FLAG")
        module_peer = self.jdk_peer("module-jdk", "JDK26_MODULE")
        self.write("ya.make", "RECURSE(global module)\n")
        self.library("global/")
        self.library("module/", f"SET(JDK_LATEST_PEERDIR {module_peer})\n")
        graph = self.graph_with_style("-DJDK_LATEST_VERSION=26", f"-DJDK_LATEST_PEERDIR={global_peer}")
        with self.subTest(module="global"):
            self.assert_style(graph, "JDK26_FLAG", "JDK26_FLAG", directory="global/")
        with self.subTest(module="module"):
            self.assert_style(graph, "JDK26_MODULE", "JDK26_MODULE", directory="module/")

    def test_empty_latest_version_uses_default_resource(self):
        self.library()
        graph = self.graph_with_style("-DJDK_LATEST_VERSION=", "-DJDK_LATEST_PEERDIR=build/platform/java/jdk/jdk26")
        self.assert_compiler_jdk(graph)
        self.assert_style(graph, "JDK_DEFAULT", "JDK26")

    def test_system_jdk_overrides_the_style_executable(self):
        version = re.search(LATEST_VERSION, (self.root / JAVA_CONF).read_text())[1]
        self.library()
        jdk = "/opt/java"
        graph = self.graph_with_style(f"-DUSE_SYSTEM_JDK={jdk}")
        self.assert_style(graph, None, "JDK" + version, system_jdk=jdk)

    def test_requires_a_unique_versioned_resource(self):
        peer = self.jdk_peer("style-jdk", "JDK26_CUSTOM")
        self.configure_latest("26", peer)
        self.library(extra="PEERDIR(build/platform/java/jdk/jdk26)\n")
        result = self.make("-t")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Found several jdk resources of the same version", result.stderr)

    def test_disabled_lint_has_no_style_peer_or_suite(self):
        peer = self.jdk_peer("style-jdk", "JDK26_DISABLED")
        self.configure_latest("26")
        self.write("ya.make", "RECURSE(enabled disabled level)\n")
        self.library("enabled/", f"PEERDIR({self.project_name}/disabled {self.project_name}/level)\n")
        peer_override = f"SET(JDK_LATEST_PEERDIR {peer})\n"
        self.library("disabled/", peer_override + "NO_LINT()\n")
        self.library("level/", peer_override + "LINT(none)\n")
        graph = self.graph_with_style()
        self.assert_compiler_jdk(graph, "disabled/")
        self.assert_compiler_jdk(graph, "level/")
        suites = [args[args.index("--project-path") + 1] for node in graph["graph"] for cmd in node["cmds"]
                  if "run_javastyle" in (args := cmd["cmd_args"])]
        self.assertEqual(suites, [f"{self.project_name}/enabled"])
        if self.backend == "ya":
            self.assertFalse(any("JDK26_DISABLED" in entry["pattern"] for entry in graph["conf"]["resources"]))
        else:
            self.assertFalse(any("JDK26_DISABLED" in output for node in graph["graph"] for output in node["outputs"]))
