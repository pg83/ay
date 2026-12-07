import contextlib
import io
import json
import os
import subprocess
import sys
import tarfile
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import provision


MODULE = "devtools/ya/build/build_opts/distbs"
DEFINITION = f"{MODULE}/__init__.py"
LIVE_TOOLS = ("AY_PROVISION_SOURCE", "AY_PROVISION_BINARY", "AY_INDEX_BINARY")


class ProvisionTest(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.work = Path(work.name)
        self.source = self.work / "source"
        self.source.mkdir()
        self.slice = self.work / "slice"

    def build_slice(self, *, reads=(), listed=(), exists=(), links=None):
        with contextlib.redirect_stdout(io.StringIO()):
            self.assertIsNone(provision.build_slice(self.source, self.slice, reads, listed, exists, links or {}))

    def unpack_slice(self):
        archive_file = self.work / "slice.tar"
        with tarfile.open(archive_file, "w") as archive:
            archive.add(self.slice, arcname="checkout")
        self.source.rename(self.work / "moved-source")
        unpacked = self.work / "unpacked"
        with tarfile.open(archive_file) as archive:
            archive.extractall(unpacked, filter="data")
        return unpacked / "checkout"

    def test_archives_build_configuration_link_chain(self):
        scripts = self.source / "build/scripts"
        scripts.mkdir(parents=True)
        contents = b"build configuration\n"
        (scripts / "original").write_bytes(contents)
        (scripts / "alias").symlink_to("original")
        (scripts / "current").symlink_to("alias")

        self.build_slice()
        archived = self.unpack_slice() / "build/scripts"

        self.assertEqual(os.readlink(archived / "current"), "alias")
        self.assertEqual(os.readlink(archived / "alias"), "original")
        self.assertEqual((archived / "original").read_bytes(), contents)
        self.assertEqual((archived / "current").read_bytes(), contents)

    def test_copies_the_embedded_frontend_module(self):
        module = self.source / MODULE
        module.mkdir(parents=True)
        definition = (
            b"class BuildMethodOptions(yarg.Options):\n"
            b"    def postprocess2(self, params):\n"
            b"        if self.use_distbuild:\n"
            b"            params.flags['UNRELATED_SWITCH'] = 'source-defined-value'\n"
        )
        (self.source / DEFINITION).write_bytes(definition)
        (module / "ya.make").write_text("PY3_LIBRARY()\nPY_SRCS(__init__.py)\nEND()\n")
        (module / "alias.py").symlink_to("__init__.py")
        (module.parent / "unrelated.py").write_text("unselected")

        self.build_slice(listed={MODULE}, exists={DEFINITION})

        self.assertEqual((self.slice / DEFINITION).read_bytes(), definition)
        self.assertEqual((self.slice / MODULE / "ya.make").read_bytes(), (module / "ya.make").read_bytes())
        alias = self.slice / MODULE / "alias.py"
        self.assertEqual(os.readlink(alias), "__init__.py")
        self.assertEqual(alias.read_bytes(), definition)
        self.assertFalse((self.slice / MODULE).with_name("unrelated.py").exists())

    def test_archives_the_target_of_a_linked_frontend_definition(self):
        module = self.source / MODULE
        module.mkdir(parents=True)
        definition = b"class BuildMethodOptions:\n    pass\n"
        physical = Path(MODULE).with_name("shared_flags.py")
        (self.source / physical).write_bytes(definition)
        (module.parent / "unrelated.py").write_text("unselected")
        (module / "ya.make").write_text("PY3_LIBRARY()\nPY_SRCS(__init__.py)\nEND()\n")
        target = "../shared_flags.py"
        (self.source / DEFINITION).symlink_to(target)

        self.assertEqual((self.source / DEFINITION).read_bytes(), definition)
        self.build_slice()
        root = self.unpack_slice()

        self.assertEqual(os.readlink(root / DEFINITION), target)
        self.assertTrue((root / physical).is_file(), f"{physical} missing from archive")
        self.assertEqual((root / physical).read_bytes(), definition)
        self.assertEqual((root / DEFINITION).read_bytes(), definition)
        self.assertFalse((root / physical.with_name("unrelated.py")).exists())

    def test_archives_an_untraced_relative_link_to_the_frontend_module(self):
        physical = self.source / "frontend" / "options"
        physical.mkdir(parents=True)
        definition = b"class BuildMethodOptions:\n    pass\n"
        (physical / "__init__.py").write_bytes(definition)
        (physical.parent / "unrelated.py").write_text("unselected")
        module = self.source / MODULE
        module.parent.mkdir(parents=True)
        target = os.path.relpath(physical, module.parent)
        module.symlink_to(target)

        self.assertEqual((self.source / DEFINITION).read_bytes(), definition)
        self.build_slice()
        root = self.unpack_slice()

        self.assertEqual(os.readlink(root / MODULE), target)
        self.assertEqual((root / DEFINITION).read_bytes(), definition)
        self.assertEqual((root / "frontend/options/__init__.py").read_bytes(), definition)
        self.assertFalse((root / "frontend/unrelated.py").exists())

    def test_archives_a_linked_frontend_parent_with_traced_and_listed_paths(self):
        parent = Path(MODULE).parent
        link = self.source / parent
        link.parent.mkdir(parents=True)
        physical = self.source / "frontend"
        physical_module = physical / "distbs"
        physical_module.mkdir(parents=True)
        target = os.path.relpath(physical, link.parent)
        link.symlink_to(target)
        (physical_module / "__init__.py").write_text("traced definition")
        (physical_module / "ya.make").write_text("untraced module content")
        (physical / "read.py").write_text("traced sibling")
        (physical / "listed.py").write_text("listed sibling")

        self.slice.mkdir()
        (self.slice / "stale").touch()
        self.build_slice(reads={DEFINITION, "frontend/read.py"}, listed={parent.as_posix(), MODULE},
                         exists={f"{MODULE}/ya.make"}, links={parent.as_posix(): target})
        root = self.unpack_slice()

        self.assertFalse((root / "stale").exists())
        self.assertEqual(os.readlink(root / parent), target)
        self.assertEqual((root / DEFINITION).read_text(), "traced definition")
        self.assertEqual((root / MODULE / "ya.make").read_text(), "untraced module content")
        self.assertEqual((root / parent / "read.py").read_text(), "traced sibling")
        self.assertEqual((root / parent / "listed.py").read_bytes(), b"")

    def test_frontend_module_is_optional_in_historical_and_incomplete_trees(self):
        marker = self.source / ".arcadia.root"
        marker.touch()
        self.build_slice()
        self.assertTrue((self.slice / marker.name).is_file())
        self.assertFalse((self.slice / MODULE).exists())

        module = self.source / MODULE
        module.parent.mkdir(parents=True)
        module.write_text("regular file in place of module directory")
        self.build_slice()
        self.assertTrue((self.slice / marker.name).is_file())
        self.assertFalse((self.slice / MODULE).exists())

        module.unlink()
        module.mkdir()
        definition = self.source / DEFINITION
        contents = "class BuildMethodOptions:\n    pass\n"
        definition.write_text(contents)
        self.build_slice()
        self.assertEqual((self.slice / DEFINITION).read_text(), contents)

        definition.unlink()
        self.build_slice()
        self.assertFalse(os.path.lexists(self.slice / DEFINITION))

    def test_frontend_module_copy_does_not_follow_a_link_outside_the_checkout(self):
        outside = self.work / "external"
        outside.mkdir()
        (outside / "__init__.py").write_text("outside source")
        module = self.source / MODULE
        module.parent.mkdir(parents=True)
        module.symlink_to(os.path.relpath(outside, module.parent))

        self.build_slice()

        self.assertFalse(os.path.lexists(self.slice / MODULE))

        module.unlink()
        module.symlink_to("missing-module")
        self.build_slice()
        self.assertFalse(os.path.lexists(self.slice / MODULE))

    def test_trace_does_not_materialize_an_escaping_frontend_parent(self):
        outside = self.source.with_name("source-outside")
        (outside / "distbs").mkdir(parents=True)
        (outside / "distbs/__init__.py").write_text("outside source")
        parent = Path(MODULE).parent
        link = self.source / parent
        link.parent.mkdir(parents=True)
        target = os.path.relpath(outside, link.parent)
        link.symlink_to(target)

        self.build_slice(reads={DEFINITION}, listed={MODULE}, exists={DEFINITION},
                         links={parent.as_posix(): target})

        self.assertFalse(os.path.lexists(self.slice / parent))
        self.assertEqual((outside / "distbs/__init__.py").read_text(), "outside source")


class MergedProvisionTest(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.root = Path(work.name)
        self.config = self.root / "config.json"
        self.workspace = self.root / "output"
        self.targets = ["pkg/first", "pkg/second"]
        self.args = [
            "ya", "make", "-G", "-j", "0", "--dist", "--sandboxing", "--output-only-tests",
            "--warning-mode", "dirloops;ChkPeers", "--target-platform", "default-linux-x86_64",
            *self.targets,
        ]
        self.entry = {
            "id": "combined", "merge": ["first", "second"], "alias": "fixture", "gate": False, "xfail": False,
            "command": self.args, "target": self.targets, "env": {"FIXTURE": "stock"},
            "vcs": "git", "remote": "fixture", "sha": "revision",
        }
        self.before = json.dumps([self.entry, {"id": "later"}])
        self.config.write_text(self.before)
        self.cli = [
            "provision.py", "--config", str(self.config), "--workspace", str(self.workspace),
            "--id", "combined", "--graph-projection", "full-v1",
        ]

    def invoke(self, *args):
        with (
            patch.object(sys, "argv", [*self.cli, *args]),
            patch.dict(provision.CASE_ENV, clear=True),
            contextlib.redirect_stdout(io.StringIO()),
        ):
            return provision.main()

    def test_collection_replays_the_complete_command_once(self):
        mount = self.root / "checkout"
        mount.mkdir()
        launcher = mount / "ya"
        launcher.touch(mode=0o755)
        command = [*self.args[:-2], "--test-size", "small", *self.targets]
        payload = '{"graph": [], "result": []}'

        def capture(raw, cwd, destination):
            self.assertEqual(raw, [str(launcher), "make", "-xx", *command[2:]])
            self.assertEqual(cwd, str(mount))
            self.assertEqual(provision.ya_env()["FIXTURE"], "stock")
            Path(destination).write_text(payload)
            return subprocess.CompletedProcess(raw, 0)

        with (
            patch.object(provision, "resolve_sha", return_value=self.entry["sha"]),
            patch.object(provision, "ya_run", side_effect=capture) as collect,
            patch.object(provision, "strace_run") as trace,
            patch.object(provision, "build_slice") as build_slice,
            patch.object(provision, "verify_slice") as verify_slice,
            patch.object(provision, "ya_upload") as upload,
        ):
            self.assertEqual(self.invoke("--mount", str(mount), "--no-upload", "--", *command), 0)
        collect.assert_called_once()
        for operation in (trace, build_slice, verify_slice, upload):
            operation.assert_not_called()
        self.assertEqual((self.workspace / "graph.fuse.json").read_text(), payload)
        self.assertEqual(json.loads((self.workspace / "meta.json").read_text()), {
            **self.entry, "graph_projection": "full-v1", "command": command,
        })
        self.assertEqual(self.config.read_text(), self.before)

    def test_reuse_requires_url_and_checksum(self):
        for args in (("--graph-url", "file:///graph"), ("--graph-sha256", "0" * 64),
                     ("--graph-url", "file:///graph", "--graph-sha256", "wrong")):
            with self.subTest(args=args), self.assertRaisesRegex(SystemExit, "graph_url and graph_sha256"):
                self.invoke(*args)
        self.assertEqual(self.config.read_text(), self.before)

    def test_collection_rejects_different_targets_and_revision(self):
        mount = str(self.root / "checkout")
        with self.assertRaisesRegex(SystemExit, "configured targets in order"):
            self.invoke("--mount", mount, "--", *self.args[:-2], *reversed(self.targets))
        with patch.object(provision, "resolve_sha", return_value="other-revision"):
            with self.assertRaisesRegex(SystemExit, "checkout revision other-revision differs"):
                self.invoke("--mount", mount)
        self.assertEqual(self.config.read_text(), self.before)


@unittest.skipUnless(all(os.environ.get(name) for name in LIVE_TOOLS), "requires current Arcadia and ay tools")
class ProvisionLiveTest(unittest.TestCase):
    def runner_flags(self, graph_path, target):
        self.assertFalse(provision.file_has_token(graph_path), "graph contains an OAuth token")
        graph = json.loads(graph_path.read_bytes())
        suffix = f"/{target}/test-results/exectest/meta.json"
        [node] = [node for node in graph["graph"] if any(path.endswith(suffix) for path in node["outputs"])]
        return sorted(
            args[i + 1]
            for command in node["cmds"]
            for args in [command["cmd_args"]]
            for i, arg in enumerate(args)
            if arg == "--flags"
        )

    def stock_runner_flags(self, source, args, graph, prefix=()):
        # The checkout's launcher supplies the embedded BuildMethodOptions.
        # Disable the ymake servers so the initial strace can finish.
        stock_args = ["--no-prefetch", "--no-ymake-tool-servermode", "--no-ymake-pic-servermode"]
        with patch.dict(os.environ, YA_SOURCE_ROOT=str(source)):
            cmd = [*prefix, str(source / "ya"), *provision.run_command([*args[:-1], *stock_args, args[-1]])]
            self.assertEqual(provision.ya_run(cmd, source, str(graph)).returncode, 0)
        return self.runner_flags(graph, args[-1])

    def frontend_layouts(self, source):
        module = source / MODULE
        definition = source / DEFINITION
        yield "regular"

        shared = module.with_name("shared_flags.py")
        definition.rename(shared)
        definition.symlink_to("../shared_flags.py")
        yield "leaf-link"
        definition.unlink()
        shared.rename(definition)

        moved = module.with_name("frontend_options")
        module.rename(moved)
        module.symlink_to(moved.name, target_is_directory=True)
        yield "parent-link"
        module.unlink()
        moved.rename(module)

    def test_sliced_distbuild_runner_matches_current_stock_ya(self):
        source, ay, index = (Path(os.environ[name]).resolve(strict=True) for name in LIVE_TOOLS)
        target = "devtools/ya/test/tests/exectest/cannot_use_system_tools"
        args = ["make", "-G", "-j0", "--dist", "--sandboxing", "--cache-tests",
                "--no-yt-store", "--no-src-links", "-t", "--test-tag=ya:manual", target]
        with tempfile.TemporaryDirectory() as work_path, patch.dict(os.environ, GOGC="100", YA_NO_REPORT="1"):
            os.environ.pop("SSH_AUTH_SOCK", None)
            work = Path(work_path)
            trace = work / "trace"
            strace = [os.environ.get("STRACE", "strace"), "-f", "-y", "-qq", "-s", "4096",
                      "-e", "trace=%file,getdents64", "-o", str(trace)]
            expected = self.stock_runner_flags(source, args, work / "stock.json", strace)
            self.assertTrue(expected)
            reads, listed, exists, links = provision.parse_trace(trace, str(source))
            self.assertNotIn(DEFINITION, reads | exists | links.keys())
            self.assertNotIn(MODULE, listed)

            sliced = work / "slice"
            with contextlib.redirect_stdout(io.StringIO()):
                provision.build_slice(source, sliced, reads, listed, exists, links)
            (sliced / "ya").chmod(0o755)

            definition = (source / DEFINITION).read_bytes()
            env = provision.ya_env()
            env.pop("YA_SOURCE_ROOT", None)
            uncached = ("--no-tree-index",)
            for name in self.frontend_layouts(sliced):
                with self.subTest(layout=name):
                    case = work / name
                    case.mkdir()
                    archive_path = case / "slice.tar"
                    with tarfile.open(archive_path, "w") as archive:
                        archive.add(sliced, arcname="checkout")
                    with tarfile.open(archive_path) as archive:
                        archive.extractall(case, filter="data")
                    physical = case / "checkout"
                    self.assertEqual((physical / DEFINITION).read_bytes(), definition)
                    stock = self.stock_runner_flags(physical, args, case / "stock.json")
                    self.assertEqual(stock, expected)

                    indexed = case / "slice.indexed"
                    with archive_path.open("rb") as archive, indexed.open("wb") as output:
                        subprocess.run([index, "--root-marker", ".arcadia.root"], stdin=archive,
                                       stdout=output, check=True, timeout=120)
                    cache = ("--tree-index", case / "tree-index")
                    for label, root, extra in (("physical", physical, uncached), ("indexed", indexed, uncached),
                                               ("cold", indexed, cache), ("warm", indexed, cache)):
                        with self.subTest(source=label):
                            actual = case / f"{label}.json"
                            with actual.open("wb") as output:
                                subprocess.run([ay, *args, "--source-root", root, *extra], cwd=work, env=env,
                                               stdout=output, stderr=subprocess.PIPE, check=True, timeout=120)
                            self.assertEqual(self.runner_flags(actual, target), stock)

            with self.subTest(layout="absent"):
                # The stock launcher still has the current embedded definition.
                # The pinned feature_cython_py2_inputs graph in dev/config.json
                # covers the historical omitted-source defaults.
                (sliced / DEFINITION).unlink()
                self.assertEqual(self.stock_runner_flags(sliced, args, work / "stock-absent.json"), expected)


if __name__ == "__main__":
    unittest.main()
