from tst.make.lib import MakeTest

LINUX = "--target-platform=default-linux-x86_64"


class AiSkillTest(MakeTest):
    """AI_SKILL (build/internal/conf/project_specific/ai_artifacts.conf) is a multimodule: the
    AI_SKILL_UNION variant packs every file of the skill's subtree (a.yaml, ya.make and local
    state are left out) and the AI_SKILL_TEST variant is an EXECTEST that runs the shared
    ai-skills-test on it."""

    def write_skill(self, body=""):
        self.write("skill/ya.make", f"AI_SKILL()\n{body}END()\n")
        self.write("skill/SKILL.md", "# skill\n")
        self.write("skill/a.yaml", "x: 1\n")
        self.write("skill/scripts/run.py", "print(1)\n")
        self.write("skill/scripts/ya.make", "")
        self.write("ya.make", "RECURSE(skill)\n")

    def outputs(self, graph):
        prefix = f"$(B)/{self.project_name}/skill/"
        return {o.removeprefix(prefix): n for n in graph["graph"] for o in n["outputs"] if o.startswith(prefix)}

    def test_union_packs_the_subtree_of_the_skill(self):
        self.write_skill()
        graph = self.graph(LINUX)
        outputs = self.outputs(graph)
        name = f"{self.project_name.replace('/', '-')}-skill"
        union = outputs[f"{name}.pkg.fake"]
        self.assertEqual(union["kv"]["p"], "UN")
        self.assertEqual(sorted(o.rsplit("/skill/", 1)[1] for o in union["outputs"]),
                         sorted([f"{name}.pkg.fake", "SKILL.md", "scripts/run.py"]))
        for copied in ("SKILL.md", "scripts/run.py"):
            node = outputs[copied]
            self.assertIn(node["kv"]["p"], ("CP", "UN"))
            self.assertIn(f"$(B)/{self.project_name}/skill/{copied}", union["inputs"])
        self.assertNotIn("a.yaml", outputs)
        self.assertNotIn("scripts/ya.make", outputs)
        self.assertIn(f"{name}.test.pkg.fake", outputs)
        self.assertIn(union["uid"], graph["result"])

    def test_explicit_sources_replace_the_default_set(self):
        self.write_skill("AI_SKILL_ALL_SRCS(RECURSIVE EXCLUDE scripts/**)\n")
        outputs = self.outputs(self.graph(LINUX))
        self.assertIn("SKILL.md", outputs)
        self.assertNotIn("scripts/run.py", outputs)

    def test_test_variant_runs_the_shared_skill_checker(self):
        self.write_skill()
        graph = self.graph(LINUX, "-t")
        outputs = self.outputs(graph)
        suite = outputs["test-results/exectest/meta.json"]
        self.assertEqual(suite["kv"]["p"], "TS")
        checker, = (n for n in graph["graph"] if "$(B)/ai/tests_artifacts/skills/ai-skills-test" in n["outputs"])
        self.assertIn(checker["uid"], suite["deps"])
