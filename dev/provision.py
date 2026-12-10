#!/usr/bin/env python3
"""provision.py — build a self-contained acceptance case from a source tree.

Standalone cases:

  --mount <tree>  arc FUSE working copy: STRACE the upstream `ya make -G` run,
                  copy a minimal slice (reads + listed dirs + stat-only + config
                  sources + root markers), and verify ya reproduces the same
                  graph off the slice. The slice does not depend on the FUSE mount.

  --url <zip>     github archive .zip: no slicing — download + store the whole
                  zip, and build the reference graph by running ya on it.

Both then `ya upload` the slice/zip + reference graph (ttl inf) and append a
dev/config.json entry (pass --no-upload to stop after verify).

  1. resolve the tree's commit sha,
  2. run upstream `ya make -G <CMD>` under strace, capturing the reference graph
     AND every path the build read / listed,
  3. copy a minimal slice (read files = real content; listed-dir entries that
     were not read = empty placeholders; symlinks recreated; root markers
     ya/ya.conf/.arcadia.root and configuration trees always copied if present),
  4. re-run `ya make -G <CMD>` against the slice and require the graph to be
     byte-identical to the FUSE run — a hole in the slice fails here,
  5. (later, run by the operator with their creds) zstd + `ya upload` the slice
     and graph, append a config.json entry.

The slice is validated by ya itself (step 4), so it never depends on ay.

Usage:
    dev/provision.py --mount <tree> --workspace <dir> -- ya make <flags> <target>

Phases write intermediate artifacts under <workspace> and are skippable with
--reuse so the strace parse / slice build can be iterated without re-running ya:

    <workspace>/trace            strace -f -y output of the FUSE run
    <workspace>/graph.fuse.json  reference graph from the FUSE run
    <workspace>/slice/           the sliced tree
    <workspace>/graph.slice.json reference graph rebuilt from the slice
    <workspace>/meta.json        {sha, command, target}

Env:
    YA — ya launcher to invoke (default: ya on PATH, the thin wrapper that jumps
         into the tree's repo ya). The SAME launcher is used for both runs.

To refresh an existing merged case, select it with --id and opt in with
--graph-projection full-v1. Use --mount to capture its combined command once,
or supply the URL and SHA-256 of a verified raw archive. The validation stand
continues to index and merge the configured source members.
"""
import argparse
import errno
import hashlib
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import tarfile
import time

if __package__:
    from .validation_lib import FULL_GRAPH_PROJECTION, LEGACY_GRAPH_PROJECTION, graph_projection
else:
    from validation_lib import FULL_GRAPH_PROJECTION, LEGACY_GRAPH_PROJECTION, graph_projection

ROOT_MARKERS = (".arcadia.root", "ya", "ya.conf")
# The distbs PY3_LIBRARY embeds its option definitions in stock ya. ay reads
# BuildMethodOptions from the module's source, which the trace may never see.
EMBEDDED_FRONTEND_DIRS = ("devtools/ya/build/build_opts/distbs",)
EMBEDDED_FRONTEND_FILES = ("__init__.py", "ya.make")

# strace -y annotates fds with their resolved path: `= 5</abs/path>`, and decodes
# dir fds inline: `getdents64(5</abs/dir>, ...)`. These regexes lift those. We
# must cover open/openat/openat2 — ymake opens sources via openat2, so tracing
# only openat misses every source read.
RE_OPEN = re.compile(r"open(?:at2?)?(?:\s+resumed>|\().*?\)\s*=\s*\d+<(?P<path>[^>]*)>")
RE_GETDENTS = re.compile(r"getdents64\(\d+<(?P<path>[^>]*)>")
RE_READLINK = re.compile(r'readlink\("(?P<link>[^"]*)"(?:<[^>]*>)?,\s*"(?P<target>[^"]*)"')
# stat-family existence checks: ymake validates that some files (e.g. LINT-CONFIGS
# .clang-format / flake8.conf) exist without opening them, so they never show up
# as reads — but their absence fails the slice. Capture successful AT_FDCWD stats.
RE_STAT = re.compile(
    r'(?:newfstatat|statx|lstat|stat|faccessat2?|access)\('
    r'(?:AT_FDCWD(?:<[^>]*>)?,\s*)?"(?P<path>[^"]*)".*=\s*0(?:\s|$)')
# strace -f splits a call interrupted by another thread: `PID lstat("p",
# <unfinished ...>` and later `PID <... lstat resumed>...) = 0`. ymake is
# multithreaded, so its existence checks must be joined across the two lines.
RE_STAT_UNFINISHED = re.compile(
    r'^(?P<pid>\d+)\s+(?P<call>newfstatat|statx|lstat|stat|faccessat2?|access)\('
    r'(?:AT_FDCWD(?:<[^>]*>)?,\s*)?"(?P<path>[^"]*)".*<unfinished \.\.\.>')
RE_STAT_RESUMED = re.compile(r'^(?P<pid>\d+)\s+<\.\.\. (?P<call>\w+) resumed>.*=\s*(?P<rc>-?\d+)')


def run(cmd, **kw):
    return subprocess.run(cmd, **kw)


