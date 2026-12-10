import ast
import base64
import functools
import hashlib
import json
import os
import re
import uuid
from pathlib import Path

import build

from dev.validation_lib import (
    FULL_GRAPH_PROJECTION,
    LEGACY_GRAPH_PROJECTION,
    graph_projection,
    result_census_path,
    validation_directory,
)


ROOT = Path(__file__).parent


def touch(path):
    return [
        "python3",
        "-c",
        f"from pathlib import Path; p=Path(r'{path}'); p.parent.mkdir(parents=True, exist_ok=True); p.touch()",
    ]


def mkdir(path):
    return [
        "python3",
        "-c",
        f"from pathlib import Path; Path(r'{path}').mkdir(parents=True, exist_ok=True)",
    ]


def slug(value):
    result = re.sub(r"[^A-Za-z0-9_]+", "_", value).strip("_")
    if not result:
        raise RuntimeError(f"cannot make target name from {value!r}")
    return result


build.flags.allow({
    "arcadia": {
        "descr": "existing Arcadia tree required by ay_e2e, ya_e2e, configure and configure_ya",
        "default": "",
    },
    "group": {
        "descr": "zero-based validation shard to include",
        "default": "",
    },
    "group_count": {
        "descr": "total number of validation shards",
        "default": "",
    },
    "coverage": {
        "descr": "build ay with -cover and merge unit coverage into $(B)/coverage/cover.out",
        "default": "",
    },
    "race": {
        "descr": "build ay with the Go race detector; run with `./build -Drace unit`",
        "default": "",
    },
})


def validation_partition():
    group = build.flags.group
    count = build.flags.group_count
    if bool(group) != bool(count):
        raise RuntimeError("-Dgroup and -Dgroup_count must be specified together")
    if not group:
        return None
    try:
        index = int(group)
        total = int(count)
    except ValueError as error:
        raise RuntimeError("validation shard values must be integers") from error
    if total <= 0 or index < 0 or index >= total:
        raise RuntimeError("validation shard requires 0 <= group < group_count")
    return index, total


partition = validation_partition()
coverage_enabled = bool(build.flags.coverage)
race_enabled = bool(build.flags.race)
COVERAGE_MINIMUM = "95"

GO_SOURCES = build.glob("$(S)/*.go")

GENERATED_DENSE_MAPS = [
    "$(B)/generated/go/dense_map_2.go",
]

dense_maps = command(
    name="dense_maps",
    inputs=["$(S)/dev/gen_densemap.py"],
    outputs=GENERATED_DENSE_MAPS,
    cmd=[
        "python3", "$(S)/dev/gen_densemap.py",
        "--out-dir", "$(B)/generated/go",
    ],
    descr="GS",
    color="magenta",
)

GENERATED_SERVICE_TOKENS = ["$(B)/generated/go/service_tokens_gen.go"]

# Scanners written as re2c grammars (*.re, Go code with /*!re2c*/ blocks)
# are generated into the overlay by re2go.
RE2GO_SOURCES = build.glob("$(S)/*.re")
GENERATED_RE2GO = [
    "$(B)/generated/go/" + os.path.basename(source)[: -len(".re")] + "_gen.go"
    for source in RE2GO_SOURCES
]

re2go_commands = []

for re2go_source, re2go_output in zip(RE2GO_SOURCES, GENERATED_RE2GO):
    re2go_commands.append(command(
        name="re2go_" + os.path.basename(re2go_source)[: -len(".re")],
        inputs=[re2go_source],
        outputs=[re2go_output],
        cmd=[
            mkdir("$(B)/generated/go"),
            ["re2go", "--no-generation-date", "--no-version", re2go_source, "-o", re2go_output],
        ],
        descr="RE",
        color="magenta",
    ))

# The macro audit's table of service keywords is mined from the Go sources at
# build time (it used to be mined at run time from sources embedded in ay).
service_tokens = command(
    name="service_tokens",
    inputs=["$(S)/dev/gen_service_tokens.py", *build.glob("$(S)/*.go")],
    outputs=GENERATED_SERVICE_TOKENS,
    cmd=[
        "python3", "$(S)/dev/gen_service_tokens.py",
        "--out", GENERATED_SERVICE_TOKENS[0],
        *build.glob("$(S)/*.go"),
    ],
    descr="GS",
    color="magenta",
)

GO_MODULE_FILES = [
    *GO_SOURCES,
    *build.glob("$(S)/*.s"),
    "$(S)/go.mod",
    "$(S)/go.sum",
    "$(S)/perf_darts_data.txt",
]

GO_INPUTS = [
    *GO_MODULE_FILES,
    *GENERATED_DENSE_MAPS,
    *GENERATED_SERVICE_TOKENS,
    *GENERATED_RE2GO,
    "$(S)/dev/go_overlay.py",
    "$(S)/.gitignore",
    "$(S)/LICENSE",
    "$(S)/PROMPTS.md",
    "$(S)/STYLE.md",
    "$(S)/acceptance",
]

GO_OVERLAY = "$(B)/go-overlay.json"
GO_OVERLAY_CMD = [
    "python3", "$(S)/dev/go_overlay.py",
    "--output", GO_OVERLAY,
    "--source-root", "$(S)",
    *GENERATED_DENSE_MAPS,
    *GENERATED_SERVICE_TOKENS,
    *GENERATED_RE2GO,
]

