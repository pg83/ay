import subprocess

from tst.backends import ay_only
from tst.make.lib import MakeTest, PROJECT


@ay_only("ay source-root and injected filesystem diagnostics; no graph assertions")
class SourceRootDiagnosticsTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")

    def test_nonexistent_source_roots_are_reported(self):
        result = subprocess.run(
            [self.binary, "make", "-j0", "--source-root", str(self.work / "missing"), PROJECT],
            cwd=self.work, capture_output=True, text=True, timeout=30,
        )
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("open source root", result.stderr)
        self.assertIn("no such file or directory", result.stderr)

    def test_targets_are_required_outside_the_source_root(self):
        result = subprocess.run(
            [self.binary, "make", "-j0", "--source-root", str(self.root)],
            cwd=self.work, capture_output=True, text=True, timeout=30,
        )
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("no targets supplied", result.stderr)

    def test_directory_read_errors_are_reported(self):
        result = self.make(dump_graph=False, env={"AY_CHAOS": "getdents-eio=0"})
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("no tool chain description", result.stderr)
        self.assertNotIn("panic:", result.stderr)

    def test_unknown_host_architectures_report_toolchain_errors(self):
        result = self.make(dump_graph=False, env={"AY_CHAOS": "host-arch=e2e_unknown"})
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn("e2e_unknown", result.stderr.lower())

    def test_distbuild_host_default_is_independent_of_the_target_and_local_host(self):
        env = {"AY_CHAOS": "host-os=linux host-arch=e2e_unknown"}
        cross = "--target-platform=default-linux-aarch64"
        result = self.make("--dist", cross, dump_graph=False, env=env)
        self.assertEqual(result.returncode, 0, result.stderr)
        for flags in (
            (cross,),
            ("--dist",),
            ("--dist", cross, "--host-platform=default-linux-e2e_unknown"),
        ):
            with self.subTest(flags=flags):
                result = self.make(*flags, dump_graph=False, env=env)
                self.assertEqual(result.returncode, 1, result.stderr)
                self.assertIn("e2e_unknown", result.stderr.lower())

    def test_cached_data_read_errors_are_reported(self):
        self.write("ya.make", f"EXECTEST()\nDATA(arcadia/{PROJECT}/value.txt)\nRUN(echo answer)\nEND()\n")
        self.write("value.txt", "42\n")
        result = self.make("-t", "--cache-tests", dump_graph=False, env={"AY_CHAOS": "test-data-read-eio=0"})
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("input/output error", result.stderr)

    def test_cached_test_data_ignores_python_bytecode_read_failures(self):
        self.write("ya.make", f"EXECTEST()\nSET(ADD_SRCDIR_TO_TEST_DATA no)\nDATA(arcadia/{PROJECT}/data)\nRUN(echo answer)\nEND()\n")
        self.write("data/ignored.pyc", "cached bytecode\n")
        result = self.make("-t", "--cache-tests", dump_graph=False, env={"AY_CHAOS": "test-data-read-eio=0"})
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_cached_test_data_reports_file_open_permissions(self):
        self.write("ya.make", f"EXECTEST()\nSET(ADD_SRCDIR_TO_TEST_DATA no)\nDATA(arcadia/{PROJECT}/value.txt)\nRUN(echo answer)\nEND()\n")
        self.write("value.txt", "42\n")
        data = self.project / "value.txt"
        self.addCleanup(data.chmod, 0o600)
        data.chmod(0)
        result = self.make("-t", "--cache-tests", dump_graph=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("permission denied", result.stderr)
        self.assertIn("value.txt", result.stderr)

    def test_make_accepts_the_debug_long_option(self):
        result = self.make("--debug", "--build-dir", str(self.work / "build"), dump_graph=False)
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_make_accepts_the_xbuild_option(self):
        result = self.make("--xbuild=debug", "--build-dir", str(self.work / "build"), dump_graph=False)
        self.assertEqual(result.returncode, 0, result.stderr)

    def test_arm64_hosts_select_the_operating_system_architecture_name(self):
        for operating_system in ("linux", "darwin"):
            with self.subTest(operating_system=operating_system):
                result = self.make(dump_graph=False, env={"AY_CHAOS": f"host-arch=arm64 host-os={operating_system}"})
                self.assertEqual(result.returncode, 0, result.stderr)