def ya_run(cmd, cwd, graph_path):
    """Run ya with its graph (stdout) going to graph_path, on a pseudo-terminal.
    Without a terminal ya exports YA_NEW_PGROUP=no to its children and test
    nodes copy it into their env; an interactive run (the partition reference)
    has none. ya's terminal output goes to graph_path + ".tty.log"; script
    (BusyBox) does not pass the exit code on, so it goes through a file."""
    rc_path = graph_path + ".rc"
    shell = shlex.join(cmd) + " > " + shlex.quote(graph_path) + "; echo $? > " + shlex.quote(rc_path)

    with open(graph_path + ".tty.log", "wb") as log:
        run(["script", "-qc", shell, "/dev/null"], cwd=cwd, env=ya_env(), stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT)

    with open(rc_path) as f:
        rc = int(f.read())

    os.remove(rc_path)

    return subprocess.CompletedProcess(cmd, rc)


def resolve_sha(mount):
    """Commit sha of the tree: git for a checkout, arc for a live mount."""
    if os.path.isdir(os.path.join(mount, ".git")):
        return run(["git", "-C", mount, "rev-parse", "HEAD"],
                   capture_output=True, text=True, check=True).stdout.strip()

    for args in (["rev-parse", "HEAD"], ["log", "-n1", "--format=%H"]):
        r = run(["arc"] + args, cwd=mount, capture_output=True, text=True)
        if r.returncode == 0 and r.stdout.strip():
            return r.stdout.strip().split()[0]

    raise SystemExit(f"provision: cannot resolve sha of {mount} (not git, arc failed)")


def _inject_after_make(toks, flag):
    i = toks.index("make") + 1
    return toks[:i] + [flag] + toks[i:]


def split_command(argv):
    """Normalize the `ya make ...` tokens: ensure -G and -j0 (graph-only, no
    build); the target is the last token. -xx is added only for the provision
    runs (run_command), never stored in config — without it `ya make` can hand
    back a cached graph, which would make the slice verify pass falsely since
    both runs share ~/.ya."""
    if "make" not in argv:
        raise SystemExit("provision: command must be a `ya make ...` invocation")

    toks = list(argv)

    if "-G" not in toks:
        toks = _inject_after_make(toks, "-G")

    if not any(t == "-j" or t.startswith("-j") for t in toks):
        toks = _inject_after_make(toks, "-j0")

    target = toks[-1]

    if target.startswith("-"):
        raise SystemExit("provision: last command token must be the build target")

    return toks, target


def run_command(cmd_cfg):
    """The provision-run form: cmd_cfg + -xx (force a fresh graph, not cached)."""
    if "-xx" in cmd_cfg:
        return cmd_cfg

    return _inject_after_make(cmd_cfg, "-xx")


def resolve_strace(mount, override):
    """A strace new enough to know openat2. The strace on PATH (under the
    /ix env) is too old and rejects `-e trace=openat2`; ya ships a recent one,
    `ya tool strace`, whose path leaks in its no-arg usage error."""
    if override:
        return override

    r = run(["ya", "tool", "strace"], cwd=mount, capture_output=True, text=True)
    m = re.search(r"(\S+/strace):", r.stdout + r.stderr)

    if m and os.path.exists(m.group(1)):
        return m.group(1)

    return "strace"


def repo_ya(root, tokens):
    """Run the repo's own ./ya launcher (pinned to this sha's ymake), not the
    system ya — a version skew breaks config. Replaces argv[0] and ensures the
    launcher is executable (zip extraction drops the +x bit)."""
    ya = os.path.join(root, "ya")
    if not os.path.isfile(ya):
        return list(tokens)
    os.chmod(ya, 0o755)
    return [ya] + list(tokens[1:])


# Toolchain env vars (CC/CXX/*FLAGS) leak into the generated graph's compile
# commands; the reference must be built in a clean env, so strip them.
TOOLCHAIN_ENV_VARS = (
    "CC", "CXX", "CPP", "LD", "AR", "NM", "RANLIB", "STRIP", "OBJCOPY",
    "CFLAGS", "CXXFLAGS", "CPPFLAGS", "LDFLAGS", "LDLIBS",
    "CGO_CFLAGS", "CGO_CXXFLAGS", "CGO_CPPFLAGS", "CGO_LDFLAGS",
    "NIX_CFLAGS_COMPILE", "NIX_CFLAGS_LINK", "NIX_LDFLAGS",
)


# ya puts its OAuth token into test node commands (devtools/ya/test/util/
# shared.py get_oauth_token_options); without one it exchanges the user's ssh
# key for the user's token. References carry this placeholder instead.
CANONIZATION_TOKEN = "AY_CANONIZATION_NO_TOKEN"

# devtools/ya/app/modules/caller_info AGENTS, JUMP_RAMPS and IDES env markers.
CALLER_ENV_VARS = (
    "OPENCODE", "CLAUDECODE", "CODEX_THREAD_ID", "CURSOR_TRACE_ID", "CODEIUM_EDITOR_APP_ROOT",
    "AIDER_API_KEY", "AMP_CURRENT_THREAD_ID", "ANTIGRAVITY_AGENT", "AUGMENT_AGENT", "GEMINI_CLI",
    "QWEN_CODE", "REPL_ID", "YA_CODE", "CODENV", "VSCODE_INJECTION", "VSCODE_IPC_HOOK_CLI",
)


