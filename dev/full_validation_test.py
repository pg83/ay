import copy
import io
import json
import os
import shutil
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path

from provision import pack_validation_archive, sha256_file
from validate_case import CaseRunner
from validation_lib import format_result_lines


GRAPH = Path(os.environ["AY_GRAPH_BINARY"])
NORMALIZE = Path(os.environ["AY_NORMALIZE_BINARY"])
SORT = Path(os.environ["AY_SORT_BINARY"])


def action(uid, output, kind, *, deps=(), inputs=(), args=()):
    return {
        "uid": uid,
        "outputs": [output],
        "kv": {"p": kind},
        "deps": list(deps),
        "inputs": list(inputs),
        "cmds": [{"cmd_args": list(args)}],
    }


def stock_graph():
    header = "$(BUILD_ROOT)/pkg/generated.pb.h"
    return {
        "graph": [
            action("1", header, "PR"),
            action("2", "$(BUILD_ROOT)/pkg/program", "LD", deps=["1"], inputs=[header]),
        ],
        # A dropped consumer edge must be visible even when the producer survives.
        "result": ["2", "1"],
    }


class FullValidationTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)

    def prepare_reference(self, graph, *, legacy=False):
        payload = json.dumps(graph).encode()
        archive = io.BytesIO()
        with tarfile.open(fileobj=archive, mode="w") as stream:
            member = tarfile.TarInfo("graph.fuse.json")
            member.size = len(payload)
            stream.addfile(member, io.BytesIO(payload))
        raw = self.root / "stock.json"
        with raw.open("wb") as stream:
            subprocess.run([GRAPH], input=archive.getvalue(), stdout=stream, check=True)
        unsorted = self.root / "stock.unsorted"
        ordered = self.root / "stock.norm.jsonl"
        options = ["--ref-graph"] if legacy else [
            "--results-out", str(ordered.with_suffix(".results.jsonl")),
        ]
        subprocess.run(
            [NORMALIZE, "--streaming", "--in", raw, "--out", unsorted, *options],
            check=True,
        )
        subprocess.run([SORT, "--in", unsorted, "--out", ordered], check=True)
        return ordered

    def compare(self, reference, candidate, *, legacy=False):
        ay = self.root / "ay"
        ay.write_text("#!/usr/bin/env python3\nprint(" + repr(json.dumps(candidate)) + ")\n")
        ay.chmod(0o755)
        spec = {
            "id": "synthetic",
            "target": "pkg",
            "command": ["ya", "make", "--sandboxing", "-G", "pkg"],
            "xfail": False,
            "slice_url": "https://example/100",
            "graph_url": "https://example/200",
        }
        if not legacy:
            spec["graph_projection"] = "full-v1"
        output = self.root / "output"
        return CaseRunner(ay, NORMALIZE, SORT, spec, output, 10).execute(
            self.root / "slice.indexed", reference,
        )

    def test_stock_graph_is_equal_to_itself(self):
        stock = stock_graph()
        legacy = self.compare(self.prepare_reference(stock, legacy=True), stock, legacy=True)
        self.assertEqual(legacy["status"], "FAIL")
        self.assertEqual((legacy["parity"]["our_only"], legacy["parity"]["ref_only"]), (2, 1))

        reference = self.prepare_reference(stock)
        result = self.compare(reference, stock)
        self.assertEqual(result["status"], "OK")
        self.assertEqual(result["parity"]["matched"], 2)
        self.assertEqual(result["result_parity"]["matched"], 2)
        link = next(row for row in map(json.loads, reference.read_text().splitlines()) if row["kv"]["p"] == "LD")
        self.assertEqual(link["inputs"], ["$(B)/pkg/generated.pb.h"])
        self.assertEqual(len(link["deps"]), 1)

    def test_dropped_generated_input_or_edge_is_detected(self):
        stock = stock_graph()
        reference = self.prepare_reference(stock)
        for fields in (("inputs",), ("deps",), ("inputs", "deps")):
            with self.subTest(fields=fields):
                candidate = copy.deepcopy(stock)
                for field in fields:
                    candidate["graph"][1][field] = []
                result = self.compare(reference, candidate)
                self.assertEqual(result["status"], "FAIL")
                self.assertEqual(result["parity"], {
                    "matched": 1, "our_only": 1, "ref_only": 1, "our_total": 2, "ref_total": 2,
                })

    def test_result_multiplicity_is_independent_of_action_parity(self):
        stock = stock_graph()
        stock["graph"].append(dict(stock["graph"][0], uid="3"))
        stock["result"].append("3")
        for count, our_only, ref_only in ((1, 0, 1), (3, 1, 0)):
            with self.subTest(count=count):
                candidate = dict(stock, result=["2", *(["1", "3", "3"][:count])])
                result = self.compare(self.prepare_reference(stock), candidate)
                self.assertEqual(result["status"], "FAIL")
                self.assertEqual(result["parity"]["matched"], 2)
                self.assertEqual(result["parity"]["our_only"], 0)
                self.assertEqual(result["parity"]["ref_only"], 0)
                counts = result["result_parity"]
                self.assertEqual((counts["our_only"], counts["ref_only"]), (our_only, ref_only))
                self.assertEqual(counts["our_total"], count + 1)
                self.assertEqual(counts["ref_total"], 3)
                self.assertIn("canonical result parity", format_result_lines(result)[1])

    def test_result_order_and_uid_spelling_follow_uid_renaming(self):
        stock = stock_graph()
        stock["graph"].append(dict(stock["graph"][0], uid="3"))
        stock["result"].append(3)
        candidate = {
            "result": ["9007199254740993", 9007199254740992, "100"],
            "graph": [
                dict(stock["graph"][2], uid=9007199254740993),
                dict(stock["graph"][1], uid=100, deps=["9007199254740992"]),
                dict(stock["graph"][0], uid=9007199254740992),
            ],
        }
        result = self.compare(self.prepare_reference(stock), candidate)
        self.assertEqual(result["status"], "OK")
        self.assertEqual(result["result_parity"]["matched"], 3)

    def test_output_equivalent_roots_are_distinguished_by_dependency_closure(self):
        stock = {
            "graph": [
                action("1", "$(B)/pkg/generated.pb.h", "PR", args=["first"]),
                action("2", "$(B)/pkg/generated.pb.h", "PR", args=["second"]),
                action("3", "$(B)/pkg/program", "LD", deps=["1"]),
                action("4", "$(B)/pkg/program", "LD", deps=["2"]),
                action("5", "$(B)/pkg/all", "UN", deps=["3", "4"]),
            ],
            "result": ["5", "3"],
        }
        result = self.compare(self.prepare_reference(stock), dict(stock, result=["5", "4"]))
        self.assertEqual(result["status"], "FAIL")
        self.assertEqual(result["parity"]["matched"], 5)
        self.assertEqual(result["result_parity"], {
            "matched": 1, "our_only": 1, "ref_only": 1, "our_total": 2, "ref_total": 2,
        })

    def test_resource_dependencies_stay_ignorable_but_direct_results_count(self):
        stock = stock_graph()
        fetch = action("3", "$(B)/resources/TOOL/bin", "FT")
        stock["graph"].append(fetch)
        stock["graph"][1]["deps"].append("3")
        candidate = stock_graph()
        reference = self.prepare_reference(stock)
        self.assertEqual(self.compare(reference, candidate)["status"], "OK")

        reference = self.prepare_reference(dict(stock, result=["2", "1", "3"]))
        result = self.compare(reference, candidate)
        self.assertEqual(result["status"], "FAIL")
        self.assertEqual(result["parity"]["matched"], 2)
        self.assertEqual(result["result_parity"]["ref_only"], 1)

    def test_corrupted_result_fails_normalization_with_uid(self):
        stock = stock_graph()
        candidate = dict(stock, result=["2", "missing-root"])
        result = self.compare(self.prepare_reference(stock), candidate)
        self.assertEqual(result["status"], "FAIL")
        self.assertEqual(result["phase"], "normalize-our")
        self.assertIn('result root "missing-root" is absent from graph',
                      (self.root / "output/commands.txt").read_text())

    def test_full_validation_requires_the_reference_result_census(self):
        stock = stock_graph()
        reference = self.prepare_reference(stock)
        reference.with_suffix(".results.jsonl").unlink()
        result = self.compare(reference, stock)
        self.assertEqual(result["status"], "FAIL")
        self.assertEqual(result["phase"], "compare-results")
        self.assertEqual(result["parity"]["matched"], 2)


