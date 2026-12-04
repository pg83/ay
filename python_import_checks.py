"""Project the registered Python import callbacks onto guards and graph effects."""

import ast
import json
import sys


def dotted(node):
    if isinstance(node, ast.Name):
        return node.id
    if isinstance(node, ast.Attribute):
        return f"{dotted(node.value)}.{node.attr}"
    return ""


def expr(op, *args, value=""):
    return {"op": op, "args": args, "value": value}


TRUE = expr("true")
FALSE = expr("false")
RECORD = expr("record")
DATA = expr("data")


def conjunction(*terms):
    if FALSE in terms:
        return FALSE
    terms = [term for term in terms if term != TRUE]
    if not terms:
        return TRUE
    return terms[0] if len(terms) == 1 else expr("and", *terms)


def negate(term):
    if term == TRUE:
        return FALSE
    if term == FALSE:
        return TRUE
    if term["op"] == "text":
        return FALSE if term["value"] else TRUE
    if term["op"] == "not":
        return term["args"][0]
    return expr("not", term)


def choice(test, yes, no):
    if test == TRUE or yes == no:
        return yes
    if test == FALSE:
        return no
    if yes == TRUE and no == FALSE:
        return test
    if yes == FALSE and no == TRUE:
        return negate(test)
    return expr("if", test, yes, no)


def unknown(node):
    return expr("unsupported", value=ast.unparse(node))


def registered_macros(body):
    decorators = set()
    for stmt in body:
        if isinstance(stmt, ast.Import):
            decorators.update(f"{alias.asname or alias.name}.macro" for alias in stmt.names if alias.name == "ymake")
        if isinstance(stmt, ast.ImportFrom) and stmt.level == 0 and stmt.module == "ymake":
            decorators.update(alias.asname or alias.name for alias in stmt.names if alias.name == "macro")
        if isinstance(stmt, ast.FunctionDef):
            for decorator in stmt.decorator_list:
                target = decorator.func if isinstance(decorator, ast.Call) else decorator
                if dotted(target) in decorators:
                    yield stmt


