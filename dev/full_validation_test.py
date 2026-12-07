import copy
import io
import json
import os
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path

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


if __name__ == "__main__":
    unittest.main()
