import io
import os
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path

from index_test import KIND_UNRESOLVED_LINK, MAGIC, MAGIC_UNRESOLVED_LINKS, MODE_SYMLINK, IndexedReader

INDEX = os.environ["AY_INDEX_BINARY"]
INDEXMERGE = os.environ["AY_INDEXMERGE_BINARY"]


class IndexMergeTest(unittest.TestCase):
    def setUp(self):
        self.directory = Path(tempfile.mkdtemp())
        self.addCleanup(lambda: __import__("shutil").rmtree(self.directory))
        self.count = 0

    def index(self, members):
        archive = io.BytesIO()
        with tarfile.open(fileobj=archive, mode="w") as stream:
            for name, kind, value, *mode in members:
                info = tarfile.TarInfo(name)
                if mode:
                    info.mode = mode[0]
                if kind == "file":
                    info.size = len(value)
                    stream.addfile(info, io.BytesIO(value))
                    continue
                info.type = {"dir": tarfile.DIRTYPE, "sym": tarfile.SYMTYPE}[kind]
                info.linkname = value or ""
                stream.addfile(info)
        self.count += 1
        output = self.directory / f"{self.count}.indexed"
        with output.open("wb") as stdout:
            subprocess.run([INDEX], input=archive.getvalue(), stdout=stdout, check=True,
                           env={**os.environ, "TMPDIR": str(self.directory)})
        return output

    def merge(self, *inputs):
        output = self.directory / "merged.indexed"
        result = subprocess.run([INDEXMERGE, "--out", str(output), *map(str, inputs)], capture_output=True, text=True)
        return result, output

    def test_union_matches_index_of_the_union(self):
        first = [
            ("a/one.txt", "file", b"1"),
            ("a/shared.txt", "file", b"shared"),
            ("empty", "dir", None),
            ("b/x", "file", b"x"),
        ]
        second = [
            ("a/shared.txt", "file", b"shared"),
            ("a/two.txt", "file", b"22"),
            ("c/y", "file", b"yy"),
            ("other", "dir", None),
        ]
        result, merged = self.merge(self.index(first), self.index(second))
        self.assertEqual(result.returncode, 0, result.stderr)
        union = IndexedReader(self.index(first + second[1:]))
        reader = IndexedReader(merged)
        self.assertEqual(reader.tree(), union.tree())
        self.assertEqual(len(reader.data), len(b"1sharedx22yy"))

    def test_links_resolve_across_slices_like_the_physical_union(self):
        slices = [
            [
                ("file-link", "sym", "real/value"),
                ("dir-link", "sym", "real"),
                ("nested/relative", "sym", "../dir-link/value"),
                ("nested/canonical-parent", "sym", "local-dir/../value"),
                ("nested/local-dir", "sym", "../real/subdir"),
                ("chain", "sym", "nested/relative"),
                ("empty-link", "sym", "empty/"),
            ],
            [
                ("real/value", "file", b"payload", 0o640),
                ("real/subdir/item", "file", b"item"),
                ("empty", "dir", None),
            ],
        ]
        reference = IndexedReader(self.index(slices[0] + slices[1]))
        inputs = [self.index(members) for members in slices]
        for order in (inputs, inputs[::-1]):
            with self.subTest(order=order):
                result, merged = self.merge(*order)
                self.assertEqual(result.returncode, 0, result.stderr)
                reader = IndexedReader(merged)
                self.assertEqual(reader.tree(), reference.tree())
                self.assertEqual(reader.magic, MAGIC)
                for alias, target in (
                    ("file-link", "real/value"), ("dir-link", "real"),
                    ("nested/relative", "real/value"), ("nested/canonical-parent", "real/value"),
                    ("nested/local-dir", "real/subdir"), ("chain", "real/value"),
                    ("empty-link", "empty"),
                ):
                    i = reader.lookup(alias)
                    ref = reference.lookup(alias)
                    self.assertEqual(reader.entries[i][2:4], reference.entries[ref][2:4])
                    self.assertEqual(reader.link_text(i), reference.link_text(ref))
                    self.assertEqual(reader.entries[i][4:], reader.entries[reader.lookup(target)][4:])
                self.assertEqual(len(reader.data), len(reference.data))

    def test_link_walk_follows_existing_aliases_before_parent_components(self):
        first = [("link", "sym", "nested/already/../value")]
        second = [
            ("nested/already", "sym", "../real/subdir"),
            ("nested/value", "file", b"wrong"),
            ("real/subdir/item", "file", b"item"),
            ("real/value", "file", b"right"),
        ]
        reference = IndexedReader(self.index(first + second))
        inputs = self.index(first), self.index(second)
        for order in (inputs, inputs[::-1]):
            with self.subTest(order=order):
                result, merged = self.merge(*order)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(IndexedReader(merged).tree(), reference.tree())

    def test_resolved_links_follow_targets_that_gain_contents(self):
        first = [
            ("directory", "dir", None),
            ("file", "file", b"", 0o644),
            ("dir-link", "sym", "directory"),
            ("file-link", "sym", "file"),
        ]
        populated = [("directory/child", "file", b"child"), ("file", "file", b"payload", 0o640)]
        reference = IndexedReader(self.index(first[:1] + first[2:] + populated))
        for repeated_aliases in ([], first[2:]):
            inputs = self.index(first), self.index(populated + repeated_aliases)
            for order in (inputs, inputs[::-1]):
                with self.subTest(repeated_aliases=repeated_aliases, order=order):
                    result, merged = self.merge(*order)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    reader = IndexedReader(merged)
                    self.assertEqual(reader.tree(), reference.tree())
                    self.assertEqual(reader.magic, MAGIC)
                    for alias, target in (("dir-link", "directory"), ("file-link", "file")):
                        i = reader.lookup(alias)
                        self.assertEqual(reader.entries[i][2:4], reference.entries[reference.lookup(alias)][2:4])
                        self.assertEqual(reader.entries[i][4:], reader.entries[reader.lookup(target)][4:])

    def test_missing_cyclic_and_outside_links_stay_unresolved(self):
        first = [
            ("missing", "sym", "absent"),
            ("left", "sym", "right"),
            ("self", "sym", "self"),
            ("absolute", "sym", "/value"),
            ("outside", "sym", "../value"),
            ("file-as-dir", "sym", "value/"),
            ("missing-component", "sym", "absent/../value"),
            ("empty-text", "sym", ""),
        ]
        second = [("right", "sym", "left"), ("value", "file", b"value")]
        reference = IndexedReader(self.index(first + second))
        inputs = self.index(first), self.index(second)
        for order in (inputs, inputs[::-1]):
            with self.subTest(order=order):
                result, merged = self.merge(*order)
                self.assertEqual(result.returncode, 0, result.stderr)
                reader = IndexedReader(merged)
                self.assertEqual(reader.magic, MAGIC_UNRESOLVED_LINKS)
                self.assertEqual(reader.tree(), reference.tree())
                for name, kind, text in first + second:
                    if kind == "sym":
                        i = reader.lookup(name)
                        self.assertEqual(reader.entries[i][2:], reference.entries[reference.lookup(name)][2:])
                        self.assertEqual(reader.link_text(i), text.encode())

    def test_links_keep_the_packers_depth_limit(self):
        first = [(f"link-{i}", "sym", f"link-{i + 1}" if i < 40 else "target") for i in range(41)]
        second = [("link-1", "sym", "link-2"), ("target", "file", b"value")]
        reference = IndexedReader(self.index(first + second[1:]))
        inputs = self.index(first), self.index(second)
        for order in (inputs, inputs[::-1]):
            with self.subTest(order=order):
                result, merged = self.merge(*order)
                self.assertEqual(result.returncode, 0, result.stderr)
                reader = IndexedReader(merged)
                self.assertEqual(reader.magic, MAGIC_UNRESOLVED_LINKS)
                self.assertEqual(reader.tree(), reference.tree())
                self.assertEqual(reader.entries[reader.lookup("link-0")][2], KIND_UNRESOLVED_LINK)
                self.assertEqual(reader.read("link-1"), b"value")

    def test_link_to_an_ancestor_reuses_its_child_range(self):
        first = [("alias", "sym", "nested/back"), ("value", "file", b"value")]
        second = [("nested/back", "sym", "..")]
        reference = IndexedReader(self.index(first + second))
        inputs = self.index(first), self.index(second)
        for order in (inputs, inputs[::-1]):
            with self.subTest(order=order):
                result, merged = self.merge(*order)
                self.assertEqual(result.returncode, 0, result.stderr)
                reader = IndexedReader(merged)
                self.assertEqual(reader.magic, MAGIC)
                self.assertEqual(reader.entries, reference.entries)
                self.assertEqual(reader.entries[reader.lookup("alias")][4:], reader.entries[0][4:])
                self.assertEqual(reader.read("alias/nested/back/value"), b"value")

    def test_unresolved_links_with_different_destinations_disagree(self):
        first = self.index([("dir/link", "sym", "first")])
        second = self.index([("dir/link", "sym", "second")])
        resolved = self.index([("dir/link", "sym", "first"), ("dir/first", "file", b"target")])
        for order in ((first, second), (second, first), (first, resolved, second), (resolved, second, first)):
            with self.subTest(order=order):
                result, _ = self.merge(*order)
                self.assertEqual(result.returncode, 1, result.stderr)
                self.assertIn("dir/link disagrees with an earlier input", result.stderr)

    def test_empty_directory_gains_children_from_another_input(self):
        first = self.index([("e", "dir", None), ("f", "dir", None), ("g/z", "file", b"z")])
        second = self.index([("f/inner.txt", "file", b"in")])
        result, merged = self.merge(first, second)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(IndexedReader(merged).tree(), {
            "e/": None, "f/": None, "f/inner.txt": b"in", "g/": None, "g/z": b"z",
        })

    def test_directory_links_stay_links(self):
        first = self.index([("real/a.txt", "file", b"a"), ("link", "sym", "real")])
        second = self.index([("real/b.txt", "file", b"bb"), ("link", "sym", "real")])
        result, merged = self.merge(first, second)
        self.assertEqual(result.returncode, 0, result.stderr)
        reader = IndexedReader(merged)
        self.assertEqual(reader.tree(), {
            "link/": None, "link/a.txt": b"a", "link/b.txt": b"bb",
            "real/": None, "real/a.txt": b"a", "real/b.txt": b"bb",
        })
        link = reader.entries[reader.lookup("link")]
        real = reader.entries[reader.lookup("real")]
        self.assertTrue(link[3] & MODE_SYMLINK)
        self.assertEqual(link[4:], real[4:])
        self.assertEqual(len(reader.data), len(b"abb"))

    def test_file_and_empty_directory_links_keep_their_destinations(self):
        first = self.index([
            ("nested/empty", "dir", None),
            ("another-empty", "dir", None),
            ("one.txt", "file", b""),
            ("two.txt", "file", b""),
            ("dir-link", "sym", "nested/empty"),
            ("file-link", "sym", "two.txt"),
        ])
        second = self.index([("nested/sibling.txt", "file", b"content")])
        result, merged = self.merge(first, second)
        self.assertEqual(result.returncode, 0, result.stderr)
        reader = IndexedReader(merged)
        for name, target in (("dir-link", b"nested/empty"), ("file-link", b"two.txt")):
            with self.subTest(name=name):
                self.assertEqual(reader.link_text(reader.lookup(name)), target)

    def test_unresolved_links_survive_unless_an_input_has_a_resolved_entry(self):
        first = self.index([
            ("dangling", "sym", "missing"),
            ("file-link", "sym", "file.txt"),
            ("dir-link", "sym", "dir"),
        ])
        second = self.index([
            ("file.txt", "file", b"file"),
            ("file-link", "sym", "file.txt"),
            ("dir/value.txt", "file", b"value"),
            ("dir-link", "sym", "dir"),
        ])
        for inputs in ((first, second), (second, first)):
            result, merged = self.merge(*inputs)
            self.assertEqual(result.returncode, 0, result.stderr)
            reader = IndexedReader(merged)
            self.assertEqual(reader.magic, MAGIC_UNRESOLVED_LINKS)
            dangling = reader.lookup("dangling")
            self.assertEqual(reader.entries[dangling][2], KIND_UNRESOLVED_LINK)
            self.assertEqual(reader.link_text(dangling), b"missing")
            self.assertEqual(reader.read("file-link"), b"file")
            self.assertEqual(reader.read("dir-link/value.txt"), b"value")

    def test_placeholders_yield_to_contents(self):
        placeholder = self.index([("a/ya.make", "file", b""), ("a/empty", "file", b"")])
        real = self.index([("a/ya.make", "file", b"LIBRARY()\n"), ("a/empty", "file", b"")])
        for inputs in ((placeholder, real), (real, placeholder)):
            result, merged = self.merge(*inputs)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(IndexedReader(merged).tree(), {
                "a/": None, "a/empty": b"", "a/ya.make": b"LIBRARY()\n",
            })

    def test_disagreeing_file_fails(self):
        result, _ = self.merge(self.index([("a.txt", "file", b"one")]), self.index([("a.txt", "file", b"three")]))
        self.assertEqual(result.returncode, 1)
        self.assertIn("a.txt disagrees with an earlier input", result.stderr)


if __name__ == "__main__":
    unittest.main()