def ya_env():
    """Env for every ya/ay invocation here. YA_TC=no keeps ya from spawning the
    persistent tools-cache daemon — under `strace -f` that daemon never exits,
    so strace would hang forever after ymake itself finished. YA_NO_RESPAWN
    stops the launcher re-exec'ing itself. -xx (added to run_command) bypasses
    the graph cache, so reads stay complete without a cold cache dir. The
    caller's toolchain vars are stripped so they don't leak into compile cmds.
    So are the variables by which ya recognizes a coding agent as its caller
    (devtools/ya/app/modules/caller_info): with one detected ya switches to
    --output-style jsonl, which ends up in the test nodes of the graph."""
    env = {k: v for k, v in os.environ.items() if k not in TOOLCHAIN_ENV_VARS and k not in CALLER_ENV_VARS}
    env.update(YA_TC="no", YA_NO_RESPAWN="yes", YA_TOKEN=CANONIZATION_TOKEN)
    env.update(CASE_ENV)

    return env


# The environment a case's reference is cut with (--env-from): the autocheck
# cases set AUTOCHECK=1, YA_STRIP_IDLE_BUILD_RESULTS=0 and friends, and the
# gate replays the same env for ay.
CASE_ENV = {}


def strace_run(mount, ya_cmd, trace_path, graph_path, strace_bin):
    """Run `ya make -G ...` from the mount under strace; graph -> graph_path."""
    strace = [
        strace_bin, "-f", "-y", "-qq", "-s", "4096",
        # %file = every path-taking syscall (open/openat/openat2/stat/...), so we
        # never guess which open variant ymake uses; getdents64 is fd-based.
        "-e", "trace=%file,getdents64",
        "-o", trace_path,
    ]

    r = ya_run(strace + repo_ya(mount, ya_cmd), mount, graph_path)

    if r.returncode != 0:
        raise SystemExit(f"provision: FUSE ya run failed (rc={r.returncode}); see {trace_path}")


def parse_trace(trace_path, mount):
    """Return (reads, listed_dirs, exists, symlinks{link:target}) mount-relative."""
    reads, listed, exists, links = set(), set(), set(), {}
    unfinished = {}
    prefix = mount.rstrip("/") + "/"

    def rel(p):
        return p[len(prefix):] if p.startswith(prefix) else None

    with open(trace_path, encoding="utf-8", errors="replace") as f:
        for line in f:
            m = RE_OPEN.search(line)
            if m and (r := rel(m["path"])):
                reads.add(r)
                continue

            m = RE_GETDENTS.search(line)
            if m and (r := rel(m["path"])) is not None:
                listed.add(r)
                continue

            m = RE_READLINK.search(line)
            if m and (r := rel(m["link"])) is not None:
                links[r] = m["target"]
                continue

            m = RE_STAT.search(line)
            if m and (r := rel(m["path"])):
                exists.add(r)
                continue

            m = RE_STAT_UNFINISHED.search(line)
            if m:
                unfinished[(m["pid"], m["call"])] = m["path"]
                continue

            m = RE_STAT_RESUMED.search(line)
            if m and (path := unfinished.pop((m["pid"], m["call"]), None)) is not None:
                if m["rc"] == "0" and (r := rel(path)):
                    exists.add(r)

    return reads, listed, exists, links


def copy_real(mount, slice_dir, rel):
    src = os.path.join(mount, rel)
    if not os.path.isfile(src) or os.path.islink(src):
        return
    dst = os.path.join(slice_dir, rel)
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    # arc answers a read of a file it will not give out (encrypted, banned) with EIO, every time.
    # ymake retries such a read, then reports -WBadFile and goes on with no content
    # (devtools/ymake/symbols/file_store.cpp, TFileConf::ReadContent). Retry the same way, then
    # keep the file in the slice as one nobody may read, so that a read of it fails there too.
    for attempt in range(4):
        try:
            shutil.copyfile(src, dst)
            return
        except OSError as error:
            if error.errno != errno.EIO:
                raise
            if attempt < 3:
                time.sleep(1)
    print(f"[provision]   unreadable (EIO): {rel}", flush=True)
    with open(dst, "wb"):
        pass
    os.chmod(dst, 0)


def _progress(label, i, total, every=2000):
    if i == total or i % every == 0:
        print(f"[provision]   {label} {i}/{total}", flush=True)


def mirror_entry(mount, slice_dir, rel):
    """Reproduce rel's presence (not content) in the slice, type-matched."""
    sp = os.path.join(mount, rel)
    dst = os.path.join(slice_dir, rel)
    if os.path.lexists(dst) or os.path.islink(sp):
        return
    if os.path.isdir(sp):
        os.makedirs(dst, exist_ok=True)
    elif os.path.isfile(sp):
        os.makedirs(os.path.dirname(dst) or slice_dir, exist_ok=True)
        open(dst, "wb").close()