GO_ENV = {
    "CGO_ENABLED": "1" if race_enabled else "0",
    "GOFLAGS": "-buildvcs=false",
    "GOTOOLCHAIN": "local",
    "GOWORK": "off",
}

# The unit tests run a binary built with the fault seam (chaos_on.go), which
# AY_CHAOS drives; the production binary compiles the seam away.
TEST_TAGS = ["aychaos", *(["aycoverage"] if coverage_enabled else [])]


def go_build_tail(output, tags):
    return [
        *(["-race"] if race_enabled else []),
        *(["-tags", ",".join(tags)] if tags else []),
        "-trimpath", "-buildvcs=false", "-o", output, ".",
    ]


def go_overlay_build(output, tags):
    return [
        GO_OVERLAY_CMD,
        ["go", "build", "-overlay=" + GO_OVERLAY, *go_build_tail(output, tags)],
    ]


def go_coverage_build(output, tags, stage):
    # Go's cover tool reads original source paths rather than the overlay.
    return [
        mkdir(stage),
        ["cp", "--", *GO_MODULE_FILES, *GENERATED_DENSE_MAPS, *GENERATED_SERVICE_TOKENS, *GENERATED_RE2GO, stage + "/"],
        ["go", "build", "-C", stage, "-cover", "-covermode=atomic", *go_build_tail(output, tags)],
    ]


def go_binary(name, output, cmd):
    return command(
        name=name,
        inputs=GO_INPUTS,
        outputs=[output],
        deps=[dense_maps, service_tokens, *re2go_commands],
        cmd=cmd,
        cwd="$(S)",
        env=GO_ENV,
        descr="GO",
        color="cyan",
    )


ay = go_binary("ay", "$(B)/bin/ay", go_overlay_build("$(B)/bin/ay", []))

# The acceptance stand's stages are standalone programs outside the ay
# package: dev/<name>.go builds alone from one stdlib-only file, and a stage
# with dependencies lives in its own module under dev/<name>/.
def dev_binary(name):
    output = f"$(B)/bin/ay-{name}"
    return command(
        name=f"dev_{name}",
        inputs=[f"$(S)/dev/{name}.go", "$(S)/go.mod", "$(S)/go.sum"],
        outputs=[output],
        cmd=["go", "build", "-trimpath", "-buildvcs=false", "-o", output, f"dev/{name}.go"],
        cwd="$(S)",
        env=GO_ENV,
        descr="GO",
        color="cyan",
    )


ay_index = dev_binary("index")
ay_graph = dev_binary("graph")
ay_sort = dev_binary("sort")
ay_graphmerge = dev_binary("graphmerge")
ay_indexmerge = dev_binary("indexmerge")
ay_normalize = command(
    name="dev_normalize",
    inputs=["$(S)/dev/norm/normalize.go", "$(S)/dev/norm/go.mod", "$(S)/dev/norm/go.sum"],
    outputs=["$(B)/bin/ay-normalize"],
    cmd=["go", "build", "-C", "dev/norm", "-trimpath", "-buildvcs=false", "-o", "$(B)/bin/ay-normalize", "."],
    cwd="$(S)",
    env=GO_ENV,
    descr="GO",
    color="cyan",
)

if coverage_enabled:
    ay_test_cmd = go_coverage_build("$(B)/bin/ay-test", TEST_TAGS, "$(B)/go-src")
else:
    ay_test_cmd = go_overlay_build("$(B)/bin/ay-test", TEST_TAGS)

ay_test = go_binary("ay_test", "$(B)/bin/ay-test", ay_test_cmd)

# go vet needs the generated dense maps, so it runs inside the build graph.
vet_stamp = "$(B)/tests/vet.stamp"
vet = command(
    name="vet",
    inputs=GO_INPUTS,
    outputs=[vet_stamp],
    deps=[dense_maps, service_tokens, *re2go_commands],
    cmd=[
        GO_OVERLAY_CMD,
        ["go", "vet", "-overlay=" + GO_OVERLAY, "."],
        ["go", "vet", "-overlay=" + GO_OVERLAY, "-tags", "aychaos,aycoverage", "."],
        touch(vet_stamp),
    ],
    cwd="$(S)",
    env=GO_ENV,
    descr="VT",
    color="green",
)

python_test_stamp = "$(B)/tests/python.stamp"
python_test = command(
    name="python_test",
    inputs=[
        "$(S)/acceptance",
        "$(S)/build",
        "$(S)/build.py",
        "$(S)/dev/config.json",
        "$(S)/dev/norm/go.mod", "$(S)/dev/norm/go.sum", "$(S)/dev/norm/normalize.go",
        *build.glob("$(S)/dev/*.go"),
        "$(S)/go.mod", "$(S)/go.sum",
        *build.glob("$(S)/dev/*.py"),
    ],
    outputs=[python_test_stamp],
    deps=[ay_index, ay_graph, ay_graphmerge, ay_indexmerge, ay_normalize, ay_sort],
    cmd=[
        ["python3", "-m", "unittest", "discover", "-s", "dev", "-p", "*_test.py"],
        touch(python_test_stamp),
    ],
    cwd="$(S)",
    env={
        "AY_INDEX_BINARY": ay_index.outputs[0],
        "AY_GRAPH_BINARY": ay_graph.outputs[0],
        "AY_GRAPHMERGE_BINARY": ay_graphmerge.outputs[0],
        "AY_INDEXMERGE_BINARY": ay_indexmerge.outputs[0],
        "AY_NORMALIZE_BINARY": ay_normalize.outputs[0],
        "AY_SORT_BINARY": ay_sort.outputs[0],
    },
    descr="PY",
    color="green",
)


