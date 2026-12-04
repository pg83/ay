import json
from unittest.mock import patch

from tst.make.lib import MakeTest, PROJECT


class TargetSelectionTest(MakeTest):
    good = f"{PROJECT}/good"
    holder = f"{PROJECT}/holder"
    child = f"{holder}/child"

    def setUp(self):
        super().setUp()
        for directory in ("good", "holder/child"):
            self.write(f"{directory}/ya.make", "LIBRARY()\nNO_UTIL()\nNO_RUNTIME()\n"
                       "SET(NEED_PLATFORM_PEERDIRS no)\nSRCS(value.cpp)\nEND()\n")
            self.write(f"{directory}/value.cpp", "int value() { return 7; }\n")

    def make_targets(self, *targets, flags=()):
        with patch.object(self, "project_name", targets[-1]):
            return self.make(*flags, *targets[:-1])

    def selection(self, result):
        self.assertEqual(result.returncode, 0, result.stderr)
        graph = json.loads(result.stdout)
        return {node["uid"]: node["outputs"] for node in graph["graph"]}, set(graph["result"])

    def test_nonbuildable_directory_keeps_explicit_sibling_and_child(self):
        expected = self.selection(self.make_targets(self.good, self.child))
        outputs, roots = expected
        self.assertEqual(len(roots), 2)
        for directory in (self.good, self.child):
            self.assertTrue(any(f"/{directory}/value.cpp.o" in output
                                for paths in outputs.values() for output in paths))
        for flags, targets in (((), (self.holder, self.good, self.child)),
                               (("-k",), (self.good, self.child, self.holder))):
            with self.subTest(flags=flags):
                result = self.make_targets(*targets, flags=flags)
                self.assertEqual(self.selection(result), expected)
                self.assertIn(f"{self.holder} is not a buildable target. Skip it.", result.stderr)

    def test_only_a_nonbuildable_directory_produces_an_empty_graph(self):
        result = self.make_targets(self.holder)
        self.assertEqual(self.selection(result), ({}, set()))
        self.assertIn(f"{self.holder} is not a buildable target. Skip it.", result.stderr)

    def test_missing_target_is_a_configure_error(self):
        missing = f"{self.holder}/missing"
        expected = self.selection(self.make_targets(self.good))
        for targets, kept in (((missing, self.good), expected), ((missing,), ({}, set()))):
            with self.subTest(targets=targets):
                result = self.make_targets(*targets)
                self.assertEqual(result.returncode, 1, result.stderr)
                self.assertEqual(result.stdout, "")
                self.assertIn(f"Target '{missing}' not found", result.stderr)

                result = self.make_targets(*targets, flags=("-k",))
                self.assertEqual(self.selection(result), kept)
                self.assertIn(f"Target '{missing}' not found", result.stderr)

    def test_a_target_with_no_parent_directory_fails_even_with_keep_going(self):
        target = f"{PROJECT}/missing/child"
        result = self.make_targets(target, self.good, flags=("-k",))
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual(result.stdout, "")
        self.assertIn("Directory of user target", result.stderr)
        self.assertIn(target, result.stderr)

    def test_a_source_file_argument_configures_the_containing_directory(self):
        expected = self.selection(self.make_targets(self.good))
        source = f"{self.good}/value.cpp"
        result = self.make_targets(source)
        self.assertEqual(self.selection(result), expected)
        self.assertIn(f"{source} is not a buildable target. Skip it.", result.stderr)

        self.write("good/unused.cpp", "int unused() { return 0; }\n")
        unused = f"{self.good}/unused.cpp"
        result = self.make_targets(unused, flags=("-k",))
        self.assertEqual(self.selection(result), expected)
        self.assertIn(f"Target '{unused}' not found", result.stderr)

    def test_make_list_arguments_keep_the_module_results(self):
        expected = self.selection(self.make_targets(self.good))
        for name in ("ya.make", "CMakeLists.txt"):
            with self.subTest(name=name):
                result = self.make_targets(f"{self.good}/{name}")
                self.assertEqual(self.selection(result), expected)
                self.assertNotIn("is not a buildable target", result.stderr)

    def test_generated_file_argument_adds_its_producer_to_the_results(self):
        expected, roots = self.selection(self.make_targets(self.good))
        target = f"{self.good}/value.cpp.o"
        producer, = (uid for uid, paths in expected.items() if any(p.endswith(f"/{target}") for p in paths))
        result = self.make_targets(target)
        self.assertEqual(self.selection(result), (expected, roots | {producer}))
        self.assertNotIn("is not a buildable target", result.stderr)

    def test_errors_in_existing_makefiles_are_reported(self):
        self.write("malformed/ya.make", "LIBRARY(\n")
        self.write("unreadable/ya.make", "LIBRARY()\nEND()\n")
        unreadable = self.project / "unreadable/ya.make"
        unreadable.chmod(0)
        self.addCleanup(unreadable.chmod, 0o600)

        expected = self.selection(self.make_targets(self.good))
        for directory, diagnostic in (("malformed", "LIBRARY"), ("unreadable", "Permission denied")):
            with self.subTest(directory=directory):
                target = f"{PROJECT}/{directory}"
                result = self.make_targets(self.good, target)
                self.assertEqual(result.returncode, 1, result.stderr)
                self.assertEqual(result.stdout, "")
                self.assertIn(f"{target}/ya.make", result.stderr)
                self.assertIn(diagnostic, result.stderr)

                result = self.make_targets(self.good, target, flags=("-k",))
                self.assertEqual(self.selection(result), expected)
                self.assertIn(f"{target}/ya.make", result.stderr)
                self.assertIn(diagnostic, result.stderr)
                self.assertNotIn("is not a buildable target", result.stderr)
