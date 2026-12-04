"""Lower Python plugin functions to source operations without loading the plugin."""

import ast
import base64
import json
import sys


def operation(op, *children, text="", slot=0, symbol=None):
    result = {"op": op, "children": children, "text": text, "slot": slot}
    if symbol is not None:
        result["symbol"] = symbol
    return result


def unsupported(node):
    raise ValueError(f"unsupported callback syntax at line {node.lineno}: {type(node).__name__}")


COMPARISONS = {
    ast.Eq: "eq", ast.NotEq: "ne", ast.Lt: "lt", ast.LtE: "le", ast.Gt: "gt", ast.GtE: "ge",
    ast.In: "in", ast.NotIn: "not_in",
}
class LocalNames(ast.NodeVisitor):
    def __init__(self):
        self.names = {}

    def visit_Name(self, node):
        if isinstance(node.ctx, ast.Store):
            self.names[node.id] = None

    def visit_ExceptHandler(self, node):
        if node.name:
            self.names[node.name] = None
        self.generic_visit(node)

    def visit_comprehension(self, node):
        pass  # comprehension targets have their own slots


def literal(node):
    match node:
        case ast.Constant(value=None):
            return operation("none")
        case ast.Constant(value=bool(value)):
            return operation("bool", slot=int(value))
        case ast.Constant(value=int(value)) if value <= sys.maxsize:
            return operation("int", text=str(value))
        case ast.Constant(value=str(value)):
            return operation("string", text=value)
        case ast.Constant(value=bytes(value)):
            return operation("bytes", text=base64.b64encode(value).decode("ascii"))
        case ast.Tuple(elts=items) | ast.List(elts=items):
            return operation("tuple" if isinstance(node, ast.Tuple) else "list", *map(literal, items))
        case ast.UnaryOp(op=ast.USub(), operand=ast.Constant(value=int(value))) if value <= sys.maxsize + 1:
            return operation("int", text=str(-value))
        case _:
            unsupported(node)


def declaration(node):
    match node:
        case ast.Name(id=name):
            return operation("global", text=name)
        case ast.Attribute(value=owner, attr=name):
            return operation("attribute", declaration(owner), text=name)
        case ast.Call(func=func, args=[], keywords=[]):
            return operation("call", declaration(func))
        case ast.Subscript(value=owner, slice=ast.Tuple(elts=[item, ast.Constant(value=typ)])) if typ is Ellipsis:
            return operation("array_type", declaration(owner), declaration(item))
        case _:
            try:
                return literal(node)
            except ValueError:
                return operation("unavailable")


def signature(fn):
    def parameter(kind, arg, *default):
        typ = declaration(arg.annotation) if arg.annotation is not None else operation("unavailable")
        return operation(kind, typ, *map(declaration, default), text=arg.arg)

    args = fn.args
    positional = args.posonlyargs + args.args
    required = len(positional) - len(args.defaults)
    for i, arg in enumerate(positional):
        defaults = () if i < required else (args.defaults[i - required],)
        yield parameter("positional_parameter", arg, *defaults)
    if args.vararg is not None:
        yield parameter("variadic_parameter", args.vararg)
    for arg, default in zip(args.kwonlyargs, args.kw_defaults):
        yield parameter("keyword_parameter", arg, *((default,) if default is not None else ()))
    if args.kwarg is not None:
        yield operation("unavailable")
    if fn.returns is not None:
        yield operation("return", declaration(fn.returns))