binary_tests = []
coverage_archives = []
python_sources = set(build.glob("$(S)/tst/**/*.py"))


@functools.cache
def python_imports(path):
    syntax = ast.parse((ROOT / path.removeprefix("$(S)/")).read_text())
    modules = [path.removeprefix("$(S)/").rsplit("/", 1)[0].replace("/", ".")]
    for node in ast.walk(syntax):
        if isinstance(node, ast.Import):
            modules.extend(alias.name for alias in node.names)
        elif isinstance(node, ast.ImportFrom) and node.module:
            modules.append(node.module)
            modules.extend(f"{node.module}.{alias.name}" for alias in node.names)
    paths = set()
    for module in modules:
        parts = module.split(".")
        paths.add("$(S)/" + "/".join(parts) + ".py")
        paths.update("$(S)/" + "/".join(parts[:i]) + "/__init__.py"
                     for i in range(1, len(parts) + 1))
    return paths & python_sources


def python_test_inputs(path):
    pending = [path, "$(S)/tst/lib.py"]
    seen = set()
    while pending:
        source = pending.pop()
        if source not in seen:
            seen.add(source)
            pending.extend(python_imports(source))
    return sorted(seen)

for test_path in build.glob("$(S)/tst/**/test_*.py"):
    if test_path.startswith("$(S)/tst/make/"):
        continue
    test_name = test_path.rsplit("/", 1)[-1][len("test_"):-len(".py")]
    test_slug = slug(test_name)
    test_module = test_path.removeprefix("$(S)/").removesuffix(".py").replace("/", ".")
    test_stamp = f"$(B)/tests/{test_slug}.stamp"
    test_inputs = python_test_inputs(test_path)
    test_commands = [["python3", "-m", test_module], touch(test_stamp)]
    test_outputs = [test_stamp]
    test_env = {
        "AY_TEST_BINARY": ay_test.outputs[0],
        "AY_NORMALIZE_BINARY": ay_normalize.outputs[0],
        "AY_SORT_BINARY": ay_sort.outputs[0],
        "AY_TEST_SSH_OAUTH": "",
        "PYTHONDONTWRITEBYTECODE": "1",
    }
    if race_enabled:
        test_env["GORACE"] = "halt_on_error=1 atexit_sleep_ms=0"
    if coverage_enabled:
        covdata_dir = f"$(B)/coverage/raw/{test_slug}"
        coverage_archive = f"$(B)/coverage/{test_slug}.tar"
        test_commands = [
            mkdir(covdata_dir),
            ["python3", "-m", test_module],
            ["python3", "$(S)/dev/coverage.py", "pack", "--dir", covdata_dir, "--out", coverage_archive],
            touch(test_stamp),
        ]
        test_inputs.append("$(S)/dev/coverage.py")
        test_outputs = [test_stamp, coverage_archive]
        test_env["GOCOVERDIR"] = covdata_dir
        coverage_archives.append(coverage_archive)
    binary_tests.append(command(
        name=f"unit_{test_slug}",
        inputs=test_inputs,
        outputs=test_outputs,
        deps=[ay_test, ay_normalize, ay_sort],
        cmd=test_commands,
        cwd="$(S)",
        env=test_env,
        descr="BT",
        color="green",
    ))

make_test_names = [path.rsplit("/", 1)[-1].removesuffix(".py") for path in sorted(build.glob("$(S)/tst/make/test_*.py"))]
# The Autocheck configure-error tests, one per ymake and build plugin configure
# error site, run apart from the e2e suite: `configure` on ay, `configure_ya` on ya.
configure_test_names = [name for name in make_test_names if name.startswith("test_conferr_") or name == "test_autocheck_configure_errors"]
e2e_test_names = [name for name in make_test_names if name not in configure_test_names]
make_test_inputs = sorted(build.glob("$(S)/tst/make/*.py")) + sorted(build.glob("$(S)/tst/make/canondata/*.json")) + ["$(S)/tst/backends.py"]
# An external, mutable Arcadia is not an input tracked by build's CAS. Give
# only these test invocations fresh identities; never reuse a cached pass.
make_test_run = uuid.uuid4().hex
make_test_binary = ay_test