def build_slice(mount, slice_dir, reads, listed, exists, links):
    if os.path.exists(slice_dir):
        print(f"[provision]   clearing old slice {slice_dir}", flush=True)
        shutil.rmtree(slice_dir)
    os.makedirs(slice_dir, exist_ok=True)
    mount_alias = os.path.abspath(mount)
    mount = os.path.realpath(mount)
    slice_dir = os.path.realpath(slice_dir)
    symlinks = {}
    frontend_links = set()

    def relative_target(rel, target):
        if not target or rel == ".arc" or rel.startswith(".arc/"):
            return None
        if not os.path.isabs(target):
            return target
        for root in (mount, mount_alias):
            if target == root or target.startswith(root.rstrip(os.sep) + os.sep):
                parent = os.path.join(mount, os.path.dirname(rel))
                to_root = os.path.relpath(mount, parent)
                suffix = target[len(root):].lstrip(os.sep)
                return os.path.join(to_root, suffix) if suffix else to_root
        return None

    def remember_link(rel, target):
        target = relative_target(rel, target)
        if target is None:
            return
        parent = os.path.join(mount, os.path.dirname(rel))
        source_target = os.path.join(parent, target)
        if (os.path.commonpath((mount, os.path.abspath(source_target))) == mount
                and os.path.commonpath((mount, os.path.realpath(source_target))) == mount):
            symlinks.setdefault(rel, target)

    def frontend_path(path, *, directory=False):
        """Collect the links needed to reach a selected frontend path."""
        needed_links = {}
        needed_dirs = set()

        def resolve(path, parent="", chain=()):
            for name in path.split(os.sep):
                if not os.path.isdir(os.path.join(mount, parent)):
                    return None
                if name in ("", "."):
                    continue
                if name == "..":
                    if not parent:
                        return None
                    needed_dirs.add(parent)
                    parent = os.path.dirname(parent)
                    continue
                rel = os.path.join(parent, name)
                src = os.path.join(mount, rel)
                if not os.path.islink(src):
                    parent = rel
                    continue
                frontend_links.add(rel)
                if rel in chain:
                    return None
                target = relative_target(rel, os.readlink(src))
                physical = resolve(target, parent, (*chain, rel)) if target is not None else None
                if physical is None:
                    return None
                needed_links[rel] = target
                parent = physical
            return parent if os.path.exists(os.path.join(mount, parent)) else None

        physical = resolve(path)
        if physical is None or (directory and not os.path.isdir(os.path.join(mount, physical))):
            return None
        symlinks.update(needed_links)
        for needed_dir in needed_dirs:
            os.makedirs(os.path.join(slice_dir, needed_dir), exist_ok=True)
        return physical

    def defer_frontend_links(src, names):
        ignored = []
        for name in names:
            path = os.path.join(src, name)
            if os.path.islink(path):
                rel = os.path.relpath(path, mount)
                if rel not in frontend_links:
                    remember_link(rel, os.readlink(path))
                ignored.append(name)
        return ignored

    for rel in ROOT_MARKERS:
        if os.path.exists(os.path.join(mount, rel)):
            copy_real(mount, slice_dir, rel)
    print(f"[provision]   root markers copied", flush=True)

    # ymake's configuration tree is copied with its original symlink entries.
    build = os.path.realpath(os.path.join(mount, "build"))
    build_in_checkout = os.path.commonpath((mount, build)) == mount
    copied_build = build_in_checkout and build != mount and os.path.isdir(build)
    if copied_build:
        shutil.copytree(build, os.path.join(slice_dir, "build"), symlinks=True, dirs_exist_ok=True)
        print("[provision]   copied build/ wholesale", flush=True)

    for d in EMBEDDED_FRONTEND_DIRS:
        rel = frontend_path(d, directory=True)
        if rel is None:
            continue
        files = [frontend_path(os.path.join(rel, name)) for name in EMBEDDED_FRONTEND_FILES]
        source = os.path.join(mount, rel)
        parent = os.path.realpath(os.path.join(mount, os.path.dirname(d)))
        # If the module points back to an ancestor, select its files without the whole tree.
        ancestor = not rel or d.startswith(rel + "/") or os.path.commonpath((parent, source)) == source
        in_build = copied_build and (rel == "build" or rel.startswith("build/"))
        if not ancestor and not in_build:
            shutil.copytree(source, os.path.join(slice_dir, rel),
                            symlinks=True, ignore=defer_frontend_links, dirs_exist_ok=True)
            print(f"[provision]   copied {d}/ wholesale", flush=True)
        for path in files:
            if path is not None and not os.path.lexists(os.path.join(slice_dir, path)):
                copy_real(mount, slice_dir, path)

    frontend_prefixes = tuple(link + "/" for link in frontend_links)

    def trace_path(rel, *, directory=False):
        normalized = os.path.normpath(rel)
        if os.path.isabs(normalized) or normalized == ".." or normalized.startswith("../"):
            return None
        parent, name = (rel, "") if directory else os.path.split(rel)
        if parent in frontend_links or parent.startswith(frontend_prefixes):
            parent = frontend_path(parent, directory=True)
            if parent is None:
                return None
            return os.path.join(parent, name) if name else parent
        if parent == "build" or parent.startswith("build/"):
            if not build_in_checkout:
                return None
            # Keep traced writes through a copied build link at its physical target.
            dst = os.path.join(slice_dir, parent)
            if os.path.realpath(dst) != os.path.normpath(dst):
                physical = os.path.realpath(os.path.join(mount, parent))
                if os.path.commonpath((mount, physical)) != mount:
                    return None
                return os.path.relpath(os.path.join(physical, name), mount)
        return rel

    for i, rel in enumerate(sorted(reads), 1):
        rel = trace_path(rel)
        if rel is not None and not os.path.lexists(os.path.join(slice_dir, rel)):
            copy_real(mount, slice_dir, rel)
        _progress("copy reads", i, len(reads))

    # listed dirs: reproduce the name set so ymake's dir scans see the same
    # entries; entries not already real-copied become empty placeholders.
    placeholders = 0
    for i, d in enumerate(sorted(listed), 1):
        d = trace_path(d, directory=True)
        if d is None:
            continue
        src_dir = os.path.join(mount, d)
        if not os.path.isdir(src_dir):
            continue
        dst_dir = os.path.join(slice_dir, d)
        os.makedirs(dst_dir, exist_ok=True)
        for name in os.listdir(src_dir):
            dst = os.path.join(dst_dir, name)
            if os.path.exists(dst) or os.path.islink(dst):
                continue
            sp = os.path.join(src_dir, name)
            if os.path.islink(sp):
                continue
            if os.path.isdir(sp):
                os.makedirs(dst, exist_ok=True)
            else:
                open(dst, "wb").close()
                placeholders += 1
        _progress("expand listed dirs", i, len(listed), every=1000)
    print(f"[provision]   placeholders={placeholders}", flush=True)

    for rel in exists:
        rel = trace_path(rel)
        if rel is not None:
            mirror_entry(mount, slice_dir, rel)
    print(f"[provision]   stat-only entries={len(exists)}", flush=True)

    for link, target in links.items():
        rel = trace_path(link)
        if rel and rel not in frontend_links and not os.path.lexists(os.path.join(slice_dir, rel)):
            remember_link(rel, target)

    # Finish all directory and file writes before installing any archive links.
    for link in symlinks:
        os.makedirs(os.path.dirname(os.path.join(slice_dir, link)), exist_ok=True)

    made = 0
    for link, target in sorted(symlinks.items()):
        dst = os.path.join(slice_dir, link)
        if link in frontend_links and os.path.islink(dst) and os.readlink(dst) != target:
            os.unlink(dst)
        if not os.path.lexists(dst):
            os.symlink(target, dst)
            made += 1
    print(f"[provision]   symlinks={made}", flush=True)


