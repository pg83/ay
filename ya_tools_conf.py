"""Project the static file declarations in the configured resource plugin."""

import ast
import json
import posixpath
import sys


REL = "<configuration>"
ABS = "/" + REL
UNIT = object()


def unsupported(node, what):
    raise ValueError(f"unsupported _YA_TOOLS_CONF {what} at line {node.lineno}")


def name_of(node):
    match node:
        case ast.Name(id=name):
            return name
        case ast.Attribute(value=owner, attr=attr):
            return f"{name_of(owner)}.{attr}"
    return ""


def calls(node, name):
    return [child for child in ast.walk(node) if isinstance(child, ast.Call) and name_of(child.func) == name]


def value(node, scope):
    match node:
        case ast.Name(id=name):
            return scope.get(name)
        case ast.Constant(value=str() as text):
            return text
        case ast.List(elts=items) | ast.Tuple(elts=items):
            return tuple(value(item, scope) for item in items)
        case ast.BinOp(left=left, op=ast.Add(), right=right):
            lhs, rhs = value(left, scope), value(right, scope)
            if isinstance(lhs, (str, tuple)) and type(lhs) is type(rhs):
                return lhs + rhs
        case ast.Call(func=ast.Name(id="list" | "tuple"), args=[items], keywords=[]):
            sequence = value(items, scope)
            if isinstance(sequence, tuple):
                return sequence
        case ast.Call(func=ast.Attribute(value=owner, attr=attr) as method, args=args, keywords=[]):
            values = [value(arg, scope) for arg in args]
            if name_of(method) == "os.path.join" and all(isinstance(arg, str) for arg in values) and values:
                return posixpath.join(*values)
            receiver = value(owner, scope)
            if receiver is UNIT and attr == "resolve" and values == ["$S/" + REL]:
                return ABS
            if isinstance(receiver, str) and len(values) == 1:
                arg = values[0]
                if attr == "rstrip" and isinstance(arg, str):
                    return receiver.rstrip(arg)
                if attr == "join" and isinstance(arg, tuple) and all(isinstance(item, str) for item in arg):
                    return receiver.join(arg)


def bind(stmt, scope):
    match stmt:
        case ast.Assign(targets=[ast.Name(id=name)], value=expr) | ast.AnnAssign(target=ast.Name(id=name), value=expr):
            scope[name] = value(expr, scope)
            return True
    return False


def relative_path(path, root, node):
    if isinstance(path, str) and path.startswith(root + "/"):
        return path[len(root) + 1:]
    unsupported(node, "configuration path")


def special_files(body, scope):
    for stmt in body:
        if bind(stmt, scope):
            continue
        match stmt:
            case ast.For(target=ast.Name(id=target), iter=items, body=loop, orelse=[]):
                candidates = value(items, scope)
                if not isinstance(candidates, tuple):
                    unsupported(stmt, "special-file list")
                for item in candidates:
                    yield from special_files(loop, {**scope, target: item})
            case ast.If(test=ast.Call(func=test, args=[checked], keywords=[]),
                        body=[ast.Expr(value=ast.Call(func=add, args=[added], keywords=[]))], orelse=[]):
                path = value(checked, scope)
                if name_of(test) != "os.path.isfile" or name_of(add) != "add_resource_file" or path != value(added, scope):
                    unsupported(stmt, "special-file guard")
                yield relative_path(path, ABS, stmt)
            case _:
                unsupported(stmt, "special-file statement")


def scan(stmt, operation, scope):
    scans = calls(stmt, operation)
    endings = [node for node in ast.walk(stmt) if isinstance(node, ast.Call)
               and isinstance(node.func, ast.Attribute) and node.func.attr == "endswith"]
    if len(scans) != 1 or len(endings) != 1:
        unsupported(stmt, "directory scan")
    [directory], [ending] = scans, endings
    if len(directory.args) != 1 or directory.keywords or len(ending.args) != 1 or ending.keywords:
        unsupported(stmt, "directory scan arguments")
    suffix = value(ending.args[0], scope)
    if not isinstance(suffix, str) or not suffix:
        unsupported(stmt, "filename suffix")
    return relative_path(value(directory.args[0], scope), ABS, directory), suffix


