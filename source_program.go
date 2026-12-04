package main

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
)

//go:embed source_program.py
var sourceProgramLowerer string

// Bodies are lowered independently of the bindings in any source tree.
type sourceProgram struct {
	Functions []sourceFunction
	Error     string
}

type sourceFunction struct {
	Body            sourceOp
	Defaults        []sourceOp
	KeywordDefaults []sourceOp
	Error           string
	Locals          int
	Parameters      int
	Variadic        bool
}

type sourceOp struct {
	children []sourceOp
	operand  any
	slot     int
	code     sourceOpcode
}

type sourceSyntax struct {
	Op       string
	Text     string
	Symbol   string
	Slot     int
	Children []sourceSyntax
}

type sourceOpcode uint8

const (
	sourceNoFlow sourceOpcode = iota
	sourceConstant
	sourceNone
	sourceBool
	sourceInteger
	sourceString
	sourceBytesOp
	sourceLocal
	sourceListOp
	sourceTupleOp
	sourceDictOp
	sourceIndexOp
	sourceSliceOp
	sourceChoose
	sourceAnd
	sourceOr
	sourceNot
	sourceNegate
	sourceCompareOp
	sourceAddOp
	sourceComprehension
	sourceBuiltin
	sourceGlobal
	sourceAttribute
	sourceCall
	sourceUnavailable
	sourceStar
	sourceUnpack
	sourceAssign
	sourceExpression
	sourceIf
	sourceFor
	sourceWith
	sourceTry
	sourceReturn
	sourceBreak
	sourceContinue
	sourceExcept
	sourceBlock
	sourceEq
	sourceNe
	sourceIn
	sourceNotIn
	sourceLt
	sourceLe
	sourceGt
	sourceGe
	sourceSetOp
	sourceJoinStrings
	sourceImportModule
	sourceImportSymbol
	sourceDefine
	sourceBind
	sourceDelete
	sourcePositionalParameter
	sourceVariadicParameter
	sourceKeywordParameter
	sourceArrayType
	sourceImportStar
)

var sourceOpcodes = map[string]sourceOpcode{
	"none": sourceNone, "bool": sourceBool, "int": sourceInteger, "string": sourceString,
	"bytes": sourceBytesOp, "local": sourceLocal, "list": sourceListOp,
	"tuple": sourceTupleOp, "dict": sourceDictOp, "index": sourceIndexOp, "slice": sourceSliceOp,
	"choose": sourceChoose, "and": sourceAnd, "or": sourceOr, "not": sourceNot, "negate": sourceNegate,
	"compare": sourceCompareOp, "add": sourceAddOp, "comprehension": sourceComprehension,
	"builtin": sourceBuiltin, "global": sourceGlobal, "attribute": sourceAttribute, "call": sourceCall,
	"unavailable": sourceUnavailable,
	"star":        sourceStar, "unpack": sourceUnpack, "assign": sourceAssign, "expression": sourceExpression,
	"if": sourceIf, "for": sourceFor, "with": sourceWith, "try": sourceTry, "return": sourceReturn,
	"break": sourceBreak, "continue": sourceContinue, "except": sourceExcept, "block": sourceBlock,
	"eq": sourceEq, "ne": sourceNe, "in": sourceIn, "not_in": sourceNotIn,
	"lt": sourceLt, "le": sourceLe, "gt": sourceGt, "ge": sourceGe,
	"set": sourceSetOp, "join_strings": sourceJoinStrings,
	"import_module": sourceImportModule, "import_symbol": sourceImportSymbol, "import_star": sourceImportStar,
	"define": sourceDefine,
	"bind":   sourceBind, "delete": sourceDelete, "positional_parameter": sourcePositionalParameter,
	"variadic_parameter": sourceVariadicParameter, "keyword_parameter": sourceKeywordParameter, "array_type": sourceArrayType,
}

var sourcePluginProgramFact = newFact("python-plugin-source-program", 2, lowerSourceProgram, readSourceProgram)

func sourceParserCommand(mode string) *exec.Cmd {
	cmd := exec.Command("python3", "-IBS", "-c", sourceProgramLowerer, mode)
	cmd.Args[0] = cmd.Path

	cmd.Env = []string{}

	return cmd
}