def ay_make_tests(names, prefix, results_dir, coverage_dir="$(B)/coverage/make", extra_env=None):
    tests, results, coverage = [], [], []
    for name in names:
        result_file = f"{results_dir}/{name}.json"
        results.append(result_file)
        test_inputs = list(make_test_inputs)
        test_outputs = [result_file]
        test_env = {"AY_E2E_RUN_ID": make_test_run, "PYTHONDONTWRITEBYTECODE": "1", **(extra_env or {})}
        test_deps = [make_test_binary]
        if name in ("test_indexed_fs", "test_stat_syscall_errors"):
            test_deps += [ay_index]
            test_env.update(AY_INDEX_BINARY=ay_index.outputs[0])
        test_commands = [
            ["python3", "-m", "tst.make", "--backend", "ay",
             "--arcadia", build.flags.arcadia, "--binary", make_test_binary.outputs[0],
             "--work-dir", "$(B)/e2e/work", "--result-file", result_file, f"tst.make.{name}"],
        ]
        if race_enabled:
            test_env["GORACE"] = "halt_on_error=1 atexit_sleep_ms=0"
        if coverage_enabled:
            covdata_dir = f"{coverage_dir}/raw/{name}"
            coverage_archive = f"{coverage_dir}/{name}.tar"
            test_commands.insert(0, mkdir(covdata_dir))
            test_commands.append([
                "python3", "$(S)/dev/coverage.py", "pack",
                "--dir", covdata_dir, "--out", coverage_archive,
            ])
            test_inputs.append("$(S)/dev/coverage.py")
            test_outputs.append(coverage_archive)
            test_env["GOCOVERDIR"] = covdata_dir
            coverage.append(coverage_archive)
        tests.append(command(
            name=f"{prefix}_{name.removeprefix('test_')}",
            inputs=test_inputs,
            outputs=test_outputs,
            deps=test_deps,
            cmd=test_commands,
            cwd="$(S)",
            env=test_env,
            descr="BT", color="green", local=True,
        ))
    return tests, results, coverage


def ya_make_tests(names, prefix, stamps_dir):
    tests = []
    for name in names:
        stamp = f"{stamps_dir}/{name}.stamp"
        tests.append(command(
            name=f"{prefix}_{name.removeprefix('test_')}",
            inputs=make_test_inputs,
            outputs=[stamp],
            deps=[ay],
            cmd=[
                ["python3", "-m", "tst.make", "--backend", "ya",
                 "--arcadia", build.flags.arcadia, "--overlay-binary", ay.outputs[0],
                 "--work-dir", "$(B)/e2e/work", f"tst.make.{name}"],
                touch(stamp),
            ],
            cwd="$(S)",
            env={"AY_E2E_RUN_ID": make_test_run, "PYTHONDONTWRITEBYTECODE": "1"},
            descr="BT", color="green", local=True,
        ))
    return tests


def make_test_gate(name, stamp, deps, results):
    return command(
        name=name,
        inputs=["$(S)/tst/make/check.py", *results],
        outputs=[stamp],
        deps=deps,
        cmd=["python3", "-m", "tst.make.check", "--stamp", stamp, *results],
        cwd="$(S)",
        descr="BT", color="green", local=True,
    )


ay_e2e_tests, make_test_results, make_coverage_archives = ay_make_tests(e2e_test_names, "ay_e2e_collect", "$(B)/e2e/ay")
configure_tests, configure_results, configure_coverage_archives = ay_make_tests(configure_test_names, "configure_collect", "$(B)/configure/ay")

# The same suites once more with every make repeated through the source-tree
# index and compared with the run that read the sources (tst/make/lib.py).
tree_tests, tree_results, tree_coverage_archives = ay_make_tests(
    make_test_names, "tree_e2e_collect", "$(B)/e2e/tree", "$(B)/coverage/tree", {"AY_E2E_TREE_INDEX": "1"})

ay_e2e_members = list(ay_e2e_tests)
if coverage_enabled:
    make_coverage = command(
        name="make_coverage_report",
        inputs=["$(S)/dev/coverage.py", *make_coverage_archives],
        outputs=["$(B)/coverage/make/cover.out", "$(B)/coverage/make/report.txt"],
        deps=ay_e2e_tests,
        cmd=[
            "python3", "$(S)/dev/coverage.py", "merge",
            "--out", "$(B)/coverage/make/cover.out",
            "--report", "$(B)/coverage/make/report.txt",
            "--minimum", "0", *make_coverage_archives,
        ],
        env=GO_ENV,
        descr="CV", color="yellow",
    )
    ay_e2e_members.append(make_coverage)

ya_e2e_tests = ya_make_tests(e2e_test_names, "ya_e2e", "$(B)/e2e/ya")
configure_ya_tests = ya_make_tests(configure_test_names, "configure_ya", "$(B)/configure/ya")
ay_e2e_gate = make_test_gate("ay_e2e_gate", "$(B)/e2e/ay/gate.stamp", ay_e2e_members, make_test_results)
configure_gate = make_test_gate("configure_gate", "$(B)/configure/ay/gate.stamp", configure_tests, configure_results)
tree_gate = make_test_gate("tree_e2e_gate", "$(B)/e2e/tree/gate.stamp", tree_tests, tree_results)
group("ay_e2e", *ay_e2e_members, ay_e2e_gate)
group("tree_e2e", *tree_tests, tree_gate)
group("ay_e2e_results", *ay_e2e_members)
group("ya_e2e", *ya_e2e_tests)
group("configure", *configure_tests, configure_gate)
group("configure_ya", *configure_ya_tests)

if coverage_enabled:
    cli_coverage = command(
        name="cli_coverage",
        inputs=["$(S)/dev/coverage.py", *coverage_archives, *make_coverage_archives, *configure_coverage_archives, *tree_coverage_archives],
        outputs=["$(B)/coverage/cli/cover.out", "$(B)/coverage/cli/report.txt"],
        deps=[*binary_tests, *ay_e2e_tests, *configure_tests, *tree_tests],
        cmd=[
            "python3", "$(S)/dev/coverage.py", "merge",
            "--out", "$(B)/coverage/cli/cover.out",
            "--report", "$(B)/coverage/cli/report.txt",
            "--minimum", "90", *coverage_archives, *make_coverage_archives, *configure_coverage_archives, *tree_coverage_archives,
        ],
        env=GO_ENV,
        descr="CV", color="yellow",
    )

