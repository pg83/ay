"""An ordinary directory that answers ay like an arc mount.

ay takes object ids from extended attributes of the mount, and `ay dev tree
import` asks the client for `ls-tree`. Tests set the attributes themselves and
put a stub client on PATH that lists the tree of the last commit().
"""

import hashlib
import json
import os
import textwrap


FAST = "user.arc.get.hash.fast"
SLOW = "user.arc.get.hash.slow"
FUSE = "user.arc.is.fuse"
UNKNOWN = bytes(20)

CLIENT = textwrap.dedent('''\
    #!/usr/bin/env python3
    import json, os, sys

    db = json.load(open(os.environ["AY_E2E_ARC_DB"]))
    args = sys.argv[1:]
    if args[0] in db.get("raw", {}):
        sys.stdout.write(db["raw"][args[0]])
        sys.exit(db.get("exit", 0))
    if args[0] == "ls-tree":
        flags = [arg for arg in args[1:] if arg.startswith("-")]
        free = [arg for arg in args[1:] if not arg.startswith("-")]
        if free[0] != "HEAD":
            sys.exit("arc: unknown revision " + free[0])
        under = free[1] + "/" if len(free) > 1 else ""
        for mode, kind, ident, path in db["tree"]:
            if path.startswith(under) and ("-r" in flags or "/" not in path[len(under):]):
                sys.stdout.write(f"{mode} {kind} {ident}\\t{path}\\n")
    else:
        sys.exit("arc: unsupported " + " ".join(args))
''')


def blob_id(path):
    return hashlib.sha1(b"blob\0" + path.read_bytes()).digest()


class ArcMount:
    def __init__(self, root, work):
        self.root = root
        self.database = work / "arc.json"
        tools = work / "arc-bin"
        tools.mkdir()
        (tools / "arc").write_text(CLIENT)
        (tools / "arc").chmod(0o755)
        self.environment = {
            "PATH": f"{tools}{os.pathsep}{os.environ['PATH']}",
            "AY_E2E_ARC_DB": str(self.database),
        }
        os.setxattr(root, FUSE, b"y")

    def answer(self, command, text, code=0):
        """Make the client print text for every `arc <command> ...` instead of what was committed."""
        db = json.loads(self.database.read_text())
        db.setdefault("raw", {})[command] = text
        db["exit"] = code
        self.database.write_text(json.dumps(db))

    def commit(self, project):
        """Give every entry of project the id a clean mount reports and publish the tree for `ls-tree`.

        Entries the mount cannot describe keep no id: links, and files or
        directories the test made unreadable.
        """
        tree = []

        def mark(path, ident):
            try:
                os.setxattr(path, FAST, ident)
                os.setxattr(path, SLOW, ident)
            except OSError:
                return False
            return True

        def visit(directory, relative):
            entries = []
            try:
                children = sorted(directory.iterdir(), key=lambda entry: entry.name)
            except OSError:
                return None
            for child in children:
                path = f"{relative}/{child.name}"
                ident = None
                if child.is_symlink():
                    pass
                elif child.is_dir():
                    at = len(tree)
                    ident = visit(child, path)
                    if ident is not None:
                        tree.insert(at, ["040000", "tree", ident.hex(), path])
                elif child.is_file():
                    try:
                        ident = blob_id(child)
                    except OSError:
                        ident = None
                    if ident is not None:
                        tree.append(["100644", "blob", ident.hex(), path])
                if ident is None or not mark(child, ident):
                    entries.append([child.name, ""])
                    continue
                entries.append([child.name, ident.hex()])
            return hashlib.sha1(json.dumps(entries).encode()).digest()

        relative = str(project.relative_to(self.root))
        ident = visit(project, relative)
        if ident is not None and mark(project, ident):
            tree.insert(0, ["040000", "tree", ident.hex(), relative])
        self.database.write_text(json.dumps({"tree": tree}))

    def edit(self, project, target, hashed=True):
        """Tell the mount that target changed: the ids of its ancestors up to project are forgotten.

        The mount hashes a changed file when its id is first asked for and
        remembers the answer; hashed=False leaves the file before that moment.
        """
        if target.is_file():
            ident = blob_id(target)
            os.setxattr(target, FAST, ident if hashed else UNKNOWN)
            os.setxattr(target, SLOW, ident)
            target = target.parent
        while True:
            os.setxattr(target, FAST, UNKNOWN)
            if target == project:
                return
            target = target.parent