func lowerSourceProgram(_ string, data [][]byte, w *FactWriter) {
	cmd := sourceParserCommand("functions")
	cmd.Stdin = bytes.NewReader(concatChunks(data))

	out, err := cmd.Output()

	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("lowering Python plugin: %s", bytes.TrimSpace(exit.Stderr))
	}

	throw(err)

	var program struct {
		Error     string
		Functions []struct {
			Error           string
			Body            sourceSyntax
			Defaults        []sourceSyntax
			KeywordDefaults []sourceSyntax `json:"keyword_defaults"`
			Locals          int
			Parameters      int
			Variadic        bool
		}
	}

	throw(json.Unmarshal(out, &program))
	w.text(program.Error)
	w.int(uint32(len(program.Functions)))

	for _, fn := range program.Functions {
		w.text(fn.Error)

		if fn.Error != "" {
			continue
		}

		w.int(uint32(fn.Locals))
		w.int(uint32(fn.Parameters))
		w.flag(fn.Variadic)
		writeSourceSyntax(w, fn.Defaults)
		writeSourceSyntax(w, fn.KeywordDefaults)
		fn.Body.write(w)
	}
}

func writeSourceSyntax(w *FactWriter, ops []sourceSyntax) {
	w.int(uint32(len(ops)))

	for _, op := range ops {
		op.write(w)
	}
}

func (op sourceSyntax) write(w *FactWriter) {
	code, ok := sourceOpcodes[op.Op]

	if !ok {
		throwFmt("unknown source operation %s", op.Op)
	}

	w.int(uint32(code))

	switch code {
	case sourceString, sourceInteger, sourceBytesOp, sourceBuiltin, sourceExcept,
		sourceGlobal, sourceAttribute, sourceDefine, sourceBind, sourceDelete,
		sourcePositionalParameter, sourceVariadicParameter, sourceKeywordParameter, sourceImportStar:
		w.text(op.Text)
	case sourceImportModule, sourceImportSymbol:
		w.text(op.Text)
		w.text(op.Symbol)
	}

	switch code {
	case sourceBool, sourceLocal, sourceExcept, sourceDefine, sourceImportSymbol, sourceImportStar:
		w.int(uint32(op.Slot))
	}

	writeSourceSyntax(w, op.Children)
}

func readSourceOps(r *FactReader, n uint32) []sourceOp {
	if n == 0 {
		return nil
	}

	ops := make([]sourceOp, n)

	for i := range ops {
		ops[i] = readSourceOp(r)
	}

	return ops
}

func readSourceOp(r *FactReader) sourceOp {
	op := sourceOp{code: sourceOpcode(r.int())}

	switch op.code {
	case sourceNone:
		op.code = sourceConstant
	case sourceBool:
		op.code, op.operand = sourceConstant, r.int() != 0
	case sourceInteger:
		op.code, op.operand = sourceConstant, throw2(strconv.Atoi(r.text()))
	case sourceString:
		op.code, op.operand = sourceConstant, r.text()
	case sourceBytesOp:
		op.code, op.operand = sourceConstant, sourceByteString(throw2(base64.StdEncoding.DecodeString(r.text())))
	case sourceBuiltin:
		op.operand = r.text()
	case sourceGlobal, sourceAttribute, sourceBind, sourceDelete, sourcePositionalParameter,
		sourceVariadicParameter, sourceKeywordParameter:
		op.operand = r.str()
	case sourceImportModule:
		op.operand = sourceImport{module: r.text(), alias: r.str()}
	case sourceImportSymbol:
		op.operand, op.slot = sourceImport{module: r.text(), alias: r.str()}, int(r.int())
	case sourceImportStar:
		op.operand, op.slot = r.text(), int(r.int())
	case sourceDefine:
		op.operand, op.slot = r.str(), int(r.int())
	case sourceExcept:
		op.operand, op.slot = r.text(), int(r.int())
	case sourceLocal:
		op.slot = int(r.int())
	}

	op.children = readSourceOps(r, r.int())

	if op.code == sourceTupleOp {
		for i := range op.children {
			if op.children[i].code != sourceConstant {
				return op
			}
		}

		// A tuple of literals can be shared by every invocation.
		items := make(sourceTuple, len(op.children))

		for i := range items {
			items[i] = op.children[i].operand
		}

		return sourceOp{code: sourceConstant, operand: &items}
	}

	return op
}

