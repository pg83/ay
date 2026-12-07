"""Fold the linter registry without importing the plugins."""

import ast
from collections import defaultdict
from functools import cache, partial
import json
import sys


UNKNOWN = object()


def fold(node, lookup):
    match node:
        case ast.Constant(value=value):
            return value
        case ast.Name(id=name):
            return lookup(name)
        case ast.Attribute(value=receiver, attr=name):
            namespace = fold(receiver, lookup)
            if isinstance(namespace, Declarations):
                return namespace.member(name)
        case ast.Tuple(elts=items) | ast.List(elts=items):
            result = []
            for item in items:
                if isinstance(item, ast.Starred):
                    shared = fold(item.value, lookup)
                    if not isinstance(shared, (str, list, tuple)):
                        return UNKNOWN
                    result.extend(shared)
                else:
                    result.append(fold(item, lookup))
            return tuple(result) if isinstance(node, ast.Tuple) else result
        case ast.BinOp(left=left, op=op, right=right):
            left, right = fold(left, lookup), fold(right, lookup)
            if isinstance(op, ast.Add) and type(left) is type(right) and isinstance(left, (str, list, tuple)):
                return left + right
            if isinstance(op, ast.BitOr) and isinstance(left, dict) and isinstance(right, dict):
                return left | right
        case ast.Dict(keys=keys, values=values):
            result = {}
            for key, value in zip(keys, values):
                if key is None:
                    shared = fold(value, lookup)
                    if not isinstance(shared, dict):
                        return UNKNOWN
                    result.update(shared)
                elif isinstance(name := fold(key, lookup), str):
                    result[name] = partial(fold, value, lookup)
            return result
    return UNKNOWN


class Declarations:
    def __init__(self, body, module=None):
        self.module = module
        self.bindings = defaultdict(list)
        for position, statement in enumerate(body):
            lookup = partial(self.lookup, before=position)
            match statement:
                case ast.ClassDef(name=name, body=items):
                    namespace = Declarations(items, module or lookup)
                    self.bindings[name].append((position, lambda namespace=namespace: namespace))
                case ast.Assign(targets=targets, value=value):
                    self.assign(targets, value, position, lookup)
                case ast.AnnAssign(target=target, value=value) if value is not None:
                    self.assign([target], value, position, lookup)
                case ast.Expr(value=ast.Call(func=ast.Attribute(value=receiver, attr="update"), args=[value], keywords=[])):
                    self.update(receiver, value, lookup)
                case ast.AugAssign(target=receiver, op=ast.BitOr(), value=value):
                    self.update(receiver, value, lookup)

    def assign(self, targets, value, position, lookup):
        read = cache(partial(fold, value, lookup))
        # A dictionary copy sees the entries present at this statement.
        if (isinstance(value, ast.Dict) and None in value.keys
                or isinstance(value, ast.BinOp) and isinstance(value.op, ast.BitOr)):
            read()
        for target in targets:
            match target:
                case ast.Name(id=name):
                    self.bindings[name].append((position, read))
                case ast.Subscript(value=receiver, slice=key):
                    mapping, key = fold(receiver, lookup), fold(key, lookup)
                    if isinstance(mapping, dict) and isinstance(key, str):
                        mapping[key] = read

    def update(self, receiver, value, lookup):
        mapping = fold(receiver, lookup)
        if isinstance(mapping, dict) and isinstance(entries := fold(value, lookup), dict):
            mapping.update(entries)

    def lookup(self, name, before=sys.maxsize, *, local=False):
        for position, read in reversed(self.bindings.get(name, ())):
            if position < before:
                return read()
        return self.module(name) if self.module and not local else UNKNOWN

    def member(self, name):
        return self.lookup(name, local=True)

    def members(self):
        return {value for name in self.bindings if isinstance(value := self.member(name), str)}


def mapping(scope, name):
    value = scope.lookup(name)
    if not isinstance(value, dict):
        raise ValueError(f"{name} must be a constant mapping")
    return value


def config_types(entries):
    # LintConfigs compares the requested tuple, then joins the alternatives in
    # its diagnostic. Preserve Python's tuple/list distinction in both cases.
    options = [
        entry for entry in entries if isinstance(entry, tuple) and all(isinstance(item, str) for item in entry)
    ] if isinstance(entries, (list, tuple)) else []
    try:
        return {"options": options, "description": ", ".join(entries)}
    except TypeError as error:
        return {"options": options, "join_error": repr(error)}


def definitions(scope):
    resources = mapping(scope, "LINTER_TO_GLOBAL_RESOURCES")
    configs = mapping(scope, "LINTER_CONFIG_TYPES")

    def names(group):
        namespace = scope.lookup(group)
        return namespace.members() if isinstance(namespace, Declarations) else set()

    # Only the C++ checks consume config types from this projection.
    cpp = names("CppLinterName")
    other = names("PythonLinterName") | names("CustomExplicitLinterName")
    config_names = configs.keys() - (other - cpp)
    result = {}
    for name in resources.keys() | config_names:
        row = result[name] = {}
        if name in resources:
            pairs = resources[name]()
            if isinstance(pairs, (list, tuple)) and all(
                isinstance(pair, (list, tuple)) and len(pair) == 2 and all(isinstance(item, str) for item in pair)
                for pair in pairs
            ):
                row["resources"] = pairs
            else:
                row["unsupported_resources"] = True
        if name in config_names:
            row["configs"] = config_types(configs[name]())
    return result


def allowed_paths(scope):
    paths = scope.lookup("LintExtraParams").member("_CUSTOM_CLANG_FORMAT_ALLOWED_PATHS")
    if isinstance(paths, str):
        return [paths]
    if isinstance(paths, tuple) and all(isinstance(path, str) for path in paths):
        return paths
    raise ValueError("_CUSTOM_CLANG_FORMAT_ALLOWED_PATHS must be a string or tuple of strings")


scope = Declarations(ast.parse(sys.stdin.buffer.read()).body)
extract = {"definitions": definitions, "paths": allowed_paths}[sys.argv[1]]
json.dump(extract(scope), sys.stdout)
