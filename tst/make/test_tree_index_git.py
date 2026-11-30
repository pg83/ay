import os
import shutil
import subprocess
import time
import unittest

from tst.backends import ay_only
from tst.make.lib import MakeTest
from tst.make.test_tree_index import normalized


@ay_only("the source-tree index is an ay feature")
@unittest.skipUnless(shutil.which("git"), "needs git")
class GitTreeIndexTest(MakeTest):
    """Runs ay with the index over a git checkout: file ids come from .git/index, checked by lstat."""

    tree_index_compared = False

    def setUp(self):
        super().setUp()
        self.index = self.work / "index"
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        self.write("main.cpp", '#include "first.h"\nint main() { return FIRST; }\n')
        self.write("first.h", '#pragma once\n#include "deep/second.h"\n#define FIRST SECOND\n')
        self.write("deep/second.h", "#pragma once\n#define SECOND 2\n")
        self.settle()
        self.git("init", "-q")
        self.commit()

    def git(self, *args):
        subprocess.run(["git", "-c", "user.name=e2e", "-c", "user.email=e2e@example.com", "-c", "core.fsmonitor=false", *args],
                       cwd=self.root, check=True, capture_output=True, timeout=60)

    def settle(self, *relative):
        """Move modification times into the past: ay does not record a directory changed within the last seconds.

        Only what a test changed is settled: touching a committed file makes
        its stat differ from what git recorded, and such a file is hashed on
        every run until git refreshes its index.
        """
        past = time.time() - 600
        targets = [self.project / path for path in relative] or [self.project, *self.project.rglob("*")]
        for target in targets:
            os.utime(target, (past, past))

    def commit(self):
        self.git("add", self.project_name)
        self.git("commit", "-q", "--allow-empty", "-m", "state")

    def plain(self):
        return self.make("--no-tree-index")

    def indexed(self, *flags, **env):
        return self.observed(self.make("--tree-index", str(self.index), *flags, env={"AY_TREE_READS": "1", "AY_TREE_STATS": "1", **env}))

    def observed(self, result):
        lines = result.stderr.splitlines()
        prefix = self.project_name
        result.diagnostics = "\n".join(line for line in lines if not line.startswith("tree:"))
        result.reads = sorted(line.removeprefix(f"tree: read {prefix}/") for line in lines if line.startswith(f"tree: read {prefix}/"))
        result.hashes = sorted(line.removeprefix(f"tree: hash {prefix}/") for line in lines if line.startswith(f"tree: hash {prefix}/"))
        result.lists = sorted(line.removeprefix("tree: list ") for line in lines if line.startswith(f"tree: list {prefix}"))
        return result

    def assert_same_graph(self, expected, actual):
        self.assertEqual(actual.returncode, expected.returncode, actual.stderr)
        self.assertEqual(normalized(actual.stdout), normalized(expected.stdout))
        self.assertEqual(actual.diagnostics, expected.stderr.rstrip("\n"))

    def test_committed_files_are_not_read_or_hashed_again(self):
        plain = self.plain()
        cold = self.indexed()
        self.assert_same_graph(plain, cold)
        self.assertEqual(cold.reads, ["deep/second.h", "first.h", "main.cpp", "ya.make"])
        self.assertEqual(cold.lists, [self.project_name, f"{self.project_name}/deep"])
        warm = self.indexed()
        self.assert_same_graph(plain, warm)
        self.assertEqual((warm.reads, warm.hashes, warm.lists), ([], [], []))

    def test_edited_file_is_hashed_and_parsed_once(self):
        self.indexed()
        self.write("deep/second.h", "#pragma once\n#define SECOND 3\n#define THIRD 4\n")
        self.settle("deep")
        plain = self.plain()
        edited = self.indexed()
        self.assert_same_graph(plain, edited)
        self.assertEqual((edited.reads, edited.hashes), (["deep/second.h"], ["deep/second.h"]))
        again = self.indexed()
        self.assert_same_graph(plain, again)
        self.assertEqual((again.reads, again.hashes, again.lists), ([], ["deep/second.h"], []))
        self.commit()
        committed = self.indexed()
        self.assert_same_graph(plain, committed)
        self.assertEqual((committed.reads, committed.hashes), ([], []))

    def test_new_files_and_directories_are_seen(self):
        self.indexed()
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp extra.cpp)\nEND()\nRECURSE(child)\n")
        self.write("extra.cpp", "int extra() { return 0; }\n")
        self.write("child/ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(child.cpp)\nEND()\n")
        self.write("child/child.cpp", "int child() { return 1; }\n")
        plain = self.plain()
        fresh = self.indexed()
        self.assert_same_graph(plain, fresh)
        self.assertEqual(fresh.reads, ["child/child.cpp", "child/ya.make", "extra.cpp", "ya.make"])
        self.assertEqual(fresh.lists, [self.project_name, f"{self.project_name}/child"])
        self.assertEqual(self.indexed().lists, [self.project_name, f"{self.project_name}/child"])
        self.settle(".", "ya.make", "extra.cpp", "child", "child/ya.make", "child/child.cpp")
        self.indexed()
        settled = self.indexed()
        self.assert_same_graph(plain, settled)
        self.assertEqual((settled.reads, settled.lists), ([], []))
        self.assertEqual(settled.hashes, ["child/child.cpp", "child/ya.make", "extra.cpp", "ya.make"])

    def test_cached_test_data_is_read_only_when_it_differs_from_the_index(self):
        self.write("ya.make", f"EXECTEST()\nDATA(arcadia/{self.project_name}/deep arcadia/{self.project_name}/first.h)\n"
                   "RUN(echo answer)\nEND()\n")
        self.settle("ya.make")
        self.commit()
        flags = ("-t", "--cache-tests")
        plain = self.make("--no-tree-index", *flags)
        self.assertEqual(plain.returncode, 0, plain.stderr)
        cold = self.indexed(*flags)
        self.assert_same_graph(plain, cold)
        self.assertEqual((cold.reads, cold.hashes), (["ya.make"], []))
        warm = self.indexed(*flags)
        self.assert_same_graph(plain, warm)
        self.assertEqual((warm.reads, warm.hashes), ([], []))
        self.write("deep/second.h", "#pragma once\n#define SECOND 3\n")
        self.write("deep/untracked.h", "#pragma once\n")
        for _ in range(2):
            changed = self.indexed(*flags)
            self.assert_same_graph(plain, changed)
            self.assertEqual((changed.reads, changed.hashes), (["deep/second.h", "deep/untracked.h"], []))
        (self.project / "deep/untracked.h").chmod(0)
        expected = self.make("--no-tree-index", *flags)
        failed = self.indexed(*flags)
        self.assertNotEqual(failed.returncode, 0)
        self.assertEqual(failed.returncode, expected.returncode)
        self.assertEqual(failed.diagnostics, expected.stderr.rstrip("\n"))
        self.assertIn("deep/untracked.h: permission denied", failed.stderr)
        (self.project / "deep/untracked.h").unlink()
        self.settle("deep", "deep/second.h")
        self.commit()
        committed = self.indexed(*flags)
        self.assert_same_graph(plain, committed)
        self.assertEqual((committed.reads, committed.hashes), ([], []))

    def test_directory_with_a_link_is_listed_every_run(self):
        (self.project / "deep/link.h").symlink_to("second.h")
        self.settle("deep")
        plain = self.plain()
        self.assert_same_graph(plain, self.indexed())
        for _ in range(2):
            result = self.indexed()
            self.assert_same_graph(plain, result)
            self.assertEqual(result.lists, [f"{self.project_name}/deep"])
            self.assertEqual(result.reads, [])

    def test_split_index_is_put_together(self):
        self.git("config", "core.splitIndex", "true")
        self.git("update-index", "--split-index")
        self.write("deep/second.h", "#pragma once\n#define SECOND 5\n")
        self.write("deep/added.h", "#pragma once\n")
        self.write("gone.h", "#pragma once\n")
        self.commit()
        (self.project / "gone.h").unlink()
        self.write("first.h", '#pragma once\n#include "deep/second.h"\n#include "deep/added.h"\n#define FIRST SECOND\n')
        self.settle(".", "deep")
        self.commit()
        self.assertTrue(list((self.root / ".git").glob("sharedindex.*")))
        plain = self.plain()
        cold = self.indexed()
        self.assert_same_graph(plain, cold)
        self.assertEqual((cold.reads, cold.hashes), (["deep/added.h", "deep/second.h", "first.h", "main.cpp", "ya.make"], []))
        warm = self.indexed()
        self.assert_same_graph(plain, warm)
        self.assertEqual((warm.reads, warm.hashes, warm.lists), ([], [], []))

    def test_prefix_compressed_index_is_read(self):
        self.git("update-index", "--index-version", "4")
        self.write("deep/more.h", "#pragma once\n")
        self.settle("deep")
        self.commit()
        plain = self.plain()
        self.assert_same_graph(plain, self.indexed())
        warm = self.indexed()
        self.assert_same_graph(plain, warm)
        self.assertEqual((warm.reads, warm.hashes, warm.lists), ([], [], []))

    def test_sha256_repository(self):
        shutil.rmtree(self.root / ".git")
        self.git("init", "-q", "--object-format=sha256")
        self.commit()
        plain = self.plain()
        self.assert_same_graph(plain, self.indexed())
        warm = self.indexed()
        self.assert_same_graph(plain, warm)
        self.assertEqual((warm.reads, warm.hashes, warm.lists), ([], [], []))
        self.write("first.h", "#pragma once\n#define FIRST 7\n")
        edited = self.indexed()
        self.assertEqual((edited.reads, edited.hashes), (["first.h"], ["first.h"]))
        self.commit()
        committed = self.indexed()
        self.assert_same_graph(self.plain(), committed)
        self.assertEqual((committed.reads, committed.hashes), ([], []))

    def test_index_is_on_by_default_in_a_git_checkout(self):
        build = self.work / "bld"
        plain = self.plain()
        first = self.observed(self.make("--build-dir", str(build), env={"AY_TREE_READS": "1"}))
        self.assert_same_graph(plain, first)
        self.assertEqual(first.reads, ["deep/second.h", "first.h", "main.cpp", "ya.make"])
        self.assertEqual(len(list((build / "tree").glob("*.ayt"))), 1)
        second = self.observed(self.make("--build-dir", str(build), env={"AY_TREE_READS": "1"}))
        self.assert_same_graph(plain, second)
        self.assertEqual((second.reads, second.hashes), ([], []))
        off = self.observed(self.make("--build-dir", str(build), "--no-tree-index", env={"AY_TREE_READS": "1", "AY_TREE_STATS": "1"}))
        self.assertNotIn("tree:", off.stderr)

    def test_checkout_without_a_usable_index_gets_no_tree_index(self):
        index = self.root / ".git/index"
        whole = index.read_bytes()
        for name, contents in (("garbage", b"not an index"), ("version", b"DIRC" + bytes([0, 0, 0, 9]) + bytes(40)),
                               ("truncated", whole[:100]), ("tail", whole + bytes(8))):
            with self.subTest(index=name):
                index.write_bytes(contents)
                result = self.indexed()
                self.assert_same_graph(self.plain(), result)
                self.assertNotIn("tree: hits", result.stderr)
                self.assertFalse(self.index.exists())
