from tst.make.lib import MakeTest, PROJECT


class JavaRuntimeOptionsTest(MakeTest):
    def test_preview_is_enabled_in_generated_launchers(self):
        self.write("ya.make", "JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nENABLE_PREVIEW()\nJAVA_SRCS(Main.java)\nEND()\n")
        self.write("Main.java", "public class Main { public static void main(String[] args) {} }\n")
        launcher = self.node(self.graph(), "answer.run.cp.jar")
        args = [arg for command in launcher["cmds"] for arg in command["cmd_args"]]
        self.assertIn("ENABLE_PREVIEW=yes", args)

    def test_disabled_tared_classpath_leaves_out_the_tarball(self):
        # _JAR_RUNNABLE (build/conf/java.conf) adds TAR_CLASSPATH to LINK_JAR_PROGRAM only when
        # TARED_CLASSPATH is yes after the module is read.
        self.write("Main.java", "public class Main { public static void main(String[] args) {} }\n")
        for uberjar in ("", "UBERJAR()\n"):
            for flag, tared in (("", True), ("DISABLE(TARED_CLASSPATH)\n", False)):
                with self.subTest(uberjar=bool(uberjar), tared=tared):
                    self.write("ya.make", f"JAVA_PROGRAM(answer)\n{flag}JDK_VERSION(17)\n{uberjar}JAVA_SRCS(Main.java)\nEND()\n")
                    launcher = self.node(self.graph(), "answer.run.cp.jar")
                    self.assertEqual(f"$(B)/{PROJECT}/answer.tar" in launcher["outputs"], tared)
                    self.assertEqual("$(S)/build/scripts/find_and_tar.py" in launcher["inputs"], tared)

    def test_generator_accepts_the_sources_classpath_flag(self):
        self.generator()
        self.write("ya.make", f"JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nRUN_JAVA_PROGRAM(Generator ${{BINDIR}}/Generated.java ADD_SRCS_TO_CLASSPATH CLASSPATH {PROJECT}/tool OUT Generated.java)\nEND()\n")
        graph = self.graph()
        generated = self.node(graph, "Generated.java")
        self.assertIn(generated["uid"], self.node(graph, "answer.jar")["deps"])
        args = [arg for command in generated["cmds"] for arg in command["cmd_args"]]
        self.assertIn("Generator", args)
        self.assertNotIn("ADD_SRCS_TO_CLASSPATH", args)

    def test_external_library_takes_the_jar_its_program_generates(self):
        # RUN_JAVA_PROGRAM (build/conf/java.conf) is a macro of EXTERNAL_JAVA_LIBRARY too: the
        # jar it generates is an input of the library (.EXTS=.jsrc .java .jar .mf).
        self.generator()
        self.write("ya.make", f"EXTERNAL_JAVA_LIBRARY()\nJDK_VERSION(17)\nRUN_JAVA_PROGRAM(Generator -o generated.jar CLASSPATH {PROJECT}/tool OUT generated.jar)\nEND()\n")
        graph = self.graph()
        generated = self.node(graph, "generated.jar")
        self.assertIn(f"$(B)/{PROJECT}/tool/generator.run.cp.jar", generated["inputs"])
        library = self.node(graph, f"{self.project_name}.jar")
        self.assertIn(f"$(B)/{PROJECT}/generated.jar", library["inputs"])
        self.assertIn(generated["uid"], library["deps"])

    def test_relative_generator_cwd_keeps_the_requested_path(self):
        self.generator()
        self.write("ya.make", f"JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nRUN_JAVA_PROGRAM(Generator ${{BINDIR}}/Generated.java CLASSPATH {PROJECT}/tool CWD work OUT Generated.java)\nEND()\n")
        self.write("work/value.txt", "42\n")
        node = self.node(self.graph(), "Generated.java")
        command = next(command for command in node["cmds"] if "Generator" in command["cmd_args"])
        self.assertEqual(command["cwd"], "work")

    def generator(self):
        self.write("tool/ya.make", "JAVA_PROGRAM(generator)\nJDK_VERSION(17)\nJAVA_SRCS(Generator.java)\nEND()\n")
        self.write("tool/Generator.java", 'public class Generator { public static void main(String[] args) throws Exception { java.nio.file.Files.writeString(java.nio.file.Path.of(args[0]), "public class Generated {}\\n"); } }\n')
