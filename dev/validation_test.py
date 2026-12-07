import hashlib
import json
import os
import signal
import tempfile
import unittest
from unittest import mock
from pathlib import Path

import validate
from fetch_validation_resource import download
from provision import OAUTH_TOKEN_RE, parse_trace, parse_xfail
from validate_case import CaseRunner
from validation_lib import (
    format_result_lines,
    make_summary,
    normalized_node_parity_counts,
    read_summary,
    write_json_atomic,
)


class ValidationCLITest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.config = self.root / "config.json"
        self.cases = json.loads(validate.CONFIG_PATH.read_text())
        self.build = self.root / "build"

    def fake_build(self, build_root, cache_root, targets):
        self.assertEqual(build_root, self.build)
        results = []
        for case in self.cases:
            if targets != ["validation_results"] and f"validation_result_{case['id']}" not in targets:
                continue
            result = {"schema": 1, "case": case["id"], "status": "OK"}
            write_json_atomic(build_root / "validation/cases" / case["id"] / "result.json", result)
            results.append(result)
        if targets == ["validation_results"]:
            write_json_atomic(build_root / "validation/summary.json", make_summary(results))
        return 0

    def run_cli(self, *args):
        self.config.write_text(json.dumps(self.cases))
        with (
            mock.patch.object(validate, "CONFIG_PATH", self.config),
            mock.patch.object(validate, "run_build", side_effect=self.fake_build) as build,
            mock.patch.object(validate.sys, "argv", ["validate.py", *args]),
            mock.patch.dict(os.environ, AY_BUILD_ROOT=str(self.build), AY_BUILD_CACHE_DIR=str(self.build)),
            mock.patch("builtins.print"),
        ):
            try:
                result = validate.main()
            finally:
                self.dispatched = [call.args[-1] for call in build.call_args_list]
        return result

    def test_select_historical_merged_case_and_dispatch_the_whole_config(self):
        p12 = next(case for case in self.cases if case["id"] == "p12_full")
        self.assertIn("merge", p12)
        self.assertNotIn("graph_projection", p12)
        self.assertNotIn("--host-platform", p12["command"])
        self.assertEqual(self.run_cli("p12_full"), 0)
        self.assertEqual(self.dispatched, [["validation_result_p12_full"]])
        self.assertEqual(self.run_cli(), 0)
        self.assertEqual(self.dispatched, [["validation_results"]])

    def test_malformed_platform_options_are_checked_for_requested_cases(self):
        good, bad = self.cases[:2]
        self.cases = [good, bad]
        good["command"] = [
            "ya", "make", "--target-platform=default-linux-aarch64",
            "--host-platform=default-linux-x86_64", good["target"],
        ]
        for options, message in (
            (["--target-platform=default-linux-aarch64", "--host-platform="], "value for --host-platform"),
            (["--target-platform=default-linux-aarch64", "--host-platform", "--sandboxing"], "value for --host-platform"),
            (["--target-platform", "--sandboxing"], "value for --target-platform"),
            (["--target-platform="], "value for --target-platform"),
            (["--host-platform=default-linux-x86_64"], "missing --target-platform"),
            (["--target-platform-flag", "A=yes"], "missing --target-platform"),
        ):
            with self.subTest(options=options):
                bad["command"] = ["ya", "make", *options, bad["target"]]
                self.assertEqual(self.run_cli(good["id"]), 0)
                self.assertEqual(self.dispatched, [[f"validation_result_{good['id']}"]])
                for args in ((bad["id"],), ()):
                    with self.assertRaisesRegex(SystemExit, message):
                        self.run_cli(*args)
                    self.assertEqual(self.dispatched, [])