def module_steps(tree):
    number = 0
    for stmt in tree.body:
        match stmt:
            case ast.Import(names=names):
                for alias in names:
                    yield operation("import_module", text=alias.name, symbol=alias.asname or "")
            case ast.ImportFrom(module=module, level=level, names=names):
                for alias in names:
                    if alias.name == "*":
                        yield operation("import_star", text=module or "", slot=level)
                    else:
                        yield operation("import_symbol", operation("global", text=alias.asname or alias.name),
                                        text=module or "", symbol=alias.name, slot=level)
            case ast.FunctionDef(name=name, decorator_list=decorators):
                yield operation("define", operation("block", *map(declaration, decorators)),
                                *(signature(stmt) if decorators else ()), text=name, slot=number)
                number += 1
            case ast.Assign(targets=targets, value=value):
                for target in targets:
                    if isinstance(target, ast.Name):
                        yield operation("bind", declaration(value), text=target.id)
            case ast.AnnAssign(target=ast.Name(id=name), value=value) if value is not None:
                yield operation("bind", declaration(value), text=name)
            case ast.ClassDef(name=name) | ast.AsyncFunctionDef(name=name):
                yield operation("bind", operation("unavailable"), text=name)
            case ast.Delete(targets=targets):
                for target in targets:
                    if isinstance(target, ast.Name):
                        yield operation("delete", text=target.id)


def function_bodies(tree):
    for stmt in tree.body:
        if isinstance(stmt, ast.FunctionDef):
            try:
                yield Function(stmt).lower()
            except ValueError as error:
                yield {"error": str(error)}


