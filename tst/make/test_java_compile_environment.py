import re

from tst.make.lib import MakeTest


JAVA_CONF = "build/conf/java.conf"
BUILD_CWD = "${cwd:ARCADIA_BUILD_ROOT} "
COMPILE_KT = "COMPILE_KT= \\\n    " + BUILD_CWD
JAVAC_HELPER = "macro _JAVAC_RUN_HELPER(JAVAC_CMD_WITH_ARGS...) {\n    .CMD=" + BUILD_CWD
COMPILE_EXTERNAL = "COMPILE_JAVA=" + BUILD_CWD
LOCALE = '${env:"LC_ALL=en_US.UTF-8"} '
DAEMON_ENV = "$_YA_JAVAC_DAEMON_ENV__NO_UID__ "
DAEMON = {"YA_JAVAC_DAEMON": "1", "YA_JAVAC_DAEMON_HOME": "$(SHALLOW_ROOT)"}


class JavaCompileEnvironmentTest(MakeTest):
    def library(self, directory="", *, kapt=False, jdk=17, extra=""):
        prefix = directory + "/" if directory else ""
        sources = "Example.java"
        kotlin = ""
        if kapt:
            sources += " Example.kt"
            kotlin = "WITH_KOTLIN()\nWITH_KAPT()\n"
            self.write(prefix + "Example.kt", "class KotlinExample\n")
        self.write(prefix + "ya.make", (
            f"JAVA_LIBRARY(answer)\nJDK_VERSION({jdk})\n{kotlin}JAVA_SRCS({sources})\n{extra}END()\n"
        ))
        self.write(prefix + "Example.java", "public class Example {}\n")

    def external_library(self):
        self.write("external/ya.make", "EXTERNAL_JAVA_LIBRARY()\nJDK_VERSION(17)\nSRCS(External.java)\nEND()\n")
        self.write("external/External.java", "public class External {}\n")

    def compilers(self):
        self.write("ya.make", "RECURSE(mixed java)\n")
        self.library("mixed", kapt=True)
        self.library("java", extra=f"PEERDIR({self.project_name}/external)\n")
        self.external_library()

    def compile_command(self, node, compiler):
        def has_script(args, script):
            return any(arg.endswith(f"/build/scripts/{script}.py") for arg in args)

        def matches(args):
            if compiler == "external":
                return has_script(args, "compile_java")
            if not has_script(args, "run_javac"):
                return False
            if compiler == "javac":
                return "--with-setup-java-tmpdir" in args
            return "--kotlin" in args and has_script(args, "with_kapt_args") == (compiler == "kapt")

        command, = [cmd for cmd in node["cmds"] if matches(cmd["cmd_args"])]
        return command

    def compile_env(self, node, compiler):
        command = self.compile_command(node, compiler)
        return command.get("env") or node.get("env") or {}

    def external_node(self, graph):
        return self.node(graph, f"external/{self.project_name}-external.jar")

    def replace_recipe_text(self, config, old, new):
        self.assertEqual(config.count(old), 1)
        return config.replace(old, new)

    def assert_compile_environment(self, graph, daemon):
        nodes = [
            ("mixed", self.node(graph, "mixed/answer.jar"), ("kotlin", "kapt", "javac")),
            ("java", self.node(graph, "java/answer.jar"), ("javac",)),
            ("external", self.external_node(graph), ("external",)),
        ]
        for directory, node, compilers in nodes:
            for compiler in compilers:
                with self.subTest(directory=directory, compiler=compiler, daemon=daemon):
                    env = self.compile_env(node, compiler)
                    self.assertEqual({name: env[name] for name in DAEMON if name in env}, daemon)
                    self.assertEqual(env.get("LC_ALL"), None if compiler == "external" else "en_US.UTF-8")
            for command in node["cmds"]:
                if any(arg.endswith("/prepare_jar_build.py") for arg in command["cmd_args"]):
                    self.assertFalse(DAEMON.keys() & (command.get("env") or node["env"]).keys())
        return sorted(graph["result"]), [(node["uid"], node["self_uid"]) for _, node, _ in nodes]

    def test_daemon_toggle_keeps_compile_uids(self):
        self.compilers()
        enabled = self.assert_compile_environment(self.graph("-DYA_JAVAC_DAEMON=yes"), DAEMON)
        disabled = self.assert_compile_environment(self.graph("-DYA_JAVAC_DAEMON=no"), {})
        default = self.assert_compile_environment(self.graph(), DAEMON)
        self.assertEqual(enabled, disabled)
        self.assertEqual(enabled, default)

    def test_kotlin_and_kapt_use_the_module_environment(self):
        config = (self.root / JAVA_CONF).read_text()
        self.write_tree(JAVA_CONF, self.replace_recipe_text(
            config, COMPILE_KT + LOCALE,
            "KOTLIN_COMPILE_LOCALE_ENV=LC_ALL=$KOTLIN_COMPILE_LOCALE\n"
            "KOTLIN_COMPILE_MODULE_ENV=JAVA_COMPILE_MODULE=$MODDIR\n"
            "KOTLIN_COMPILE_JDK_ENV=JAVA_COMPILE_JDK=${JDK_RESOURCE}/configured\n"
            "KOTLIN_COMPILE_MODELS_ENV=JAVA_COMPILE_MODELS=${COMPILE_MODELS_RESOURCE_GLOBAL}/payload\n"
            "KOTLIN_COMPILE_ENV=${env:KOTLIN_COMPILE_LOCALE_ENV} ${env:KOTLIN_COMPILE_MODULE_ENV} "
            "${env:KOTLIN_COMPILE_JDK_ENV} ${env:KOTLIN_COMPILE_MODELS_ENV}\n"
            + COMPILE_KT + "$KOTLIN_COMPILE_ENV ",
        ))
        self.write("ya.make", "RECURSE(first second)\n")
        self.write("resources/ya.make", "RESOURCES_LIBRARY()\nDECLARE_EXTERNAL_RESOURCE(COMPILE_MODELS sbr:123456789)\nEND()\n")
        modules = [("first", "C.UTF-8", 17), ("second", "C", 21)]
        for directory, locale, jdk in modules:
            self.library(directory, kapt=True, jdk=jdk, extra=(
                f"SET(KOTLIN_COMPILE_LOCALE {locale})\nPEERDIR({self.project_name}/resources)\n"
            ))

        graph = self.graph("-DYA_JAVAC_DAEMON=no")
        for directory, locale, jdk in modules:
            node = self.node(graph, f"{directory}/answer.jar")
            for compiler in ("kotlin", "kapt"):
                with self.subTest(directory=directory, compiler=compiler):
                    command = self.compile_command(node, compiler)
                    java, = [arg for arg in command["cmd_args"] if arg.endswith("/bin/java")]
                    jdk_root = java.removesuffix("/bin/java")
                    self.assertRegex(jdk_root, rf"^\$\((?:B|BUILD_ROOT)\)/resources/JDK{jdk}$|^\$\(JDK{jdk}-\d+\)$")
                    env = self.compile_env(node, compiler)
                    self.assertEqual(env.get("LC_ALL"), locale)
                    self.assertEqual(env.get("JAVA_COMPILE_MODULE"), f"{self.project_name}/{directory}")
                    self.assertEqual(env.get("JAVA_COMPILE_JDK"), jdk_root + "/configured")
                    models = env.get("JAVA_COMPILE_MODELS", "")
                    self.assertTrue(models.endswith("/payload"))
                    root = models.removesuffix("/payload")
                    if root.startswith("$(B)/"):
                        self.assertEqual(root, "$(B)/resources/COMPILE_MODELS")
                        fetch, = [entry for entry in graph["graph"] if root in entry["outputs"]]
                        self.assertEqual(node["deps"].count(fetch["uid"]), 1)
                    else:
                        self.assertIn(root[2:-1], {item["pattern"] for item in graph["conf"]["resources"]})
            javac_env = self.compile_env(node, "javac")
            self.assertEqual(javac_env.get("LC_ALL"), "en_US.UTF-8")
            self.assertNotIn("JAVA_COMPILE_MODELS", javac_env)

    def test_javac_and_external_use_their_configured_environment(self):
        config = (self.root / JAVA_CONF).read_text()
        config = self.replace_recipe_text(
            config, JAVAC_HELPER + LOCALE,
            "JAVAC_COMPILE_MODULE_ENV=JAVA_COMPILE_MODULE=$MODDIR/javac\n"
            + JAVAC_HELPER + LOCALE + "${env:JAVAC_COMPILE_MODULE_ENV} ",
        )
        self.write_tree(JAVA_CONF, self.replace_recipe_text(
            config, COMPILE_EXTERNAL,
            "EXTERNAL_COMPILE_MODULE_ENV=JAVA_COMPILE_MODULE=$MODDIR/external\n"
            + COMPILE_EXTERNAL + "${env:EXTERNAL_COMPILE_MODULE_ENV} ",
        ))
        self.library(extra=f"PEERDIR({self.project_name}/external)\n")
        self.external_library()
        graph = self.graph("-DYA_JAVAC_DAEMON=no")
        for node, compiler, module in [
            (self.node(graph, "answer.jar"), "javac", f"{self.project_name}/javac"),
            (self.external_node(graph), "external", f"{self.project_name}/external/external"),
        ]:
            with self.subTest(compiler=compiler):
                self.assertEqual(self.compile_env(node, compiler).get("JAVA_COMPILE_MODULE"), module)

    def test_kotlin_and_kapt_share_a_resource_exported_by_two_peers(self):
        config = (self.root / JAVA_CONF).read_text()
        self.write_tree(JAVA_CONF, self.replace_recipe_text(
            config, COMPILE_KT + LOCALE,
            "COMPILE_MODELS_ENV=JAVA_COMPILE_MODELS=${COMPILE_MODELS_RESOURCE_GLOBAL}/payload\n"
            + COMPILE_KT + "${env:COMPILE_MODELS_ENV} " + LOCALE,
        ))
        self.library(kapt=True, extra=f"PEERDIR({self.project_name}/left {self.project_name}/right)\n")
        for directory in ("left", "right"):
            self.write(f"{directory}/ya.make", f"RESOURCES_LIBRARY()\nPEERDIR({self.project_name}/models)\nEND()\n")
        self.write("models/ya.make", "RESOURCES_LIBRARY()\nDECLARE_EXTERNAL_RESOURCE(COMPILE_MODELS sbr:123456789)\nEND()\n")

        graph = self.graph()
        node = self.node(graph, "answer.jar")
        models, = {self.compile_env(node, compiler)["JAVA_COMPILE_MODELS"] for compiler in ("kotlin", "kapt")}
        self.assertTrue(models.endswith("/payload"))
        root = models.removesuffix("/payload")
        if root.startswith("$(B)/"):
            self.assertEqual(root, "$(B)/resources/COMPILE_MODELS")
            fetch, = [entry for entry in graph["graph"] if root in entry["outputs"]]
            self.assertEqual(node["deps"].count(fetch["uid"]), 1)
        else:
            self.assertIn(root[2:-1], {item["pattern"] for item in graph["conf"]["resources"]})

    def test_legacy_recipes_keep_their_compile_environment(self):
        config = (self.root / JAVA_CONF).read_text()
        config, count = re.subn(r"(?m)^YA_JAVAC_DAEMON=yes\n_YA_JAVAC_DAEMON_ENV__NO_UID__=\nwhen [^\n]+\n[^\n]+\n}\n", "", config)
        self.assertEqual(count, 1)
        self.assertGreaterEqual(config.count(DAEMON_ENV), 3)
        self.write_tree(JAVA_CONF, config.replace(DAEMON_ENV, ""))
        self.compilers()
        self.assert_compile_environment(self.graph(), {})
