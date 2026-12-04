"""Project the registered ROS_SRCS source dispatch into configured macro calls."""

import ast
from itertools import product
import json
from posixpath import basename
import sys


ROLES = ("CPP_ROS", "PY3_CPP_ROS", "PY3_ROS", "GO_ROS")
LITERAL, SOURCE, PATH, VARIABLE = range(4)
BASE = "\0stem\0"
SOURCE_DIR = "\0directory\0"


def attribute(node, owner, name):
    return isinstance(node, ast.Attribute) and node.attr == name and isinstance(node.value, ast.Name) and node.value.id == owner


def comparison(test):
    match test:
        case ast.Compare(left=left, ops=[ast.Eq()], comparators=[ast.Constant(value=str(value))]):
            return left, value
    return None, ""


def unit_setting(node, unit):
    if isinstance(node, ast.Call) and attribute(node.func, unit, "get") and len(node.args) == 1:
        return ast.literal_eval(node.args[0])
    return ""


def configure_error(statements):
    for stmt in statements:
        match stmt:
            case ast.Expr(value=ast.Call(func=func, args=[ast.Constant(value=str(message))])) if attribute(func, "ymake", "report_configure_error"):
                return message
    return ""


def branches(stmt):
    while isinstance(stmt, ast.If):
        yield stmt
        stmt = stmt.orelse[0] if len(stmt.orelse) == 1 else None


class Unit:
    def __init__(self, settings, extension, prefixes, variables):
        self.settings = settings
        self.extension = extension
        self.prefixes = prefixes
        self.variables = variables
        self.source = SOURCE_DIR + "/" + BASE + extension
        self.calls = []

    def get(self, name):
        return self.settings.get(name, "${" + name + "}")

    def macro(self, name):
        if name == "SRC":
            name = "_SRC:" + self.extension[1:]

        def record(*args):
            if len(args) == 1 and isinstance(args[0], (list, tuple)):
                args = args[0]
            self.calls.append((name, tuple(map(self.operand, args))))

        return record

    def operand(self, word):
        if word == self.source:
            return SOURCE, 0, ""
        if BASE in word and SOURCE_DIR not in word:
            prefix, suffix = word.split(BASE)
            return PATH, self.prefixes.setdefault(prefix, len(self.prefixes)), suffix
        if word.startswith("$"):
            variable = word[1:].removeprefix("{").removesuffix("}")
            if variable.isidentifier():
                return VARIABLE, self.variables.setdefault(variable, len(self.variables)), ""
        if "\0" in word:
            raise ValueError(f"unsupported symbolic ROS operand {word!r}")
        return LITERAL, 0, word


class Projection:
    # Only the source dispatch and the pure helpers it calls are interpreted.
    # Unit methods record macro operands. Imports, decorators and other Python
    # statements have no execution path through this projection.
    def __init__(self, functions):
        self.functions = functions

    def arguments(self, nodes, scope):
        for node in nodes:
            if isinstance(node, ast.Starred):
                yield from self.value(node.value, scope)
            else:
                yield self.value(node, scope)

    def value(self, node, scope):
        match node:
            case None:
                return None
            case ast.Constant(value=value):
                return value
            case ast.Name(id=name):
                if name in scope:
                    return scope[name]
                return self.helper(self.functions[name])
            case ast.Attribute(value=owner, attr="basename") if attribute(owner, "os", "path"):
                return basename
            case ast.Attribute(value=owner, attr=name):
                value = self.value(owner, scope)
                if isinstance(value, Unit):
                    if name == "get":
                        return value.get
                    if name.startswith("on"):
                        return value.macro(name[2:].upper())
                if isinstance(value, list) and name in ("append", "extend"):
                    return getattr(value, name)
            case ast.Call(func=func, args=args, keywords=keywords):
                return self.value(func, scope)(*self.arguments(args, scope), **{kw.arg: self.value(kw.value, scope) for kw in keywords})
            case ast.List(elts=items):
                return list(self.arguments(items, scope))
            case ast.Tuple(elts=items):
                return tuple(self.arguments(items, scope))
            case ast.GeneratorExp(elt=item, generators=[ast.comprehension(target=ast.Name(id=name), iter=items, ifs=[], is_async=0)]):
                return tuple(self.value(item, scope | {name: value}) for value in self.value(items, scope))
            case ast.BinOp(left=left, op=ast.Add(), right=right):
                return self.value(left, scope) + self.value(right, scope)
            case ast.UnaryOp(op=ast.Not(), operand=operand):
                return not self.value(operand, scope)
            case ast.BoolOp(op=op, values=tests):
                for test in tests:
                    result = self.value(test, scope)
                    if bool(result) == isinstance(op, ast.Or):
                        break
                return result
            case ast.Compare(left=left, ops=[ast.Eq()], comparators=[right]):
                return self.value(left, scope) == self.value(right, scope)
            case ast.IfExp(test=test, body=yes, orelse=no):
                return self.value(yes if self.value(test, scope) else no, scope)
            case ast.Subscript(value=value, slice=ast.Slice(lower=lo, upper=hi, step=None)):
                return self.value(value, scope)[slice(ast.literal_eval(lo) if lo else None, ast.literal_eval(hi) if hi else None)]
        raise ValueError(f"unsupported ROS helper expression at line {node.lineno}: {ast.dump(node)}")

    def block(self, statements, scope):
        for stmt in statements:
            match stmt:
                case ast.Assign(targets=[ast.Name(id=name)], value=value):
                    scope[name] = self.value(value, scope)
                case ast.If(test=test, body=yes, orelse=no):
                    self.block(yes if self.value(test, scope) else no, scope)
                case ast.Expr(value=value):
                    self.value(value, scope)
                case _:
                    raise ValueError(f"unsupported ROS helper statement at line {stmt.lineno}: {ast.dump(stmt)}")

    def helper(self, function):
        params = [arg.arg for arg in function.args.args]
        defaults = function.args.defaults
        bound = dict(zip(params[len(params) - len(defaults):], map(ast.literal_eval, defaults)))

        def call(*args, **kwargs):
            self.block(function.body, bound | dict(zip(params, args)) | kwargs)

        return call