class Function:
    def __init__(self, function):
        self.function = function
        self.locals = 0

    def allocate(self, names):
        slots = {name: i for i, name in enumerate(names, self.locals)}
        self.locals += len(slots)
        return slots

    def lower(self):
        params = self.function.args
        if params.kwarg:
            unsupported(self.function)
        positional = params.posonlyargs + params.args
        names = {param.arg: None for param in positional}
        if params.vararg is not None:
            names[params.vararg.arg] = None
        names.update((param.arg, None) for param in params.kwonlyargs)
        visitor = LocalNames()
        for stmt in self.function.body:
            visitor.visit(stmt)
        slots = self.allocate(names | visitor.names)
        body = self.block(self.function.body, slots)
        return {"parameters": len(positional), "variadic": params.vararg is not None,
                "defaults": [self.value(default, {}) for default in params.defaults],
                "keyword_defaults": [self.value(default, {}) if default is not None else operation("unavailable")
                                     for default in params.kw_defaults], "locals": self.locals, "body": body}

    def target(self, node, slots):
        match node:
            case ast.Name(id=name):
                return operation("local", slot=slots[name])
            case ast.Tuple(elts=items) | ast.List(elts=items):
                return operation("unpack", *(self.target(item, slots) for item in items))
            case ast.Starred(value=value):
                return operation("star", self.target(value, slots))
            case ast.Subscript(value=owner, slice=index):
                return operation("index", self.value(owner, slots), self.value(index, slots))
            case _:
                unsupported(node)

    def comprehension(self, item, generators, slots):
        clauses = []
        for gen in generators:
            if gen.is_async:
                unsupported(gen.iter)
            iterable = self.value(gen.iter, slots)
            names = LocalNames()
            names.visit(gen.target)
            slots = slots | self.allocate(names.names)
            clauses.append(operation("for", self.target(gen.target, slots), iterable,
                                     *(self.value(cond, slots) for cond in gen.ifs)))
        return operation("comprehension", self.value(item, slots), *clauses)

    def value(self, node, slots):
        def value(expr):
            return self.value(expr, slots)

        match node:
            case None:
                return operation("none")
            case ast.Constant():
                return literal(node)
            case ast.Name(id=name) if name in slots:
                return operation("local", slot=slots[name])
            case ast.Name(id=name):
                return operation("global", text=name)
            case ast.Attribute(value=owner, attr=name):
                return operation("attribute", value(owner), text=name)
            case ast.Call(func=func, args=args, keywords=[]):
                return operation("call", value(func), *map(value, args))
            case ast.List(elts=items) | ast.Tuple(elts=items):
                return operation("tuple" if isinstance(node, ast.Tuple) else "list", *map(value, items))
            case ast.Set(elts=items):
                return operation("set", *map(value, items))
            case ast.JoinedStr(values=items):
                return operation("join_strings", *map(value, items))
            case ast.FormattedValue(value=expr, conversion=-1, format_spec=None):
                return operation("builtin", value(expr), text="str")
            case ast.Dict(keys=keys, values=items) if all(key is not None for key in keys):
                return operation("dict", *(value(expr) for pair in zip(keys, items) for expr in pair))
            case ast.Starred(value=expr):
                return operation("star", value(expr))
            case ast.Subscript(value=owner, slice=ast.Slice(lower=lo, upper=hi, step=step)):
                return operation("slice", value(owner), value(lo), value(hi), value(step))
            case ast.Subscript(value=owner, slice=index):
                return operation("index", value(owner), value(index))
            case ast.IfExp(test=test, body=yes, orelse=no):
                return operation("choose", value(test), value(yes), value(no))
            case ast.BoolOp(op=op, values=items):
                return operation("or" if isinstance(op, ast.Or) else "and", *map(value, items))
            case ast.UnaryOp(op=ast.Not(), operand=expr):
                return operation("not", value(expr))
            case ast.UnaryOp(op=ast.USub(), operand=expr):
                return operation("negate", value(expr))
            case ast.Compare(left=left, ops=ops, comparators=right) if all(type(op) in COMPARISONS for op in ops):
                return operation("compare", value(left), *(operation(COMPARISONS[type(op)], value(rhs))
                                                           for op, rhs in zip(ops, right)))
            case ast.Compare(left=left, ops=[ast.Is() | ast.IsNot()], comparators=[ast.Constant(value=None)]):
                op = "eq" if isinstance(node.ops[0], ast.Is) else "ne"
                return operation("compare", value(left), operation(op, operation("none")))
            case ast.BinOp(left=left, op=ast.Add(), right=right):
                return operation("add", value(left), value(right))
            case ast.GeneratorExp(elt=item, generators=generators) | ast.ListComp(elt=item, generators=generators):
                loop = self.comprehension(item, generators, slots)
                return loop if isinstance(node, ast.GeneratorExp) else operation("list", operation("star", loop))
        unsupported(node)

    def block(self, statements, slots):
        def value(node):
            return self.value(node, slots)

        def block(body):
            return self.block(body, slots)

        lowered = []
        for stmt in statements:
            match stmt:
                case ast.Assign(targets=targets, value=expr):
                    lowered.append(operation("assign", value(expr), *(self.target(t, slots) for t in targets)))
                case ast.Expr(value=ast.Constant(value=str())) | ast.Pass():
                    pass
                case ast.Expr(value=expr):
                    lowered.append(operation("expression", value(expr)))
                case ast.If(test=test, body=yes, orelse=no):
                    lowered.append(operation("if", value(test), block(yes), block(no)))
                case ast.For(target=target, iter=items, body=body, orelse=[]):
                    lowered.append(operation("for", self.target(target, slots), value(items), block(body)))
                case ast.Return(value=expr):
                    lowered.append(operation("return", value(expr)))
                case ast.Continue():
                    lowered.append(operation("continue"))
                case ast.Break():
                    lowered.append(operation("break"))
                case ast.With(items=[ast.withitem(context_expr=expr, optional_vars=target)], body=body):
                    lowered.append(operation("with", value(expr), self.target(target, slots) if target else operation("none"),
                                             block(body)))
                case ast.Try(body=body, handlers=handlers, orelse=[], finalbody=[]) if all(
                        handler.type is None or isinstance(handler.type, ast.Name) for handler in handlers):
                    lowered.append(operation("try", block(body), *(operation(
                        "except", block(handler.body), text=handler.type.id if handler.type else "Exception",
                        slot=slots[handler.name] + 1 if handler.name else 0) for handler in handlers)))
                case _:
                    unsupported(stmt)
        return operation("block", *lowered)


def extract(data, mode):
    try:
        tree = ast.parse(data)
        if mode == "module":
            return {"steps": list(module_steps(tree))}
        return {"functions": list(function_bodies(tree))}
    except SyntaxError as error:
        return {"error": str(error)}


if sys.argv[1] == "module":
    while size := sys.stdin.buffer.readline():
        print(json.dumps(extract(sys.stdin.buffer.read(int(size)), "module")), flush=True)
else:
    print(json.dumps(extract(sys.stdin.buffer.read(), "functions")))
