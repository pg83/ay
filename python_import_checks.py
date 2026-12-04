import ast
import sys


def registered(functions, name):
    function = functions.get(name)
    if function:
        for decorator in function.decorator_list:
            target = decorator.func if isinstance(decorator, ast.Call) else decorator
            if isinstance(target, ast.Attribute) and target.attr == "macro" and named(target.value, "ymake"):
                return function
    return functions.get("on" + name.lower())


def named(node, name):
    return isinstance(node, ast.Name) and node.id == name


def method(call, receiver, name):
    return (isinstance(call, ast.Call) and isinstance(call.func, ast.Attribute)
            and call.func.attr == name and named(call.func.value, receiver))


def gets(node, unit, key):
    return method(node, unit, "get") and len(node.args) == 1 and literal(node.args[0], key)


def literal(node, value):
    return isinstance(node, ast.Constant) and node.value == value


def get_equals(node, unit, key, value):
    return (isinstance(node, ast.Compare) and gets(node.left, unit, key) and len(node.ops) == 1
            and isinstance(node.ops[0], ast.Eq) and literal(node.comparators[0], value))


def test_hooks(function):
    if function is None:
        return
    unit = function.args.args[-1].arg
    for stmt in function.body:
        if isinstance(stmt, ast.Expr) and method(stmt.value, unit, "onpeerdir"):
            for peer in ast.literal_eval(stmt.value.args[0]):
                print("peer", peer)
        if not isinstance(stmt, ast.If):
            continue
        if (isinstance(stmt.test, ast.BoolOp) and isinstance(stmt.test.op, ast.And)
                and len(stmt.body) == 1 and isinstance(stmt.body[0], ast.Return)
                and any(get_equals(term, unit, "MODULE_LANG", "PY2") for term in stmt.test.values)
                and any(get_equals(term, unit, "DISABLE_PY2_CHECKS", "yes") for term in stmt.test.values)):
            print("disable_py2")
        if gets(stmt.test, unit, "EXTERNAL_PY_FILES"):
            print("skip_external")
        for call in ast.walk(stmt):
            if method(call, unit, "set_property") and isinstance(call.args[0], ast.List) and literal(call.args[0].elts[0], "DART_DATA"):
                print("dart")


def calls(function, callee):
    if function is None:
        return False
    unit = function.args.args[0].arg
    return any(isinstance(node, ast.Call) and named(node.func, callee) and node.args and named(node.args[0], unit)
               for node in ast.walk(function))


def build_hooks(functions):
    program = functions.get("py_program")
    if program is None:
        return
    unit = program.args.args[0].arg
    if not any(isinstance(stmt, ast.If) and get_equals(stmt.test, unit, "MODULE_TYPE", "PROGRAM")
               and any(isinstance(body, ast.Expr) and method(body.value, unit, "onadd_check_py_imports") for body in stmt.body)
               for stmt in program.body):
        return
    if calls(registered(functions, "PY_SRCS"), "py_program"):
        print("sources")
    if calls(registered(functions, "PY_MAIN"), "py_main") and calls(functions.get("py_main"), "py_program"):
        print("main")
    if calls(registered(functions, "_PY_PROGRAM"), "py_program"):
        print("program")


functions = {node.name: node for node in ast.parse(sys.stdin.buffer.read()).body if isinstance(node, ast.FunctionDef)}
build_hooks(functions)
test_hooks(registered(functions, "ADD_CHECK_PY_IMPORTS"))