FAKE_AY = r'''#!/usr/bin/env python3
import json
import os
import shutil
import signal
import sys
import time
from pathlib import Path

tool = Path(__file__).name
args = sys.argv[1:]
with (Path(__file__).parent / "calls.jsonl").open("a") as calls:
    calls.write(json.dumps({"tool": tool, "args": args, "env": dict(os.environ),
                            "tty": [os.isatty(fd) for fd in range(3)]}) + "\n")
if tool == "ay" and args and args[0] == "make":
    if "--report-terminal" in args:
        # A provisioned command gets EOF from script's /dev/null input.
        if os.isatty(0):
            assert os.read(0, 1) == b""
        print(json.dumps({"stdin": os.isatty(0), "stdout": os.isatty(1)}))
        print("generation diagnostics", file=sys.stderr)
    elif "--interrupted" in args:
        print("interrupted generator", file=sys.stderr)
        os.kill(os.getpid(), signal.SIGTERM)
    elif "--slow" in args:
        print("slow generator", file=sys.stderr)
        time.sleep(60)
    else:
        print('{"node":1}')
elif tool == "normalize":
    source = Path(args[args.index("--in") + 1])
    destination = Path(args[args.index("--out") + 1])
    shutil.copyfile(source, destination)
elif tool == "sort":
    source = Path(args[args.index("--in") + 1])
    destination = Path(args[args.index("--out") + 1])
    destination.write_text("".join(sorted(source.read_text().splitlines(keepends=True))))
else:
    raise SystemExit("unexpected fake invocation: " + repr([tool, *args]))
'''


