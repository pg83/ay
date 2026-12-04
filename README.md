# ay

[![CI](https://github.com/pg83/ay/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/pg83/ay/actions/workflows/ci.yml)
[![codecov](https://codecov.io/gh/pg83/ay/branch/master/graph/badge.svg)](https://app.codecov.io/gh/pg83/ay/tree/master)
[![Go version](https://img.shields.io/github/go-mod/go-version/pg83/ay)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

A Go reimplementation of the ya/ymake build graph generator, with a local
executor that starts running nodes while the graph is still being built.
The generated graphs are compared byte for byte against reference ymake
graphs on fixed source slices.

## Build and test

```sh
./build                      # build and publish ./ay
./build unit                 # Python unit tests and the binary-driven graph tests
./build vet                  # go vet over the sources and the generated dense maps
./build -Drace unit          # unit against a -race build
./build -Dcoverage coverage  # unit against a -cover build, per-file table and cover.out
./build test                 # unit plus the validation gate; needs the internal Sandbox
./build -k validate_quick    # 12 small canonical graph cases for iteration
./build -j4 -Darcadia=/home/pg/2 ay_e2e
./build -Darcadia=/home/pg/2 ya_e2e
./build -j4 -Darcadia=/home/pg/2 configure
./build -Darcadia=/home/pg/2 configure_ya
./build -j4 -Darcadia=/home/pg/2 tree_e2e
./build -j4 -Dcoverage -Darcadia=/home/pg/2 ay_e2e
./build -j4 -Dcoverage -Darcadia=/home/pg/2 ay_e2e_results
./build -j4 -Dcoverage -Darcadia=/home/pg/2 cli_coverage
```

The make e2e targets run the Python tests in `tst/make/`. Graph tests use
`make -j0`, usually with `-G`; explicitly marked ay-only tests also exercise
execution. The ay suite uses the test binary with chaos fault points;
the production binary compiles those points out. Both require `-Darcadia` pointing to an existing
Arcadia tree. `ay_e2e` runs test modules in parallel, with each test linking
the tree's top-level entries into its own temporary source root. `ya_e2e`
also runs modules in parallel: `ay dev overlay` gives each worker a private
mount namespace and writable OverlayFS layer over Arcadia at its original
path, preserving UID/GID. Tests create `__ay_e2e__` only in that layer; the
source tree stays unchanged. Linux must allow unprivileged user namespaces
and OverlayFS mounts. Each test gets its own `--build-dir`, including
configuration files and ymake caches, because the same source paths have
different contents across workers. Ya's optional whole-command lock is
disabled with `--no-locked`; downloaded tools stay shared and keep their
own locks. Both fixture roots
omit `.arc`, whose symlink refers to the live mount's shared database outside
the source tree. Ya also runs with `--no-prefetch`, so neither VCS status nor
prefetch opens that database from the overlay. Neither target
reuses cached test results, since Arcadia can change independently.

Tests can override `project_name` with a path inside a subtree that has specific
build policies. The ay fixture expands its parent directories privately before
creating the test project.

Autocheck configure checks (`assertConfigureLikeYa` in `tst/make/lib.py`) run
graph generation the way an Autocheck graph-generation node does: the `ya make`
command, environment and seven outputs of
`devtools/autocheck/ggaas/builders/meta_graph2` (`tst/make/autocheck.py`). They
check the node contract (exit code 0 despite configure errors, every output
written, `.uc` streams decodable by `contexts_difference`) and compare what
Autocheck consumes from the saved context: `configure_errors` and the fixture's
`make_files`. The expected output is ya's own, recorded with
`python3 -m tst.make --backend ya --canonize ...` into
`tst/make/canondata/<module>.json`.

The configure-error modules (`tst/make/test_conferr_*.py` and
`tst/make/test_autocheck_configure_errors.py`, one test per ymake and build plugin
configure error site) run apart from the e2e suite: `configure` checks ay against
the recorded output and fails on any red test, `configure_ya` checks ya; `ay_e2e`
and `ya_e2e` do not run them. Their JSON statuses are in `.build/configure/ay/`.

With `-Dcoverage`, `ay_e2e` uses an instrumented binary and merges each test
module's counters into `.build/coverage/make/cover.out` and `report.txt`.
This local report measures coverage of the whole binary by the make tests
alone and has no minimum threshold.
`ay_e2e_results` collects statuses and coverage even when assertions fail;
it is not a passing-test gate. The JSON statuses are in `.build/e2e/ay/`.
`ay_e2e` checks those statuses and fails on any red test.

`cli_coverage` combines the existing CLI tests and the make tests, `configure`
included, writes
`.build/coverage/cli/cover.out` and `report.txt`, and requires at least 90%
statement coverage of the whole binary. It measures coverage independently
of make test failures; use `ay_e2e` for their pass/fail status. Every make
graph test must pass on upstream `ya`; confirmed ay failures stay red without
XFAIL or backend-specific assertions. Mark tests of the local executor or
ay-specific CLI commands with `@ay_only("reason")` from `tst.backends`.
The make runner skips these tests on `ya`, including their fixture setup,
and records the skip reasons in its JSON results.

`tree_e2e` runs both make suites with `AY_E2E_TREE_INDEX=1`: every `make` of
every test is repeated twice through the source-tree index described below,
first recording into it and then from what was recorded, and both runs must
give the exit code, diagnostics and graph of the run that read the sources.

See [dev/BUILD.md](dev/BUILD.md) for the validation cases and the gate.

## Source-tree index

`ay make --tree-index <dir>` (or `AY_TREE_INDEX=<dir>`) keeps what ay extracts
from source files in `<dir>` and takes it from there on later runs instead of
reading the files. In an arc or git checkout, recognised by `.arc` or `.git`
in the source root, the index is on by default and lives in
`<build dir>/tree` (`~/.ya/ay/tree`); `--no-tree-index` turns it off. Content hashes then come
from VCS object ids, so node UIDs differ from a run without the index.

What is stored is a fact about one file or directory: the listing of a
directory, the include directives of a source file, the token stream of a
`ya.make`, the fields ay needs from a `package.json` or a lock file. File
contents are never stored. A fact is found by a hash of its kind and version,
the path, and the VCS object id of the file or directory, so an edited file
simply has no fact yet: ay reads it, computes the fact and records it under
the new id. Files under `build/` and the tool chain description in
`devtools/ya/opensource/` are always read from disk.

With `--cache-tests` ay reads every file a selected test lists in
`DATA(arcadia/...)` to drop the suites whose data cannot be read. With the
index a file that has an object id is not opened: only changed and untracked
files are read.

Object ids come from the source tree itself:

- on an arc mount, from the extended attributes `user.arc.get.hash.fast` and
  `user.arc.get.hash.slow`;
- in a git checkout (Linux and macOS), the id of a tracked file is its blob id
  from `.git/index`, trusted when `lstat` matches what git recorded there; a
  changed or untracked file is hashed the way git hashes a blob. A directory
  listing is stored under the directory's own `stat`, without the ids of its
  entries, so such listings are not portable between machines. Index versions
  2 to 4, split indexes and SHA-256 repositories are read; ay never runs git;
- in an `.indexed` archive (the gate's source slices), ids are synthetic and
  change with the archive;
- an ordinary directory has no ids, and `--tree-index` does nothing there.

A file given as `--source-root` is opened as an `.indexed` archive, a
directory as a source tree; the same binary serves the gate.

`--dist` applies the flag changes from the source tree's
`BuildMethodOptions.postprocess2`. The tree index caches the static AST
projection by source object ID. Historical source slices that omit the
frontend retain their frontend's `CONSISTENT_DEBUG=yes` default.

The index is a directory of immutable `.ayt` files. A run maps them all,
writes one new file with the facts it had to compute, and merges small files
once there are more than eight. Strings inside a file are numbers into the
file's own string table, stored with their hashes, and are interned on first
use.

| Switch | Effect |
|---|---|
| `--no-tree-index` | Read the source files; neither use nor fill an index. |
| `--tree-shared <path>` | Also look facts up in `<path>`, one `.ayt` file or a directory of them; it is never written. |
| `--tree-compact` | After the run leave in `<dir>` only the facts this run used. |
| `AY_TREE_STATS=1` | Print `tree: hits=… misses=… recorded=… reads=… listings=… files=…` to stderr at exit. |
| `AY_TREE_READS=1` | Print `tree: read <path>` and `tree: list <path>` for every file read and directory listed from disk, and `tree: hash <path>` for every file hashed to get its id. |
| `AY_TREE_STRICT=1` | Fail on any read of a file outside the always-read locations. |

`ay dev tree stat <dir>` shows the files of an index, `ay dev tree merge <dir>`
merges them into one, and `ay dev tree import <dir> <commit> [<path>...]`
records the directory listings of an arc revision from `arc ls-tree` without a
build.

`ay dev refac lint` reports any new read of raw source text outside the tree
code and the loaders of `build/` (`raw-read`).

The tests in `tst/make/test_tree_index.py` run ay over a model of an arc
mount (`tst/make/arcmount.py`): an ordinary directory with the ids in
extended attributes and a stub `arc` on `PATH`.
