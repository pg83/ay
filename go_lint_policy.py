import ast
import json
import sys


def excluded_prefixes(expression, path):
    if isinstance(expression, ast.BoolOp) and isinstance(expression.op, ast.And):
        return [prefix for term in expression.values for prefix in excluded_prefixes(term, path)]
    if isinstance(expression, ast.Constant) and expression.value is True:
        return []
    match expression:
        case ast.UnaryOp(op=ast.Not(), operand=ast.Call(
            func=ast.Attribute(value=ast.Name(id=receiver), attr="startswith"), args=[arg], keywords=[]
        )) if receiver == path:
            value = ast.literal_eval(arg)
            if isinstance(value, str):
                return [value]
            if isinstance(value, tuple) and all(isinstance(prefix, str) for prefix in value):
                return list(value)
    raise ValueError(f"unsupported need_lint predicate at line {expression.lineno}")


def clears_vet_configs(function):
    unit = function.args.args[0].arg
    paths = set()
    for stmt in function.body:
        match stmt:
            case ast.Assign(
                targets=[ast.Name(id=path)],
                value=ast.Call(func=ast.Attribute(value=ast.Name(id=receiver), attr="path"), args=[], keywords=[]),
            ) if receiver == unit:
                paths.add(path)
        if not isinstance(stmt, ast.If):
            continue
        test = stmt.test
        if isinstance(test, ast.UnaryOp) and isinstance(test.op, ast.Not):
            test, body = test.operand, stmt.body
        else:
            body = stmt.orelse
        match test:
            case ast.Call(func=ast.Name(id="need_lint"), args=[ast.Name(id=path)], keywords=[]) if path in paths:
                for effect in body:
                    match effect:
                        case ast.Expr(value=ast.Call(
                            func=ast.Attribute(value=ast.Name(id=receiver), attr="set"),
                            args=[ast.List(elts=[ast.Constant(value="_GO_VET_LINT_CONFIGS"), ast.Constant(value="")])],
                            keywords=[]
                        )) if unit == receiver:
                            return True
    return False


functions = {
    stmt.name: stmt for stmt in ast.parse(sys.stdin.buffer.read()).body if isinstance(stmt, ast.FunctionDef)
}
need_lint = functions["need_lint"]
predicate, = need_lint.body[1:] if ast.get_docstring(need_lint) is not None else need_lint.body
json.dump({
    "clear_vet": clears_vet_configs(functions["_GO_PROCESS_SRCS"]),
    "prefixes": excluded_prefixes(predicate.value, need_lint.args.args[0].arg),
}, sys.stdout)
