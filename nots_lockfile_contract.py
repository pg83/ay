"""Follow the lockfile API's version checks and archive values in its AST."""

import ast
import operator
import re
import sys
from collections import ChainMap
from types import SimpleNamespace


UNKNOWN, NO_RETURN, VERSION, DOCUMENT, PACKAGES, METADATA, RESOLUTION, URL = (object() for _ in range(8))

# Only these fields contribute to the two queries. An archive can read the
# tarball field of an ordinary package. A versioned YAML document is nonempty.
FIELDS = {
    VERSION: {"lockfileVersion": "6.0"},
    DOCUMENT: {"packages": PACKAGES},
    METADATA: {"resolution": RESOLUTION},
    RESOLUTION: {"tarball": URL},
}


class Namespace(SimpleNamespace):
    pass


class Rejected(Exception):
    pass


def namespace(obj):
    return isinstance(obj, Namespace) or isinstance(obj, type) and issubclass(obj, Namespace)


def member(obj, name):
    if namespace(obj) and not name.startswith("__"):
        return getattr(obj, name, UNKNOWN)
    if type(obj) is object and obj in FIELDS and name == "get":
        return lambda key, default=None: FIELDS[obj].get(key, UNKNOWN)
    if obj is PACKAGES and name == "items":
        return lambda: ((UNKNOWN, METADATA),)
    if obj is URL and name in ("strip", "split", "rsplit", "replace"):
        return lambda *args: URL
    if isinstance(obj, re.Pattern) and name == "match":
        return lambda text: bool(obj.match(text)) if isinstance(text, str) else UNKNOWN
    if isinstance(obj, dict) and name == "get":
        return obj.get
    return UNKNOWN


def index(obj, key):
    if obj is URL:
        return URL
    if type(obj) is object:
        return FIELDS.get(obj, {}).get(key, UNKNOWN)
    if isinstance(obj, (tuple, dict, str)):
        try:
            return obj[key]
        except (IndexError, KeyError, TypeError):
            pass
    return UNKNOWN


def bind(target, item, scope):
    match target:
        case ast.Name(id=name):
            scope[name] = item
        case ast.Tuple(elts=targets) | ast.List(elts=targets):
            for i, child in enumerate(targets):
                bind(child, index(item, i), scope)
        case ast.Attribute(value=obj, attr=name) if not name.startswith("__"):
            obj = value(obj, scope)
            if namespace(obj):
                setattr(obj, name, item)
        case ast.Subscript(value=obj, slice=key):
            obj = value(obj, scope)
            if isinstance(obj, dict):
                obj[value(key, scope)] = item


def archive(obj):
    if isinstance(obj, tuple):
        return any(map(archive, obj))
    return isinstance(obj, Namespace) and member(obj, "tarball_url") is URL


def join(a, b):
    if a is NO_RETURN or a is None and b is not NO_RETURN:
        return b
    if b is NO_RETURN or b is None or a is b or a is URL or archive(a):
        return a
    return b if b is URL or archive(b) else UNKNOWN


COMPARISONS = {ast.Eq: operator.eq, ast.NotEq: operator.ne, ast.Is: operator.is_, ast.IsNot: operator.is_not}


def compare(op, a, b):
    if a is UNKNOWN or b is UNKNOWN:
        return UNKNOWN
    if isinstance(op, (ast.In, ast.NotIn)):
        if type(b) is object and a not in FIELDS.get(b, ()):
            return UNKNOWN
        return (a in (FIELDS[b] if type(b) is object else b)) == isinstance(op, ast.In)
    return COMPARISONS.get(type(op), lambda a, b: UNKNOWN)(a, b)


def truth(item):
    return UNKNOWN if item is UNKNOWN else bool(item)


def predicate(node, scope):
    if isinstance(node, ast.BoolOp):
        decisive = isinstance(node.op, ast.Or)
        result = not decisive
        for expr in node.values:
            item = predicate(expr, scope)
            if item is decisive:
                return decisive
            if item is UNKNOWN:
                result = UNKNOWN
        return result
    return truth(value(node, scope))


active = set()


def function(node, closure):
    params = [arg.arg for arg in node.args.posonlyargs + node.args.args]
    defaults = [UNKNOWN] * (len(params) - len(node.args.defaults)) + [value(d, closure) for d in node.args.defaults]

    def call(*args, **kwargs):
        if node in active:
            return UNKNOWN
        scope = closure.new_child(dict(zip(params, defaults)) | dict(zip(params, args)) | kwargs)
        active.add(node)
        try:
            if isinstance(node, ast.Lambda):
                return value(node.body, scope)
            falls, returned = block(node.body, scope)
            if returned is NO_RETURN:
                if not falls:
                    raise Rejected
                return None
            return returned
        finally:
            active.remove(node)

    return call


def sequence(item):
    return item if isinstance(item, tuple) else ()