unit_members = [python_test, *binary_tests]
if coverage_enabled:
    coverage_profile = "$(B)/coverage/cover.out"
    coverage_report = "$(B)/coverage/report.txt"
    coverage = command(
        name="coverage",
        inputs=["$(S)/dev/coverage.py", *coverage_archives],
        outputs=[coverage_profile, coverage_report],
        deps=binary_tests,
        cmd=[
            "python3", "$(S)/dev/coverage.py", "merge",
            "--out", coverage_profile, "--report", coverage_report,
            "--minimum", COVERAGE_MINIMUM,
            *coverage_archives,
        ],
        env=GO_ENV,
        descr="CV",
        color="yellow",
    )
    unit_members.append(coverage)


with (ROOT / "dev" / "config.json").open(encoding="utf-8") as stream:
    validation_config = json.load(stream)

# The trunk gate: the same p12 groups with the graphs stock ya built at
# Arcadia r22471117 and the source slices of that revision. The cases of
# dev/config.json stay as they are and keep their own gate.
TRUNK_REVISION = "baee68fbe0d8f0b9657c2884714265af6f077291"
TRUNK_RESOURCE = "https://proxy.sandbox.yandex-team.ru/"
# case: graph resource, graph SHA-256, slice resource, slice SHA-256
TRUNK_REFERENCES = {
    "p12_group_01": (
        "14446938830", "8d40f480a628e40c478f5d4468ec565174835e72e2a5cec0981cfb259564a44e",
        "14447039129", "e44ba5e9aecac99b15ec1842582d9ebcce49733d6873a33a439bba1207b905d2",
    ),
    "p12_group_02": (
        "14446744218", "5801fd02298a3168a52474efdd226f9aa43b26f5def5e2fd2475b2eee6507327",
        "14446964429", "6be8001552c5d18c874abe25e319a6aa4ae5bfefb4ff75e57b7b7b127acf74b1",
    ),
    "p12_group_03": (
        "14447142802", "19c8e547131b9a64c0415504229e74688c7fdfaabcdcc00ccb970019070977e3",
        "14447146252", "628991c81a844c1e97e213193b7a5dfb21f748e9920754bd7e37189191b3046d",
    ),
    "p12_group_04": (
        "14447291779", "869280c1c44b9e51de5b65a90ef65b7c0b184aff88e79d0bdf900b2db6a887a9",
        "14447295894", "71e8cab767453b8283c809b37b4126f92babc62f8db62303d9c9b351927049f8",
    ),
    "p12_group_05": (
        "14476416466", "c383218e10c4279909c9f08bfef80f221da93c7a7507f2e5d3b0f43f51dccd24",
        "14476420096", "069d6c430dd78a0952925cfdc286540689699c108e538016d055917fa8d35a25",
    ),
    "p12_group_06": (
        "14447940642", "278a74699e47f7a3a0391ef6d27468f79c02e218dfe1176567f2ce67d03e4511",
        "14447941381", "3d9165f694d0f7b9ae09cdc98445e5a03f641d754a7b4a5f952cb50f3e310350",
    ),
    "p12_group_07": (
        "14447998878", "6629d5be35377338147cbd1a34428e5d48efce45c209f4a9cca3ca73f1c2a973",
        "14447999534", "b21c6c584cbc3a3fb493ac5fbf28c3c5b9269ca4e8924655509d572050c67dfe",
    ),
    "p12_group_08": (
        "14448092741", "42d81c52f6fe3ed2bbc9e5f9d913611efac28b56fe3fb88f1847449366e9c492",
        "14448093241", "95a37fe5414a9ed33c60d061d20e1356be7c09057ebb485524705bc37aaeffa9",
    ),
    "p12_group_09": (
        "14455532992", "0609d502ab973b253b08aa2738ef0419e1d0f6224bc7b856d30a60eefca6c6e6",
        "14455534052", "7dbdb20e7bc70f3201eff8da483f97766301529a3c04b35907a7091379e40289",
    ),
    "p12_group_10": (
        "14455884014", "ab4aeff1e2e1a02c642a0aa413dbef04598077162e66dc48435bc75fd2afc60e",
        "14455884930", "51d846430e2ef81b9a3e6eb89ec5366cf17848e86498a09d07feb644ab7ff80b",
    ),
    "p12_group_11": (
        "14455989083", "470da1fa7b596efd4da57269e4cb84fb817ddd2ec3e5ffb908f7e71eab39342d",
        "14455989700", "9158fc9f4dc588e04b748b2c508a9cb7e10b242691ee95ae4cd83461153dd3bb",
    ),
    "p12_group_12": (
        "14456762551", "c99c5e3b2129d0a4b1ccb830751877551a89230a16155c48271c7c1f366cc4a4",
        "14456767013", "642d779e9d0cf190650929cd9abf557893068ae5448c4674501562444c9856a2",
    ),
    "p12_group_13": (
        "14498994783", "323be8cf4274c2f41d3342743d8287d23a23f4777c2768b7395fecbe460eff2d",
        "14498997927", "396af14f217604c7dbf0919025ddec4156b47b6c3bb6f63686df7721dca5f92f",
    ),
    "p12_group_14": (
        "14499021492", "dc3b3f19862b7051c267b7b952e6cbacc80a74d2a14cc60fec3bac95cb44cd2d",
        "14499025338", "9c39413a6b476945cf9ea2099d9e18f68f6bf232ffdbc3458ce55af728fe2dc9",
    ),
    "p12_group_15": (
        "14499067961", "4650874987e5683be4444a72b5aebabd90588bae29a6fc4b1727ec1ed3f6300d",
        "14499070737", "da603446bc836374df0d7af2debb69fd0803ba7a9f838d0e7ce0f5a496c50ad0",
    ),
    "p12_group_16": (
        "14499097542", "ec01be614ee1d40261a9511b7febad2e7fa329537d1fa8919d75dadac644ea37",
        "14499099751", "e219bdf634b4b7be8f2f44e9b1b3bec3653c75c408944e9bce88f66635e220c6",
    ),
    "p12_group_17": (
        "14499152987", "790faa044505b155f2dd391383d18eab3ad593a6660cb0328064e92303670597",
        "14499155411", "a773d046d8232613c1c6f78903f8477dbeae7559246872ca9cc80df241869adf",
    ),
    "p12_group_18": (
        "14499180923", "4095426cbc3410b092528f2803553cd3c69c10629655c030f7fcd7a2ed7f57be",
        "14499184026", "f66f824fc2f503c7126aea45a75032f159f16d33e43b9385649c269d709be714",
    ),
    "p12_group_19": (
        "14499214935", "cf0ddeedb03726415036570070adc53b048cdb5ef6330e169e402b9b925a970a",
        "14499218960", "9127b517108ae4c7d7b2326ebb1f50636889b59be046b789e19929cdc1afb581",
    ),
    "p12_group_20": (
        "14499247243", "17441f36345414f894e56f66dc7b1a454935bc645fa2511f01d8b808bd6e9786",
        "14499249570", "52374891bb69fc8ce004ce9cf79d2fb97e1bf0a64113c15476c974ee7a2a54a5",
    ),
}


