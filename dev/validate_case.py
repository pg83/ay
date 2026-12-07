#!/usr/bin/env python3
"""Execute one configured graph-equivalence validation case."""

from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
import pty
import shlex
import shutil
import subprocess
import tempfile
import termios
import time
from contextlib import ExitStack
from pathlib import Path

from validation_lib import (
    FULL_GRAPH_PROJECTION,
    RESULT_SCHEMA,
    format_result_lines,
    graph_projection,
    normalized_node_parity_counts,
    result_census_path,
    write_json_atomic,
)


TOOLCHAIN_ENV_VARS = (
    "CC", "CXX", "CPP", "LD", "AR", "NM", "RANLIB", "STRIP", "OBJCOPY",
    "CFLAGS", "CXXFLAGS", "CPPFLAGS", "LDFLAGS", "LDLIBS",
    "CGO_CFLAGS", "CGO_CXXFLAGS", "CGO_CPPFLAGS", "CGO_LDFLAGS",
    "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS",
)


# The variables by which ya (and ay after it) recognizes a coding agent as its
# caller (devtools/ya/app/modules/caller_info); references are cut without
# them (provision.ya_env), so ay is run without them too.
CALLER_ENV_VARS = (
    "OPENCODE", "CLAUDECODE", "CODEX_THREAD_ID", "CURSOR_TRACE_ID", "CODEIUM_EDITOR_APP_ROOT",
    "AIDER_API_KEY", "AMP_CURRENT_THREAD_ID", "ANTIGRAVITY_AGENT", "AUGMENT_AGENT", "GEMINI_CLI",
    "QWEN_CODE", "REPL_ID", "YA_CODE", "CODENV", "VSCODE_INJECTION", "VSCODE_IPC_HOOK_CLI",
)


def clean_env() -> dict[str, str]:
    return {
        key: value for key, value in os.environ.items()
        if key not in TOOLCHAIN_ENV_VARS and key not in CALLER_ENV_VARS
    }


def resource_id(url: str) -> str:
    return url.rstrip("/").rsplit("/", 1)[-1]


def file_sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        while chunk := stream.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


