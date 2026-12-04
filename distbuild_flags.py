"""Project edits to the flags in BuildMethodOptions.postprocess2 in dist mode."""

import ast
import json
import sys


UNKNOWN = object()


def bound_names(node):
    match node:
        case ast.ClassDef(name=name) | ast.FunctionDef(name=name) | ast.AsyncFunctionDef(name=name):
            yield name
        case ast.Import(names=aliases) | ast.ImportFrom(names=aliases):
            for alias in aliases:
                yield alias.asname or alias.name.split(".", 1)[0]
        case ast.Name(id=name, ctx=ast.Store() | ast.Del()):
            yield name
        case (ast.ExceptHandler(name=name) | ast.MatchAs(name=name) | ast.MatchStar(name=name)
                | ast.MatchMapping(rest=name)) if name is not None:
            yield name
            for child in ast.iter_child_nodes(node):
                yield from bound_names(child)
        case _:
            for child in ast.iter_child_nodes(node):
                yield from bound_names(child)


def constant(node, scope):
    if isinstance(node, ast.Constant):
        return node.value
    if isinstance(node, ast.Name):
        value = scope.get(node.id, UNKNOWN)
        if not isinstance(value, ast.AST):
            return value
    return UNKNOWN


def declarations(body):
    scope = {}
    for stmt in body:
        match stmt:
            case ast.ClassDef(name=name) | ast.FunctionDef(name=name):
                scope[name] = stmt
            case ast.Assign(targets=targets, value=value):
                value = constant(value, scope)
                for target in targets:
                    scope.update(dict.fromkeys(bound_names(target), UNKNOWN))
                    if isinstance(target, ast.Name):
                        scope[target.id] = value
            case ast.AnnAssign(target=ast.Name(id=name), value=value) if value is not None:
                scope[name] = constant(value, scope)
            case ast.AnnAssign(value=None):
                pass
            case _:
                scope.update(dict.fromkeys(bound_names(stmt), UNKNOWN))
    return scope


def reject(node, message):
    sys.exit(f"{node.lineno}: BuildMethodOptions.postprocess2: {message}")