# Targets of the old groups that the new revision does not build any more.
TRUNK_DROPPED_TARGETS = {
    "p12_group_04": ["rtmapreduce/mrtasks"],
    "p12_group_05": ["market/tg_bots", "sandbox/projects/YabsDownloadHostOptions"],
}


def trunk_case(case):
    graph, graph_sha256, source, source_sha256 = TRUNK_REFERENCES[case["id"]]
    dropped = TRUNK_DROPPED_TARGETS.get(case["id"], [])
    if any(name not in case["command"] for name in dropped):
        raise RuntimeError(f"{case['id']}: a dropped target is not in the command")
    target = case["target"]
    if isinstance(target, list):
        target = [name for name in target if name not in dropped]
    return dict(
        case,
        id=case["id"].replace("p12_group_", "trunk_group_"),
        target=target,
        command=[arg for arg in case["command"] if arg not in dropped],
        sha=TRUNK_REVISION,
        graph_url=TRUNK_RESOURCE + graph,
        graph_sha256=graph_sha256,
        slice_url=TRUNK_RESOURCE + source,
        slice_sha256=source_sha256,
    )


trunk_config = [trunk_case(case) for case in validation_config if case["id"] in TRUNK_REFERENCES]
if len(trunk_config) != len(TRUNK_REFERENCES):
    raise RuntimeError("a trunk reference names a case missing from dev/config.json")
trunk_case_ids = {case["id"] for case in trunk_config}

resource_targets = {}
resource_specs = {}


def resource_id(url):
    return url.rstrip("/").rsplit("/", 1)[-1]


def validation_resource(url, checksum):
    resource = resource_id(url)
    if not re.fullmatch(r"[A-Za-z0-9_.-]+", resource):
        raise RuntimeError(f"unsafe validation resource id in {url!r}")
    checksum = checksum or "-"
    spec = (url, checksum)
    previous = resource_specs.get(resource)
    if previous is not None and previous != spec:
        raise RuntimeError(f"conflicting validation resource {resource}: {previous!r} vs {spec!r}")
    resource_specs[resource] = spec
    if resource not in resource_targets:
        output = f"$(B)/validation/resources/{resource}.archive"
        resource_targets[resource] = command(
            name=f"validation_resource_{slug(resource)}",
            inputs=["$(S)/dev/fetch_validation_resource.py"],
            outputs=[output],
            cmd=[
                "python3",
                "$(S)/dev/fetch_validation_resource.py",
                url,
                output,
                checksum,
            ],
            descr="DL",
            color="blue",
        )
    return resource_targets[resource]


indexed_targets = {}
graph_targets = {}
reference_targets = {}


# Resource archives are tar.zst (older ones tar.gz, which zstd also reads);
# the stage programs read the plain tar stream.
UNPACK = 'zstd -dc < "$1" | "$2" "${@:4}" > "$3"'


def validation_indexed(archive, resource, root_marker=None):
    """The resource tarball as one .indexed file (dev/index.go)."""
    if resource not in indexed_targets:
        output = f"$(B)/validation/indexed/{resource}.indexed"
        indexed_targets[resource] = command(
            name=f"validation_indexed_{slug(resource)}",
            outputs=[output],
            deps=[archive, ay_index],
            cmd=[
                mkdir("$(B)/validation/indexed"),
                [
                    "bash", "-o", "pipefail", "-c", UNPACK, "index",
                    archive.outputs[0], ay_index.outputs[0], output,
                    *(["--root-marker", root_marker] if root_marker else []),
                ],
            ],
            descr="IX",
            color="blue",
        )
    return indexed_targets[resource]