def project(module):
    entries = [stmt for stmt in module.body if isinstance(stmt, ast.FunctionDef) and stmt.name == "_YA_TOOLS_CONF"]
    if len(entries) != 1:
        raise ValueError("expected one _YA_TOOLS_CONF definition")
    [entry] = entries
    args = entry.args
    params = args.posonlyargs + args.args
    if len(params) != 2 or args.defaults or args.kwonlyargs or args.kwarg:
        unsupported(entry, "parameters")
    scope = {}
    for stmt in module.body:
        bind(stmt, scope)
    unit, directory = (arg.arg for arg in params)
    scope.update({unit: UNIT, directory: REL})

    toolscan, chain, template, prefix = None, None, None, None
    manifest, manifest_read, special = "", "", []
    for stmt in entry.body:
        if bind(stmt, scope):
            continue
        if calls(stmt, "os.walk"):
            if toolscan is not None:
                unsupported(stmt, "multiple tool scans")
            toolscan = scan(stmt, "os.walk", scope)
        elif calls(stmt, "os.listdir"):
            if chain is not None:
                unsupported(stmt, "multiple toolchain scans")
            chain = scan(stmt, "os.listdir", scope)
        elif isinstance(stmt, ast.FunctionDef) and stmt.name == "add_tool_formula":
            formats = [node.func.value for node in ast.walk(stmt)
                       if isinstance(node, ast.Call) and isinstance(node.func, ast.Attribute)
                       and node.func.attr == "format" and isinstance(node.func.value, ast.Name)]
            if len(formats) != 1:
                unsupported(stmt, "default formula")
            template = value(formats[0], scope)
        elif calls(stmt, "add_resource_file") and not calls(stmt, "add_tool_formula"):
            special.extend(special_files([stmt], scope.copy()))
        elif isinstance(stmt, ast.With) and calls(stmt, "json.load"):
            match stmt.items:
                case [ast.withitem(context_expr=ast.Call(func=ast.Name(id="open"), args=[filename], keywords=[]))] if not manifest_read:
                    manifest_read = relative_path(value(filename, scope), ABS, stmt)
                case _:
                    unsupported(stmt, "manifest read")

        for call in calls(stmt, f"{unit}.onresource_files"):
            match call:
                case ast.Call(args=[ast.List() as registration], keywords=[]):
                    values = value(registration, scope)
                    if not isinstance(stmt, ast.Expr) or len(values) != 3 or values[:2] != ("STRIP", REL + "/") or manifest:
                        unsupported(call, "manifest registration")
                    manifest = relative_path(values[2], REL, call)
                case ast.Call(args=[ast.BinOp(left=registration, op=ast.Add(), right=ast.Call(
                        func=ast.Name(id="sorted"), args=[ast.Name()], keywords=[]))], keywords=[]):
                    values = value(registration, scope)
                    if (not isinstance(values, tuple) or len(values) != 4 or values[0] != "PREFIX"
                            or values[2:] != ("STRIP", REL) or prefix is not None):
                        unsupported(call, "resource registration")
                    prefix = values[1]
                case ast.Call(args=[ast.Name()], keywords=[]):
                    # The formula loop emits one resource call per formula.
                    pass
                case _:
                    unsupported(call, "resource registration")

    if toolscan is None or chain is None or not isinstance(prefix, str):
        unsupported(entry, "resource layout")
    if manifest != manifest_read:
        unsupported(entry, "manifest registration and read")
    if not isinstance(template, str):
        unsupported(entry, "default formula template")
    before, marker, after = template.partition("{}")
    if not marker or any(ch in before + after for ch in "{}"):
        unsupported(entry, "default formula template")
    return dict(Manifest=manifest, SpecialFiles=special, ToolsDir=toolscan[0], ToolSuffix=toolscan[1],
                ChainsDir=chain[0], ChainSuffix=chain[1], ResourcePrefix=prefix,
                FormulaPrefix=before, FormulaSuffix=after, AcceptsTools=args.vararg is not None)


try:
    print(json.dumps(project(ast.parse(sys.stdin.buffer.read()))))
except (SyntaxError, ValueError) as error:
    sys.exit(str(error))
