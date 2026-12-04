import json
import re
import tarfile

from tst.backends import ay_only
from tst.make.lib import MakeTest, TS_CONFIG, nodejs_version


NOTS_RUNNER = "devtools/frontend_build_platform/nots/builder"
SOURCE_RUNNER = ("-DTS_USE_PREBUILT_NOTS_TOOL=no", "--host-platform-flag=TS_USE_PREBUILT_NOTS_TOOL=no")
PYTHON_RUNNER = ("-DTS_NOTS_BUILDER_IMPL=python", "--host-platform-flag=TS_NOTS_BUILDER_IMPL=python")


class TypescriptSourceStagingTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "TS_PACKAGE()\nEND()\n")
        self.write("package.json", json.dumps({
            "name": "@e2e/source-staging",
            "version": "0.0.1",
            "private": True,
            "engines": {"node": nodejs_version(self.root)},
            "files": ["style.css", "style-link.css"],
        }))
        self.write("style.css", "body { color: teal; }\n")
        (self.project / "style-link.css").symlink_to("style.css")
        self.write("unselected.css", "body { color: red; }\n")
        self.archive = self.work / "install" / self.project_name / "output.tar"

    def package_node(self, graph):
        package = self.node(graph, "output.tar")
        self.assertIn(package["uid"], graph["result"])
        for name in ("style.css", "unselected.css"):
            self.assertIn(f"$(S)/{self.project_name}/{name}", package["inputs"])
        return package

    def test_package_declares_regular_source_files(self):
        self.package_node(self.graph())

    def require_source_runner(self):
        declaration = self.root / NOTS_RUNNER / "ya.make"
        if not declaration.is_file() or "NOTS_BUNDLE_RUNNER()" not in declaration.read_text():
            self.skipTest("the configured nots tool does not declare the source-built bundle runner")

    def test_source_compiled_runner_declares_its_archive_input(self):
        self.require_source_runner()
        graph = self.graph(*SOURCE_RUNNER)
        package = self.package_node(graph)
        runner, = [node for node in graph["graph"]
                   if node["uid"] in package["deps"] and f"$(B)/{NOTS_RUNNER}/builder" in node["outputs"]]
        command, = runner["cmds"]
        argv = command["cmd_args"]
        self.assertIn("--archive", argv)
        archive = argv[argv.index("--archive") + 1].replace("$(BUILD_ROOT)", "$(B)")
        self.assertIn(archive, runner["inputs"])
        self.assertTrue(any(node["uid"] in runner["deps"] and archive in node["outputs"] for node in graph["graph"]))

    def require_python_runner(self):
        if not re.search(r"^[ \t]*TS_NOTS_BUILDER_IMPL[ \t]*=", (self.root / TS_CONFIG).read_text(), re.MULTILINE):
            self.skipTest("the configured nots tool does not select a Python builder")

    def test_python_runner_declares_regular_source_files(self):
        self.require_python_runner()
        self.package_node(self.graph(*PYTHON_RUNNER))

    def build_package(self, *flags):
        result = self.make(
            "-j2", "--ninja", "--stat", "--build-dir", str(self.work / "build"),
            "--install", str(self.work / "install"), *flags, dump_graph=False,
            env={"NOTS_STORE_PATH": str(self.work / "nots"), "XDG_CACHE_HOME": str(self.work / "xdg-cache")},
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        return result.stderr

    def assert_package_archive(self):
        with tarfile.open(self.archive) as archive:
            names = archive.getnames()
            self.assertIn("style.css", names)
            self.assertCountEqual(names, ["package.json", "style.css"])
            member = archive.getmember("style.css")
            self.assertTrue(member.isfile(), member)
            with archive.extractfile(member) as content:
                self.assertEqual(content.read(), (self.project / "style.css").read_bytes())

    @ay_only("archive execution uses the local executor")
    def test_package_archives_regular_source_on_cold_and_cached_builds(self):
        for cached in (False, True):
            with self.subTest(cached=cached):
                if cached:
                    self.archive.unlink()
                stderr = self.build_package()
                self.assertEqual("10 longest tasks:" not in stderr, cached, stderr)
                self.assert_package_archive()

    @ay_only("source-built runner execution uses the local executor")
    def test_source_compiled_runner_archives_regular_source(self):
        self.require_source_runner()
        self.build_package(*SOURCE_RUNNER)
        self.assert_package_archive()

    @ay_only("Python runner execution uses the local executor")
    def test_python_runner_archives_regular_source(self):
        self.require_python_runner()
        self.build_package(*PYTHON_RUNNER)
        self.assert_package_archive()
