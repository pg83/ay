package main

import (
	"slices"
	"strings"
	"unicode"
)

var literalCompilerFlagMemo TwoBitSet

var compilerFlagsIdentityLast struct {
	args []ANY
	id   STR
}

const (
	compilerFlagsCommon CompilerFlagKind = iota
	compilerFlagsCxx
	compilerFlagsCOnly
)

type CompilerFlagValue struct {
	Resources []STR
	Name      STR
	Args      []ANY
}

type CompilerFlagKind uint8

func (r *ModuleEmitResult) compilerFlagValues(kind CompilerFlagKind) []CompilerFlagValue {
	switch kind {
	case compilerFlagsCommon:
		return r.CFlagsGlobal
	case compilerFlagsCxx:
		return r.CXXFlagsGlobal
	default:
		return r.COnlyFlagsGlobal
	}
}

func (e *EmitContext) compilerFlagExports(seen *DeDuper, peers []ResolvedPeer, kind CompilerFlagKind, capacity int, own, flat []ANY) ([]CompilerFlagValue, []ANY) {
	if capacity == 0 && len(own) == 0 {
		return nil, flat
	}

	values := e.ctx.na.compilerFlags.alloc(capacity + 1)[:0]

	seen.reset()

	for _, peer := range peers {
		for _, value := range peer.result.compilerFlagValues(kind) {
			if seen.addStable(uint32(value.Name)) {
				values = append(values, value)
				flat = append(flat, value.Args...)
			}
		}
	}

	if len(own) > 0 {
		values = append(values, e.compilerFlagValue(own, kind))
	}

	e.ctx.na.compilerFlags.commit(len(values))

	return values[:len(values):len(values)], flat
}

func (e *EmitContext) compilerFlagValue(args []ANY, kind CompilerFlagKind) CompilerFlagValue {
	value := compilerCommandFlags(args, Environment{s: &e.frame.ifEnv})

	value.Args = e.ctx.argSlices.internCopy(value.Args)
	value.Resources = resourceKeyUnion(value.Resources, e.d.compilerFlagUses[kind].Global)

	return value
}

func (e *EmitContext) ownCompilerFlagValues(args []ANY, kind CompilerFlagKind) []CompilerFlagValue {
	if len(args) == 0 {
		return nil
	}

	return e.ctx.na.compilerFlags.list(e.compilerFlagValue(args, kind))
}

func compilerFlagsIdentity(args []ANY) STR {
	last := &compilerFlagsIdentityLast

	if last.id != 0 && slices.Equal(last.args, args) {
		return last.id
	}

	last.id, last.args = internAnyWords(args), append(last.args[:0], args...)

	return last.id
}

func compilerCommandFlags(args []ANY, env Environment) CompilerFlagValue {
	identity := compilerFlagsIdentity(args)

	if !slices.ContainsFunc(args, compilerFlagExpands) {
		return CompilerFlagValue{Name: identity, Args: args}
	}

	var resources []STR

	parentUses := env.resourceUses

	env.resourceUses = &resources

	key := expansionKey(uint32(identity), expansionCompilerFlags)
	words, ok := expansionMemo.find(key, env)

	if !ok {
		values, name := compilerFlagExpression(identity.string(), env, compilerFlagExpanding[:0])

		words = append(append(make([]ANY, 0, len(values)+1), name.any()), values...)

		expansionMemo.endRetained(key, words...)
	}

	if parentUses != nil {
		*parentUses = resourceKeyUnion(*parentUses, resources)
	}

	return CompilerFlagValue{Name: words[0].str(), Args: words[1:len(words):len(words)], Resources: resources}
}

func compilerFlagExpands(arg ANY) bool {
	text := arg.relOrSelf().string()

	return arg.vfs() != 0 || strings.ContainsAny(text, "$\\\"'&") || strings.ContainsFunc(text, unicode.IsSpace)
}

func ownCompilerFlagArgs(values []CompilerFlagValue, own []ANY) []ANY {
	if len(own) == 0 {
		return nil
	}

	return values[len(values)-1].Args
}

type CompilerFlagResourceUses struct {
	Global  []STR
	Private []STR
}

type compilerFlagResourceOrigin struct {
	key   STR
	track SourceTextTracker
}

func literalCompilerFlag(arg ANY) bool {
	id := arg.str()

	if state := literalCompilerFlagMemo.get(uint32(id)); state != 0 {
		return state == 1
	}

	text := id.string()
	literal := text != "" && !strings.ContainsAny(text, "$ \t\r\n\\\"'&;")
	state := uint8(2)

	if literal {
		state = 1
	}

	literalCompilerFlagMemo.set(uint32(id), state)

	return literal
}

func appendLiteralCompilerFlags(args []ANY, env Environment, name string, allGlobal bool, global, own []ANY, export func([]ANY) bool) ([]ANY, []ANY) {
	globalStart, ownStart := len(global), len(own)
	nextGlobal := false

	for _, arg := range args {
		if arg == kwGLOBAL.any() {
			nextGlobal = true

			continue
		}

		if allGlobal || nextGlobal {
			global = append(global, arg)
		} else {
			own = append(own, arg)
		}

		nextGlobal = false
	}

	if len(own) > ownStart {
		appendMacroEnvSTR(env, name, internAnyWords(own[ownStart:]))
	}

	if len(global) == globalStart {
		return global, own
	}

	if !export(global[globalStart:]) {
		return global[:globalStart], own
	}

	appendMacroEnvSTR(env, name+"_GLOBAL", internAnyWords(global[globalStart:]))

	return global, own
}