def validation_graph(archive, resource):
    if resource not in graph_targets:
        graph = f"$(B)/validation/graphs/{resource}.json"
        graph_targets[resource] = command(
            name=f"validation_graph_{slug(resource)}",
            outputs=[graph],
            deps=[archive, ay_graph],
            cmd=[
                mkdir("$(B)/validation/graphs"),
                ["bash", "-o", "pipefail", "-c", UNPACK, "graph", archive.outputs[0], ay_graph.outputs[0], graph],
            ],
            descr="RG",
            color="blue",
        )
    return graph_targets[resource]


def validation_reference(archive, resource, projection):
    """The reference graph extracted (dev/graph.go), normalized and sorted once."""
    key = (resource, projection)
    if key not in reference_targets:
        extracted = validation_graph(archive, resource)
        directory = "$(B)/" + validation_directory("reference", projection)
        unsorted = f"{directory}/{resource}.unsorted"
        output = f"{directory}/{resource}.norm.jsonl"
        outputs = [output]
        name = f"validation_reference_{slug(resource)}"
        options = ["--ref-graph"]
        if projection == FULL_GRAPH_PROJECTION:
            results = str(result_census_path(Path(output)))
            outputs.append(results)
            name = f"validation_{slug(projection)}_reference_{slug(resource)}"
            options = ["--results-out", results]
        reference_targets[key] = command(
            name=name,
            outputs=outputs,
            deps=[extracted, ay_normalize, ay_sort],
            cmd=[
                mkdir(directory),
                [
                    ay_normalize.outputs[0], *options, "--auto-streaming",
                    "--in", extracted.outputs[0], "--out", unsorted,
                ],
                [ay_sort.outputs[0], "--in", unsorted, "--out", output],
                ["rm", "-f", unsorted],
            ],
            descr="RN",
            color="blue",
        )
    return reference_targets[key]


validation_results = []
validation_gates = []
validation_result_paths = []
validation_gate_by_id = {}
validation_inputs_by_id = {}
trunk_results = []
trunk_gates = []
trunk_result_paths = []
legacy_merge_members = {
    member
    for case in validation_config if graph_projection(case) == LEGACY_GRAPH_PROJECTION
    for member in case.get("merge", [])
}


def validation_merged(case_id, members, reference):
    """Merge the source indexes and, for legacy cases, the member references."""
    indexed = f"$(B)/validation/indexed/{case_id}.indexed"
    slices = [validation_inputs_by_id[member][0] for member in members]
    merged_indexed = command(
        name=f"validation_indexed_{slug(case_id)}",
        outputs=[indexed],
        deps=[ay_indexmerge, *slices],
        cmd=[
            mkdir("$(B)/validation/indexed"),
            [ay_indexmerge.outputs[0], "--out", indexed, *(target.outputs[0] for target in slices)],
        ],
        descr="IM",
        color="blue",
    )
    if reference is not None:
        return merged_indexed, reference

    reference_path = f"$(B)/validation/reference/{case_id}.norm.jsonl"
    references = [validation_inputs_by_id[member][1] for member in members]
    merged_reference = command(
        name=f"validation_reference_{slug(case_id)}",
        outputs=[reference_path],
        deps=[ay_graphmerge, *references],
        cmd=[
            mkdir("$(B)/validation/reference"),
            [
                "bash", "-o", "pipefail", "-c", '"$1" "${@:3}" > "$2"', "graphmerge",
                ay_graphmerge.outputs[0], reference_path, *(target.outputs[0] for target in references),
            ],
        ],
        descr="GM",
        color="blue",
    )
    return merged_indexed, merged_reference


for case in [*validation_config, *trunk_config]:
    case_id = case["id"]
    case_slug = slug(case_id)
    if case_id != case_slug:
        raise RuntimeError(f"validation case id must be path-safe: {case_id!r}")
    projection = graph_projection(case)
    merged = "merge" in case
    reference = None
    if not merged:
        slice_archive = validation_resource(case["slice_url"], case.get("slice_sha256"))
        slice_indexed = validation_indexed(slice_archive, resource_id(case["slice_url"]), ".arcadia.root")
    if not merged or projection == FULL_GRAPH_PROJECTION:
        graph_archive = validation_resource(case["graph_url"], case.get("graph_sha256"))
        graph_resource = resource_id(case["graph_url"])
        reference = validation_reference(graph_archive, graph_resource, projection)
    if merged:
        slice_indexed, reference = validation_merged(case_id, case["merge"], reference)
    member_reference = reference
    if case_id in legacy_merge_members and projection == FULL_GRAPH_PROJECTION:
        # A legacy merge still consumes the legacy projection of every member.
        member_reference = validation_reference(graph_archive, graph_resource, LEGACY_GRAPH_PROJECTION)
    validation_inputs_by_id[case_id] = (slice_indexed, member_reference)
    result_directory = f"$(B)/{validation_directory('cases', projection)}/{case_id}"
    result_path = result_directory + "/result.json"
    encoded_spec = base64.urlsafe_b64encode(
        json.dumps(case, sort_keys=True, separators=(",", ":")).encode()
    ).decode()

    result = command(
        name=f"validation_data_{case_slug}",
        inputs=[
            "$(S)/dev/validate_case.py",
            "$(S)/dev/validation_lib.py",
        ],
        outputs=[result_directory],
        deps=[ay, ay_normalize, ay_sort, slice_indexed, reference],
        cmd=[
            "python3",
            "$(S)/dev/validate_case.py",
            "--ay", ay.outputs[0],
            "--normalize", ay_normalize.outputs[0],
            "--sort", ay_sort.outputs[0],
            "--spec-base64", encoded_spec,
            "--slice", slice_indexed.outputs[0],
            "--reference", reference.outputs[0],
            "--out", result_directory,
        ],
        cwd="$(B)",
        env={"AY_TEST_SSH_OAUTH": ""},
        descr="VR",
        color="magenta",
    )

    gate_stamp = f"$(B)/{validation_directory('gates', projection)}/{case_id}.stamp"
    gate = command(
        name=f"validate_{case_slug}",
        inputs=[
            "$(S)/dev/check_validation_result.py",
            "$(S)/dev/validation_lib.py",
        ],
        outputs=[gate_stamp],
        deps=[result],
        cmd=[
            "python3",
            "$(S)/dev/check_validation_result.py",
            result_path,
            gate_stamp,
        ],
        descr="VG",
        color="green",
    )

    group(f"validation_result_{case_slug}", result)
    if case_id in trunk_case_ids:
        trunk_results.append(result)
        trunk_gates.append(gate)
        trunk_result_paths.append(result_path)
        continue
    if "alias" in case:
        group(case["alias"], gate)
    if case.get("gate") is False:
        continue
    validation_results.append(result)
    validation_gates.append(gate)
    validation_result_paths.append(result_path)
    validation_gate_by_id[case_id] = gate