def graph_core(path):
    """The semantic part of a ya -G dump: nodes + results, minus the volatile
    `conf` header (gsid is a random per-run id, host/arc-version differ on the
    arc-less slice) which must NOT count as a slice hole. Streamed node by node
    (a --sandboxing graph can take several GB): uid -> (sha256 of the node,
    its first output), and the result uid set. ya prints nodes in no stable
    order under --dist with tests, so order does not count."""
    nodes, result = {}, set()
    section = None
    block = []

    with open(path, encoding="utf-8") as f:
        for line in f:
            if section is None:
                if line.startswith('    "graph": ['):
                    section = "graph"
                elif line.startswith('    "result": ['):
                    section = "result"
            elif line.startswith("    ]"):
                section = None
            elif section == "result":
                result.add(json.loads(line.strip().rstrip(",")))
            else:
                block.append(line)

                if line.startswith("        }"):
                    node = json.loads("".join(block).strip().rstrip(","))
                    digest = hashlib.sha256(json.dumps(node, sort_keys=True).encode()).hexdigest()
                    nodes[node["uid"]] = (digest, fuse_node_label(node))
                    block = []

    return nodes, result


def verify_slice(slice_dir, ya_cmd, graph_slice, graph_fuse):
    r = ya_run(repo_ya(slice_dir, ya_cmd), slice_dir, graph_slice)

    if r.returncode != 0:
        raise SystemExit(f"provision: slice ya run failed (rc={r.returncode}) — slice incomplete")

    fuse_g, fuse_r = graph_core(graph_fuse)
    slice_g, slice_r = graph_core(graph_slice)

    if fuse_g == slice_g and fuse_r == slice_r:
        return

    only_fuse = sorted(set(fuse_g) - set(slice_g))
    only_slice = sorted(set(slice_g) - set(fuse_g))
    changed = sorted(u for u in fuse_g if u in slice_g and fuse_g[u] != slice_g[u])
    msg = [f"provision: slice graph != FUSE graph (nodes fuse={len(fuse_g)} slice={len(slice_g)}, results equal: {fuse_r == slice_r})"]

    if only_fuse:
        msg.append(f"  nodes only in FUSE ({len(only_fuse)}): e.g. {fuse_g[only_fuse[0]][1]}")
    if only_slice:
        msg.append(f"  nodes only in SLICE ({len(only_slice)}): e.g. {slice_g[only_slice[0]][1]}")
    if changed:
        msg.append(f"  nodes with other content ({len(changed)}): e.g. {fuse_g[changed[0]][1]}")

    raise SystemExit("\n".join(msg))


def fuse_node_label(node):
    outs = node.get("outputs") or []
    return outs[0] if outs else node.get("uid", "?")


def find_url(obj):
    found = []

    def walk(o):
        if isinstance(o, dict):
            for v in o.values():
                walk(v)
        elif isinstance(o, list):
            for v in o:
                walk(v)
        elif isinstance(o, str) and o.startswith("http"):
            found.append(o)

    walk(obj)

    for pref in ("proxy", "mds", "storage"):
        for u in found:
            if pref in u:
                return u

    return found[0] if found else None


def ya_upload(path, tar, owner, descr):
    """Upload one artifact; return its http link. Sandbox caps resources owned
    by a user at 30 days (ttl inf needs a group owner). tar=True tars+zstd a
    directory; tar=False uploads a single file as-is (e.g. a zip)."""
    cmd = ["ya", "upload", path, "--ttl", "30",
           "--owner", owner, "-d", descr, "--json-output"]
    if tar:
        cmd[3:3] = ["--tar", "--zstd"]

    print(f"[provision]   ya upload {os.path.basename(path)} ...", flush=True)
    # The upload needs the user's own authorization, not the placeholder token.
    env = {k: v for k, v in ya_env().items() if k != "YA_TOKEN"}
    r = run(cmd, env=env, capture_output=True, text=True)

    if r.returncode != 0:
        raise SystemExit(f"provision: ya upload {path} failed:\n{(r.stderr or r.stdout)[-2000:]}")

    out = r.stdout.strip()

    try:
        url = find_url(json.loads(out)) if out else None
    except json.JSONDecodeError:
        url = None

    if not url:
        m = re.search(r"https?://\S+", out + "\n" + r.stderr)
        url = m.group(0).rstrip(".,)") if m else None

    if not url:
        raise SystemExit(f"provision: cannot parse upload URL:\n{(out + r.stderr)[-2000:]}")

    return url


