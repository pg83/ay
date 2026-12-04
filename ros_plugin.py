import ast
import json
import sys


def attribute(node, owner, name):
    return isinstance(node, ast.Attribute) and node.attr == name and isinstance(node.value, ast.Name) and node.value.id == owner


def comparison(test, op):
    if isinstance(test, ast.Compare) and len(test.ops) == 1 and isinstance(test.ops[0], op):
        value = test.comparators[0]
        if isinstance(value, ast.Constant) and isinstance(value.value, str):
            return test.left, value.value
    return None, ""


def configure_error(statements):
    for stmt in statements:
        if isinstance(stmt, ast.Expr) and isinstance(stmt.value, ast.Call):
            call = stmt.value
            if attribute(call.func, "ymake", "report_configure_error") and len(call.args) == 1:
                value = call.args[0]
                if isinstance(value, ast.Constant) and isinstance(value.value, str):
                    return value.value
    return ""


def reaches_split_command(statements, functions, unit, visited):
    def is_split_method(ref):
        return attribute(ref, unit, "on_ros_generate_file") or attribute(ref, unit, "on_ros_generate_global_file")

    commands = {stmt.targets[0].id for stmt in statements if isinstance(stmt, ast.Assign)
                and len(stmt.targets) == 1 and isinstance(stmt.targets[0], ast.Name)
                and any(is_split_method(ref) for ref in ast.walk(stmt.value))}
    for stmt in statements:
        for call in (node for node in ast.walk(stmt) if isinstance(node, ast.Call)):
            if is_split_method(call.func):
                return True
            if not isinstance(call.func, ast.Name):
                continue
            if call.func.id in commands:
                return True
            if not call.args or not isinstance(call.args[0], ast.Name) or call.args[0].id != unit:
                continue
            func = functions.get(call.func.id)
            if func is not None and func.name not in visited and func.args.args:
                visited.add(func.name)
                if reaches_split_command(func.body, functions, func.args.args[0].arg, visited):
                    return True
    return False


def branches(stmt):
    while isinstance(stmt, ast.If):
        yield stmt
        stmt = stmt.orelse[0] if len(stmt.orelse) == 1 else None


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
    flags = {}
    result = {"registered": True}
    for stmt in loop.body:
        for branch in branches(stmt):
            test = branch.test
            left, keyword = comparison(test, ast.Eq)
            if isinstance(left, ast.Name) and left.id == token:
                for assignment in branch.body:
                    if (isinstance(assignment, ast.Assign) and len(assignment.targets) == 1
                            and isinstance(assignment.targets[0], ast.Name)
                            and isinstance(assignment.value, ast.Constant) and assignment.value.value is True):
                        flags[assignment.targets[0].id] = keyword
            elif (isinstance(test, ast.Call) and attribute(test.func, token, "endswith") and len(test.args) == 1
                  and isinstance(test.args[0], ast.Constant) and test.args[0].value == ".srv"
                  and not any(isinstance(item, (ast.Continue, ast.Return, ast.Raise)) for item in branch.body)):
                result["services"] = True
                for check in branch.body:
                    if isinstance(check, ast.If) and isinstance(check.test, ast.Name) and flags.get(check.test.id) == "ZERO_COPY":
                        result["service_error"] = configure_error(check.body)
            elif (isinstance(left, ast.Call) and attribute(left.func, unit, "get") and len(left.args) == 1
                  and isinstance(left.args[0], ast.Constant) and isinstance(left.args[0].value, str)
                  and reaches_split_command(branch.body, functions, unit, set())):
                result["split_variable"], result["split_value"] = left.args[0].value, keyword

    # The converter modifier is the flag checked together with ZERO_COPY.
    for stmt in loop.body:
        if not isinstance(stmt, ast.If) or not isinstance(stmt.test, ast.BoolOp) or not isinstance(stmt.test.op, ast.And):
            continue
        checks = stmt.test.values
        if not any(isinstance(check, ast.UnaryOp) and isinstance(check.op, ast.Not)
                   and isinstance(check.operand, ast.Name) and flags.get(check.operand.id) == "ZERO_COPY" for check in checks):
            continue
        for check in checks:
            if not isinstance(check, ast.Name) or check.id not in flags:
                continue
            result["converter_keyword"] = flags[check.id]
            result["converter_requires_zero_copy"] = configure_error(stmt.body)
            for after in entry.body[entry.body.index(loop) + 1:]:
                if isinstance(after, ast.If) and isinstance(after.test, ast.Name) and after.test.id == check.id:
                    result["converter_requires_source"] = configure_error(after.body)
                    break
    return result


json.dump(parse(sys.stdin.read()), sys.stdout)