class ValidationTest(unittest.TestCase):
    def run_case(self, reference: str, xfail=False, timeout=10, **extra):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        tools = {}
        for name in ("ay", "normalize", "sort"):
            tools[name] = root / name
            tools[name].write_text(FAKE_AY)
            tools[name].chmod(0o755)
        source = root / "slice.indexed"
        source.write_bytes(b"")
        graph = root / "reference.norm.jsonl"
        graph.write_text("".join(sorted(reference.splitlines(keepends=True))))
        spec = {
            "id": "synthetic",
            "target": "pkg/app",
            "command": ["ya", "make", "-G", "--sandboxing", "pkg/app"],
            "slice_url": "https://example/100",
            "graph_url": "https://example/200",
            "xfail": xfail,
            **extra,
        }
        output = root / "output"
        result = CaseRunner(tools["ay"], tools["normalize"], tools["sort"], spec, output, timeout).execute(source, graph)
        return result, output

    def fake_ay_calls(self, output: Path) -> dict[str, list[dict]]:
        calls: dict[str, list[dict]] = {}
        for line in (output.parent / "calls.jsonl").read_text().splitlines():
            call = json.loads(line)
            calls.setdefault(call["args"][0] if call["tool"] == "ay" else call["tool"], []).append(call)
        return calls

    def test_token_guard_ignores_uids_with_the_token_prefix(self):
        self.assertIsNone(OAUTH_TOKEN_RE.search(b'"self_uid": "FSJXp6E7uOy1__ABCDEFGH",'))
        self.assertIsNotNone(OAUTH_TOKEN_RE.search(b'"--token", "y1__AgAAAAABCDEFGHIJKLMNOPQRSTUV"'))

    def test_parity_counts_and_sample(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            left = root / "left"
            right = root / "right"
            left.write_text("a\nb\nd\n")
            right.write_text("a\nc\nd\ne\n")
            parity, sample = normalized_node_parity_counts(left, right)
        self.assertEqual(parity, {
            "matched": 2,
            "our_only": 1,
            "ref_only": 2,
            "our_total": 3,
            "ref_total": 4,
        })
        self.assertEqual(sample, ["- b", "+ c", "+ e"])

    def test_case_runner_reports_exact_result(self):
        result, output = self.run_case('{"node":1}\n')
        self.assertEqual(result["status"], "OK")
        self.assertTrue(result["exact"])
        self.assertTrue((output / "commands.txt").is_file())
        self.assertEqual((output / "ours.only.jsonl").read_text(), "")
        self.assertEqual((output / "ref.only.jsonl").read_text(), "")

    def test_generation_replays_provisioned_terminal_input(self):
        command = ["ya", "make", "-G", "--sandboxing", "--report-terminal", "pkg/a b"]
        for provenance in ({"vcs": "arc"}, {"vcs": "git"}, {"merge": ["one", "two"]}):
            with self.subTest(provenance=provenance):
                result, output = self.run_case('{"stdin": true, "stdout": false}\n',
                                               command=command, **provenance)
                self.assertEqual(result["status"], "OK", result)
                calls = self.fake_ay_calls(output)
                self.assertEqual(calls["make"][0]["args"], [
                    *command[1:], "--source-root", str(output.parent / "slice.indexed"),
                ])
                self.assertEqual(calls["make"][0]["tty"], [True, False, False])
                for phase in ("normalize", "sort"):
                    self.assertEqual(calls[phase][0]["tty"], [os.isatty(0), False, False])
                self.assertIn("generation diagnostics", (output / "commands.txt").read_text())

    def test_generation_reports_an_interrupt_and_a_timeout(self):
        for flag, returncode, diagnostic in (
            ("--interrupted", -signal.SIGTERM, "interrupted generator"),
            ("--slow", 124, "slow generator"),
        ):
            with self.subTest(flag=flag):
                result, output = self.run_case(
                    "", timeout=1,
                    command=["ya", "make", "-G", "--sandboxing", flag, "pkg/app"],
                )
                self.assertEqual((result["phase"], result["returncode"]), ("generate", returncode))
                log = (output / "commands.txt").read_text()
                self.assertIn(diagnostic, log)
                if flag == "--slow":
                    self.assertIn("TIMEOUT after 1s", log)
                self.assertNotIn("normalize", self.fake_ay_calls(output))

    def test_case_runner_retains_full_differences_beyond_the_sample(self):
        nodes = [json.dumps({"node": index, "payload": "x" * 1500}) + "\n" for index in range(50)]
        result, output = self.run_case("".join(nodes))
        self.assertEqual(result["parity"], {
            "matched": 0, "our_only": 1, "ref_only": 50, "our_total": 1, "ref_total": 50,
        })
        self.assertEqual((output / "ours.only.jsonl").read_text(), '{"node":1}\n')
        self.assertEqual((output / "ref.only.jsonl").read_text(), "".join(sorted(nodes)))
        sample = (output / "diff-sample.txt").read_text().splitlines()
        self.assertEqual(len(sample), 40)
        self.assertTrue(all(len(line) <= 1002 for line in sample))
        calls = self.fake_ay_calls(output)
        self.assertEqual(len(calls["make"]), 1)
        self.assertEqual(len(calls["normalize"]), 1)
        self.assertEqual(len(calls["sort"]), 1)

    def test_case_runner_passes_targets_to_generator_and_env(self):
        env = {"AUTOCHECK": "1", "YA_NO_GEN_RENAMED_RESULTS": "1"}
        targets = ["pkg/app", "pkg/lib"]
        with mock.patch.dict(os.environ, {"CC": "gcc"}):
            for name in env:
                os.environ.pop(name, None)
            result, output = self.run_case(
                '{"node":1}\n',
                target=targets,
                command=["ya", "make", "-G", *targets],
                env=env,
            )
        self.assertEqual(result["status"], "OK")
        self.assertEqual(result["target"], targets)
        calls = self.fake_ay_calls(output)
        self.assertEqual(sorted(calls), ["make", "normalize", "sort"])
        [make] = calls["make"]
        self.assertEqual(make["args"][:4], ["make", "-G", *targets])
        self.assertEqual({name: make["env"].get(name) for name in env}, env)
        self.assertNotIn("CC", make["env"])
        for call in calls["normalize"]:
            self.assertNotIn("--target", call["args"])
        for name in ("normalize", "sort"):
            for call in calls[name]:
                self.assertFalse(env.keys() & call["env"].keys(), call["args"])

    def test_case_runner_reports_auto_xfail_with_parity(self):
        result, output = self.run_case('{"node":2}\n', xfail="auto")
        self.assertEqual(result["status"], "XFAIL")
        self.assertFalse(result["exact"])
        self.assertEqual(result["parity"]["matched"], 0)
        self.assertTrue((output / "diff-sample.txt").is_file())

    def test_generation_failure_retains_xfail_policy(self):
        for policy, expected in ((False, "FAIL"), ("auto", "FAIL"), (True, "XFAIL")):
            with self.subTest(policy=policy):
                result, output = self.run_case(
                    '{"node":1}\n', xfail=policy,
                    command=["ya", "invalid-validation-command"],
                )
                self.assertEqual(result["status"], expected)
                self.assertEqual(result["phase"], "generate")
                self.assertEqual(result["xfail"], policy)
                self.assertFalse(result["exact"])
                self.assertNotEqual(result["returncode"], 0)
                self.assertNotIn("parity", result)
                self.assertNotIn("normalize", self.fake_ay_calls(output))

    def test_resource_download_checks_content_hash(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "source"
            output = root / "output"
            source.write_bytes(b"immutable")
            digest = hashlib.sha256(source.read_bytes()).hexdigest()
            download(source.as_uri(), output, digest, attempts=1)
            self.assertEqual(output.read_bytes(), b"immutable")

    def test_resource_download_rejects_empty_body(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "source"
            output = root / "output"
            source.write_bytes(b"")
            with self.assertRaisesRegex(ValueError, "empty download"):
                download(source.as_uri(), output, "", attempts=1)
            self.assertFalse(output.exists())

    def test_resource_download_checks_sandbox_md5(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "source"
            output = root / "output"
            source.write_bytes(b"cut")
            sources = ([(source.as_uri(), False)], hashlib.md5(b"complete").hexdigest())
            with mock.patch("fetch_validation_resource.sandbox_sources", return_value=sources):
                with self.assertRaisesRegex(ValueError, "md5 mismatch"):
                    download(source.as_uri(), output, "", attempts=1)
            self.assertFalse(output.exists())

    def test_summary_is_structured_and_readable(self):
        results = [
            {"schema": 1, "case": "b", "target": ["b/x", "b/y"], "status": "XFAIL", "exact": False},
            {"schema": 1, "case": "a", "target": "a", "status": "OK", "exact": True},
        ]
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "summary.json"
            write_json_atomic(path, make_summary(results))
            summary = read_summary(path)
        self.assertEqual(list(summary["cases"]), ["a", "b"])
        self.assertEqual(summary["counts"], {"FAIL": 0, "OK": 1, "XFAIL": 1})

    def test_text_report_surfaces_xfail_and_parity(self):
        lines = format_result_lines({
            "case": "known_gap",
            "status": "XFAIL",
            "detail": "normalized graphs differ",
            "parity": {
                "matched": 100,
                "our_only": 2,
                "ref_only": 3,
                "our_total": 102,
                "ref_total": 103,
            },
        })
        self.assertEqual(
            lines,
            [
                "[known_gap] exact normalized-node parity: matched=100 "
                "our_only=2 ref_only=3 our_total=102 ref_total=103",
                "[known_gap] XFAIL (not gating) — normalized graphs differ",
            ],
        )

    def test_provision_joins_stats_split_across_threads(self):
        with tempfile.TemporaryDirectory() as directory:
            trace = Path(directory) / "trace"
            trace.write_text(
                '11 lstat("/m/a/gotest/ya.make",  <unfinished ...>\n'
                '12 lstat("/m/b/ya.make",  <unfinished ...>\n'
                '11 <... lstat resumed>{st_mode=S_IFREG|0644, st_size=10, ...}) = 0\n'
                '12 <... lstat resumed>0x7ffd) = -1 ENOENT (No such file or directory)\n'
                '13 newfstatat(AT_FDCWD, "/m/c/x.h", {st_mode=S_IFREG|0644, st_size=1, ...}, 0) = 0\n'
            )
            _, _, exists, _ = parse_trace(str(trace), "/m")
        self.assertEqual(exists, {"a/gotest/ya.make", "c/x.h"})

    def test_provision_normalizes_xfail_values(self):
        self.assertIs(parse_xfail("false"), False)
        self.assertIs(parse_xfail("true"), True)
        self.assertEqual(parse_xfail("auto"), "auto")


if __name__ == "__main__":
    unittest.main()