# A user OAuth token as ya writes it into test commands (--token y1__...).
# The prefix alone also turns up inside random node uids ("...uOy1__XXXXXXXX"),
# so a token must start at a token boundary and be token-long.
OAUTH_TOKEN_RE = re.compile(rb"(?<![A-Za-z0-9_-])y1__[A-Za-z0-9_-]{20,}")


def file_has_token(path):
    tail = b""

    with open(path, "rb") as f:
        for chunk in iter(lambda: f.read(1 << 24), b""):
            if OAUTH_TOKEN_RE.search(tail + chunk):
                return True

            tail = chunk[-256:]

    return False


def sha256_file(path):
    digest = hashlib.sha256()
    with open(path, "rb") as stream:
        while chunk := stream.read(1024 * 1024):
            digest.update(chunk)
    return digest.hexdigest()


def pack_validation_archive(source, destination):
    """Create tar.zst upload bytes using level 3 and two compression workers."""
    parent = os.path.dirname(source.rstrip(os.sep))
    unreadable = []

    # A file nobody may read (copy_real) goes in with its mode and without content.
    def defer_unreadable(info):
        if info.isreg() and not os.access(os.path.join(parent, info.name), os.R_OK):
            if info.size:
                raise RuntimeError(f"{info.name}: cannot read {info.size} bytes to archive")
            unreadable.append(info)
            return None
        return info

    with open(destination, "wb") as output:
        with subprocess.Popen(
            ["zstd", "-q", "-3", "-T2", "-c"],
            stdin=subprocess.PIPE, stdout=output,
        ) as compressor:
            with compressor.stdin, tarfile.open(fileobj=compressor.stdin, mode="w|") as archive:
                archive.add(source, arcname=os.path.basename(source.rstrip(os.sep)), filter=defer_unreadable)
                for info in unreadable:
                    archive.addfile(info)
            if compressor.wait() != 0:
                raise subprocess.CalledProcessError(compressor.returncode, compressor.args)
    return destination


def upload_reference(graph_path, workspace, owner, entry):
    archive = pack_validation_archive(graph_path, os.path.join(workspace, "graph.tar.zst"))
    checksum = sha256_file(archive)
    url = ya_upload(archive, False, owner, f"ay acceptance ref graph {entry['id']} @ {entry['sha']}")
    return {"graph_url": url, "graph_sha256": checksum}


def parse_xfail(value):
    normalized = str(value).lower()
    if normalized == "false":
        return False
    if normalized == "true":
        return True
    if normalized == "auto":
        return "auto"
    raise SystemExit("provision: --xfail must be false, true or auto")


def load_config(config_path):
    if not os.path.exists(config_path):
        return []
    with open(config_path) as f:
        return json.load(f)


def case_key(e):
    return (e.get("remote"), e.get("sha"), tuple(e.get("command", [])))


def append_config(config_path, entry):
    data = [e for e in load_config(config_path) if case_key(e) != case_key(entry)]

    ids = {e["id"] for e in data}
    base, i = entry["id"], 2
    while entry["id"] in ids:
        entry["id"] = f"{base}_{i}"
        i += 1

    write_config(config_path, [*data, entry])


def write_config(config_path, data):
    with open(config_path, "w") as f:
        json.dump(data, f, indent=2)
        f.write("\n")


def find_arcadia_root(d):
    if os.path.exists(os.path.join(d, ".arcadia.root")):
        return d
    for root, _dirs, files in os.walk(d):
        if ".arcadia.root" in files:
            return root
    raise SystemExit(f"provision: no .arcadia.root under {d}")


def sha_from_url(url, fallback_dir):
    m = re.search(r"/archive/(?:refs/[^/]+/)?(?P<sha>[0-9a-fA-F]{7,40})\.zip", url)
    if m:
        return m.group("sha")
    return os.path.basename(fallback_dir).rsplit("-", 1)[-1]


def download(url, dst):
    print(f"[provision]   download {url}", flush=True)
    r = run(["curl", "-fSL", "-o", dst, url])
    if r.returncode != 0:
        raise SystemExit(f"provision: download failed (rc={r.returncode}): {url}")


def extract_zip(zip_path, dst_dir):
    import zipfile
    if os.path.exists(dst_dir):
        shutil.rmtree(dst_dir)
    os.makedirs(dst_dir, exist_ok=True)
    with zipfile.ZipFile(zip_path) as z:
        z.extractall(dst_dir)
    return find_arcadia_root(dst_dir)


def detect_vcs(mount):
    return "git" if os.path.isdir(os.path.join(mount, ".git")) else "arc"


def resolve_remote(mount, vcs, override):
    if override:
        return override
    if vcs == "git":
        r = run(["git", "-C", mount, "remote", "get-url", "origin"], capture_output=True, text=True)
        if r.returncode == 0:
            return r.stdout.strip()
    return "arcadia"


def collect_reference(root, ya_args, graph_path):
    print(f"[provision] run cmd: {shlex.join(ya_args)}  (root {root})", flush=True)
    rc = ya_run(repo_ya(root, ya_args), root, graph_path).returncode
    if rc != 0:
        raise SystemExit(f"provision: ya graph build failed (rc={rc})")


