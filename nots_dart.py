"""Lower the Python used by the NOTS check plugin. No plugin code is run here."""

import ast
import json
import sys


def imported_symbols(stmt):
    # These imports are bound to the same host interface inside and outside
    # functions. The binding retains the name assigned by the Python import.
    modules = {"_dart_fields": "df", "ymake": "ymake", "ytest": "ytest",
               "lib.nots.package_manager.common_config": "common_config"}
    if isinstance(stmt, ast.Import):
        return [(item.asname or item.name, modules[item.name]) for item in stmt.names
                if item.name in modules and (item.asname or "." not in item.name)]
    if module := modules.get(stmt.module):
        return [(item.asname or item.name, f"{module}.{item.name}") for item in stmt.names if item.name != "*"]
    return []


def lower(node):
    match node:
        case None:
            return None
        case ast.Constant(value=value):
            return value
        case ast.Name(id=name):
            return ["name", name]
        case ast.Attribute(value=value, attr=name):
            return ["attr", lower(value), name]
        case ast.List(elts=items) | ast.Tuple(elts=items):
            return ["list", *map(lower, items)]
        case ast.JoinedStr(values=items):
            return ["join", *map(lower, items)]
        case ast.FormattedValue(value=value, conversion=-1, format_spec=None):
            return lower(value)
        case ast.Dict(keys=keys, values=values):
            return ["dict", *[[lower(k), lower(v)] for k, v in zip(keys, values)]]
        case ast.ListComp(elt=value, generators=[ast.comprehension(target=target, iter=items, ifs=[], is_async=0)]):
            return ["comprehension", lower(target), lower(items), lower(value)]
        case ast.Call(func=ast.Name(id="dict"), args=[], keywords=keywords) if all(k.arg for k in keywords):
            return ["dict", *[[k.arg, lower(k.value)] for k in keywords]]
        case ast.Call(func=fn, args=args, keywords=[]):
            return ["call", lower(fn), *map(lower, args)]
        case ast.Subscript(value=value, slice=key):
            return ["subscript", lower(value), lower(key)]
        case ast.BinOp(left=a, op=ast.Add(), right=b):
            return ["add", lower(a), lower(b)]
        case ast.BoolOp(op=op, values=items):
            return [type(op).__name__, *map(lower, items)]
        case ast.UnaryOp(op=ast.Not(), operand=value):
            return ["not", lower(value)]
        case ast.Compare(left=a, ops=[op], comparators=[b]):
            return [type(op).__name__, lower(a), lower(b)]
        case ast.IfExp(test=test, body=yes, orelse=no):
            return ["choose", lower(test), lower(yes), lower(no)]
        case ast.Assign(targets=[target], value=value) | ast.AnnAssign(target=target, value=value):
            return ["set", lower(target), lower(value)]
        case ast.AugAssign(target=target, op=ast.Add(), value=value):
            return ["set", lower(target), ["add", lower(target), lower(value)]]
        case ast.Expr(value=value):
            return lower(value)
        case ast.If(test=ast.Constant(value=value), body=yes, orelse=no):
            return ["block", block(yes if value else no)]
        case ast.If(test=test, body=yes, orelse=no):
            return ["if", lower(test), block(yes), block(no)]
        case ast.For(target=target, iter=items, body=body, orelse=[]):
            return ["for", lower(target), lower(items), block(body)]
        case ast.Return(value=value):
            return ["return", lower(value)]
        case ast.Import() | ast.ImportFrom():
            if bindings := imported_symbols(node):
                return ["block", [["set", ["name", name], ["symbol", symbol]] for name, symbol in bindings]]
    return ["unsupported", type(node).__name__, node.lineno]


def block(body):
    return [lower(stmt) for stmt in body if not isinstance(stmt, ast.Pass)]


definitions = {}
for stmt in ast.parse(sys.stdin.buffer.read()).body:
    match stmt:
        case ast.FunctionDef(name=name) | ast.Assign(targets=[ast.Name(id=name)]) | ast.AugAssign(target=ast.Name(id=name)):
            definitions.setdefault(name, []).append(stmt)
        case ast.Import() | ast.ImportFrom():
            for name, _ in imported_symbols(stmt):
                definitions.setdefault(name, []).append(stmt)

# Keep the entry points and their transitive references. The bridge provides the
# existing package, resource and check-list operations at the plugin boundary.
provided = {"_create_pm", "_create_erm_json", "_parse_ts_checks"}
included = set()
functions = {}
initializers = {}


def include(name):
    if name not in definitions or name in included or name in provided:
        return
    included.add(name)
    for stmt in definitions[name]:
        match stmt:
            case ast.FunctionDef(args=args, body=body):
                params = [p.arg for p in args.posonlyargs + args.args]
                functions[name] = [params, block(body), list(map(lower, args.defaults))]
                visit(functions[name])
            case _:
                initializers[stmt.lineno] = lower(stmt)
                visit(initializers[stmt.lineno])


def visit(node):
    if isinstance(node, list):
        if len(node) == 2 and node[0] == "name":
            include(node[1])
        else:
            for item in node:
                visit(item)


include("_TS_CHECK_CONFIGURE")
include("_NOTS_TOOL_CONFIGURE")
print(json.dumps({"functions": functions, "initializers": [initializers[n] for n in sorted(initializers)]},
                 separators=(",", ":")))