def value(node, scope):
    match node:
        case None:
            return None
        case ast.Constant(value=item):
            return item
        case ast.Name(id=name):
            return scope.get(name, UNKNOWN)
        case ast.Attribute(value=obj, attr=name):
            return member(value(obj, scope), name)
        case ast.Subscript(value=obj, slice=key):
            return index(value(obj, scope), value(key, scope))
        case ast.List(elts=elts) | ast.Tuple(elts=elts) | ast.Set(elts=elts):
            return tuple(value(item, scope) for item in elts)
        case ast.Dict(keys=keys, values=items):
            return {value(k, scope): value(v, scope) for k, v in zip(keys, items) if k is not None}
        case ast.Call(func=func, args=args, keywords=keywords):
            fn = value(func, scope)
            positional = []
            for arg in args:
                if isinstance(arg, ast.Starred):
                    positional.extend(sequence(value(arg.value, scope)))
                else:
                    positional.append(value(arg, scope))
            named = {k.arg: value(k.value, scope) for k in keywords if k.arg}
            return fn(*positional, **named) if callable(fn) else UNKNOWN
        case ast.GeneratorExp(elt=elt, generators=[gen]) | ast.ListComp(elt=elt, generators=[gen]):
            nested = scope.new_child()
            result = []
            for item in sequence(value(gen.iter, scope)):
                bind(gen.target, item, nested)
                if all(predicate(test, nested) is not False for test in gen.ifs):
                    result.append(value(elt, nested))
            return tuple(result)
        case ast.Lambda():
            return function(node, scope)
        case ast.Compare(left=a, ops=[op], comparators=[b]):
            return compare(op, value(a, scope), value(b, scope))
        case ast.UnaryOp(op=ast.Not(), operand=arg):
            check = predicate(arg, scope)
            return UNKNOWN if check is UNKNOWN else not check
        case ast.BoolOp(op=op, values=exprs):
            decisive = isinstance(op, ast.Or)
            result = NO_RETURN
            for expr in exprs:
                item = value(expr, scope)
                check = truth(item)
                if check is decisive:
                    break
                if check is UNKNOWN:
                    result = join(result, item)
            return join(result, item)
        case ast.IfExp(test=test, body=yes, orelse=no):
            check = predicate(test, scope)
            return join(value(yes, scope), value(no, scope)) if check is UNKNOWN else value(yes if check else no, scope)
    return UNKNOWN


def block(body, scope, methods=None):
    returned = NO_RETURN
    for stmt in body:
        try:
            match stmt:
                case ast.Return(value=item):
                    return False, join(returned, value(item, scope))
                case ast.Raise():
                    return False, returned
                case ast.If(test=test, body=yes, orelse=no):
                    check = predicate(test, scope)
                    if check is UNKNOWN:
                        arms = [(scope.new_child(), arm) for arm in (yes, no)]
                    else:
                        arms = [(scope, yes if check else no)]
                case ast.With(items=items, body=inner):
                    for item in items:
                        bind(item.optional_vars, value(item.context_expr, scope), scope)
                    arms = [(scope, inner)]
                case ast.Try(body=inner):
                    # The version query follows a successfully parsed document.
                    arms = [(scope, inner)]
                case ast.Assign(targets=targets, value=expr):
                    item = value(expr, scope)
                    for target in targets:
                        bind(target, item, scope)
                    continue
                case ast.AnnAssign(target=target, value=expr):
                    bind(target, value(expr, scope), scope)
                    continue
                case ast.FunctionDef(name=name):
                    fn = function(stmt, scope if methods is None else methods)
                    for decorator in reversed(stmt.decorator_list):
                        wrapper = value(decorator, scope)
                        if wrapper is staticmethod or wrapper is classmethod:
                            fn = wrapper(fn)
                    scope[name] = fn
                    continue
                case ast.ClassDef(name=name, body=inner):
                    cls = scope.new_child()
                    block(inner, cls, scope)
                    members = {k: v for k, v in cls.maps[0].items() if not k.startswith("__") or k == "__init__"}
                    scope[name] = type(name, (Namespace,), members)
                    continue
                case ast.Import(names=names) | ast.ImportFrom(names=names):
                    module = getattr(stmt, "module", None)
                    for name in names:
                        host = MODULES.get(module or name.name, UNKNOWN)
                        scope[name.asname or name.name] = member(host, name.name) if module else host
                    continue
                case ast.Expr(value=expr):
                    value(expr, scope)
                    continue
                case _:
                    continue
            live = []
            for frame, arm in arms:
                falls, result = block(arm, frame, methods)
                returned = join(returned, result)
                if falls:
                    live.append(frame)
            if not live:
                return False, returned
            if len(live) == 1 and live[0] is not scope:
                scope.update(live[0].maps[0])
            if len(live) == 2:
                for name in live[0].maps[0].keys() | live[1].maps[0].keys():
                    scope[name] = join(live[0].get(name, UNKNOWN), live[1].get(name, UNKNOWN))
        except Rejected:
            return False, returned
    return True, returned


# The host interfaces describe external values used in the analysis.
def open_source(*args, **kwargs):
    return Namespace(read=lambda *args: Namespace(strip=lambda: True))


yaml = Namespace(load=lambda *args, **kw: VERSION, safe_load=lambda *args: VERSION)
MODULES = {"io": Namespace(open=open_source), "yaml": yaml, "ymakeyaml": yaml, "re": Namespace(compile=re.compile)}
scope = ChainMap({}, {
    "dict": dict, "open": open_source, "str": lambda item: item if item is UNKNOWN or item is URL else str(item),
    "isinstance": lambda obj, cls: obj is VERSION and cls is dict or isinstance(obj, cls),
    "staticmethod": staticmethod, "classmethod": classmethod,
    "map": lambda fn, seq: tuple(fn(item) for item in sequence(seq)),
    "filter": lambda fn, seq: tuple(item for item in sequence(seq) if truth(fn(item)) is not False),
})
block(ast.parse(sys.stdin.buffer.read()).body, scope)

lockfile = scope["Lockfile"]
try:
    lockfile(UNKNOWN).read()
    accepts_v6 = True
except Rejected:
    accepts_v6 = False

reader = lockfile(UNKNOWN)
reader.data = DOCUMENT
print(f"{int(not archive(reader.get_packages_meta()))}{int(accepts_v6)}", end="")
