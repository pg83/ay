import json

from tst.make.lib import PROJECT
from tst.make.test_target_selection import MakeTargetTest


class IdleBuildResultsTest(MakeTargetTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "RECURSE(idle smoke)\n")
        self.write("smoke/ya.make", "PY3TEST()\nTEST_SRCS(test_answer.py)\nEND()\n")
        self.write("smoke/test_answer.py", "def test_answer(): assert True\n")
        self.write("idle/ya.make", "PROGRAM(idle)\nSRCS(main.cpp)\nEND()\n")
        self.write("idle/main.cpp", "int main() { return 0; }\n")

    def test_strip_idle_program_before_promoting_reachable_modules(self):
        for flags, env, keep in (
            ((), {}, False),
            (("--add-modules-to-results",), {}, False),
            (("--add-modules-to-results",), {"YA_STRIP_IDLE_BUILD_RESULTS": "0"}, True),
        ):
            with self.subTest(flags=flags, env=env):
                graph = self.graph("-t", *flags, env=env)
                test = self.node(graph, "smoke/test-results/py3test/meta.json")
                self.assertIn(test["uid"], graph["result"])
                if keep:
                    program = self.node(graph, "idle/idle")
                    self.assertIn(program["uid"], graph["result"])
                else:
                    self.assertFalse(any(f"/{PROJECT}/idle/" in output
                                         for node in graph["graph"] for output in node["outputs"]))

    def test_all_filtered_strips_results_only_for_a_test_request(self):
        graph = self.graph(env={"YA_STRIP_IDLE_BUILD_RESULTS": "1"})
        self.assertIn(self.node(graph, "idle/idle")["uid"], graph["result"])

        filtered = ("-t", "--test-size=medium", "--add-modules-to-results")
        graph = self.graph(*filtered, env={"YA_STRIP_IDLE_BUILD_RESULTS": "0"})
        self.assertIn(self.node(graph, "idle/idle")["uid"], graph["result"])
        self.assertFalse(any(f"/{PROJECT}/smoke/test-results/" in output
                             for node in graph["graph"] for output in node["outputs"]))

        result = self.make(*filtered)
        self.assertEqual(result.returncode, 0, result.stderr)
        graph = json.loads(result.stdout)
        self.assertEqual(graph["result"], [])
        self.assertEqual(graph["graph"], [])

    def test_explicit_object_is_stripped_with_other_build_results(self):
        target = f"{PROJECT}/idle/main.cpp.o"
        run = self.make_targets(target, flags=("-t",))
        self.assertEqual(self.selection(run), ({}, set()))

        run = self.make_targets(target, flags=("-t", "--no-strip-idle-build-results"))
        outputs, roots = self.selection(run)
        self.assertTrue(any(path.endswith(f"/{target}") for uid in roots for path in outputs[uid]))

    def test_make_config_overrides_global_strip_setting(self):
        conf = (self.root / "ya.conf").read_text()
        if "[make]" not in conf:
            conf += "\n[make]\n"
        conf = conf.replace("[make]", "[make]\nstrip_idle_build_results = true", 1)
        self.write_tree("ya.conf", "strip_idle_build_results = false\n" + conf)
        graph = self.graph("-t")
        self.node(graph, "smoke/test-results/py3test/meta.json")
        self.assertFalse(any(f"/{PROJECT}/idle/" in output for node in graph["graph"] for output in node["outputs"]))
