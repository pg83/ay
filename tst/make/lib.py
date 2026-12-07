import ast
import functools
import json
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import tempfile
import unittest
from compression import zstd

from tst.make import autocheck


PROJECT = "__ay_e2e__"
CANONDATA = Path(__file__).parent / "canondata"
TS_CONFIG = "build/conf/ts/ts.conf"
ROS_CONFIG = "build/internal/conf/project_specific/sdc/ros.conf"
ROS_PLUGIN = "build/internal/plugins/ros.py"
TS_CONFIG_IMPORT = re.compile(r'^[ \t]*@import[ \t]+"\$\{CONF_ROOT\}/conf/ts/([^"\n]+)"', re.MULTILINE)
LEGACY_TS_IMPORTS = {
    "TS_TSC": "ts_tsc.conf",
    "TS_VITE": "ts_vite.conf",
    "TS_NEXT": "ts_next.conf",
    "TS_RSPACK": "ts_rspack.conf",
    "TS_TEST_JEST_FOR": "ts_test.conf",
    "TS_TEST_VITEST_FOR": "ts_test.conf",
}


def xfail_on_ay(reason):
    """An expected failure on the ay backend only, while ay does not model the ymake behaviour in reason."""
    def decorate(test):
        test.ay_xfail_reason = reason
        return unittest.expectedFailure(test) if os.environ.get("AY_E2E_BACKEND") == "ay" else test

    return decorate


@functools.cache
def ts_resource_paths(arcadia):
    conf = (arcadia / TS_CONFIG).read_text(encoding="utf-8")
    return dict(re.findall(r"^[ \t]*(ERM_PACKAGES_PATH|NODEJS_CATALOG_PATH)[ \t]*=[ \t]*([^#\s]+)", conf, re.MULTILINE))


@functools.cache
def nodejs_catalog(arcadia):
    paths = ts_resource_paths(arcadia)
    if catalog := paths.get("NODEJS_CATALOG_PATH"):
        return json.loads((arcadia / catalog).read_text(encoding="utf-8"))
    return json.loads((arcadia / paths["ERM_PACKAGES_PATH"]).read_text(encoding="utf-8"))["nodejs"]


def nodejs_version(arcadia=None):
    """The tree's default Node.js; fixtures must not pin a version the tree may drop."""
    return nodejs_catalog(arcadia or Path(os.environ["AY_E2E_ARCADIA"]))["default"]


def plain_stderr(result):
    return re.sub(r"\x1b\[[0-9;]*m", "", result.stderr)


def ya_tools_conf_supports_tools(root):
    conf = (root / "build/ymake.core.conf").read_text()
    return re.search(r"(?m)^[ \t]*macro YA_TOOLS_CONF\([^)]*\bTOOLS\s*\[\s*\]", conf) is not None


def ros_srcs_conditions(root):
    plugin = root / ROS_PLUGIN
    if not plugin.is_file():
        return
    for function in ast.parse(plugin.read_text()).body:
        if isinstance(function, ast.FunctionDef) and function.name == "ROS_SRCS":
            yield from (node.test for node in ast.walk(function) if isinstance(node, ast.If))
            return


def ros_supports_services(root):
    return any(
        isinstance(test, ast.Call) and isinstance(test.func, ast.Attribute) and test.func.attr == "endswith"
        and len(test.args) == 1 and isinstance(test.args[0], ast.Constant) and test.args[0].value == ".srv"
        for test in ros_srcs_conditions(root)
    )