func compilerFlagForwardingWithoutRoots(value string, env Environment, parameters map[string][]ANY) (string, []compilerFlagResourceOrigin) {
	roots := [...]ENV{envARCADIA_ROOT, envARCADIA_BUILD_ROOT, envCURDIR, envBINDIR}

	var kinds [len(roots)]EnvKind

	for i, root := range roots {
		kinds[i] = env.unbind(root)
	}

	defer func() {
		for i, root := range roots {
			env.rebind(root, kinds[i])
		}
	}()

	return compilerFlagForwarding(value, env, parameters)
}

func compilerFlagForwarding(value string, env Environment, parameters map[string][]ANY) (string, []compilerFlagResourceOrigin) {
	var keys []STR
	env.resourceUses = &keys

	body := continueConfigMacroBody(value, env, parameters)

	var origins []compilerFlagResourceOrigin

	for _, key := range keys {
		store := *env.s

		store.textInputs = make(map[ENV][]SourceTextRange)

		for _, bound := range store.resourceBindings {
			if bound.key == key {
				store.textInputs[bound.id] = []SourceTextRange{{0, len(env.string(bound.id))}}
			}
		}

		origin := compilerFlagResourceOrigin{key: key}

		continueConfigMacroBodyTracked(value, Environment{s: &store}, parameters, &origin.track)
		origins = append(origins, origin)
	}

	return body, origins
}

func compilerFlagWordResources(origins []compilerFlagResourceOrigin, span SourceTextRange) []STR {
	var keys []STR

	for _, origin := range origins {
		if origin.track.contains(span.Start, span.End) {
			keys = append(keys, origin.key)
		}
	}

	return keys
}

// A module exports a variable to its consumers only when its .GLOBAL property lists it:
// TModuleDef::ProcessSetAppendWithGlobal (devtools/ymake/module_loader.cpp) refuses the
// export otherwise, and the error of that statement is reported as a syntax error by the
// makefile reader (devtools/ymake/lang/makefile_reader.cpp).
func (d *ModuleData) exportsGlobalOperands(ctx *GenCtx, modulePath string, file STR, name string, line int, macro string, onWarn func(Warn), platform *Platform) func([]ANY) bool {
	return func(operands []ANY) bool {
		if d.confModule == nil || platform.conf.exportsVariable(d.confModule, internStr(name)) {
			return true
		}

		if file == 0 && d.inConfMacro {
			file = d.macroFile
		}

		where := d.statementFile(ctx, modulePath)

		if file != 0 {
			where = file.string()
		}

		onWarn(statementSyntaxErrorIn(ctx.fs, where, modulePath, line, macro,
			"SET_APPEND with GLOBAL for "+name+" is not applied in this kind of module. Skip this options: "+vecDump(operands)))

		d.macroAborted = d.inConfMacro

		return false
	}
}

// SET_APPEND_WITH_GLOBAL (TModuleDef::ProcessSetAppendWithGlobal,
// devtools/ymake/module_loader.cpp): every operand after a GLOBAL marker is appended to
// <name>_GLOBAL, the rest to <name>. CFLAGS, CXXFLAGS and CONLYFLAGS are this macro over
// the USER_*FLAGS variables, so a write to one of them goes through their statement.
func (d *ModuleData) applySetAppendWithGlobal(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, v *UnknownStmt, env Environment, onWarn func(Warn), platform *Platform) {
	args := expandStmtTokens(v.Args, env)

	if len(args) == 0 {
		return
	}

	name := args[0].str()

	switch name {
	case strUserCflags:
		d.collectMacroCall(ctx, modulePath, kind, language, kwCFLAGS, args[1:], v.Line, env, onWarn, platform)

		return
	case strUserCxxflags:
		d.collectMacroCall(ctx, modulePath, kind, language, kwCXXFLAGS, args[1:], v.Line, env, onWarn, platform)

		return
	case strUserConlyflags:
		d.collectMacroCall(ctx, modulePath, kind, language, kwCONLYFLAGS, args[1:], v.Line, env, onWarn, platform)

		return
	}

	var local, global []ANY

	exported := false

	for _, arg := range args[1:] {
		if arg == kwGLOBAL.any() {
			exported = true

			continue
		}

		if exported {
			global = append(global, arg)
		} else {
			local = append(local, arg)
		}

		exported = false
	}

	if len(local) > 0 {
		d.collectMacroCall(ctx, modulePath, kind, language, strSetAppend, append([]ANY{args[0]}, local...), v.Line, env, onWarn, platform)
	}

	if len(global) == 0 || !d.exportsGlobalOperands(ctx, modulePath, v.File, name.string(), v.Line, v.Raw.string(), onWarn, platform)(global) {
		return
	}

	d.collectMacroCall(ctx, modulePath, kind, language, strSetAppend, append([]ANY{internV(name.string(), "_GLOBAL").any()}, global...), v.Line, env, onWarn, platform)
}

func (d *ModuleData) collectMacroCall(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, macro STR, args []ANY, line int, env Environment, onWarn func(Warn), platform *Platform) {
	var scratch [1]Stmt

	stmts := appendMacroCallStmts(scratch[:0], macro, args, args, line, func(format string, a ...any) {
		throwFmt("%s: "+format, append([]any{macro.string()}, a...)...)
	})

	collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
}

func (d *ModuleData) statementFile(ctx *GenCtx, modulePath string) string {
	if d.stmtFile != 0 {
		return d.stmtFile.string()
	}

	if file := ctx.statementFile(); file != 0 {
		return file.string()
	}

	return joinRel(modulePath, "ya.make")
}