class FlagProjection:
    def __init__(self, method, module, use_json_cache):
        args = method.args.posonlyargs + method.args.args
        if len(args) != 2:
            reject(method, "expected an instance method taking one options argument")
        self.receiver, self.params = (arg.arg for arg in args)
        # A local declaration shadows a global throughout the method.
        self.scope = module | dict.fromkeys((name for stmt in method.body for name in bound_names(stmt)), UNKNOWN)
        self.use_json_cache = use_json_cache
        self.edits = []

    def value(self, node):
        match node:
            case ast.Attribute(value=ast.Name(id=name), attr="use_distbuild") if name == self.receiver:
                return True
            case ast.Attribute(value=ast.Name(id=name), attr="use_json_cache") if name == self.params:
                return self.use_json_cache
            case ast.UnaryOp(op=ast.Not(), operand=operand):
                value = self.value(operand)
                return UNKNOWN if value is UNKNOWN else not value
            case ast.BoolOp(op=op, values=values):
                for operand in values:
                    value = self.value(operand)
                    if value is UNKNOWN or bool(value) == isinstance(op, ast.Or):
                        break
                return value
            case ast.Call(func=ast.Name(id="str"), args=[arg], keywords=[]) if "str" not in self.scope:
                value = self.value(arg)
                return UNKNOWN if value is UNKNOWN else str(value)
            case ast.Dict(keys=keys, values=values):
                result = {}
                for key, value in zip(keys, values):
                    key, value = self.value(key), self.value(value)
                    if not isinstance(key, str) or not isinstance(value, str):
                        return UNKNOWN
                    result[key] = value
                return result
        return constant(node, self.scope)

    def flag_mapping(self, node):
        return (isinstance(node, ast.Attribute) and node.attr == "flags"
                and isinstance(node.value, ast.Name) and node.value.id == self.params)

    def affects_flags(self, node):
        # Independent option attributes, such as debug_options, can be skipped.
        # Using the whole options object can escape the tracked mapping.
        match node:
            case ast.Attribute(value=ast.Name(id=name), attr=attr) if name == self.params:
                return attr == "flags" or attr.startswith("__")
            case ast.Attribute(value=ast.Name(id=name), attr=attr, ctx=ctx) if name == self.receiver:
                return attr.startswith("__") or attr == "use_distbuild" and not isinstance(ctx, ast.Load)
            case ast.Name(id=name):
                return name in (self.receiver, self.params)
            case ast.Return() | ast.Raise() | ast.Yield() | ast.YieldFrom() | ast.Global() | ast.Nonlocal():
                return True
        return any(self.affects_flags(child) for child in ast.iter_child_nodes(node))

    def skip(self, node, diagnostic="unsupported flag mutation"):
        if self.affects_flags(node):
            reject(node, diagnostic)
        self.scope.update(dict.fromkeys(bound_names(node), UNKNOWN))

    def flag_key(self, node):
        key = self.value(node)
        if not isinstance(key, str):
            reject(node, "expected a string flag name")
        return key

    def update_flags(self, node, value):
        if not isinstance(value, dict):
            reject(node, "expected a dictionary of string flags")
        self.edits.extend(("set", key, flag_value) for key, flag_value in value.items())

    def assign(self, targets, value, stmt):
        result = self.value(value)
        if result is UNKNOWN:
            self.skip(value, "unsupported flag mutation in assignment value")
        for target in targets:
            match target:
                case ast.Subscript(value=mapping, slice=key) if self.flag_mapping(mapping):
                    if not isinstance(result, str):
                        reject(stmt, "expected a string flag value")
                    self.edits.append(("set", self.flag_key(key), result))
                case ast.Name(id=name) if name not in (self.receiver, self.params):
                    self.scope[name] = result
                case _ if self.flag_mapping(target):
                    self.edits.append(("clear", "", ""))
                    self.update_flags(stmt, result)
                case _:
                    self.skip(target)

    def block(self, body):
        for stmt in body:
            match stmt:
                case ast.If(test=test, body=then, orelse=otherwise):
                    condition = self.value(test)
                    if condition is UNKNOWN:
                        self.skip(stmt, "cannot determine which flag assignments run")
                    elif self.block(then if condition else otherwise):
                        return True
                case ast.Assign(targets=targets, value=value):
                    self.assign(targets, value, stmt)
                case ast.AnnAssign(target=target, value=value) if value is not None:
                    self.assign([target], value, stmt)
                case ast.Expr(value=ast.Call(func=ast.Attribute(value=mapping, attr="update"),
                                              args=[value], keywords=[])) if self.flag_mapping(mapping):
                    self.update_flags(stmt, self.value(value))
                case ast.Delete(targets=targets):
                    for target in targets:
                        if isinstance(target, ast.Subscript) and self.flag_mapping(target.value):
                            self.edits.append(("delete", self.flag_key(target.slice), ""))
                        else:
                            self.skip(target)
                case ast.Return(value=value):
                    if value is not None:
                        self.skip(value)
                    return True
                case _:
                    self.skip(stmt)
        return False


try:
    tree = ast.parse(sys.stdin.buffer.read())
except SyntaxError as error:
    sys.exit(f"{error.lineno}: {error.msg}")

module = declarations(tree.body)
options = module.get("BuildMethodOptions")
if not isinstance(options, ast.ClassDef):
    sys.exit("missing BuildMethodOptions class")
method = declarations(options.body).get("postprocess2")
if not isinstance(method, ast.FunctionDef):
    sys.exit("missing BuildMethodOptions.postprocess2 method")


def project(use_json_cache):
    projection = FlagProjection(method, module, use_json_cache)
    projection.block(method.body)
    return projection.edits


# Cache the effects for both settings from the same AST. Stock frontends
# yield the same edits because the cache option only affects debug_options.
default = project(True)
no_cache = project(False)
json.dump([default] if no_cache == default else [default, no_cache], sys.stdout)
