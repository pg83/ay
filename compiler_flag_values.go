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

var compilerFlagVariables = [...]STR{
	compilerFlagsCommon: strUserCflags,
	compilerFlagsCxx:    strUserCxxflags,
	compilerFlagsCOnly:  strUserConlyflags,
}

func (d *ModuleData) compilerFlagOperands(kind CompilerFlagKind) (global, local *[]ANY) {
	switch kind {
	case compilerFlagsCxx:
		return &d.cxxFlagsGlobal, &d.cxxFlags
	case compilerFlagsCOnly:
		return &d.cOnlyFlagsGlobal, &d.cOnlyFlags
	default:
		return &d.cFlagsGlobal, &d.cFlags
	}
}

func (d *ModuleData) addCompilerFlags(ctx *GenCtx, conf *Conf, env Environment, modulePath string, stmt Stmt, args []ANY, allGlobal bool, kind CompilerFlagKind, onWarn func(Warn)) {
	name := compilerFlagVariables[kind]
	global, local := d.compilerFlagOperands(kind)
	var rejected []ANY
	*global, *local, rejected = appendCompilerFlags(args, env, name, allGlobal, *global, *local, &d.compilerFlagUses[kind], conf, d.confModule)

	if len(rejected) != 0 {
		d.rejectGlobalAppend(ctx, modulePath, stmtLine(stmt), name, rejected, onWarn)
	}
}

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

func appendLiteralCompilerFlags(args []ANY, env Environment, name STR, allGlobal bool, global, own []ANY, conf *Conf, module *confModule) ([]ANY, []ANY, []ANY) {
	globalStart, ownStart := len(global), len(own)
	global, own = splitGlobalAppendOperands(args, allGlobal, global, own)

	if len(own) > ownStart {
		appendMacroEnvSTR(env, name.string(), internAnyWords(own[ownStart:]))
	}

	if len(global) > globalStart {
		if !conf.allowsGlobalVariable(module, name) {
			return global[:globalStart], own, global[globalStart:]
		}

		appendMacroEnvSTR(env, name.string()+"_GLOBAL", internAnyWords(global[globalStart:]))
	}

	return global, own, nil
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
