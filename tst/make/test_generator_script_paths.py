from tst.make.lib import MakeTest, PROJECT


def command_args(node):
    return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
            for arg in node["cmds"][0]["cmd_args"]]


class GeneratorScriptPathsTest(MakeTest):
    def assert_script(self, node, script):
        self.assertEqual(command_args(node)[1], script)
        self.assertIn(script, node["inputs"])

    def test_scripts_use_local_then_declared_source_dirs(self):
        self.write("ya.make", f"""LIBRARY()
SRCDIR({PROJECT}/first {PROJECT}/second)
RUN_PYTHON3(local.py STDOUT local.cpp)
RUN_PYTHON3(shared.py STDOUT shared.cpp)
RUN_PYTHON3({PROJECT}/root/generate.py STDOUT relative.cpp)
RUN_PYTHON3(${{ARCADIA_ROOT}}/{PROJECT}/root/generate.py STDOUT rooted.cpp)
RUN_LUA(shared.lua STDOUT lua.cpp)
END()
""")
        for name in ("local.py", "first/local.py", "first/shared.py", "second/shared.py",
                     "root/generate.py", f"first/{PROJECT}/root/generate.py"):
            self.write(name, 'print("int value;")\n')
        self.write("second/shared.lua", 'print("int value;")\n')
        graph = self.graph("-k")
        for output, script in (
            ("local.cpp", "local.py"),
            ("shared.cpp", "first/shared.py"),
            ("relative.cpp", f"first/{PROJECT}/root/generate.py"),
            ("rooted.cpp", "root/generate.py"),
            ("lua.cpp", "second/shared.lua"),
        ):
            with self.subTest(output=output):
                self.assert_script(self.node(graph, output), f"$(S)/{PROJECT}/{script}")

    def test_generated_scripts_follow_source_search_and_keep_producers(self):
        self.write("ya.make", f"""LIBRARY()
SRCDIR(${{ARCADIA_BUILD_ROOT}}/{PROJECT}/scripts {PROJECT}/shared)
COPY_FILE(template.py scripts/generate.py)
COPY_FILE(template.py local.py)
RUN_PYTHON3(generate.py STDOUT from_srcdir.cpp)
RUN_PYTHON3(local.py STDOUT from_source.cpp)
RUN_PYTHON3(${{BINDIR}}/local.py STDOUT from_root.cpp)
RUN_PYTHON3(implicit.py STDOUT from_build.cpp)
RUN_PYTHON3(later.py STDOUT from_forward_srcdir.cpp)
RUN_PYTHON3({PROJECT}/published.py STDOUT from_build_root.cpp)
RUN_PYTHON3(available.py STDOUT from_available_source.cpp)
RUN_PYTHON3(write_scripts.py OUT_NOAUTO implicit.py scripts/later.py published.py scripts/available.py)
END()
""")
        for name in ("template.py", "local.py", "shared/generate.py", "shared/available.py"):
            self.write(name, 'print("int value;")\n')
        self.write("write_scripts.py", """from pathlib import Path
for name in ('implicit.py', 'scripts/later.py', 'published.py', 'scripts/available.py'):
    Path(name).write_text('print("int value;")\\n')
""")
        graph = self.graph("-k")
        self.assert_script(self.node(graph, "from_source.cpp"), f"$(S)/{PROJECT}/local.py")
        for output, script, root in (("from_srcdir.cpp", "scripts/generate.py", "B"),
                                     ("from_root.cpp", "local.py", "B"),
                                     ("from_build.cpp", "implicit.py", "B"),
                                     ("from_forward_srcdir.cpp", "scripts/later.py", "B"),
                                     ("from_build_root.cpp", "published.py", "B"),
                                     ("from_available_source.cpp", "shared/available.py", "S")):
            with self.subTest(output=output):
                action = self.node(graph, output)
                self.assert_script(action, f"$({root})/{PROJECT}/{script}")
                if root == "B":
                    self.assertIn(self.node(graph, script)["uid"], action["deps"])

    def test_go_test_for_resolves_scripts_in_its_own_source_search(self):
        self.write("ya.make", "RECURSE(program program/gotest)\n")
        self.write("program/ya.make", """GO_PROGRAM()
SRCS(main.go)
GO_TEST_SRCS(main_test.go)
RUN_PYTHON3(generate data.txt shared.txt version.go IN data.txt shared.txt OUT version.go)
RUN_PYTHON3(shadow.py STDOUT shadow.go)
END()
""")
        self.write("program/gotest/ya.make", f"GO_TEST_FOR({PROJECT}/program)\nEND()\n")
        self.write("program/main.go", "package main\nfunc main() {}\n")
        self.write("program/main_test.go", 'package main\nimport "testing"\nfunc TestVersion(t *testing.T) {}\n')
        self.write("program/generate", 'from pathlib import Path\nimport sys\nPath(sys.argv[3]).write_text("package main\\n")\n')
        self.write("program/shared.txt", "shared\n")
        for path in ("program", "program/gotest"):
            self.write(f"{path}/shadow.py", 'print("package main")\n')
            self.write(f"{path}/data.txt", f"{path}\n")

        graph = self.graph("-t", "-k")
        for path in ("program", "program/gotest"):
            with self.subTest(module=path):
                output = f"$(B)/{PROJECT}/{path}/version.go"
                inputs = [f"$(S)/{PROJECT}/{name}"
                          for name in ("program/generate", f"{path}/data.txt", "program/shared.txt")]
                action = self.node(graph, f"{path}/version.go")
                self.assertEqual(command_args(action)[1:], [*inputs, output])
                self.assertCountEqual(action["inputs"], inputs)
                self.assertTrue(any(output in node["inputs"] and action["uid"] in node["deps"]
                                    for node in graph["graph"]))
                self.assert_script(self.node(graph, f"{path}/shadow.go"), f"$(S)/{PROJECT}/{path}/shadow.py")