def provision_merged(args, cmd, existing):
    entry = dict(existing, graph_projection=FULL_GRAPH_PROJECTION)
    command = cmd or entry["command"]
    targets = entry["target"]
    targets = targets if isinstance(targets, list) else [targets]
    if len(command) < 3 or command[1] != "make" or not targets or command[-len(targets):] != targets:
        raise SystemExit("provision: merged command must be a ya make invocation ending with the configured targets in order")
    entry["command"], _ = split_command(command)
    if args.remote is not None:
        entry["remote"] = args.remote
    if args.xfail is not None:
        entry["xfail"] = parse_xfail(args.xfail)
    if args.env_from:
        entry["env"] = dict(sorted(CASE_ENV.items()))
    else:
        CASE_ENV.update(entry.get("env", {}))

    provided_graph = args.graph_url is not None or args.graph_sha256 is not None
    if args.url or bool(args.mount) == provided_graph:
        raise SystemExit("provision: for a merged case pass --mount or --graph-url and --graph-sha256")
    if provided_graph:
        entry.update(graph_url=args.graph_url, graph_sha256=args.graph_sha256)
        try:
            graph_projection(entry)
        except ValueError as error:
            raise SystemExit(f"provision: {error}") from None

    workspace = os.path.abspath(args.workspace)
    os.makedirs(workspace, exist_ok=True)
    if provided_graph:
        print(f"[provision] using pinned raw graph {args.graph_url}", flush=True)
    else:
        mount = os.path.abspath(args.mount)
        sha = resolve_sha(mount)
        if sha != entry["sha"]:
            raise SystemExit(f"provision: checkout revision {sha} differs from {entry['id']} revision {entry['sha']}")
        graph_path = os.path.join(workspace, "graph.fuse.json")
        collect_reference(mount, run_command(entry["command"]), graph_path)
        if file_has_token(graph_path):
            raise SystemExit(f"provision: {graph_path} carries an OAuth token (y1__...)")
        entry.pop("graph_url", None)
        entry.pop("graph_sha256", None)
        if not args.no_upload:
            owner = os.environ.get("USER") or "ay"
            entry.update(upload_reference(graph_path, workspace, owner, entry))
        print(f"[provision] collected combined graph at {graph_path}", flush=True)

    with open(os.path.join(workspace, "meta.json"), "w") as f:
        json.dump(entry, f, indent=2)
    if not args.no_upload:
        config = load_config(args.config)
        if existing not in config:
            raise SystemExit(f"provision: merged case {entry['id']} changed since provisioning started")
        write_config(args.config, [entry if case == existing else case for case in config])
        print(f"[provision] OK — config updated: {args.config}", flush=True)
    return 0


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--mount", default=None, help="arc/git working tree for upstream graph collection")
    ap.add_argument("--url", default=None, help="github archive .zip (no-slice mode: store the whole zip)")
    ap.add_argument("--workspace", required=True)
    ap.add_argument("--id", default=None)
    ap.add_argument("--strace", default=os.environ.get("STRACE"),
                    help="strace binary (default: ya tool strace)")
    ap.add_argument("--reuse", action="store_true",
                    help="skip standalone phases whose artifacts already exist")
    ap.add_argument("--no-upload", action="store_true",
                    help="stop after verify; do not ya upload or write config")
    ap.add_argument("--config", default=os.path.join(os.path.dirname(os.path.abspath(__file__)), "config.json"))
    ap.add_argument("--remote", default=None, help="provenance remote (default: git origin / arcadia)")
    ap.add_argument("--xfail", help="gating mode (false|true|auto; default: auto for new cases)")
    ap.add_argument("--graph-projection", choices=(LEGACY_GRAPH_PROJECTION, FULL_GRAPH_PROJECTION),
                    help="record the graph projection used by validation")
    ap.add_argument("--graph-url", help="verified raw graph archive for an existing full-v1 merged case")
    ap.add_argument("--graph-sha256", help="SHA-256 of the archive at --graph-url")
    ap.add_argument("--env-from", default=None,
                    help="cut with the env of this existing case and record it in the new one")
    ap.usage = ("provision.py (--mount TREE | --url ZIP) --workspace W [opts] -- ya make <flags> <target>\n"
                "       provision.py --id MERGED_CASE --graph-projection full-v1 --workspace W\n"
                "                    (--mount TREE | --graph-url URL --graph-sha256 SHA256)\n"
                "                    [opts] [-- ya make <flags> <targets>]")

    # Split on the first `--` ourselves; argparse REMAINDER mishandles `--`
    # once other optionals are present.
    argv = sys.argv[1:]
    if "--" in argv:
        i = argv.index("--")
        pre, cmd = argv[:i], argv[i + 1:]
    else:
        pre, cmd = argv, []

    args = ap.parse_args(pre)

    refresh_merged = args.id and args.graph_projection == FULL_GRAPH_PROJECTION
    config = load_config(args.config) if args.env_from or refresh_merged else []
    merged = next((e for e in config if e["id"] == args.id and "merge" in e), None)

    if args.env_from:
        source = next((e for e in config if e["id"] == args.env_from), None)

        if source is None or not source.get("env"):
            raise SystemExit(f"provision: --env-from {args.env_from}: no such case with an env")

        CASE_ENV.update(source["env"])

    if refresh_merged and merged is not None:
        return provision_merged(args, cmd, merged)
    if args.graph_url is not None or args.graph_sha256 is not None:
        raise SystemExit("provision: raw graph reuse requires an existing merged --id and --graph-projection full-v1")
    if not cmd:
        raise SystemExit("provision: missing `-- ya make <flags> <target>`")
    if bool(args.mount) == bool(args.url):
        raise SystemExit("provision: pass exactly one of --mount or --url")

    ws = os.path.abspath(args.workspace)
    os.makedirs(ws, exist_ok=True)

    ya_cmd, target = split_command(cmd)
    ya_args = run_command(ya_cmd)
    case_id = args.id or target.replace("/", "_")
    graph_fuse = os.path.join(ws, "graph.fuse.json")
    owner = os.environ.get("USER") or "ay"

    if args.url:
        # git: no slicing — store the whole archive, build the ref graph off it.
        vcs, remote = "git", (args.remote or args.url)
        zip_path = os.path.join(ws, "repo.zip")
        repo_dir = os.path.join(ws, "repo")

        # same url already uploaded? reuse its repo blob link, rebuild only the graph.
        reuse_entry = next((e for e in load_config(args.config)
                            if e.get("vcs") == "git" and e.get("remote") == remote and e.get("slice_url")), None)
        reuse_slice = reuse_entry.get("slice_url") if reuse_entry else None

        root = find_arcadia_root(repo_dir) if (args.reuse and os.path.isdir(repo_dir)) else None
        if root is None:
            download(args.url, zip_path)
            root = extract_zip(zip_path, repo_dir)
        sha = sha_from_url(args.url, root)

        print(f"[provision] id={case_id} sha={sha} target={target} (git, no slice)", flush=True)
        if reuse_slice:
            print(f"[provision] reusing repo blob {reuse_slice}", flush=True)
        print("[provision] build ref graph", flush=True)
        collect_reference(root, ya_args, graph_fuse)

        slice_artifact, slice_tar, slice_url = zip_path, False, reuse_slice
    else:
        mount = os.path.abspath(args.mount)
        vcs, remote = detect_vcs(mount), resolve_remote(mount, detect_vcs(mount), args.remote)
        sha = resolve_sha(mount)
        trace = os.path.join(ws, "trace")
        slice_dir = os.path.join(ws, "slice")
        graph_slice = os.path.join(ws, "graph.slice.json")

        print(f"[provision] id={case_id} sha={sha} target={target}", flush=True)
        print(f"[provision] config cmd: {' '.join(ya_cmd)}", flush=True)
        print(f"[provision] run cmd:    {' '.join(ya_args)}", flush=True)

        if not (args.reuse and os.path.exists(trace) and os.path.exists(graph_fuse)):
            strace_bin = resolve_strace(mount, args.strace)
            print(f"[provision] phase 1: strace FUSE run ({strace_bin})", flush=True)
            strace_run(mount, ya_args, trace, graph_fuse, strace_bin)

        print("[provision] phase 2: parse trace", flush=True)
        reads, listed, exists, links = parse_trace(trace, mount)
        print(f"[provision]   reads={len(reads)} listed_dirs={len(listed)} stat_only={len(exists)} symlinks={len(links)}", flush=True)

        print("[provision] phase 3: build slice", flush=True)
        build_slice(mount, slice_dir, reads, listed, exists, links)
        nfiles = sum(len(fs) for _, _, fs in os.walk(slice_dir))
        print(f"[provision]   slice files={nfiles}", flush=True)

        print("[provision] phase 4: verify (ya on slice == FUSE)", flush=True)
        verify_slice(slice_dir, ya_args, graph_slice, graph_fuse)
        print("[provision]   slice graph byte-identical to FUSE graph ✓", flush=True)

        slice_artifact, slice_tar, slice_url = slice_dir, True, None

    entry = {
        "id": case_id,
        "vcs": vcs,
        "remote": remote,
        "sha": sha,
        "command": ya_cmd,
        "target": target,
        "xfail": parse_xfail(args.xfail if args.xfail is not None else "auto"),
    }

    if CASE_ENV:
        entry["env"] = dict(sorted(CASE_ENV.items()))
    if args.graph_projection is not None:
        entry["graph_projection"] = args.graph_projection

    with open(os.path.join(ws, "meta.json"), "w") as f:
        json.dump(entry, f, indent=2)

    if args.no_upload:
        print(f"[provision] OK — artifact at {slice_artifact} (--no-upload: skipped upload + config)", flush=True)
        return 0

    if file_has_token(graph_fuse):
        raise SystemExit(f"provision: {graph_fuse} carries an OAuth token (y1__...): not uploading")

    print("[provision] phase 6: upload + config", flush=True)
    if slice_url:
        entry["slice_url"] = slice_url
        if reuse_entry and reuse_entry.get("slice_sha256"):
            entry["slice_sha256"] = reuse_entry["slice_sha256"]
    else:
        slice_upload = (
            pack_validation_archive(slice_artifact, os.path.join(ws, "slice.tar.zst"))
            if slice_tar else slice_artifact
        )
        entry["slice_url"] = ya_upload(slice_upload, False, owner, f"ay acceptance slice {case_id} @ {sha}")
        entry["slice_sha256"] = sha256_file(slice_upload)

    entry.update(upload_reference(graph_fuse, ws, owner, entry))
    append_config(args.config, entry)

    print(f"[provision]   slice_url: {entry['slice_url']}", flush=True)
    print(f"[provision]   graph_url: {entry['graph_url']}", flush=True)
    print(f"[provision] OK — config updated: {args.config}", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
