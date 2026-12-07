from tst.make.lib import MakeTest, PROJECT


class AIReferenceTests(MakeTest):
    def test_publishes_files_and_one_witness_per_referenced_directory(self):
        self.write("ya.make", f"""\
EXECTEST()
RUN(python3 --version)
AI_REFERENCE({PROJECT}/direct.md {PROJECT}/preferred {PROJECT}/fallback {PROJECT}/empty)
END()
""")
        self.write("direct.md", "Direct reference\n")
        self.write("preferred/first.txt", "Fallback candidate\n")
        self.write("preferred/child/a.yaml", "Preferred witness\n")
        self.write("preferred/child/ya.make", "RECURSE()\n")
        self.write("fallback/b.txt", "Second file\n")
        self.write("fallback/a.txt", "First file\n")
        self.write("fallback/child/0.txt", "Nested file\n")
        (self.project / "empty").mkdir()

        test = self.node(self.graph("-t", "--cache-tests"), "test-results/exectest/meta.json")
        related = {
            path for path in test["inputs"]
            if path.startswith(f"$(S)/{PROJECT}/")
        }
        self.assertEqual(related, {
            f"$(S)/{PROJECT}/direct.md",
            f"$(S)/{PROJECT}/preferred/child/ya.make",
            f"$(S)/{PROJECT}/fallback/a.txt",
        })

    def test_directory_can_choose_a_dangling_symlink_as_its_witness(self):
        self.write("ya.make", f"""\
EXECTEST()
RUN(python3 --version)
AI_REFERENCE({PROJECT}/data)
END()
""")
        self.write("data/fallback.txt", "Fallback candidate\n")
        (self.project / "data/ya.make").symlink_to("missing")

        test = self.node(self.graph("-t", "--cache-tests"), "test-results/exectest/meta.json")
        self.assertIn(f"$(S)/{PROJECT}/data/ya.make", test["inputs"])
        self.assertNotIn(f"$(S)/{PROJECT}/data/fallback.txt", test["inputs"])