summary_json = "$(B)/validation/summary.json"
summary_text = "$(B)/validation/summary.txt"
validation_summary = command(
    name="validation_summary",
    inputs=[
        "$(S)/dev/validation_summary.py",
        "$(S)/dev/validation_lib.py",
    ],
    outputs=[summary_json, summary_text],
    deps=validation_results,
    cmd=[
        "python3",
        "$(S)/dev/validation_summary.py",
        "--json", summary_json,
        "--text", summary_text,
        *validation_result_paths,
    ],
    descr="VS",
    color="cyan",
)

validation_gate_stamp = "$(B)/validation/gate.stamp"
validation_gate = command(
    name="validation_gate",
    inputs=[
        "$(S)/dev/check_validation_summary.py",
        "$(S)/dev/validation_lib.py",
    ],
    outputs=[validation_gate_stamp],
    deps=[validation_summary],
    cmd=[
        "python3",
        "$(S)/dev/check_validation_summary.py",
        summary_json,
        validation_gate_stamp,
    ],
    descr="VG",
    color="green",
)

trunk_summary_json = "$(B)/validation/trunk/summary.json"
trunk_summary_text = "$(B)/validation/trunk/summary.txt"
trunk_summary = command(
    name="trunk_summary",
    inputs=[
        "$(S)/dev/validation_summary.py",
        "$(S)/dev/validation_lib.py",
    ],
    outputs=[trunk_summary_json, trunk_summary_text],
    deps=trunk_results,
    cmd=[
        "python3",
        "$(S)/dev/validation_summary.py",
        "--json", trunk_summary_json,
        "--text", trunk_summary_text,
        *trunk_result_paths,
    ],
    descr="VS",
    color="cyan",
)

trunk_gate_stamp = "$(B)/validation/trunk/gate.stamp"
trunk_gate = command(
    name="trunk_gate",
    inputs=[
        "$(S)/dev/check_validation_summary.py",
        "$(S)/dev/validation_lib.py",
    ],
    outputs=[trunk_gate_stamp],
    deps=[trunk_summary],
    cmd=[
        "python3",
        "$(S)/dev/check_validation_summary.py",
        trunk_summary_json,
        trunk_gate_stamp,
    ],
    descr="VG",
    color="green",
)

selected_validation_gates = validation_gates
if partition is not None:
    group_index, group_count = partition
    ranked_validation_gates = sorted(
        validation_gate_by_id.items(),
        key=lambda item: (hashlib.sha256(item[0].encode()).digest(), item[0]),
    )
    selected_validation_gates = [
        gate
        for rank, (_case_id, gate) in enumerate(ranked_validation_gates)
        if rank % group_count == group_index
    ]

group("install", ay)
group("unit", *unit_members)
group("validation_resources", *resource_targets.values())
group("validation_results", validation_summary)
group("validation_report", validation_summary)
group("validation_cases", *validation_gates)
group("validation_shard", *selected_validation_gates)
group(
    "validate_quick",
    *[validation_gate_by_id[case_id] for case_id in (
        "feature_cpp_generated_header",
        "feature_resource_order",
        "feature_cython_py3_inputs",
        "feature_cython_py2_inputs",
        "p12_python_contexts",
        "p12_proto",
        "p12_go",
        "p12_java",
        "p12_typescript",
        "p12_cuda",
        "p12_docs",
        "devtools_ya_bin",
    )],
)
group(
    "validate_source_features",
    validation_gate_by_id["feature_resource_order"],
    validation_gate_by_id["feature_cython_py3_inputs"],
    validation_gate_by_id["feature_cpp_generated_header"],
    validation_gate_by_id["feature_cython_py2_inputs"],
)
group("validate", validation_summary, validation_gate)
group("trunk_cases", *trunk_gates)
group("validate_trunk", trunk_summary, trunk_gate)
group("test", *unit_members, validation_summary, validation_gate)