@unittest.skipUnless(shutil.which("zstd"), "requires zstd for validation archives")
class FullMergedValidationTest(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        repo = Path(__file__).resolve().parents[1]
        for name in ("build", "go.mod", "go.sum"):
            shutil.copy2(repo / name, self.root)
        shutil.copy2(repo / "build.py", self.root / "stand.py")
        for name in (
            "config.json", "fetch_validation_resource.py", "provision.py", "validate_case.py",
            "validate.py", "check_validation_result.py", "validation_lib.py",
            "index.go", "indexmerge.go", "graph.go",
            "graphmerge.go", "sort.go", "norm/go.mod", "norm/go.sum", "norm/normalize.go",
        ):
            destination = self.root / "dev" / name
            destination.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(repo / "dev" / name, destination)
        self.config = self.root / "dev/config.json"
        self.cases = json.loads(self.config.read_text())
        # Substitute the graph generator only. The stand registers and runs
        # its ordinary resource, index, projection, comparison and gate nodes.
        (self.root / "build.py").write_text("""
from pathlib import Path

register = command
def command(**spec):
    if spec["name"] == "ay":
        spec = dict(name="ay", inputs=["$(S)/fixture_ay.py"],
                    outputs=spec["outputs"], cmd=["cp", "$(S)/fixture_ay.py", spec["outputs"][0]])
    return register(**spec)

stand = Path(__file__).with_name("stand.py")
exec(compile(stand.read_bytes(), str(stand), "exec"))
""")
        self.command = [
            "ya", "make", "-G", "-j", "0", "--dist", "--sandboxing", "--output-only-tests",
            "--target-platform", "default-linux-x86_64",
            "pkg/left", "pkg/right",
        ]
        stock = stock_graph()
        combined = {"graph": [*stock["graph"], dict(stock["graph"][0], uid="3")], "result": ["2", "1", "3"]}
        legacy = {"graph": [dict(stock["graph"][1], deps=[], inputs=[])], "result": ["2"]}
        candidate = self.root / "fixture_ay.py"
        candidate.write_text(f"""#!/usr/bin/env python3
import json
import os
import sys
from pathlib import Path

assert sys.argv[1:-2] == {self.command[1:]!r}, sys.argv
assert sys.argv[-2] == "--source-root", sys.argv
assert os.environ["FIXTURE_ENV"] == "replayed"
index = Path(sys.argv[-1]).read_bytes()
assert index.startswith(b"AYIDX\\0\\0\\1")
assert b"left-fixture-contents" in index and b"right-fixture-contents" in index
graphs = {{
    "combined": {combined!r},
    "missing-root": {dict(combined, result=["2", "3"])!r},
    "legacy": {legacy!r},
    "legacy-combined": {{"graph": [*{legacy["graph"]!r}, {combined["graph"][2]!r}], "result": ["2", "3"]}},
}}
print(json.dumps(graphs[os.environ["FIXTURE_GRAPH"]]))
""")
        candidate.chmod(0o755)
        graph = self.archive("combined-stock", "graph.fuse.json", json.dumps(combined))
        # Independently each member selects one canonical header root and
        # the link. A set union would count two roots and a sum would count
        # four. The authoritative combined invocation selects three.
        for member in ("left", "right"):
            slice_path = self.archive(
                f"{member}-slice", f"pkg/{member}/source", f"{member}-fixture-contents", source=True,
            )
            member_graph = self.archive(f"{member}-stock", "graph.fuse.json", json.dumps(stock))
            self.cases.append({
                **self.case(member, "legacy"),
                **self.resource("slice", slice_path),
                **self.resource("graph", member_graph),
            })
        self.full = {
            **self.case("combined_ok", "combined"),
            **self.resource("graph", graph),
            "graph_projection": "full-v1",
            "merge": ["left", "right"],
            "alias": "fixture_combined",
            "vcs": "git",
            "remote": "fixture",
            "sha": "fixture-revision",
        }

    def case(self, case_id, candidate):
        return {
            "id": case_id, "command": self.command, "target": self.command[-2:],
            "env": {"FIXTURE_ENV": "replayed", "FIXTURE_GRAPH": candidate},
            "xfail": False, "gate": False,
        }

    def archive(self, name, filename, contents, *, source=False):
        directory = self.root / name
        member = directory / filename
        member.parent.mkdir(parents=True)
        member.write_text(contents)
        if source:
            (directory / ".arcadia.root").touch()
        archive = self.root / (name + ".tar.zst")
        return Path(pack_validation_archive(str(directory if source else member), archive))

    def resource(self, kind, archive):
        return {f"{kind}_url": archive.as_uri(), f"{kind}_sha256": sha256_file(archive)}

    def build(self, *args):
        self.config.write_text(json.dumps(self.cases))
        return subprocess.run(
            [self.root / "build", "-j4", *args], cwd=self.root, capture_output=True, text=True, timeout=120,
            env={**os.environ, "B": str(self.root / ".build"), "BUILD_CACHE_DIR": str(self.root / ".build")},
        )

    def result(self, directory):
        return json.loads((self.root / ".build/validation/cases" / directory / "result.json").read_text())

    def cli(self, *args):
        return subprocess.run(
            ["python3", self.root / "dev/validate.py", *args], cwd=self.root,
            capture_output=True, text=True, timeout=120,
            env={**os.environ, "AY_BUILD_ROOT": str(self.root / ".cli"),
                 "AY_BUILD_CACHE_DIR": str(self.root / ".cli")},
        )

    def test_public_cli_replays_recorded_commands(self):
        case_ids = ("p12_codegen_tail", "devtools_ymake_bin")
        cases = {case["id"]: case for case in self.cases if case["id"] in case_ids}
        native, cross = (cases[case_id]["command"] for case_id in case_ids)
        self.assertIn("--dist", native)
        self.assertNotIn("--host-platform", native)
        self.assertEqual(native[native.index("--target-platform") + 1], "default-linux-x86_64")
        self.assertEqual(cross[cross.index("--target-platform") + 1], "default-linux-aarch64")
        self.assertEqual(cross[cross.index("--host-platform") + 1], "default-linux-x86_64")

        # Replay real command and environment records against local archives.
        commands = [(case["command"][1:], case.get("env", {})) for case in cases.values()]
        stock = {"graph": [action("1", "$(BUILD_ROOT)/pkg/program", "LD")], "result": ["1"]}
        candidate = self.root / "fixture_ay.py"
        candidate.write_text(f"""#!/usr/bin/env python3
import json
import os
import sys
from pathlib import Path

records = {commands!r}
env = dict((tuple(argv), env) for argv, env in records)[tuple(sys.argv[1:-2])]
assert all(os.environ.get(key) == value for key, value in env.items())
assert sys.argv[-2] == "--source-root"
assert Path(sys.argv[-1]).read_bytes().startswith(b"AYIDX\\0\\0\\1")
print(json.dumps({stock!r}))
""")
        source = self.archive("recorded-source", "pkg/source", "fixture", source=True)
        graph = self.archive("recorded-stock", "graph.fuse.json", json.dumps(stock))
        for case in cases.values():
            case.update(self.resource("slice", source), **self.resource("graph", graph))

        direct = self.build(
            *(f"validate_{case_id}" for case_id in case_ids),
            *(f"validation_result_{case_id}" for case_id in case_ids),
        )
        self.assertEqual(direct.returncode, 0, direct.stdout + direct.stderr)
        for case_id in case_ids:
            with self.subTest(case=case_id):
                self.assertEqual(self.result(case_id)["status"], "OK")
                self.assertTrue((self.root / ".build/validation/gates" / f"{case_id}.stamp").is_file())
                cli = self.cli(case_id)
                self.assertEqual(cli.returncode, 0, cli.stdout + cli.stderr)
                self.assertIn(f"[{case_id}] OK (byte-exact)", cli.stdout)

    def test_build_uses_authoritative_combined_graph(self):
        resource_fields = ("graph_url", "graph_sha256", "graph_projection")
        template = {key: value for key, value in self.full.items() if key not in resource_fields}
        self.cases.append(template)
        self.config.write_text(json.dumps(self.cases))
        provisioned = subprocess.run(
            ["python3", self.root / "dev/provision.py", "--config", self.config,
             "--workspace", self.root / "provisioned", "--id", template["id"],
             "--graph-projection", "full-v1", "--graph-url", self.full["graph_url"],
             "--graph-sha256", self.full["graph_sha256"]],
            cwd=self.root, capture_output=True, text=True, timeout=30,
        )
        self.assertEqual(provisioned.returncode, 0, provisioned.stdout + provisioned.stderr)
        self.assertEqual(json.loads(self.config.read_text()), [*self.cases[:-1], self.full])
        self.cases = json.loads(self.config.read_text())
        result = self.build("validate_combined_ok", "fixture_combined", "validation_result_combined_ok")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertNotIn("$(B)/validation/graphs/left-stock", result.stderr)
        self.assertNotIn("$(B)/validation/graphs/right-stock", result.stderr)
        combined = self.result("full-v1/combined_ok")
        self.assertEqual(combined["slice_resource"], "combined_ok")
        self.assertEqual(combined["graph_resource"], "combined-stock.tar.zst")
        self.assertEqual(combined["result_parity"], {
            "matched": 3, "our_only": 0, "ref_only": 0, "our_total": 3, "ref_total": 3,
        })

    def test_strict_result_failure_and_historical_legacy_merges(self):
        red = {
            **self.full, **self.case("combined_red", "missing-root"), "alias": "fixture_red",
        }
        historical = {**self.case("legacy_merge", "legacy"), "merge": ["left", "right"]}
        nested = {
            **self.case("legacy_nested", "legacy-combined"), "merge": ["combined_ok", "right"],
        }
        self.cases.extend([self.full, red, historical, nested])
        run = self.build(
            "validate_combined_ok", "validate_legacy_merge", "validate_legacy_nested",
            "validation_result_combined_ok", "validation_result_combined_red", "validation_result_legacy_merge",
        )
        self.assertEqual(run.returncode, 0, run.stdout + run.stderr)
        results = self.root / ".build/validation"
        for directory in ("full-v1/combined_ok", "legacy_merge", "legacy_nested"):
            self.assertTrue((results / "gates" / (directory + ".stamp")).is_file(), run.stdout + run.stderr)
        red_result = self.result("full-v1/combined_red")
        self.assertEqual(red_result["status"], "FAIL")
        self.assertEqual(red_result["detail"], "canonical results differ")
        self.assertEqual(red_result["parity"], {
            "matched": 2, "our_only": 0, "ref_only": 0, "our_total": 2, "ref_total": 2,
        })
        self.assertEqual(red_result["result_parity"], {
            "matched": 2, "our_only": 0, "ref_only": 1, "our_total": 2, "ref_total": 3,
        })
        red_run = self.build("fixture_red")
        self.assertEqual(red_run.returncode, 1, red_run.stdout + red_run.stderr)
        self.assertIn("[combined_red] FAIL (canonical results differ)", red_run.stdout)
        self.assertFalse((results / "gates/full-v1/combined_red.stamp").exists())
        self.assertEqual(len((results / "cases/full-v1/combined_red/ref.results.only.jsonl").read_text().splitlines()), 1)
        self.assertEqual(run.stderr.count("$(B)/validation/reference/combined-stock.tar.zst.norm.jsonl"), 1)
        self.assertEqual(run.stderr.count("$(B)/validation/reference/full-v1/combined-stock.tar.zst.norm.jsonl"), 1)
        self.assertEqual(run.stdout.count("validation/resources/combined-stock.tar.zst.archive"), 1)
        self.assertEqual(run.stderr.count("$(B)/validation/graphs/combined-stock.tar.zst.json"), 1)
        self.assertEqual(self.result("legacy_merge")["status"], "OK")
        self.assertNotIn("result_parity", self.result("legacy_merge"))
        cli = self.cli("legacy_merge", "combined_ok")
        self.assertEqual(cli.returncode, 0, cli.stdout + cli.stderr)
        self.assertIn("[legacy_merge] OK (byte-exact)", cli.stdout)
        self.assertIn("[combined_ok] canonical result parity: matched=3", cli.stdout)
        red_cli = self.cli("combined_red")
        self.assertEqual(red_cli.returncode, 1, red_cli.stdout + red_cli.stderr)
        self.assertIn("[combined_red] FAIL (canonical results differ)", red_cli.stdout)

    def test_full_merge_requires_a_pinned_raw_archive(self):
        for key, value in (("graph_url", None), ("graph_sha256", None), ("graph_sha256", "-")):
            with self.subTest(key=key, value=value):
                self.cases.append(dict(self.full, **{key: value}))
                result = self.build("fixture_combined")
                self.cases.pop()
                self.assertEqual(result.returncode, 1, result.stdout + result.stderr)
                self.assertIn("requires a raw reference archive with graph_url and graph_sha256", result.stderr)


if __name__ == "__main__":
    unittest.main()