class CaseRunner:
    def __init__(self, ay: Path, normalize: Path, sort: Path, spec: dict, output: Path, timeout: int):
        self.ay = ay
        self.normalize = normalize
        self.sort = sort
        self.spec = spec
        self.full_projection = graph_projection(spec) == FULL_GRAPH_PROJECTION
        self.output = output
        self.timeout = timeout
        self.log = None

    def run_command(
        self,
        command: list[str],
        *,
        cwd: Path,
        stdout: Path | None = None,
        extra_env: dict[str, str] | None = None,
        terminal_input: bool = False,
    ) -> tuple[int, float]:
        assert self.log is not None
        extra_env = extra_env or {}
        env = {**clean_env(), **extra_env}
        self.log.write("$ cd " + shlex.quote(str(cwd)) + " && ")
        self.log.write("".join(f"{key}={shlex.quote(value)} " for key, value in extra_env.items()))
        self.log.write(" ".join(shlex.quote(item) for item in command) + "\n")
        self.log.flush()
        started = time.monotonic()
        try:
            with ExitStack() as streams:
                stdin = None
                if terminal_input:
                    master, stdin = pty.openpty()
                    streams.callback(os.close, master)
                    streams.callback(os.close, stdin)
                    # Provision's script reads /dev/null. Give the terminal EOF too.
                    os.write(master, termios.tcgetattr(stdin)[6][termios.VEOF])
                destination = self.log if stdout is None else streams.enter_context(stdout.open("wb"))
                result = subprocess.run(
                    command,
                    cwd=cwd,
                    env=env,
                    stdin=stdin,
                    stdout=destination,
                    stderr=subprocess.STDOUT if stdout is None else self.log,
                    timeout=self.timeout,
                )
            return result.returncode, time.monotonic() - started
        except subprocess.TimeoutExpired:
            self.log.write(f"TIMEOUT after {self.timeout}s\n")
            self.log.flush()
            return 124, time.monotonic() - started

    def phase_failure(self, phase: str, returncode: int, **extra: object) -> dict:
        allow_failure = self.spec.get("xfail") is True
        return {
            "schema": RESULT_SCHEMA,
            "case": self.spec["id"],
            "target": self.spec["target"],
            "status": "XFAIL" if allow_failure else "FAIL",
            "exact": False,
            "xfail": self.spec.get("xfail", False),
            "phase": phase,
            "detail": f"{phase} exited {returncode}",
            "returncode": returncode,
            **extra,
        }

    def execute(self, slice_indexed: Path, reference: Path) -> dict:
        self.output.mkdir(parents=True, exist_ok=True)
        with (self.output / "commands.txt").open("w", encoding="utf-8") as log:
            self.log = log
            with tempfile.TemporaryDirectory(prefix="ay-validation-") as temporary:
                work = Path(temporary)
                our_raw = work / "our.json"
                our_unsorted = work / "our.norm.unsorted"
                our_sorted = work / "our.norm.jsonl"

                generation = [str(self.ay), *self.spec["command"][1:], "--source-root", str(slice_indexed)]
                # provision.ya_run gives both sliced and Git archive references a PTY.
                # Merges reuse those references. ya checks any standard descriptor, so
                # terminal input reproduces that policy with JSON and diagnostics in files.
                rc, generation_seconds = self.run_command(
                    generation, cwd=work, stdout=our_raw, extra_env=self.spec.get("env"), terminal_input=True,
                )
                if rc != 0:
                    return self.phase_failure("generate", rc, generation_seconds=generation_seconds)

                normalize = [str(self.normalize), "--auto-streaming", "--in", str(our_raw), "--out", str(our_unsorted)]
                our_results = result_census_path(our_sorted)
                if self.full_projection:
                    normalize.extend(["--results-out", str(our_results)])

                commands = (
                    ("normalize-our", normalize, our_raw),
                    ("sort-our", [str(self.sort), "--in", str(our_unsorted), "--out", str(our_sorted)], our_unsorted),
                )
                for phase, command, consumed in commands:
                    rc, _ = self.run_command(command, cwd=work)
                    if rc != 0:
                        return self.phase_failure(phase, rc, generation_seconds=generation_seconds)
                    consumed.unlink()

                parity, sample = normalized_node_parity_counts(
                    our_sorted, reference, diff_directory=self.output,
                )
                details = []
                if parity["our_only"] or parity["ref_only"]:
                    details.append("normalized graphs differ")

                result_counts = {}
                if self.full_projection:
                    try:
                        result_parity, result_sample = normalized_node_parity_counts(
                            our_results, result_census_path(reference), diff_directory=self.output,
                            diff_filenames=("ours.results.only.jsonl", "ref.results.only.jsonl"),
                        )
                    except OSError as error:
                        log.write(f"cannot compare canonical results: {error}\n")
                        return self.phase_failure(
                            "compare-results", 1, parity=parity, generation_seconds=generation_seconds,
                            detail="cannot compare canonical results",
                        )
                    result_counts["result_parity"] = result_parity
                    if result_parity["our_only"] or result_parity["ref_only"]:
                        details.append("canonical results differ")
                        sample += ["Canonical result differences", *result_sample]

                exact = not details
                xfail = self.spec.get("xfail", False)
                status = "OK" if exact else ("XFAIL" if xfail in (True, "auto") else "FAIL")
                detail = " and ".join(details) if details else "byte-exact"

                budget = self.spec.get("budget")
                if budget is not None and generation_seconds > 1.2 * float(budget):
                    status = "FAIL"
                    detail = (
                        f"generation {generation_seconds:.2f}s exceeds "
                        f"1.2x budget {float(budget):.2f}s"
                    )

                if sample:
                    (self.output / "diff-sample.txt").write_text("\n".join(sample) + "\n", encoding="utf-8")

                return {
                    "schema": RESULT_SCHEMA,
                    "case": self.spec["id"],
                    "target": self.spec["target"],
                    "status": status,
                    "exact": exact,
                    "xfail": xfail,
                    "phase": "compare",
                    "detail": detail,
                    "generation_seconds": round(generation_seconds, 6),
                    "ay_sha256": file_sha256(self.ay),
                    "slice_resource": resource_id(self.spec["slice_url"]) if "merge" not in self.spec else self.spec["id"],
                    "graph_resource": resource_id(self.spec["graph_url"]) if "merge" not in self.spec else self.spec["id"],
                    "parity": parity,
                    **result_counts,
                }


def decode_spec(encoded: str) -> dict:
    value = json.loads(base64.urlsafe_b64decode(encoded.encode()).decode())
    required = ("id", "target", "command", "xfail", *(() if "merge" in value else ("slice_url", "graph_url")))
    missing = [key for key in required if key not in value]
    if missing:
        raise ValueError(f"validation case is missing: {', '.join(missing)}")
    return value


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--ay", required=True)
    parser.add_argument("--normalize", required=True)
    parser.add_argument("--sort", required=True)
    parser.add_argument("--spec-base64", required=True)
    parser.add_argument("--slice", required=True)
    parser.add_argument("--reference", required=True)
    parser.add_argument("--out", required=True)
    parser.add_argument("--timeout", type=int, default=2400)
    args = parser.parse_args()
    output = Path(args.out)
    if output.exists():
        shutil.rmtree(output)
    runner = CaseRunner(
        Path(args.ay), Path(args.normalize), Path(args.sort),
        decode_spec(args.spec_base64), output, args.timeout,
    )
    result = runner.execute(Path(args.slice), Path(args.reference))
    write_json_atomic(output / "result.json", result)
    for line in format_result_lines(result):
        print(line, flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
