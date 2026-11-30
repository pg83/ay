import fcntl
import json
import os
import shutil
import subprocess

from tst.backends import ay_only
from tst.make.arcmount import ArcMount, FUSE
from tst.make.lib import MakeTest


def normalized(stdout):
    graph = json.loads(stdout)
    for node in graph["graph"]:
        node["inputs"] = sorted(node["inputs"])
    return graph


@ay_only("the source-tree index is an ay feature")
class TreeIndexTest(MakeTest):
    """Runs ay over a directory that answers like an arc mount: ids in xattrs, `arc ls-tree` from a stub client."""

    tree_index_compared = False

    def setUp(self):
        super().setUp()
        self.index = self.work / "index"
        self.mount = ArcMount(self.root, self.work)
        self.environment = {**self.mount.environment, "AY_TREE_READS": "1", "AY_TREE_STATS": "1"}
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        self.write("main.cpp", '#include "first.h"\nint main() { return FIRST; }\n')
        self.write("first.h", '#pragma once\n#include "deep/second.h"\n#define FIRST SECOND\n')
        self.write("deep/second.h", "#pragma once\n#define SECOND 2\n")
        self.write("deep/unused.h", "#pragma once\n")

    def commit(self):
        self.mount.commit(self.project)

    def edit(self, relative, text, hashed=True):
        self.write(relative, text)
        self.mount.edit(self.project, self.project / relative, hashed)

    def forget(self, directory):
        self.mount.edit(self.project, directory)

    def plain(self, *flags):
        result = self.make("--no-tree-index", *flags)
        self.assertEqual(result.returncode, 0, result.stderr)
        return result

    def indexed(self, *flags, **env):
        return self.observed(self.make("--tree-index", str(self.index), *flags, env={**self.environment, **env}))

    def observed(self, result):
        result.diagnostics = "\n".join(line for line in result.stderr.splitlines() if not line.startswith("tree:"))
        result.reads = sorted(
            line.removeprefix(f"tree: read {self.project_name}/") for line in result.stderr.splitlines()
            if line.startswith(f"tree: read {self.project_name}/"))
        result.lists = sorted(
            line.removeprefix("tree: list ") for line in result.stderr.splitlines()
            if line.startswith(f"tree: list {self.project_name}"))
        result.stats = {}
        for line in result.stderr.splitlines():
            if line.startswith("tree: hits="):
                result.stats = {key: int(value) for key, value in (item.split("=") for item in line.split()[1:])}
        return result

    def assert_same_graph(self, expected, actual):
        self.assertEqual(actual.returncode, expected.returncode, actual.stderr)
        self.assertEqual(normalized(actual.stdout), normalized(expected.stdout))
        self.assertEqual(actual.diagnostics, expected.stderr.rstrip("\n"))

    def index_files(self, directory=None):
        return sorted(path.name for path in (directory or self.index).glob("*.ayt"))

    def tool(self, *args):
        result = subprocess.run([self.binary, "dev", "tree", *args], cwd=self.root, text=True, capture_output=True,
                                env={**os.environ, **self.environment}, timeout=60)
        return result

    def test_filled_index_gives_the_same_graph_without_reading_project_files(self):
        self.commit()
        plain = self.plain()
        cold = self.indexed()
        self.assert_same_graph(plain, cold)
        self.assertEqual(cold.reads, ["deep/second.h", "first.h", "main.cpp", "ya.make"])
        self.assertEqual(len(self.index_files()), 1)
        warm = self.indexed(AY_TREE_STRICT="1")
        self.assert_same_graph(plain, warm)
        self.assertEqual(warm.reads, [])
        self.assertEqual(warm.lists, [])

    def test_listings_are_recorded_and_not_read_again(self):
        self.commit()
        cold = self.indexed()
        self.assertEqual(cold.lists, [self.project_name, f"{self.project_name}/deep"])
        self.assertEqual(self.indexed().lists, [])

    def test_directory_missing_from_its_parent_is_not_looked_up_on_disk(self):
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nADDINCL(" + self.project_name + "/absent/inner "
                   + self.project_name + "/first.h/inner)\nSRCS(main.cpp)\nEND()\n")
        self.commit()
        plain = self.make("--no-tree-index", "-k")
        cold = self.indexed("-k")
        self.assert_same_graph(plain, cold)
        self.assertEqual(cold.lists, [self.project_name, f"{self.project_name}/deep"])
        warm = self.indexed("-k")
        self.assert_same_graph(plain, warm)
        self.assertEqual(warm.lists, [])

    def test_file_the_mount_has_not_hashed_is_read_every_run(self):
        self.commit()
        self.indexed()
        self.edit("first.h", "#pragma once\n#define FIRST 1\n", hashed=False)
        plain = self.plain()
        for _ in range(2):
            result = self.indexed()
            self.assert_same_graph(plain, result)
            self.assertEqual(result.reads, ["first.h"])

    def test_edited_header_is_the_only_file_read_again(self):
        self.commit()
        self.indexed()
        self.edit("deep/second.h", '#pragma once\n#include "unused.h"\n#define SECOND 3\n')
        plain = self.plain()
        edited = self.indexed()
        self.assert_same_graph(plain, edited)
        self.assertEqual(edited.reads, ["deep/second.h", "deep/unused.h"])
        again = self.indexed()
        self.assert_same_graph(plain, again)
        self.assertEqual(again.reads, [])
        self.commit()
        committed = self.indexed(AY_TREE_STRICT="1")
        self.assert_same_graph(plain, committed)
        self.assertEqual(committed.reads, [])

    def test_edit_reverted_to_committed_content_reuses_old_facts(self):
        self.commit()
        self.indexed()
        original = (self.project / "first.h").read_text()
        self.edit("first.h", "#pragma once\n#define FIRST 1\n")
        self.indexed()
        self.edit("first.h", original)
        reverted = self.indexed()
        self.assert_same_graph(self.plain(), reverted)
        self.assertEqual(reverted.reads, [])

    def test_added_and_removed_files_change_the_graph_like_without_index(self):
        self.commit()
        self.indexed()
        self.edit("extra.cpp", '#include "deep/unused.h"\nint extra() { return 0; }\n')
        self.edit("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp extra.cpp)\nEND()\n")
        added = self.indexed()
        self.assert_same_graph(self.plain(), added)
        self.assertEqual(added.reads, ["deep/unused.h", "extra.cpp", "ya.make"])
        (self.project / "extra.cpp").unlink()
        self.edit("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        removed = self.indexed()
        self.assert_same_graph(self.plain(), removed)
        self.assertNotEqual(normalized(removed.stdout), normalized(added.stdout))
        self.assertEqual(removed.reads, [])

    def test_new_directory_is_listed_from_disk_and_recorded_after_commit(self):
        self.commit()
        self.indexed()
        self.edit("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\nRECURSE(child)\n")
        self.edit("child/ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(child.cpp)\nEND()\n")
        self.edit("child/child.cpp", "int child() { return 1; }\n")
        self.forget(self.project / "child")
        plain = self.plain()
        grown = self.indexed()
        self.assert_same_graph(plain, grown)
        self.assertEqual(grown.reads, ["child/child.cpp", "child/ya.make", "ya.make"])
        self.assertEqual(grown.lists, [self.project_name, f"{self.project_name}/child"])
        self.assertEqual(self.indexed().lists, [self.project_name, f"{self.project_name}/child"])
        self.commit()
        self.indexed()
        committed = self.indexed(AY_TREE_STRICT="1")
        self.assert_same_graph(plain, committed)
        self.assertEqual(committed.lists, [])

    def test_makefile_diagnostics_are_the_same_from_a_filled_index(self):
        cases = {
            "lexer": "LIBRARY()\nSRCS(main.cpp \"unterminated)\nEND()\n",
            "recurse": "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\nRECURSE(first.h)\n",
            "resource": "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nRESOURCE(only_one)\nEND()\n",
        }
        for name, makefile in cases.items():
            with self.subTest(name=name):
                self.write("ya.make", makefile)
                self.commit()
                plain = self.make("-k")
                cold = self.indexed("-k")
                warm = self.indexed("-k", AY_TREE_STRICT="1")
                self.assertNotEqual(plain.stderr, "")
                for result in (cold, warm):
                    self.assertEqual(result.returncode, plain.returncode)
                    self.assertEqual(result.stdout, plain.stdout)
                    self.assertEqual(result.diagnostics, plain.stderr.rstrip("\n"))
                self.assertEqual(warm.reads, [])

    def test_compaction_keeps_only_the_facts_of_the_run(self):
        self.commit()
        self.indexed()
        self.edit("first.h", '#pragma once\n#define FIRST 1\n')
        self.indexed()
        self.assertEqual(len(self.index_files()), 2)
        before = self.tool("stat", str(self.index))
        compact = self.indexed("--tree-compact")
        after = self.tool("stat", str(self.index))
        self.assertEqual(len(self.index_files()), 1)
        keys = lambda result: int(result.stdout.splitlines()[-1].split()[1].removeprefix("keys="))
        self.assertLess(keys(after), keys(before))
        again = self.indexed(AY_TREE_STRICT="1")
        self.assert_same_graph(self.plain(), again)
        self.assertEqual(again.stats["recorded"], 0)
        self.assertEqual(compact.stats["hits"] + compact.stats["recorded"], keys(after))

    def test_shared_index_is_read_and_left_untouched(self):
        self.commit()
        self.indexed()
        shared = self.index
        self.index = self.work / "own"
        for source in (shared, shared / self.index_files(shared)[0]):
            with self.subTest(shared=source.name):
                snapshot = {path.name: path.read_bytes() for path in shared.iterdir()}
                result = self.indexed("--tree-shared", str(source), AY_TREE_STRICT="1")
                self.assert_same_graph(self.plain(), result)
                self.assertEqual(result.reads, [])
                self.assertEqual(self.index_files(), [])
                self.assertEqual({path.name: path.read_bytes() for path in shared.iterdir()}, snapshot)

    def test_merge_and_stat_commands(self):
        self.commit()
        self.indexed()
        self.edit("first.h", "#pragma once\n#define FIRST 1\n")
        self.indexed()
        (self.index / "junk.ayt").write_bytes(b"not an index at all")
        stat = self.tool("stat", str(self.index))
        self.assertEqual(stat.returncode, 0, stat.stderr)
        self.assertIn("junk.ayt: not a tree index", stat.stdout)
        total = stat.stdout.splitlines()[-1]
        merged = self.tool("merge", str(self.index))
        self.assertEqual(merged.returncode, 0, merged.stderr)
        self.assertEqual(len(self.index_files()), 2)
        self.assertEqual(self.tool("stat", str(self.index)).stdout.splitlines()[-1].split()[1], total.split()[1])
        result = self.indexed()
        self.assert_same_graph(self.plain(), result)
        self.assertEqual(result.reads, [])
        usage = self.tool("stat")
        self.assertNotEqual(usage.returncode, 0)
        self.assertIn("usage: ay dev tree", usage.stderr)

    def test_imported_listings_spare_reading_directories(self):
        self.commit()
        imported = self.tool("import", str(self.index), "HEAD", self.project_name)
        self.assertEqual(imported.returncode, 0, imported.stderr)
        self.assertIn("imported: directories=2 entries=6 skipped=0", imported.stdout)
        first = self.indexed()
        self.assert_same_graph(self.plain(), first)
        self.assertEqual(first.lists, [])
        self.assertEqual(first.reads, ["deep/second.h", "first.h", "main.cpp", "ya.make"])
        whole = self.tool("import", str(self.work / "whole"), "HEAD")
        self.assertIn("imported: directories=2 entries=6 skipped=0", whole.stdout)
        for args, message in (
            (["import", str(self.index)], "usage: ay dev tree import"),
            (["import", str(self.index), "HEAD", "no/such/dir"], "is not a directory of that revision"),
            (["import", str(self.index), "main"], "unknown revision"),
        ):
            with self.subTest(args=args):
                failed = self.tool(*args)
                self.assertNotEqual(failed.returncode, 0)
                self.assertIn(message, failed.stderr)

    def test_index_is_on_by_default_in_an_arc_checkout(self):
        self.commit()
        plain = self.plain()
        build = self.work / "bld"
        default = self.observed(self.make("--build-dir", str(build), env=self.environment))
        self.assertEqual(default.stats, {})
        self.assertFalse((build / "tree").exists())
        (self.root / ".arc").mkdir()
        first = self.observed(self.make("--build-dir", str(build), env=self.environment))
        self.assert_same_graph(plain, first)
        self.assertEqual(first.reads, ["deep/second.h", "first.h", "main.cpp", "ya.make"])
        self.assertEqual(len(self.index_files(build / "tree")), 1)
        second = self.observed(self.make("--build-dir", str(build), env=self.environment))
        self.assert_same_graph(plain, second)
        self.assertEqual(second.reads, [])
        for flags, env in ((["--no-tree-index"], {}), (["--no-tree-index"], {"AY_TREE_INDEX": str(self.index)})):
            off = self.observed(self.make("--build-dir", str(build), *flags, env={**self.environment, **env}))
            self.assert_same_graph(plain, off)
            self.assertEqual(off.stats, {})
            self.assertFalse(self.index.exists())
        self.assertEqual(len(self.index_files(build / "tree")), 1)
        explicit = self.indexed("--build-dir", str(build))
        self.assertEqual(len(self.index_files()), 1)
        self.assertEqual(explicit.reads, ["deep/second.h", "first.h", "main.cpp", "ya.make"])

    def test_directory_that_is_not_an_arc_mount_gets_no_index(self):
        os.removexattr(self.root, FUSE)
        result = self.indexed()
        self.assert_same_graph(self.plain(), result)
        self.assertEqual(result.stats, {})
        self.assertFalse(self.index.exists())

    def damaged(self, name, change):
        """A copy of the index the test first filled, with its file changed by change(bytearray, layout)."""
        if not hasattr(self, "filled"):
            self.filled = self.index
        directory = self.work / f"damaged-{name}"
        shutil.copytree(self.filled, directory)
        target = directory / self.index_files(directory)[0]
        data = bytearray(target.read_bytes())
        slot = lambda number: int.from_bytes(data[8 * number:8 * number + 8], "little")
        layout = {"strings": (slot(3), slot(2)), "keys": (slot(7), slot(6)),
                  "fanout": (slot(9), (1 << slot(8)) + 1), "words": (slot(10), slot(11))}
        target.write_bytes(change(data, layout) or data)
        return directory, target

    def test_index_files_that_are_not_indexes_are_ignored(self):
        self.commit()
        self.indexed()
        plain = self.plain()

        def magic(data, layout):
            data[0] ^= 0xFF

        def size(data, layout):
            data += bytes(8)

        def fanout(data, layout):
            offset, count = layout["fanout"]
            data[offset + 4 * (count - 1)] ^= 0xFF

        for change in (magic, size, fanout):
            with self.subTest(change=change.__name__):
                self.index, target = self.damaged(change.__name__, change)
                result = self.indexed()
                self.assert_same_graph(plain, result)
                self.assertEqual(result.reads, ["deep/second.h", "first.h", "main.cpp", "ya.make"])
                self.assertIn(f"{target}: not a tree index", self.tool("stat", str(self.index)).stdout)
        self.index, target = self.damaged("unreadable", lambda data, layout: None)
        target.chmod(0)
        self.addCleanup(target.chmod, 0o600)
        self.assert_same_graph(plain, self.indexed())

    def test_damaged_facts_are_reported_as_a_corrupt_index(self):
        self.commit()
        self.indexed()

        def words(data, layout):
            offset, count = layout["words"]
            data[offset:offset + 4 * count] = b"\xff" * (4 * count)

        def numbers(data, layout):
            keys, count = layout["keys"]
            base = layout["words"][0]
            for record in range(count):
                at = base + 4 * int.from_bytes(data[keys + 24 * record + 16:keys + 24 * record + 20], "little")
                if int.from_bytes(data[at:at + 4], "little"):
                    data[at + 4:at + 8] = (0xFFFFFF).to_bytes(4, "little")

        def text(data, layout):
            offset, count = layout["strings"]
            offsets = offset + 16 * count
            data[offsets:offsets + 4 * count] = (0xFFFFFFF0).to_bytes(4, "little") * count

        def length(data, layout):
            keys, count = layout["keys"]
            for record in range(count):
                at = keys + 24 * record + 20
                size = int.from_bytes(data[at:at + 4], "little")
                data[at:at + 4] = max(size - 1, 1).to_bytes(4, "little")

        for change in (words, numbers, text, length):
            with self.subTest(change=change.__name__):
                self.index, target = self.damaged(change.__name__, change)
                result = self.indexed()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(f"tree index {target} is corrupt; remove it", result.stderr)
        self.index, target = self.damaged("merge", numbers)
        shutil.copy(target, target.with_name("copy.ayt"))
        merged = self.tool("merge", str(self.index))
        self.assertNotEqual(merged.returncode, 0)
        self.assertIn("is corrupt; remove it", merged.stderr)

    def test_small_index_files_are_merged(self):
        self.commit()
        self.indexed()
        big = self.index_files()
        for number in range(8):
            self.edit("first.h", f"#pragma once\n#define FIRST {number}\n")
            self.indexed()
        files = self.index_files()
        self.assertEqual(len(files), 2)
        self.assertIn(big[0], files)
        result = self.indexed()
        self.assert_same_graph(self.plain(), result)
        self.assertEqual(result.reads, [])
        shared, self.index = self.index, self.work / "small"
        for number in range(9):
            self.edit("first.h", f"#pragma once\n#define FIRST {100 + number}\n")
            self.indexed("--tree-shared", str(shared))
        self.assertEqual(len(self.index_files()), 1)
        result = self.indexed("--tree-shared", str(shared))
        self.assert_same_graph(self.plain(), result)
        self.assertEqual(result.reads, [])

    def test_merge_command_drops_repeated_facts_and_needs_two_files(self):
        self.commit()
        self.indexed()
        only = self.index / self.index_files()[0]
        self.assertEqual(self.tool("merge", str(self.index)).stdout, "")
        keys = self.tool("stat", str(self.index)).stdout.splitlines()[-1].split()[1]
        shutil.copy(only, self.index / "copy.ayt")
        merged = self.tool("merge", str(self.index))
        self.assertEqual(merged.returncode, 0, merged.stderr)
        self.assertEqual(len(self.index_files()), 1)
        self.assertEqual(self.tool("stat", str(self.index)).stdout.splitlines()[-1].split()[1], keys)

    def test_busy_or_broken_lock_leaves_the_index_files_alone(self):
        self.commit()
        self.indexed()
        with open(self.index / "lock", "w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            self.edit("first.h", "#pragma once\n#define FIRST 1\n")
            self.indexed("--tree-compact")
            self.assertEqual(len(self.index_files()), 2)
        (self.index / "lock").unlink()
        (self.index / "lock").mkdir()
        self.edit("first.h", "#pragma once\n#define FIRST 2\n")
        result = self.indexed("--tree-compact")
        self.assert_same_graph(self.plain(), result)
        self.assertEqual(len(self.index_files()), 3)

    def test_cached_test_data_is_read_only_where_the_mount_has_no_id(self):
        self.write("ya.make", f"EXECTEST()\nDATA(arcadia/{self.project_name}/deep arcadia/{self.project_name}/first.h)\n"
                   "RUN(echo answer)\nEND()\n")
        self.commit()
        flags = ("-t", "--cache-tests")
        plain = self.plain(*flags)
        cold = self.indexed(*flags)
        self.assert_same_graph(plain, cold)
        self.assertEqual(cold.reads, ["ya.make"])
        warm = self.indexed(*flags, AY_TREE_STRICT="1")
        self.assert_same_graph(plain, warm)
        self.assertEqual(warm.reads, [])
        self.edit("deep/second.h", "#pragma once\n#define SECOND 3\n", hashed=False)
        for _ in range(2):
            changed = self.indexed(*flags)
            self.assert_same_graph(plain, changed)
            self.assertEqual(changed.reads, ["deep/second.h"])
        strict = self.indexed(*flags, AY_TREE_STRICT="1")
        self.assertNotEqual(strict.returncode, 0)
        self.assertIn(f"tree: strict mode: {self.project_name}/deep/second.h was read from the source tree", strict.stderr)
        (self.project / "deep/second.h").chmod(0)
        expected = self.make("--no-tree-index", *flags)
        failed = self.indexed(*flags)
        self.assertNotEqual(failed.returncode, 0)
        self.assertEqual(failed.returncode, expected.returncode)
        self.assertEqual(failed.diagnostics, expected.stderr.rstrip("\n"))
        self.assertIn("deep/second.h: permission denied", failed.stderr)
        (self.project / "deep/second.h").chmod(0o644)
        self.edit("deep/second.h", "#pragma once\n#define SECOND 4\n")
        hashed = self.indexed(*flags)
        self.assert_same_graph(plain, hashed)
        self.assertEqual(hashed.reads, [])

    def test_strict_mode_fails_on_a_source_read(self):
        self.commit()
        self.indexed()
        self.edit("first.h", "#pragma once\n#define FIRST 1\n")
        result = self.indexed(AY_TREE_STRICT="1")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(f"tree: strict mode: {self.project_name}/first.h was read from the source tree", result.stderr)

    def test_files_without_ids_and_odd_paths_are_read_every_run(self):
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nADDINCL(${ARCADIA_ROOT}/" + self.project_name
                   + "/deep/empty)\nSRCS(main.cpp deep/../extra.cpp)\nEND()\n")
        self.write("extra.cpp", '#include "noid.h"\nint extra() { return NOID; }\n')
        (self.project / "deep/empty").mkdir()
        self.commit()
        self.write("noid.h", "#pragma once\n#define NOID 1\n")
        self.forget(self.project)
        plain = self.plain()
        for _ in range(2):
            result = self.indexed()
            self.assert_same_graph(plain, result)
            self.assertIn("noid.h", result.reads)

    def test_very_long_string_is_stored_like_any_other(self):
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nSET(BIG \"" + "x" * (1 << 24) + "\")\nSRCS(main.cpp)\nEND()\n")
        self.commit()
        plain = self.plain()
        self.assert_same_graph(plain, self.indexed())
        again = self.indexed(AY_TREE_STRICT="1")
        self.assert_same_graph(plain, again)
        self.assertEqual(again.reads, [])

    def test_import_skips_what_it_cannot_describe(self):
        self.commit()
        project = self.project_name
        ident = "11" * 20
        cases = {
            "link": (f"040000 tree {ident}\t{project}\n120000 blob {ident}\t{project}/link\n", "directories=0 entries=0 skipped=1"),
            "other": (f"160000 commit {ident}\t{project}\n", "directories=0 entries=0 skipped=0"),
            "good": (f"040000 tree {ident}\t{project}\n100755 blob {ident}\t{project}/tool\n", "directories=1 entries=1 skipped=0"),
        }
        for name, (answer, summary) in cases.items():
            with self.subTest(case=name):
                self.mount.answer("ls-tree", answer)
                imported = self.tool("import", str(self.work / f"import-{name}"), "HEAD")
                self.assertEqual(imported.returncode, 0, imported.stderr)
                self.assertIn("imported: " + summary, imported.stdout)
                self.assertEqual(len(self.index_files(self.work / f"import-{name}")), int(name == "good"))
        failures = {
            "tab": ("no tab here\n", "unexpected line"),
            "fields": ("100644 blob\tpath\n", "unexpected line"),
            "hex": (f"100644 blob {'zz' * 20}\tpath\n", "unexpected line"),
            "quoted": (f"100644 blob {ident}\t\"quo\\ted\"\n", "unexpected line"),
            "orphan": (f"040000 tree {ident}\t{project}\n100644 blob {ident}\t{project}/ghost/file\n", "is listed outside its directory"),
            "status": (f"040000 tree {ident}\t{project}\n", "exit status 3"),
        }
        for name, (answer, message) in failures.items():
            with self.subTest(case=name):
                self.mount.answer("ls-tree", answer, code=3 if name == "status" else 0)
                failed = self.tool("import", str(self.work / f"import-{name}"), "HEAD")
                self.assertNotEqual(failed.returncode, 0)
                self.assertIn(message, failed.stderr)