func readSourceProgram(r *FactReader, _ string) *sourceProgram {
	message, count := r.text(), r.int()
	p := &sourceProgram{Error: message, Functions: make([]sourceFunction, count)}

	for i := range p.Functions {
		fn := &p.Functions[i]

		fn.Error = r.text()

		if fn.Error != "" {
			continue
		}

		fn.Locals, fn.Parameters, fn.Variadic = int(r.int()), int(r.int()), r.int() != 0
		fn.Defaults = readSourceOps(r, r.int())
		fn.KeywordDefaults = readSourceOps(r, r.int())
		fn.Body = readSourceOp(r)
	}

	return p
}

type sourceProgramHost interface {
	unitPath() string
	resolveArcPath(string) string
	resolvePath(string) string
	report(string)
	submit(string, []any)
}

type sourceDocumentHost interface {
	openSource(string) sourceStream
	loadJSON(sourceStream) *sourceJSONDocument
}

type sourceVariableHost interface {
	getVariable(string) any
	setVariable(string, string)
}

type sourceUnit struct{}
type sourceStream STR
type sourceByteString string

type sourceFrame struct {
	fs      *Tree
	module  *sourceModule
	host    sourceProgramHost
	runtime *sourceRuntime
	locals  []any
	depth   int
}

// Values and locals can outlive a helper call. The invocation owns their
// storage until the callback has finished submitting its actions.
type sourceRuntime struct {
	operands SliceScratchPool[any]
	values   BumpAllocator[any]
	lists    BumpAllocator[sourceList]
	tuples   BumpAllocator[sourceTuple]
	dicts    BumpAllocator[sourceDict]
}

func (r *sourceRuntime) slots(n int) []any {
	if n == 0 {
		return nil
	}

	values := r.values.alloc(n)[:n:n]
	r.values.commit(n)

	return values
}

func (r *sourceRuntime) list(items []any) *sourceList {
	list := r.lists.one()
	list.items = items

	return list
}

func (r *sourceRuntime) tuple(items []any) *sourceTuple {
	tuple := r.tuples.one()
	*tuple = items

	return tuple
}

type sourceFlow struct {
	kind  sourceOpcode
	value any
}

func (cb *registeredSourceCallback) run(fs *Tree, host sourceProgramHost, args []ANY) (failure string) {
	defer func() {
		if ex := recover(); ex != nil {
			switch fault := ex.(type) {
			case sourceFault:
				failure = fault.repr
			case sourceUnsupportedOperation:
				failure = "NotImplementedError(" + pyRepr(string(fault)) + ")"
			default:
				panic(ex)
			}
		}
	}()

	runtime := sourceRuntime{
		operands: newSliceScratchPool[any](2),
		values:   BumpAllocator[any]{next: 16},
		lists:    BumpAllocator[sourceList]{next: 4},
		tuples:   BumpAllocator[sourceTuple]{next: 4},
		dicts:    BumpAllocator[sourceDict]{next: 2},
	}
	f := sourceFrame{fs: fs, module: cb.function.module, host: host, runtime: &runtime}
	words, keywords, failure := cb.bind(&runtime, args)
	if failure == "" {
		f.call(cb.function.index, words, keywords)
	}

	return failure
}

func (f *sourceFrame) call(id int, args, keywords []any) any {
	if f.depth >= 1000 {
		raiseSource("RecursionError", "maximum recursion depth exceeded")
	}

	program := f.module.loadProgram(f.fs)
	if program.Error != "" {
		raiseSource("ImportError", program.Error)
	}

	fn := &program.Functions[id]

	if fn.Error != "" {
		raiseSource("NotImplementedError", fn.Error)
	}

	scope := sourceFrame{fs: f.fs, module: f.module, host: f.host, runtime: f.runtime,
		locals: f.runtime.slots(fn.Locals), depth: f.depth + 1}
	n := fn.Parameters

	if len(args) < n-len(fn.Defaults) || len(args) > n && !fn.Variadic {
		raiseSource("TypeError", "wrong number of arguments to source helper")
	}

	copy(scope.locals[:n], args)

	for i := len(args); i < n; i++ {
		scope.locals[i] = f.value(fn.Defaults[i-n+len(fn.Defaults)])
	}

	if fn.Variadic {
		scope.locals[n] = f.runtime.tuple(args[min(n, len(args)):])
		n++
	}

	if keywords != nil {
		copy(scope.locals[n:], keywords)
	} else {
		for i, value := range fn.KeywordDefaults {
			scope.locals[n+i] = f.value(value)
		}
	}

	return scope.block(fn.Body).value
}