def read_modifiers(branches_in_loop, token):
    flags = {}
    for branch in branches_in_loop:
        left, keyword = comparison(branch.test)
        if isinstance(left, ast.Name) and left.id == token:
            for stmt in branch.body:
                match stmt:
                    case ast.Assign(targets=[ast.Name(id=name)], value=ast.Constant(value=True)):
                        flags[keyword] = name
    return flags


def service_checks(statements):
    for stmt in statements:
        if isinstance(stmt, ast.If) and (message := configure_error(stmt.body)):
            yield stmt.test, message, any(isinstance(item, ast.Return) for item in stmt.body)


def parse(source):
    functions = {stmt.name: stmt for stmt in ast.parse(source).body if isinstance(stmt, ast.FunctionDef)}
    entry = functions.get("ROS_SRCS")
    if entry is None or not any(attribute(decorator, "ymake", "macro") for decorator in entry.decorator_list):
        return {}

    unit = entry.args.args[0].arg
    loop = next(stmt for stmt in entry.body if isinstance(stmt, ast.While))
    token = next(stmt.targets[0].id for stmt in loop.body if isinstance(stmt, ast.Assign)
                 and len(stmt.targets) == 1 and isinstance(stmt.targets[0], ast.Name)
                 and isinstance(stmt.value, ast.Call) and isinstance(stmt.value.func, ast.Attribute)
                 and stmt.value.func.attr == "pop")
    settings = {stmt.targets[0].id: setting for stmt in entry.body if isinstance(stmt, ast.Assign)
                and len(stmt.targets) == 1 and isinstance(stmt.targets[0], ast.Name)
                and (setting := unit_setting(stmt.value, unit)) in ROLES}
    dispatch = next(stmt for stmt in loop.body if isinstance(stmt, ast.If) and isinstance(stmt.test, ast.Name)
                    and settings.get(stmt.test.id) == "PY3_ROS")
    split_variable, split_value = "", ""
    for branch in branches(dispatch):
        left, value = comparison(branch.test)
        if name := unit_setting(left, unit):
            split_variable, split_value = name, value
            break
    result = {"registered": True, "split_variable": split_variable, "split_value": split_value}

    loop_branches = [branch for stmt in loop.body for branch in branches(stmt)]
    flags = read_modifiers(loop_branches, token)
    zero = flags["ZERO_COPY"]
    converter = ""
    types = {}
    for branch in loop_branches:
        if isinstance(branch.test, ast.Call) and attribute(branch.test.func, token, "endswith"):
            if not any(isinstance(stmt, (ast.Continue, ast.Return, ast.Raise)) for stmt in branch.body):
                types[ast.literal_eval(branch.test.args[0])] = branch.body
        if isinstance(branch.test, ast.BoolOp) and isinstance(branch.test.op, ast.And):
            if any(isinstance(test, ast.UnaryOp) and isinstance(test.op, ast.Not)
                   and isinstance(test.operand, ast.Name) and test.operand.id == zero for test in branch.test.values):
                converter = next(test.id for test in branch.test.values if isinstance(test, ast.Name))
                result["converter_keyword"] = next(keyword for keyword, name in flags.items() if name == converter)
                result["converter_requires_zero_copy"] = configure_error(branch.body)
                for after in entry.body[entry.body.index(loop) + 1:]:
                    if isinstance(after, ast.If) and isinstance(after.test, ast.Name) and after.test.id == converter:
                        result["converter_requires_source"] = configure_error(after.body)
                        break

    result["services"] = ".srv" in types
    projection = Projection(functions)
    checks = list(service_checks(types.get(".srv", ())))
    inputs = [{zero: bool(i & 1), **({converter: bool(i & 2)} if converter else {})} for i in range(4)]
    result["service_checks"] = [next(({"message": msg, "stop": stop} for test, msg, stop in checks
                                      if projection.value(test, modifiers)), {}) for modifiers in inputs]

    plans = {(): 0}
    cases = []
    prefixes, variables = {}, {}
    # Case bits are, from least significant, zero copy, converter, service,
    # and split. Equal call sequences share a plan across cases.
    for role in ROLES:
        ids = []
        for split, extension, modifiers in product((False, True), (".msg", ".srv"), inputs):
            file_branch = types.get(extension)
            if file_branch is None:
                ids.append(0)
                continue
            unit_values = {tag: "yes" if tag == role else "" for tag in ROLES}
            if split_variable:
                unit_values[split_variable] = split_value if split else ""
            proxy = Unit(unit_values, extension, prefixes, variables)
            scope = modifiers | {unit: proxy, token: proxy.source}
            scope.update({name: proxy.get(setting) for name, setting in settings.items()})
            for stmt in file_branch:
                if isinstance(stmt, ast.Assign):
                    projection.block([stmt], scope)
            projection.block([dispatch], scope)
            plan = tuple(proxy.calls)
            ids.append(plans.setdefault(plan, len(plans)))
        cases.append(ids)
    result["cases"] = cases
    result["prefixes"] = list(prefixes)
    result["variables"] = list(variables)
    result["plans"] = [
        [{"name": name, "args": [dict(kind=kind, index=index, value=value) for kind, index, value in args]}
         for name, args in calls]
        for calls in plans
    ]
    return result


json.dump(parse(sys.stdin.read()), sys.stdout)
