from tst.make.lib import MakeTest, PROJECT


class ApphostTestEnvironmentTest(MakeTest):
    def assert_runner_environment(self, graph, suite, expected):
        runner = self.node(graph, f"test-results/{suite}/meta.json")
        args, = [command["cmd_args"] for command in runner["cmds"] if "run_test" in command["cmd_args"]]
        self.assertEqual([args[i + 1] for i, arg in enumerate(args) if arg == "--env"], expected)

    def test_apphost_configuration_environment_follows_macro_call_order(self):
        if not (self.root / "build/internal/conf/project_specific/apphost.conf").is_file():
            self.skipTest("GENERAL_APPHOST_CONFIG requires the internal AppHost configuration")

        self.write("ya.make", f"""PY3TEST()
TEST_SRCS(test_answer.py)
CONFTEST_LOAD_POLICY_LOCAL()
ENV("E2E_LITERAL=left ? right |")
SET(E2E_ENV_FILE {PROJECT}/test.env)
INCLUDE(${{CURDIR}}/apphost.inc)
ENV(E2E_BETWEEN=middle)
GENERAL_APPHOST_CONFIG({PROJECT}/second.yml ENV_DIR {PROJECT}/environments)
ENV(E2E_LAST=done)
END()
""")
        self.write("apphost.inc", f"GENERAL_APPHOST_CONFIG({PROJECT}/first.yml ENV ${{E2E_ENV_FILE}})\n")
        self.write("test_answer.py", "def test_answer(): assert True\n")
        self.write("first.yml", "{}\n")
        self.write("second.yml", "{}\n")
        self.write("test.env", "ANSWER=42\n")
        self.write("environments/testing.env", "ANSWER=43\n")

        first = f"{PROJECT}/first.yml ? {PROJECT}/test.env ? ? ? |"
        second = f"{PROJECT}/second.yml ? ? {PROJECT}/environments ? ? |"
        expected = [
            "CONFTEST_LOAD_POLICY=LOCAL",
            "E2E_LITERAL=left ? right |",
            f"GENERAL_APPHOST_CONFIG_FILES={first}",
            "E2E_BETWEEN=middle",
            f"GENERAL_APPHOST_CONFIG_FILES={first} {second}",
            "E2E_LAST=done",
        ]
        graph = self.graph("-t", "--no-src-links")
        for suite in ("py3test", "import_test"):
            with self.subTest(suite=suite):
                self.assert_runner_environment(graph, suite, expected)

    def test_configured_environment_wrappers_follow_makefile_branches(self):
        config = self.root / "build/ymake.core.conf"
        self.write_tree("build/ymake.core.conf", config.read_text() + """
macro E2E_WRAP_ENV(DataPath, Name, Value) {
    DATA_FILES($DataPath)
    ENV($Name=$Value)
}
macro E2E_APPEND_ENV(Destination, Name, Value) {
    SET_APPEND($Destination "${Name}=${Value}")
}
""")
        self.write("ya.make", f"""PY3TEST()
TEST_SRCS(test_answer.py)
SET(E2E_SELECT yes)
SET(E2E_NAME E2E_SELECTED)
SET(E2E_VALUE chosen)
IF (E2E_SELECT == "yes")
    E2E_WRAP_ENV({PROJECT}/test_answer.py ${{E2E_NAME}} ${{E2E_VALUE}})
ELSE()
    E2E_WRAP_ENV({PROJECT}/test_answer.py E2E_UNSELECTED unused)
ENDIF()
ENV(E2E_REPEAT=intended)
ENV(E2E_REPEAT=intended)
E2E_APPEND_ENV(TEST_ENV_VALUE E2E_APPENDED independent)
END()
""")
        self.write("test_answer.py", "def test_answer(): assert True\n")
        self.assert_runner_environment(self.graph("-t", "--no-src-links"), "py3test", [
            "E2E_SELECTED=chosen",
            "E2E_REPEAT=intended",
            "E2E_REPEAT=intended",
            "E2E_APPENDED=independent",
        ])