class MakeTest(unittest.TestCase):
    project_name = PROJECT
    # Tests that drive the source-tree index themselves turn the suite-wide comparison off.
    tree_index_compared = True

    def setUp(self):
        self.backend = os.environ["AY_E2E_BACKEND"]
        arcadia = Path(os.environ["AY_E2E_ARCADIA"])
        self.binary = os.environ["AY_E2E_BINARY"]
        work = tempfile.TemporaryDirectory(dir=os.environ["AY_E2E_WORK_DIR"])
        self.addCleanup(work.cleanup)
        self.work = Path(work.name)
        if self.backend == "ay":
            self.root = self.work / "src"
            self.root.mkdir()
            for entry in arcadia.iterdir():
                if entry.name not in (self.project_name, ".arc"):
                    (self.root / entry.name).symlink_to(entry)
        else:
            self.root = arcadia
        self.project = self.root / self.project_name
        if self.backend == "ay":
            self.private_directory(Path(self.project_name).parent)
        elif not self.project.parent.is_dir():
            # ya uses a private overlay, which may lack a fixture's namespace.
            if not self.project.parent.resolve().is_relative_to(self.root.resolve()):
                raise ValueError(f"{self.project.parent} is outside the private source overlay")
            for parent in reversed(Path(self.project_name).parents):
                directory = self.root / parent
                if not directory.exists():
                    directory.mkdir()
                    self.addCleanup(directory.rmdir)
        # Never reuse or remove a pre-existing directory in the user's tree.
        self.project.mkdir()
        self.addCleanup(shutil.rmtree, self.project)
        self.calls = 0

    def private_directory(self, relative):
        current = self.root
        for part in Path(relative).parts:
            current = current / part
            if current.is_symlink():
                source = Path(os.readlink(current))
                current.unlink()
                current.mkdir()
                for entry in source.iterdir():
                    (current / entry.name).symlink_to(entry)
            else:
                current.mkdir(exist_ok=True)

    def write(self, path, text):
        path = self.project / path
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(text)

    def write_tree(self, path, text):
        """Write a tree file outside the fixture for this test only.

        ay sees the tree through a per-test symlink farm: every directory on
        the way is replaced by a directory of links, so nothing is written
        through to Arcadia. ya runs in a private overlay; the file is restored
        when the test ends.
        """
        target = self.root / path
        if self.backend == "ay":
            self.private_directory(Path(path).parent)
            if target.is_symlink():
                target.unlink()
            target.write_text(text)
            return
        created = [parent for parent in target.parents if not parent.exists()]
        original = target.read_bytes() if target.exists() else None

        def restore():
            if original is None:
                target.unlink()
            else:
                target.write_bytes(original)
            for directory in created:
                directory.rmdir()

        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(text)
        self.addCleanup(restore)

    def stub_nots_builder(self):
        # These graph tests only need a tool path to generate nots commands.
        self.write("builder.sh", "#!/bin/sh\nexit 1\n")
        self.write_tree(
            "devtools/frontend_build_platform/nots/builder/ya.make",
            f"YQL_PREBUILT_TOOL(builder)\nPRIMARY_OUTPUT(${{ARCADIA_ROOT}}/{self.project_name}/builder.sh)\nEND()\n",
        )

    def make(self, *flags, dump_graph=True, env=None, sandboxing=True):
        result = self.make_once(flags, dump_graph, env, sandboxing)
        self.calls += 1
        (self.work / f"graph-{self.calls}.json").write_text(result.stdout)
        (self.work / f"graph-{self.calls}.stderr").write_text(result.stderr)
        if self.tree_index_applies(flags, dump_graph, env):
            self.assert_tree_index_agrees(result, flags, env, sandboxing)
        return result

    def tree_index_applies(self, flags, dump_graph, env):
        """Graph dumps only: a run that executes nodes changes the caches the next run starts from.

        Chaos runs are left out as well: their faults are tied to the order
        in which ay meets strings, which the index changes.
        """
        return (
            self.backend == "ay" and self.tree_index_compared and bool(os.environ.get("AY_E2E_TREE_INDEX")) and dump_graph
            and not {"--source-root", "--tree-index"} & set(flags) and "AY_CHAOS" not in (env or {})
        )

    def make_once(self, flags, dump_graph, env, sandboxing):
        cmd = [self.binary, "make", "-j0"]
        if sandboxing:
            cmd.append("--sandboxing")
        if dump_graph:
            cmd.append("-G")
        if self.backend == "ya":
            cmd += ["--build-dir", str(self.work / "build"), "-xx", "--no-locked", "--no-prefetch", "--no-ymake-tool-servermode", "--no-ymake-pic-servermode", "--no-ymake-multiconfig"]
        cmd += [*flags, self.project_name]
        return self.run_process(cmd, self.root, {"YA_TC": "no", "YA_NO_RESPAWN": "yes", **(env or {})})

    def assert_tree_index_agrees(self, plain, flags, env, sandboxing):
        """With AY_E2E_TREE_INDEX set, every make of the suite is repeated through the source-tree index.

        The fixture is committed into a model of an arc mount, then built
        with an index that has not seen this state of the project and once
        more from the index it filled; both runs must agree with the run
        that read the sources.
        """
        from tst.make.arcmount import ArcMount

        if not hasattr(self, "tree_mount"):
            self.tree_mount = ArcMount(self.root, self.work)
        self.tree_mount.commit(self.project)
        for state in ("recording", "filled"):
            indexed = self.make_once(
                ("--tree-index", str(self.work / "tree-index"), *flags), True,
                {**(env or {}), **self.tree_mount.environment}, sandboxing)
            (self.work / f"graph-{self.calls}.{state}.json").write_text(indexed.stdout)
            (self.work / f"graph-{self.calls}.{state}.stderr").write_text(indexed.stderr)
            if os.environ.get("AY_E2E_TREE_DEBUG"):
                shutil.copytree(self.work, Path(os.environ["AY_E2E_TREE_DEBUG"]) / f"{self.id()}-{self.calls}-{state}",
                                ignore=shutil.ignore_patterns("src", "tree-index", "arc-bin"), dirs_exist_ok=True)
            self.assertEqual(indexed.returncode, plain.returncode, f"tree index, {state}: exit code\n{indexed.stderr[-4000:]}")
            if "\ngoroutine " in plain.stderr:
                # A crash report carries addresses of that one process.
                continue
            # ay reports in the order it met the files, and the index changes that order.
            self.assertEqual(sorted(indexed.stderr.splitlines()), sorted(plain.stderr.splitlines()), f"tree index, {state}: diagnostics")
            self.assertEqual(self.unordered_inputs(indexed.stdout), self.unordered_inputs(plain.stdout), f"tree index, {state}: output")

    @staticmethod
    def unordered_inputs(stdout):
        """A graph with node inputs sorted: their order follows the order ay first saw the paths in."""
        try:
            graph = json.loads(stdout)
        except ValueError:
            return stdout
        if not isinstance(graph, dict) or not isinstance(graph.get("graph"), list):
            return stdout
        for node in graph["graph"]:
            if isinstance(node.get("inputs"), list):
                node["inputs"] = sorted(node["inputs"])
        return graph

    def run_process(self, cmd, cwd, extra, *, stdin=None):
        env = os.environ.copy()
        for key in ("CC", "CXX", "CPP", "LD", "AR", "CFLAGS", "CXXFLAGS", "CPPFLAGS", "LDFLAGS"):
            env.pop(key, None)
        env.update({"PYTHONDONTWRITEBYTECODE": "1", **extra})
        proc = subprocess.Popen(
            cmd, cwd=cwd, env=env, start_new_session=True, stdin=stdin,
            stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
        )
        try:
            stdout, stderr = proc.communicate(timeout=600)
        except BaseException:
            os.killpg(proc.pid, signal.SIGTERM)
            try:
                proc.communicate(timeout=5)
            except subprocess.TimeoutExpired:
                os.killpg(proc.pid, signal.SIGKILL)
                proc.communicate()
            raise
        return subprocess.CompletedProcess(cmd, proc.returncode, stdout, stderr)

    def autocheck_configure(self, *targets):
        """Generate the graph as an Autocheck graph-generation node does; return the configure output it consumes.

        Checks the node contract on the way: exit code 0 despite configure
        errors, every declared output written, ucompress streams decodable by
        contexts_difference and ygdiff, JSON profiles readable by ya.
        """
        self.calls += 1
        run = self.work / f"autocheck-{self.calls}"
        build_dir, output_dir, tmp_dir = run / "build", run / "result", run / "tmp"
        for directory in (build_dir, output_dir, tmp_dir):
            directory.mkdir(parents=True)
        cmd = autocheck.command(self.binary, list(targets) or [self.project_name], build_dir, output_dir, self.root)
        if self.backend == "ya":
            cmd.insert(cmd.index("make") + 1, "--no-locked")
        # A graph-generation node is never started by a coding agent. ya would
        # detect the agent running these tests, switch to its JSONL display and
        # skip --html-display.
        result = self.run_process(cmd, build_dir, {
            "YA_TC": "no", "YA_AUTO_DETECT_AGENT": "0", **autocheck.ENVIRONMENT, "TMPDIR": str(tmp_dir),
        })
        (run / "stdout").write_text(result.stdout)
        (run / "stderr").write_text(result.stderr)
        self.assertEqual(result.returncode, 0, f"{cmd!r}\n{result.stderr[-4000:]}")
        missing = [name for name in autocheck.OUTPUTS.values() if not (output_dir / name).is_file()]
        self.assertEqual(missing, [], f"graph generation did not write its declared outputs\n{result.stderr[-4000:]}")
        for name in ("context.profile.json", "context.stages.json"):
            json.loads((output_dir / name).read_text())
        autocheck.read_uc(output_dir / "generating.log.uc")
        zstd.decompress((output_dir / "generating.evlog.zst").read_bytes())
        graph = json.loads(autocheck.read_uc(output_dir / "graph.json.uc"))
        self.assertIn("graph", graph)
        context = json.loads(autocheck.read_uc(output_dir / "context.json.uc"))
        # ay's source root is a symlink farm inside the work directory, so it is replaced first.
        replacements = [(os.path.realpath(self.root), "$(SOURCE_ROOT)"), (str(self.root), "$(SOURCE_ROOT)"), (str(self.work), "$(WORK)")]
        return autocheck.configure_output(context, self.project_name, replacements)

    def assertConfigureLikeYa(self, name="", targets=()):
        """Compare the configure output Autocheck consumes with ya's canonical output for this check.

        Canonical outputs live in tst/make/canondata/<module>.json, keyed by
        class, test and name. Record them with
        `python3 -m tst.make --backend ya --canonize ...`; every other run of
        either backend compares against them.
        """
        output = self.autocheck_configure(*targets)
        key = f"{type(self).__name__}.{self._testMethodName}" + (f"/{name}" if name else "")
        path = CANONDATA / f"{type(self).__module__.rsplit('.', 1)[-1]}.json"
        canon = json.loads(path.read_text()) if path.exists() else {}
        if os.environ.get("AY_E2E_CANONIZE"):
            canon[key] = output
            path.parent.mkdir(exist_ok=True)
            path.write_text(json.dumps(canon, indent=2, sort_keys=True, ensure_ascii=False) + "\n")
            return
        self.assertIn(key, canon, f"no canonical ya output for {key}; record it with --backend ya --canonize")
        self.maxDiff = None
        self.assertEqual(output, canon[key])

    def graph(self, *flags, env=None):
        return self.read_graph(self.make(*flags, env=env))

    def require_legacy_ts_module(self, module):
        """Select tests that exercise the original TypeScript declarations."""
        path = LEGACY_TS_IMPORTS[module]
        config = self.root / TS_CONFIG
        if path in TS_CONFIG_IMPORT.findall(config.read_text(encoding="utf-8")):
            definitions = (config.parent / path).read_text(encoding="utf-8")
            if re.search(rf"^[ \t]*(?:module|multimodule)[ \t]+{module}\b", definitions, re.MULTILINE):
                return
        self.skipTest(f"{module} requires its declaration in the configured {path}")

    def read_graph(self, result):
        self.assertEqual(result.returncode, 0, f"{result.args!r}\n{result.stderr}")
        graph = json.loads(result.stdout)
        # The two CLIs spell source/build root placeholders differently.
        for node in graph["graph"]:
            for field in ("inputs", "outputs"):
                node[field] = [p.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for p in node.get(field, [])]
        self.assertTrue(graph["result"], "generation returned no roots")
        return graph

    def node(self, graph, output):
        expected = f"$(B)/{self.project_name}/{output}"
        matches = [node for node in graph["graph"] if expected in node["outputs"]]
        outputs = [path for node in graph["graph"] for path in node["outputs"] if f"/{self.project_name}/" in path]
        self.assertEqual(len(matches), 1, f"expected one producer of {expected}; fixture outputs: {outputs[:80]}")
        return matches[0]