func (f *sourceFrame) arguments(dst []any, ops []sourceOp) []any {
	for _, op := range ops {
		if op.code == sourceStar {
			dst = appendSourceValues(dst, f.value(op.children[0]))
		} else {
			dst = append(dst, f.value(op))
		}
	}

	return dst
}

func appendSourceMacroArgs(dst []ANY, args []any) []ANY {
	for _, arg := range args {
		dst = appendSourceMacroArg(dst, arg)
	}

	return dst
}

func appendSourceMacroArg(dst []ANY, arg any) []ANY {
	switch arg := arg.(type) {
	case string:
		return append(dst, internAny(arg))
	case *STR:
		return append(dst, canonicalANY(arg.any()))
	case *ANY:
		return append(dst, canonicalANY(*arg))
	case *sourceList:
		for i := range arg.len() {
			dst = appendSourceMacroArg(dst, arg.at(i))
		}
	case *sourceTuple:
		return appendSourceMacroArgs(dst, *arg)
	default:
		raiseSource("TypeError", "expected string macro operands")
	}

	return dst
}

func (f *sourceFrame) value(op sourceOp) any {
	c := op.children

	switch op.code {
	case sourceConstant:
		return op.operand
	case sourceUnavailable:
		raiseSource("NameError", "unavailable source value")
	case sourceGlobal:
		name := op.operand.(STR)
		value := f.module.lookup(name)

		if _, missing := value.(unavailableSourceValue); missing {
			raiseSource("NameError", "unavailable source name "+name.string())
		}

		return value
	case sourceAttribute:
		owner, name := f.value(c[0]), op.operand.(STR)
		if opaque, ok := owner.(sourceOpaqueValue); ok {
			opaque.unsupported("accessing " + name.string() + " on")
		}
		value := sourceMember(owner, name)
		if _, missing := value.(unavailableSourceValue); missing {
			raiseSource("AttributeError", "unavailable source attribute "+name.string())
		}
		return value
	case sourceLocal:
		return f.locals[op.slot]
	case sourceListOp, sourceTupleOp:
		values := f.arguments(f.runtime.slots(len(c))[:0], c)

		if op.code == sourceTupleOp {
			return f.runtime.tuple(values)
		}

		return f.runtime.list(values)
	case sourceDictOp:
		value := f.runtime.dicts.one()

		for i := 0; i < len(c); i += 2 {
			value.set(f.value(c[i]), f.value(c[i+1]))
		}

		return value
	case sourceSetOp:
		value := make(sourceSet, len(c))

		for _, child := range c {
			value[sourceKey(f.value(child))] = struct{}{}
		}

		return value
	case sourceJoinStrings:
		var text strings.Builder

		for _, child := range c {
			text.WriteString(sourceText(f.value(child)))
		}

		return text.String()
	case sourceIndexOp:
		return sourceIndex(f.value(c[0]), f.value(c[1]))
	case sourceSliceOp:
		return f.runtime.slice(f.value(c[0]), f.value(c[1]), f.value(c[2]), f.value(c[3]))
	case sourceChoose:
		if sourceTruth(f.value(c[0])) {
			return f.value(c[1])
		}

		return f.value(c[2])
	case sourceAnd, sourceOr:
		var result any

		for _, child := range c {
			result = f.value(child)

			if sourceTruth(result) == (op.code == sourceOr) {
				break
			}
		}

		return result
	case sourceNot:
		return !sourceTruth(f.value(c[0]))
	case sourceNegate:
		return -sourceInt(f.value(c[0]))
	case sourceCompareOp:
		left := f.value(c[0])

		for _, test := range c[1:] {
			right := f.value(test.children[0])

			if !sourceCompare(test.code, left, right) {
				return false
			}

			left = right
		}

		return true
	case sourceAddOp:
		return f.runtime.add(f.value(c[0]), f.value(c[1]))
	case sourceComprehension:
		// Python evaluates the outer iterable at generator construction.
		first := f.value(c[1].children[1])

		return sourceIterator(func(yield func(any) bool) {
			f.comprehension(c[0], c[1:], first, yield)
		})
	case sourceBuiltin:
		return f.invoke(sourceBuiltinValue(internStr(op.operand.(string))), c)
	case sourceCall:
		return f.invoke(f.value(c[0]), c[1:])
	}

	throwFmt("unknown source operation %d", op.code)

	return nil
}