class Projection:
    def __init__(self, functions, *, build):
        self.functions = functions
        self.build = build
        self.actions = []

    def value(self, node, unit, bindings, helpers=()):
        def read(child):
            return self.value(child, unit, bindings, helpers)

        match node:
            case ast.Constant(value=None):
                return expr("none")
            case ast.Constant(value=True):
                return TRUE
            case ast.Constant(value=False):
                return FALSE
            case ast.Constant(value=str(text)):
                return expr("text", value=text)
            case ast.Name(id=name):
                return bindings[name] if name in bindings else unknown(node)
            case ast.Call(func=ast.Attribute(value=ast.Name(id=receiver), attr=method),
                          args=[ast.Constant(value=str(name))], keywords=[]) if receiver == unit and method in ("get", "get_nosubst"):
                return expr("get", value=name)
            case ast.Call(func=ast.Attribute(value=value, attr="strip"), args=[], keywords=[]):
                return expr("strip", read(value))
            case ast.Call(func=ast.Name(id=name), args=[ast.Name(id=receiver)], keywords=[]) if receiver == unit:
                helper = self.functions.get(name)
                if helper and name not in helpers and len(helper.body) == 1 and isinstance(helper.body[0], ast.Return):
                    return self.value(helper.body[0].value, helper.args.args[0].arg, {}, (*helpers, name))
            case ast.UnaryOp(op=ast.Not(), operand=operand):
                return negate(read(operand))
            case ast.BoolOp(op=op, values=values):
                return expr("and" if isinstance(op, ast.And) else "or", *map(read, values))
            case ast.IfExp(test=test, body=yes, orelse=no):
                return choice(read(test), read(yes), read(no))
            case ast.Compare(left=left, ops=[op], comparators=[right]):
                if isinstance(op, (ast.Eq, ast.NotEq, ast.Is, ast.IsNot)):
                    check = expr("equal", read(left), read(right))
                    return negate(check) if isinstance(op, (ast.NotEq, ast.IsNot)) else check
                if isinstance(op, (ast.In, ast.NotIn)) and isinstance(right, (ast.Tuple, ast.List, ast.Set)):
                    check = expr("in", read(left), *map(read, right.elts))
                    return negate(check) if isinstance(op, ast.NotIn) else check

        return unknown(node)

    def effect(self, op, guard, peers=()):
        if guard != FALSE:
            self.actions.append({"op": op, "when": guard, "peers": peers})

    def call(self, node, unit, bindings, guard, stack):
        if not isinstance(node, ast.Call):
            return
        target = dotted(node.func)
        if self.build:
            if target == unit + ".onadd_check_py_imports":
                self.effect("request", guard)
            elif node.args and dotted(node.args[0]) == unit and isinstance(node.func, ast.Name):
                helper = self.functions.get(target)
                if helper and target not in stack:
                    args = {arg.arg: self.value(value, unit, bindings)
                            for arg, value in zip(helper.args.args[1:], node.args[1:])}
                    self.block(helper.body, helper.args.args[0].arg, args, guard, (*stack, target))
        elif target == unit + ".onpeerdir":
            self.effect("peer", guard, ast.literal_eval(node.args[0]))
        elif target == unit + ".set_property":
            prop = node.args[0]
            if isinstance(prop, (ast.List, ast.Tuple)) and isinstance(prop.elts[0], ast.Constant) and prop.elts[0].value == "DART_DATA":
                self.effect("dart", conjunction(guard, self.value(prop.elts[1], unit, bindings)))

    def assignment(self, target, node, unit, bindings, guard):
        if isinstance(target, ast.Name):
            value = self.value(node, unit, bindings)
            if not self.build and isinstance(node, ast.Call):
                if dotted(node.func) in ("create_dart_record", "df.create_dart_record"):
                    self.effect("record", guard)
                    value = RECORD
                elif dotted(node.func) == "dump_test":
                    self.effect("dump", conjunction(guard, self.value(node.args[1], unit, bindings)))
                    value = DATA
            bindings[target.id] = value
        elif (not self.build and isinstance(target, ast.Subscript)
              and dotted(target.slice) == "df.SkipTest.KEY" and self.value(target.value, unit, bindings) == RECORD):
            value = self.value(node, unit, bindings)
            self.effect("skip", conjunction(guard, value))
            self.effect("unskip", conjunction(guard, negate(value)))

    def block(self, statements, unit, bindings, entry, stack):
        # Track paths that reach each effect. A helper's return only narrows
        # the effects inside that helper.
        live = TRUE
        for stmt in statements:
            guard = conjunction(entry, live)
            if guard == FALSE:
                break
            match stmt:
                case ast.If(test=test, body=yes, orelse=no):
                    condition = self.value(test, unit, bindings)
                    if condition in (TRUE, FALSE):
                        selected = yes if condition == TRUE else no
                        live = conjunction(live, self.block(selected, unit, bindings, guard, stack))
                        continue
                    yes_vars, no_vars = bindings.copy(), bindings.copy()
                    then = self.block(yes, unit, yes_vars, conjunction(guard, condition), stack)
                    otherwise = self.block(no, unit, no_vars, conjunction(guard, negate(condition)), stack)
                    for name in yes_vars.keys() & no_vars.keys():
                        bindings[name] = choice(condition, yes_vars[name], no_vars[name])
                    live = conjunction(live, choice(condition, then, otherwise))
                case ast.Assign(targets=[target], value=value):
                    self.assignment(target, value, unit, bindings, guard)
                case ast.Expr(value=value):
                    self.call(value, unit, bindings, guard, stack)
                case ast.Return(value=value):
                    self.call(value, unit, bindings, guard, stack)
                    return FALSE
        return live

    def macro(self, function):
        if function:
            unit = next(arg.arg for arg in function.args.args if dotted(arg.annotation).split(".")[-1] == "Unit")
            self.block(function.body, unit, {}, TRUE, (function.name,))
        return self.actions


body = ast.parse(sys.stdin.buffer.read()).body
functions = {node.name: node for node in body if isinstance(node, ast.FunctionDef)}
registered = {}
for function in registered_macros(body):
    registered.setdefault(function.name, function)

requests = []
for name in ("PY_SRCS", "PY_MAIN", "_PY_PROGRAM"):
    actions = Projection(functions, build=True).macro(registered.get(name))
    if len(actions) == 1:
        requests.append(actions[0]["when"])
    else:
        requests.append(expr("or", *(action["when"] for action in actions)) if actions else FALSE)
actions = Projection(functions, build=False).macro(registered.get("ADD_CHECK_PY_IMPORTS"))
print(json.dumps({"requests": requests, "actions": actions}))
