import re

from tst.make.lib import MakeTest


JAVA_CONF = "build/conf/java.conf"
COLD_OPTIONS = [
    "--subprocess-jvm-opt=-XX:TieredStopAtLevel=1",
    "--subprocess-jvm-opt=-XX:ReservedCodeCacheSize=512m",
    "--subprocess-jvm-opt=-Xss8m",
]
COLD_OPERAND = "${pre=--subprocess-jvm-opt=:_KOTLINC_COLD_C1_JVM_OPTS} "
CPU_OPERAND = "-XX:ActiveProcessorCount=$KOTLINC_CPU_COUNT "
NATIVE_OPERAND = "$KOTLINC_ENABLE_NATIVE_ACCESS "
NATIVE_OPTIONS = ["--enable-native-access=ALL-UNNAMED", "--sun-misc-unsafe-memory-access=allow"]


class JavaCompileRuntimeTest(MakeTest):
    def library(self, directory="", *, jdk=17, extra=""):
        prefix = directory + "/" if directory else ""
        self.write(prefix + "ya.make", f"""JAVA_LIBRARY(answer)
JDK_VERSION({jdk})
WITH_KOTLIN()
JAVA_SRCS(Answer.kt Example.java)
KOTLINC_FLAGS(-Xskip-prerelease-check)
JAVAC_FLAGS(-Xlint:all)
{extra}END()
""")
        self.write(prefix + "Answer.kt", "class Answer\n")
        self.write(prefix + "Example.java", "public class Example {}\n")

    def compile_commands(self, graph, directory=""):
        prefix = directory + "/" if directory else ""
        jar = self.node(graph, prefix + "answer.jar")
        commands = [cmd["cmd_args"] for cmd in jar["cmds"]
                    if any(arg.endswith("/run_javac.py") for arg in cmd["cmd_args"])]
        javacs = [args for args in commands if "--with-setup-java-tmpdir" in args]
        self.assertEqual(len(javacs), 1)
        kotlin = [args for args in commands if "--kotlin" in args]
        return kotlin, javacs[0]

    def assert_kotlin_launch(self, args, wrapper_options, jvm_options):
        wrapper = next(i for i, arg in enumerate(args) if arg.endswith("/run_javac.py"))
        start = next(i for i, arg in enumerate(args) if arg.endswith("/bin/java"))
        compiler = args.index("-jar", start)
        self.assertEqual(args[wrapper + 1:wrapper + 3], ["--kotlin", "--sources-list"])
        self.assertEqual(args[wrapper + 4:start], wrapper_options)
        self.assertEqual(args[start + 1:compiler], jvm_options)
        self.assertTrue(args[compiler + 1].endswith("/kotlin-compiler.jar"))
        self.assertIn("-Xskip-prerelease-check", args[compiler + 2:])
        self.assertFalse(any(arg.startswith("--subprocess-jvm-opt=") for arg in args[compiler:]))

    def assert_javac_launch(self, args, cpu):
        javac = next(i for i, arg in enumerate(args) if arg.endswith("/bin/javac"))
        self.assertEqual(args[javac + 4:javac + 6], ["-Xpkginfo:always", f"-J-XX:ActiveProcessorCount={cpu}"])
        self.assertIn("-Xlint:all", args[javac + 6:])
        self.assertFalse(any(arg.startswith(("--subprocess-jvm-opt=", "-XX:")) for arg in args))

    def test_cold_jvm_options_are_forwarded_by_the_wrapper(self):
        self.library()
        (kotlin,), javac = self.compile_commands(self.graph())
        java = next(i for i, arg in enumerate(kotlin) if arg.endswith("/bin/java"))
        self.assertEqual(kotlin[kotlin.index("--sources-list") + 2:java], COLD_OPTIONS)
        self.assert_javac_launch(javac, 4)

    def test_kotlin_and_javac_cpu_flags_use_module_values(self):
        self.write("ya.make", "RECURSE(global local)\n")
        self.library("global")
        self.library("local", extra="SET(JAVAC_CPU_COUNT 3)\nSET(KOTLINC_CPU_COUNT 7)\n")
        graph = self.graph("-DKOTLINC_COLD_C1=no", "-DJAVAC_CPU_COUNT=6")
        for directory, kotlin_cpu, javac_cpu in [("global", 6, 6), ("local", 7, 3)]:
            (kotlin,), javac = self.compile_commands(graph, directory)
            with self.subTest(directory=directory, compiler="Kotlin"):
                self.assert_kotlin_launch(kotlin, [], [f"-XX:ActiveProcessorCount={kotlin_cpu}"])
            with self.subTest(directory=directory, compiler="javac"):
                self.assert_javac_launch(javac, javac_cpu)

    def test_cold_switch_uses_the_module_scope(self):
        self.write("ya.make", "RECURSE(opted_in opted_out)\n")
        self.library("opted_in", extra="SET(KOTLINC_COLD_C1 yes)\n")
        self.library("opted_out", extra="SET(KOTLINC_COLD_C1 no)\n")
        graph = self.graph("-DKOTLINC_COLD_C1=no", "-DKOTLINC_CPU_COUNT=5")
        for directory, cold in [("opted_in", COLD_OPTIONS), ("opted_out", [])]:
            with self.subTest(directory=directory):
                (kotlin,), _ = self.compile_commands(graph, directory)
                self.assert_kotlin_launch(kotlin, cold, ["-XX:ActiveProcessorCount=5"])

    def test_kapt_and_kotlinc_share_the_jvm_options(self):
        self.library(jdk=24, extra="WITH_KAPT()\n")
        (kapt, kotlin), javac = self.compile_commands(self.graph("-DKOTLINC_CPU_COUNT=5"))
        self.assertTrue(any(arg.endswith("/with_kapt_args.py") for arg in kapt))
        self.assertFalse(any(arg.endswith("/with_kapt_args.py") for arg in kotlin))
        for args in (kapt, kotlin):
            self.assert_kotlin_launch(args, [], ["-XX:ActiveProcessorCount=5", *NATIVE_OPTIONS])
        self.assert_javac_launch(javac, 4)

    def test_configured_launch_expands_arguments_from_the_recipe(self):
        config = (self.root / JAVA_CONF).read_text()
        launch = CPU_OPERAND + NATIVE_OPERAND
        self.assertEqual(config.count(launch), 1)
        self.write_tree(JAVA_CONF, config.replace(
            launch, NATIVE_OPERAND + "${pre=-Dcpu=:KOTLINC_CPU_COUNT} -Dmodule=$MODDIR ",
        ))
        self.library(jdk=24, extra="SET(KOTLINC_ENABLE_NATIVE_ACCESS -Dnative=module)\nSET(KOTLINC_CPU_COUNT)\n")
        (kotlin,), _ = self.compile_commands(self.graph())
        self.assert_kotlin_launch(kotlin, COLD_OPTIONS, ["-Dnative=module", f"-Dmodule={self.project_name}"])

    def test_legacy_recipe_keeps_kapt_and_abi_compilation(self):
        config = (self.root / JAVA_CONF).read_text()
        self.assertIn(COLD_OPERAND, config)
        self.assertIn(CPU_OPERAND, config)
        config = config.replace(COLD_OPERAND, "").replace(CPU_OPERAND, "")
        config = re.sub(r"(?m)^(?:KOTLINC_COLD_C1|_KOTLINC_COLD_C1_JVM_OPTS|KOTLINC_CPU_COUNT)=.*\n", "", config)
        config, removed = re.subn(
            r'(?m)^        when \(\$KOTLINC_COLD_C1 == "yes" && \$WITH_KAPT_VALUE != "yes"\) \{\n[^\n]*\n        \}\n',
            "", config,
        )
        self.assertEqual(removed, 1)
        self.write_tree(JAVA_CONF, config)
        self.library(jdk=24, extra="WITH_KAPT()\nENABLE_KOTLIN_ABI_JAR()\n")
        graph = self.graph()
        (kapt, kotlin), javac = self.compile_commands(graph)
        for args in (kapt, kotlin):
            self.assert_kotlin_launch(args, [], NATIVE_OPTIONS)
            self.assertTrue(any(arg.endswith("/kotlin-jvm-abi-gen-plugin.jar") for arg in args))
        self.assert_javac_launch(javac, 4)
        self.assertIn(f"$(B)/{self.project_name}/answer-stripped.jar", self.node(graph, "answer.jar")["outputs"])

    def test_javac_flags_survive_a_late_jdk_selection(self):
        self.library(jdk=24, extra="JDK_VERSION(17)\n")
        _, javac = self.compile_commands(self.graph())
        self.assert_javac_launch(javac, 4)
        self.assertNotIn("--should-stop=ifError=FLOW", javac)

    def test_opt_in_recipe_places_cold_options_in_java_argv(self):
        config = (self.root / JAVA_CONF).read_text()
        self.assertIn(COLD_OPERAND, config)
        config = config.replace(COLD_OPERAND, "").replace(
            CPU_OPERAND + NATIVE_OPERAND, CPU_OPERAND + NATIVE_OPERAND + "$_KOTLINC_COLD_C1_JVM_OPTS ",
        )
        self.write_tree(JAVA_CONF, config.replace("KOTLINC_COLD_C1=yes", "KOTLINC_COLD_C1=no").replace("512m -Xss8m", "512m"))
        self.library()
        (kotlin,), _ = self.compile_commands(self.graph("-DKOTLINC_COLD_C1=yes"))
        self.assert_kotlin_launch(kotlin, [], [
            "-XX:ActiveProcessorCount=4", "-XX:TieredStopAtLevel=1", "-XX:ReservedCodeCacheSize=512m",
        ])
