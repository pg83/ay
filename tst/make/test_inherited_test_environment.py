import os
import pty
import subprocess
from unittest.mock import patch

from tst.make.lib import MakeTest


class InheritedTestEnvironmentTest(MakeTest):
    def test_runner_inherits_the_cli_process_group_policy(self):
        self.write("ya.make", "EXECTEST()\nRUN(echo answer)\nEND()\n")
        master, slave = pty.openpty()
        with os.fdopen(master, "rb"), os.fdopen(slave, "rb") as terminal:
            cases = (
                ("redirected", subprocess.DEVNULL, (), None, "no"),
                ("terminal", terminal, (), None, None),
                ("option", subprocess.DEVNULL, ("--no-new-pgroup",), None, None),
                ("inherit", subprocess.DEVNULL, (), "0", "0"),
                ("force", terminal, ("--no-new-pgroup",), "yes", "no"),
            )
            for name, stdin, flags, inherited, expected in cases:
                with self.subTest(name=name), patch.dict(os.environ):
                    os.environ.pop("YA_NEW_PGROUP", None)
                    if inherited is not None:
                        os.environ["YA_NEW_PGROUP"] = inherited
                    command = [
                        self.binary, *flags, "make", "-G", "-j0", "--sandboxing", "-t",
                        "--build-dir", str(self.work / name), "--no-yt-store", self.project_name,
                    ]
                    graph = self.read_graph(self.run_process(
                        command, self.root, {"YA_TC": "no", "YA_NO_RESPAWN": "yes"}, stdin=stdin,
                    ))
                    runner = self.node(graph, "test-results/exectest/meta.json")
                    self.assertEqual(runner["env"].get("YA_NEW_PGROUP"), expected)

    def test_bare_environment_entries_inherit_only_existing_values(self):
        self.write("ya.make", "PY3TEST()\nTEST_SRCS(test_answer.py)\nENV(AY_E2E_INHERITED)\nENV(AY_E2E_UNDEFINED)\nEND()\n")
        self.write("test_answer.py", "def test_answer(): assert True\n")
        with patch.dict(os.environ, {"AY_E2E_INHERITED": "42"}):
            os.environ.pop("AY_E2E_UNDEFINED", None)
            node = self.node(self.graph("-t"), "test-results/py3test/meta.json")
        args = [arg for command in node["cmds"] for arg in command["cmd_args"]]
        self.assertIn("AY_E2E_INHERITED=42", args)
        self.assertFalse(any(arg.startswith("AY_E2E_UNDEFINED") for arg in args))