func (f *sourceFrame) comprehension(item sourceOp, clauses []sourceOp, iterable any, yield func(any) bool) bool {
	c := clauses[0].children

next:
	for value := range sourceValues(iterable) {
		f.bind(c[0], value)

		for _, filter := range c[2:] {
			if !sourceTruth(f.value(filter)) {
				continue next
			}
		}

		if len(clauses) == 1 {
			if !yield(f.value(item)) {
				return false
			}
		} else if !f.comprehension(item, clauses[1:], f.value(clauses[1].children[1]), yield) {
			return false
		}
	}

	return true
}

func (f *sourceFrame) bind(target sourceOp, value any) {
	switch target.code {
	case sourceLocal:
		f.locals[target.slot] = value

		return
	case sourceIndexOp:
		owner, ok := f.value(target.children[0]).(*sourceDict)
		if !ok {
			raiseSource("TypeError", "item assignment requires a dictionary")
		}

		owner.set(f.value(target.children[1]), value)

		return
	}

	children := target.children
	values, borrowed := sourceSequence(value)

	if !borrowed {
		values = appendSourceValues(nil, value)
	}

	n := len(children)

	for i, child := range children {
		if child.code == sourceStar {
			if len(values) < n-1 {
				raiseSource("ValueError", "not enough values to unpack")
			}

			for j := 0; j < i; j++ {
				f.bind(children[j], values[j])
			}

			end := len(values) - (n - 1 - i)
			items := f.runtime.slots(end - i)
			copy(items, values[i:end])
			f.bind(child.children[0], f.runtime.list(items))

			for j := i + 1; j < n; j++ {
				f.bind(children[j], values[end+j-i-1])
			}

			return
		}
	}

	if len(values) != n {
		raiseSource("ValueError", "wrong number of values to unpack")
	}

	for i, child := range children {
		f.bind(child, values[i])
	}
}

func (f *sourceFrame) block(block sourceOp) sourceFlow {
	for _, op := range block.children {
		c := op.children
		var flow sourceFlow

		switch op.code {
		case sourceAssign:
			value := f.value(c[0])

			for _, target := range c[1:] {
				f.bind(target, value)
			}
		case sourceExpression:
			f.value(c[0])
		case sourceIf:
			branch := c[2]

			if sourceTruth(f.value(c[0])) {
				branch = c[1]
			}

			flow = f.block(branch)
		case sourceFor:
			flow = f.loop(c)
		case sourceWith:
			stream, ok := f.value(c[0]).(sourceStream)

			if !ok {
				raiseSource("TypeError", "with requires a source stream")
			}

			if c[1].code != sourceConstant {
				f.bind(c[1], stream)
			}

			flow = f.block(c[2])
		case sourceTry:
			flow = f.try(c)
		case sourceReturn:
			return sourceFlow{kind: sourceReturn, value: f.value(c[0])}
		case sourceBreak, sourceContinue:
			return sourceFlow{kind: op.code}
		default:
			throwFmt("unknown source statement %d", op.code)
		}

		if flow.kind != sourceNoFlow {
			return flow
		}
	}

	return sourceFlow{}
}

func (f *sourceFrame) loop(ops []sourceOp) sourceFlow {
	for value := range sourceValues(f.value(ops[1])) {
		f.bind(ops[0], value)
		step := f.block(ops[2])

		switch step.kind {
		case sourceBreak:
			return sourceFlow{}
		case sourceReturn:
			return step
		}
	}

	return sourceFlow{}
}

func (f *sourceFrame) try(ops []sourceOp) (flow sourceFlow) {
	defer func() {
		if ex := recover(); ex != nil {
			if fault, ok := ex.(sourceFault); ok {
				for _, handler := range ops[1:] {
					if kind := handler.operand.(string); kind == "Exception" || kind == fault.kind {
						if handler.slot != 0 {
							f.locals[handler.slot-1] = fault
						}

						flow = f.block(handler.children[0])

						return
					}
				}
			}

			panic(ex)
		}
	}()

	return f.block(ops[0])
}
