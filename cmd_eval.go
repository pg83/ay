package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var cmdWriterSubst substPolicy

var cmdIfSignature = ConfMacroSignature{
	keywords:   []ConfKeyword{{name: kwTHEN, kind: confKeywordArray}, {name: kwELSE, kind: confKeywordArray}},
	positional: []STR{kwCOND},
}

type CmdInput struct {
	path VFS
	text bool
}

type CmdOutput struct {
	name     ANY
	path     VFS
	global   bool
	noauto   bool
	noRel    bool
	toBinDir bool
	addIncl  bool
	main     bool
	// A temporary output (modifier tmp, IsTmp): an output of the node that
	// TModuleBuilder does not add to the module sources.
	tmp bool
	// An output of the module (modifier add_to_outs, AddToModOutputs).
	addToOuts bool
}

type CmdTool struct {
	ref    NodeRef
	binary VFS
}

type CmdParam struct {
	name   STR
	args   []CmdArg
	preset []ANY
	set    bool
}

type CmdScope struct {
	params []CmdParam
	base   int
}

type CmdHost interface {
	cmdInstance() ModuleInstance
	cmdVars() *EnvStore
	cmdTool(name ARG) (NodeRef, VFS)
	cmdInput(name ANY) VFS
	cmdCompilerFlags(id ENV) ([]ANY, []STR, bool)
}

type CmdEval struct {
	ctx       *GenCtx
	host      CmdHost
	instance  ModuleInstance
	name      STR
	locals    []confMacroBinding
	scopes    []CmdScope
	scope     int
	bindings  BumpAllocator[confMacroBinding]
	vars      Environment
	expanding []ENV
	inputs    []CmdInput
	outputs   []CmdOutput
	tools     []CmdTool
	words     []ANY
	args      []ANY
	cmds      []Cmd
	cmdEnv    EnvVars
	envDone   bool
	scalar    bool
	cwd       ANY
	stdout    VFS
	reqs      []string
	inputDir  string
	buildDir  string
	resources []STR
	uris      []STR
	lateOuts  []VFS
	includes  []ANY
	induced   []TypedInclude
	peers     []VFS
	// The nodes of the peers: ymake makes the node of every input a dependency, and a
	// descriptor peer is not among the generated files.
	peerRefs  []NodeRef
	auto      bool
	syntactic int
	kv        KV
	kvExts    []KVExt
	// The macro has deep replacements, so the inliner of ymake parses its argument values
	// as command syntax.
	inline bool
	// Words a variable took from the files its value declares as text inputs (the late
	// glob of DECLARE_IN_DIRS): ymake does not parse such an input (an IsGlob input of
	// TActionInputResolver::Resolve).
	textWords map[ANY]bool
	// The command read CURDIR or BINDIR of the scope it renders in.
	readDirs bool
	// The paths the outputs the arguments name read as, set while the command is rendered
	// again because its main output is not the first it collects (mainFirstRenames).
	renames [][2]VFS
	// The body of a transformation with an input, output or other modifier that ymake
	// evaluates ahead is being rendered (TRefReducer, devtools/ymake/commands/preeval_reducer.h).
	preeval int
	// The places of the inputs and the outputs by path once a command collects more than a
	// linear search takes cheaply: a command of a generated library collects thousands
	// (the unique vectors of TMakeCommand::MineInputsAndOutputs, devtools/ymake/mkcmd.cpp).
	inputAt, outputAt cmdPlaces
}

func (ctx *GenCtx) takeCmdEval() *CmdEval {
	if n := len(ctx.cmdEvals); n > 0 {
		ev := ctx.cmdEvals[n-1]

		ctx.cmdEvals = ctx.cmdEvals[:n-1]

		return ev
	}

	return &CmdEval{bindings: BumpAllocator[confMacroBinding]{next: bumpChunkInitial}}
}

func (c *confCommand) template() *CmdTemplate {
	if c.tpl == nil {
		c.tpl = parseCmdTemplate(c.cmd)
	}

	return c.tpl
}

func (ctx *GenCtx) cmdFragment(text STR) *CmdTemplate {
	if tpl, ok := ctx.cmdFragments[text]; ok {
		return tpl
	}

	if ctx.cmdFragments == nil {
		ctx.cmdFragments = map[STR]*CmdTemplate{}
	}

	tpl := parseCmdTemplate(text.string())

	ctx.cmdFragments[text] = tpl

	return tpl
}

// Whether the syntax of each value ends where the value does.
func (ctx *GenCtx) cmdValuesSelfContained(values []ANY) bool {
	for _, value := range values {
		if ctx.cmdValueFragment(value) == nil {
			return false
		}
	}

	return true
}

// The parse of a value alone, kept; nil when its syntax may go on past it.
func (ctx *GenCtx) cmdValueFragment(value ANY) *CmdTemplate {
	tpl, ok := ctx.cmdValueFragments[value]

	if !ok {
		if ctx.cmdValueFragments == nil {
			ctx.cmdValueFragments = map[ANY]*CmdTemplate{}
		}

		if text := string(appendANYText(nil, value)); cmdSelfContained(text) {
			tpl = parseCmdTemplate(text)
		}

		ctx.cmdValueFragments[value] = tpl
	}

	return tpl
}

// Whether the command syntax of a value ends where the value does, whatever follows it
// after a blank (the command mode of CmdLexer): it holds plain words, $(...) placeholders,
// $NAME and ${NAME} references and blanks, and nothing that opens a quote, a call, an
// evaluation or a command separator, or an escape that would take the blank.
func cmdSelfContained(s string) bool {
	for i := 0; i < len(s); {
		switch s[i] {
		case '\'', '"', '\\', '(', ')', '&':
			return false
		case '$':
			rest := s[i+1:]

			switch {
			case strings.HasPrefix(rest, "("):
				end := strings.IndexAny(rest[1:], "()")

				if end < 0 || rest[1+end] != ')' {
					return false
				}

				i += 1 + 1 + end + 1
			case strings.HasPrefix(rest, "{"):
				n := cmdIdentLen(rest[1:])

				if n == 0 || 1+n >= len(rest) || rest[1+n] != '}' {
					return false
				}

				i += 1 + 1 + n + 1
			default:
				i += 1 + cmdIdentLen(rest)
			}
		default:
			i++
		}
	}

	return true
}

func (e *EmitContext) emitConfCommand(name STR, args []ANY) {
	program := e.instance.Platform.conf.program
	command := program.commands[name.string()]
	macro := program.macros[name]

	if command == nil || macro == nil {
		throwFmt("%s: the configuration has no command for this macro", name.string())
	}

	tpl := command.template()
	ev := e.ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.renames = nil
		e.ctx.cmdEvals = append(e.ctx.cmdEvals, ev)
	}()

	ev.start(e.ctx, e, name)

	locals, failure := macro.sig.bind(args, &ev.bindings)

	if failure != "" {
		throwFmt("%s: %s", name.string(), failure)
	}

	ev.locals = locals
	ev.render(tpl.script)

	if renames := ev.mainFirstRenames(); renames != nil {
		ev.start(e.ctx, e, name)
		ev.renames = renames
		ev.render(tpl.script)
		ev.renames = nil
	}

	for _, output := range ev.outputs {
		if info := e.codegen.lookup(output.path); info != nil && info.OwnerModule == e.instance.Path && (info.OwnerSerial == e.frame.serial || e.commandOutputs[output.path]) {
			e.ctx.onWarn(Warn{Kind: WarnDupSrc, Where: makeFileWhere(e.instance.Path.relString()), Error: ymakeVFS(output.path) + " was already added in this project. Skip command: " + name.string()})

			return
		}
	}

	ev.emit(e)
}

func (e *EmitContext) genModuleCommand() *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	text := instance.Platform.conf.moduleCommand(d.confModule)

	if text == "" {
		throwFmt("gen: %s: module %s has no .CMD", instance.Path.relString(), d.moduleStmt.Name.string())
	}

	own := e.resourceDeclarations()
	closure := e.resourcesLibraryPeerClosure(own)

	for _, decl := range own {
		emitResourceFetch(ctx, decl)
	}

	e.frame.peerCtx = PeerContext{ResourceGlobals: closure.resourceGlobals}
	e.peers = &e.frame.peerCtx

	env := Environment{s: &e.frame.ifEnv}

	for _, decl := range closure.resourceGlobals {
		env.setResource(decl)
	}

	target := build(instance.Path.relString(), "/", env.expand(env.string(envREALPRJNAME))+env.expand(env.string(envMODULE_SUFFIX)))
	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.locals = nil

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, d.moduleStmt.Name.str())

	targets := [1]ANY{target.any()}

	// TModuleRestorer::UpdateLocalVarsFromModule (devtools/ymake/module_restorer.cpp) gives the
	// command the outputs of the peers only for a module that builds from them
	// (.PEERDIR_POLICY=as_build_from); one that takes them as includes, as _BARE_UNIT does,
	// has none.
	if d.conf.moduleUsesPeers(d.confModule) {
		ev.peers = concat(closure.archivePaths, closure.sbomPaths)
	}

	ev.locals = []confMacroBinding{{name: strTARGET, values: targets[:], bound: true}}
	ev.renderModuleCommand(e, internStr(text))

	ref := ev.emitNode(e, target)

	result := &ModuleEmitResult{ModuleStmtName: d.moduleStmt.Name, isPROGRAM: true, LDRef: ref, LDPath: &target, ResourceGlobalClosure: closure.resourceGlobals,
		PeerSbomClosureRefs: closure.sbomRefs, PeerSbomClosurePaths: closure.sbomPaths, fixedName: instance.Platform.conf.setsVariable(d.confModule, envMODULE_SUFFIX)}

	ctx.memoPut(instance, result)

	return result
}

func (e *EmitContext) cmdInstance() ModuleInstance {
	return e.instance
}

func (e *EmitContext) cmdVars() *EnvStore {
	return &e.frame.ifEnv
}

func (e *EmitContext) cmdTool(name ARG) (NodeRef, VFS) {
	// A tool may be named with a root prefix (TOOL ${ARCADIA_BUILD_ROOT}/dir): the module
	// is that directory (collectRunProgramAuxTools does the same for the TOOL keyword).
	if text := name.string(); vfsHasPrefix(text) {
		name = internArg(filepath.Clean(intern(text).relString()))
	}

	// A command a makefile calls (RUN_PROGRAM ...) takes its tools as tool dependencies of
	// the module in the graph of its own platform (ToolDep): the tool's makefile is
	// configured there too, its configure errors included, and a library is "No suitable
	// TOOL module" (foreignToolResult reports it). One module calls the same tool from
	// many commands, so the answer is kept for it.
	if e.foreignCmdTools {
		if tool, done := e.cmdTools[name]; done {
			return tool.ref, tool.binary
		}

		tool := CmdTool{}

		if res := e.foreignToolResult(name); res.LDPath != nil {
			tool = CmdTool{ref: res.LDRef, binary: *res.LDPath}
		} else {
			tool.ref, tool.binary = e.tool(name)
		}

		if e.cmdTools == nil {
			e.cmdTools = map[ARG]CmdTool{}
		}

		e.cmdTools[name] = tool

		return tool.ref, tool.binary
	}

	return e.tool(name)
}

func (e *EmitContext) cmdInput(name ANY) VFS {
	return e.resolveModuleSourceVFS(name, e.d.srcDirs)
}

func cmdCompilerFlagVar(id ENV) bool {
	return id == envCflags || id == envCxxflags || id == envCFlagsPlatform || id == envCInclude || id == envProtoInclude
}

// The compiler flags of a command: build/conf/compilers/gnu_compiler.conf composes
// $CFLAGS and $CXXFLAGS out of the platform flags, the defines and the USER_*FLAGS of
// the module and of its peers, and $C_FLAGS_PLATFORM carries the target selection. ay
// keeps all of that split in the compile blocks of the module (emit_cc.go
// composeCCCommandArgBlocks), the way its own compilation commands are built.
func (e *EmitContext) cmdCompilerFlags(id ENV) ([]ANY, []STR, bool) {
	if e.d.moduleStmt == nil {
		return nil, nil, false
	}

	switch id {
	case envCflags, envCxxflags:
		// The MSVC compile of ay expands the flags of build/conf/compilers/msvc_compiler.conf
		// with the USER_*FLAGS of the module (msvc.go msvcModuleFlags).
		if e.instance.Platform.MSVC {
			flags, resources := msvcModuleFlags(&e.d.cc, "$"+id.str().string())

			return flags, resources, true
		}

		blocks := compilerCommandBlocks(&e.d.cc.CCBlocks, id != envCflags)
		flags := blocks.flags[len(e.d.cc.ClangWarnings):]

		if id == envCflags {
			return flags, blocks.resources, true
		}

		return concat(flags, blocks.cxxTail), blocks.resources, true
	case envCFlagsPlatform:
		return e.instance.Platform.CCHead, nil, true
	case envCInclude:
		in := &e.d.cc
		dirs := make([]ANY, 0, 2+len(in.AddIncl)+len(in.PeerAddInclGlobal))

		dirs = append(dirs, bldRootDirVFS.any(), srcRootDirVFS.any())

		for _, group := range [2][]VFS{in.AddIncl, in.PeerAddInclGlobal} {
			for _, dir := range group {
				dirs = append(dirs, dir.any())
			}
		}

		return dirs, nil, true
	case envProtoInclude:
		// The include directories of protoc are the reserved _PROTO__INCLUDE of the
		// module (TModuleIncDirs::GetIncludeVarName), which ay keeps in the command scope.
		dirs := e.commandScope().protoInclude
		out := make([]ANY, 0, 2+len(dirs))

		out = append(out, bldRootDirVFS.any(), srcRootDirVFS.any())

		for _, dir := range dirs {
			out = append(out, dir.any())
		}

		return out, nil, true
	}

	return nil, nil, false
}

func (ev *CmdEval) start(ctx *GenCtx, host CmdHost, name STR) {
	ev.ctx, ev.host, ev.instance, ev.name = ctx, host, host.cmdInstance(), name
	ev.scopes, ev.scope = ev.scopes[:0], -1
	ev.vars = Environment{s: host.cmdVars(), resourceUses: &ev.resources}
	ev.expanding, ev.inputs, ev.outputs, ev.tools = ev.expanding[:0], ev.inputs[:0], ev.outputs[:0], ev.tools[:0]
	ev.inputAt.reset()
	ev.outputAt.reset()
	ev.words, ev.args, ev.cmds, ev.cmdEnv = ev.words[:0], ev.args[:0], ev.cmds[:0], ev.cmdEnv[:0]
	ev.resources, ev.kvExts, ev.reqs, ev.uris, ev.peers, ev.includes = ev.resources[:0], ev.kvExts[:0], ev.reqs[:0], ev.uris[:0], nil, ev.includes[:0]
	ev.peerRefs = nil
	ev.induced, ev.lateOuts = ev.induced[:0], ev.lateOuts[:0]
	ev.kv = KV{}
	ev.preeval = 0
	ev.readDirs = false
	ev.inputDir = ev.instance.Path.relString()
	ev.buildDir = ev.inputDir
}

// lookupVar reads a variable of the scope the command renders in and notes a read of the
// directories of its module.
func (ev *CmdEval) lookupVar(id ENV) (EnvKind, STR) {
	if commandOnlyVar(id) {
		ev.readDirs = true
	}

	return ev.vars.s.lookup(id)
}

func (ev *CmdEval) setMainInput(path VFS) {
	rel := path.relString()
	module := ev.instance.Path.relString()

	ev.inputDir, ev.buildDir = "", module

	if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
		ev.inputDir = rel[:slash]
	}

	relative := strings.ReplaceAll(relativePath(ev.inputDir, module), "..", "__")

	switch {
	case relative == "":
	case strings.HasPrefix(relative, "__"):
		ev.buildDir = module + "/" + relative
	default:
		ev.buildDir = module + "/_/" + relative
	}
}

func relativePath(path, root string) string {
	var parts []string

	p, r := strings.Split(path, "/"), strings.Split(root, "/")

	if path == "" {
		p = nil
	}

	if root == "" {
		r = nil
	}

	common := 0

	for common < len(p) && common < len(r) && p[common] == r[common] {
		common++
	}

	for range r[common:] {
		parts = append(parts, "..")
	}

	return strings.Join(append(parts, p[common:]...), "/")
}

// baseValue is the value a variable takes inside its own definition. TCommands::GetVariableDefinition
// (devtools/ymake/command_store.cpp) follows TYVar::BaseVal once for each definition of the
// variable being inlined; the value a module sets has the value of the configuration as its base
// (TVars::SetValue, devtools/ymake/vars.h, with the configuration the base of the module
// variables in module_state.cpp), and the configuration value has none.
func (ev *CmdEval) baseValue(id ENV, name STR) STR {
	depth := 0

	for _, e := range ev.expanding {
		if e == id {
			depth++
		}
	}

	kind, value := ev.lookupVar(id)

	if depth == 1 && ev.instance.Platform != nil {
		base := ev.instance.Platform.ifEnv

		if baseKind, baseValue := base.s.lookup(id); baseKind != envAbsent && (baseKind != kind || baseValue != value) {
			if baseKind != envStr {
				baseValue = internStr(base.string(id))
			}

			return baseValue
		}
	}

	ev.unsupported("variable $" + name.string() + " that refers to itself")

	return 0
}

func (ev *CmdEval) unsupported(what string) {
	throwFmt("%s: %s in the command template is not supported yet", ev.name.string(), what)
}

func (ev *CmdEval) useLocalResources(name STR) {
	for i := range ev.locals {
		if ev.locals[i].name == name {
			for _, key := range ev.locals[i].resources {
				if !slices.Contains(ev.resources, key) {
					ev.resources = append(ev.resources, key)
				}
			}

			return
		}
	}
}

func (ev *CmdEval) local(name STR) ([]ANY, bool) {
	for i := range ev.locals {
		if ev.locals[i].name == name {
			return ev.locals[i].values, true
		}
	}

	return nil, false
}

func (ev *CmdEval) termWords(t CmdTerm, out []ANY) []ANY {
	switch t.kind {
	case cmdTermText:
		ev.syntactic++

		return append(out, t.text)
	case cmdTermVar:
		return ev.varWords(t, out)
	case cmdTermXfm:
		return ev.renderXfm(t.xfm, out)
	}

	return ev.callWords(t.call, out)
}

func (ev *CmdEval) callWords(call *CmdCall, out []ANY) []ANY {
	if call.name == kwIF {
		return ev.ifWords(call, out)
	}

	program := ev.instance.Platform.conf.program
	command := program.commands[call.name.string()]
	macro := program.macros[call.name]

	if command == nil || macro == nil {
		throwFmt("%s: unknown macro: %s", ev.name.string(), call.name.string())
	}

	tpl := command.template()

	switch len(tpl.script) {
	case 0:
		return out
	case 1:
	default:
		ev.unsupported("a call of the multicommand macro " + call.name.string())
	}

	ev.scopes = append(ev.scopes, ev.bindCall(call, &macro.sig))

	saved := ev.scope

	ev.scope = len(ev.scopes) - 1

	for _, arg := range tpl.script[0] {
		out = ev.renderArg(arg, out)
	}

	ev.scope = saved
	ev.scopes = ev.scopes[:len(ev.scopes)-1]

	return out
}

func (ev *CmdEval) bindCall(call *CmdCall, sig *ConfMacroSignature) CmdScope {
	params := make([]CmdParam, 0, len(sig.keywords)+len(sig.positional)+1)

	for _, keyword := range sig.keywords {
		params = append(params, CmdParam{name: keyword.name})
	}

	for _, name := range sig.positional {
		params = append(params, CmdParam{name: name})
	}

	if sig.vararg != 0 {
		params = append(params, CmdParam{name: sig.vararg})
	}

	active, positional := -1, 0

	for _, arg := range call.args {
		if len(arg) == 1 && arg[0].kind == cmdTermText && arg[0].idStr {
			if k := sig.keyword(arg[0].text); k >= 0 {
				if sig.keywords[k].kind == confKeywordFlag {
					if !params[k].set {
						params[k].preset, params[k].set = sig.keywords[k].present, true
					}

					active = -1
				} else {
					params[k].set, active = true, k
				}

				continue
			}
		}

		switch {
		case active >= 0:
			params[active].args = append(params[active].args, arg)

			if sig.keywords[active].kind == confKeywordScalar {
				active = -1
			}
		case positional < len(sig.positional):
			p := &params[len(sig.keywords)+positional]

			p.args, p.set = append(p.args, arg), true
			positional++
		case sig.vararg != 0:
			p := &params[len(params)-1]

			p.args, p.set = append(p.args, arg), true
			positional++
		default:
			throwFmt("Macro %s called with too many positional arguments (%d expected)", call.name.string(), len(sig.positional))
		}
	}

	if positional < len(sig.positional) {
		throwFmt("Macro %s called with too few positional arguments (%d expected)", call.name.string(), len(sig.positional))
	}

	for k, keyword := range sig.keywords {
		if params[k].set && keyword.kind == confKeywordScalar && len(params[k].args) == 0 {
			throwFmt("Macro %s did not get enough data for the named argument %s", call.name.string(), keyword.name.string())
		}

		if !params[k].set {
			params[k].preset, params[k].set = keyword.missing, true
		}
	}

	return CmdScope{params: params, base: ev.scope}
}

func (ev *CmdEval) paramWords(name STR, out []ANY) ([]ANY, bool) {
	for s := ev.scope; s >= 0; s = ev.scopes[s].base {
		for i := range ev.scopes[s].params {
			p := &ev.scopes[s].params[i]

			if p.name != name {
				continue
			}

			out = append(out, p.preset...)

			saved := ev.scope

			ev.scope = ev.scopes[s].base

			for _, arg := range p.args {
				out = ev.renderArg(arg, out)
			}

			ev.scope = saved

			return out, true
		}
	}

	return out, false
}

func (ev *CmdEval) varWords(t CmdTerm, out []ANY) []ANY {
	if out, ok := ev.paramWords(t.name, out); ok {
		return out
	}

	if values, ok := ev.local(t.name); ok {
		ev.syntactic++
		ev.useLocalResources(t.name)

		if !ev.inline || len(values) == 0 {
			return append(out, values...)
		}

		// TCommands::TInliner (devtools/ymake/command_store.cpp) parses the values of a
		// macro argument joined (GetAll) as command syntax. A value whose syntax ends where
		// it does parses alone the same way, and the blank that joins it to the next one
		// separates their words: the values are parsed one by one then, each once, as the
		// files of a long input list come in many modules.
		if ev.ctx.cmdValuesSelfContained(values) {
			for _, value := range values {
				for _, command := range ev.ctx.cmdValueFragment(value).script {
					for _, arg := range command {
						out = ev.renderArg(arg, out)
					}
				}
			}

			return out
		}

		var buf []byte

		for i, value := range values {
			if i > 0 {
				buf = append(buf, ' ')
			}

			buf = appendANYText(buf, value)
		}

		return ev.renderDeepArg(internBytes(buf).any(), out)
	}

	if cmdCompilerFlagVar(t.env) {
		if words, resources, ok := ev.host.cmdCompilerFlags(t.env); ok {
			ev.syntactic++
			ev.resources = resourceKeyUnion(ev.resources, resources)

			return append(out, words...)
		}
	}

	id := t.env
	kind, value := ev.lookupVar(id)

	switch kind {
	case envAbsent:
		ev.syntactic++

		// TRefReducer::Evaluate keeps a variable no scope defines as it is written.
		if ev.preeval > 0 {
			return append(out, internStr("$"+t.name.string()).any())
		}

		if name := t.name.string(); name == "B" || name == "S" {
			return append(out, internStr("$"+name).any())
		}

		return out
	case envVFS:
		ev.syntactic++
		ev.vars.recordResourceUse(id)

		path := VFS(uint32(value)).any()

		// A variable that holds one declared file keeps it a glob match.
		if len(ev.vars.s.textInputs[id]) > 0 {
			if ev.textWords == nil {
				ev.textWords = map[ANY]bool{}
			}

			ev.textWords[path] = true
		}

		return append(out, path)
	}

	ev.vars.recordResourceUse(id)

	if kind != envStr {
		value = internStr(ev.vars.string(id))
	}

	if value == 0 || value == strEmpty {
		return out
	}

	if slices.Contains(ev.expanding, id) {
		if value = ev.baseValue(id, t.name); value == 0 || value == strEmpty {
			return out
		}
	}

	fragment := ev.ctx.cmdFragment(value)

	switch len(fragment.script) {
	case 0:
		return out
	case 1:
	default:
		throwFmt("%s: unexpected multicommand substitution: %s", ev.name.string(), t.name.string())
	}

	ev.expanding = append(ev.expanding, id)

	var declared map[string]bool

	var track SourceTextTracker

	if ranges := ev.vars.s.textInputs[id]; len(ranges) > 0 {
		text := value.string()
		declared = map[string]bool{}
		track.ranges = ranges

		for _, r := range ranges {
			if word := strings.TrimSpace(text[min(r.Start, len(text)):min(r.End, len(text))]); word != "" {
				declared[word] = true
			}
		}
	}

	if declared == nil {
		for _, arg := range fragment.script[0] {
			out = ev.renderArg(arg, out)
		}
	} else {
		// The declared files are glob matches, taken as they are (a '$' in a file name
		// stays); the rest of the value is command syntax.
		if ev.textWords == nil {
			ev.textWords = map[ANY]bool{}
		}

		text := value.string()

		for _, span := range appendTrackedWordSpans(nil, text, separatedBySpace, &track) {
			word := text[span.Start:span.End]

			if declared[word] {
				w := pathAny(internStr(word))

				ev.textWords[w] = true
				out = append(out, w)

				continue
			}

			for _, command := range ev.ctx.cmdFragment(internStr(word)).script {
				for _, arg := range command {
					out = ev.renderArg(arg, out)
				}
			}
		}
	}

	ev.expanding = ev.expanding[:len(ev.expanding)-1]

	return out
}

// An argument value with a deep replacement, rendered as the command syntax it is.
func (ev *CmdEval) renderDeepArg(value ANY, out []ANY) []ANY {
	var tpl *CmdTemplate

	// The same values come again (the arguments of a macro of the configuration a module calls
	// for each of its sources): their parse is kept as the fragments of the configuration are.
	if value.vfs() == 0 {
		tpl = ev.ctx.cmdFragment(value.str())
	} else {
		tpl = parseCmdTemplate(value.string())
	}

	for _, command := range tpl.script {
		for _, arg := range command {
			out = ev.renderArg(arg, out)
		}
	}

	return out
}

func (ev *CmdEval) renderArg(arg CmdArg, out []ANY) []ANY {
	scalar := ev.scalar

	defer func() { ev.scalar = scalar }()

	if len(arg) == 1 {
		ev.scalar = false

		return ev.termWords(arg[0], out)
	}

	ev.syntactic++

	var buf [128]byte

	text := buf[:0]
	mark := len(out)

	ev.scalar = true

	for _, t := range arg {
		out = ev.termWords(t, out)

		for _, w := range out[mark:] {
			text = appendANYText(text, w)
		}

		out = out[:mark]
	}

	if s := bytesString(text); vfsHasPrefix(s) && len(s) > vfsPrefixLen {
		return append(out, intern(s).any())
	}

	return append(out, internBytes(text).any())
}

func (ev *CmdEval) modText(arg CmdArg) string {
	var buf [64]byte

	text := buf[:0]

	for _, t := range arg {
		mark := len(ev.words)

		ev.words = ev.termWords(t, ev.words)

		for _, w := range ev.words[mark:] {
			text = appendANYText(text, w)
		}

		ev.words = ev.words[:mark]
	}

	return string(text)
}

func (ev *CmdEval) renderXfm(x *CmdXfm, out []ANY) []ANY {
	if len(x.mods) != 0 {
		ev.syntactic++
	}

	mark := len(out)

	// TRefReducer::ReduceCmd evaluates the body of a transformation ahead when one of its
	// modifiers must be preevaluated.
	preeval := slices.ContainsFunc(x.mods, func(mod CmdMod) bool { return cmdFnMustPreevaluate(mod.fn) })

	if preeval {
		ev.preeval++
	}

	out = ev.termWords(x.body, out)

	if preeval {
		ev.preeval--
	}

	for i := len(x.mods) - 1; i >= 0; i-- {
		if i > 0 && x.mods[i].fn == cmdFnPre && x.mods[i-1].fn == cmdFnExtFilter {
			if kept, ok := ev.applyPreExt(&x.mods[i], &x.mods[i-1], out, mark); ok {
				out = kept
				i--

				continue
			}
		}

		out = ev.applyMod(&x.mods[i], out, mark)
	}

	return out
}

// ${ext=<ext>;pre=<prefix>:X} (LINKER_SCRIPT_VALUE of build/conf/linkers/ld.conf filters the
// global sources of a program): a prefix without a space keeps every word one word and only
// leads it, so the filter, which looks at the end of a word, keeps the same words when it is
// applied first, and only they are prefixed.
func (ev *CmdEval) applyPreExt(pre, ext *CmdMod, out []ANY, mark int) ([]ANY, bool) {
	if len(pre.args) != 1 || len(ext.args) != 1 {
		return out, false
	}

	prefix := ev.modText(pre.args[0])

	if strings.ContainsAny(prefix, " \t") {
		return ev.applyMod(ext, ev.applyModPrefix(prefix, out, mark), mark), true
	}

	suffix := ev.modText(ext.args[0])
	kept := out[mark:mark]
	// A prefix without a dot holds no part of an extension, which starts with one.
	cells, byCell := extSuffixCells(suffix)
	byCell = byCell && !strings.Contains(prefix, ".")

	for _, w := range out[mark:] {
		if byCell && cells.has(w) || !byCell && prefixedHasSuffix(prefix, w, suffix) {
			kept = append(kept, internV(prefix, w.string()).any())
		}
	}

	return out[:mark+len(kept)], true
}

func (ev *CmdEval) applyMod(mod *CmdMod, out []ANY, mark int) []ANY {
	words := out[mark:]

	switch mod.fn {
	case cmdFnInput:
		text := false

		switch len(mod.args) {
		case 0:
		case 1:
			if ev.modText(mod.args[0]) != "TEXT" {
				ev.unsupported("an input context other than TEXT")
			}

			text = true
		default:
			throwFmt("%s: modifier input expects at most a context", ev.name.string())
		}

		for j, w := range words {
			path := ev.inputPath(w)

			ev.addInput(CmdInput{path: path, text: text || ev.textWords[w]})
			words[j] = path.any()
		}
	case cmdFnOutput, cmdFnTmp:
		for j, w := range words {
			path := ev.addOutput(w)

			if mod.fn == cmdFnTmp {
				ev.outputs[ev.outputPlace(path)].tmp = true
			}

			words[j] = ev.renamed(path).any()
		}
	case cmdFnTool:
		for j, w := range words {
			ref, binary := ev.host.cmdTool(internArg(w.string()))

			if tool := (CmdTool{ref: ref, binary: binary}); !slices.Contains(ev.tools, tool) {
				ev.tools = append(ev.tools, tool)
			}

			words[j] = binary.any()
		}
	case cmdFnGlobal, cmdFnNoAutoSrc, cmdFnNoRel, cmdFnResolveToBinDir, cmdFnAddToIncl, cmdFnMain, cmdFnAddToModOutputs:
		for j, w := range words {
			path := ev.unrenamed(w.vfs())
			k := ev.outputPlace(path)

			if k < 0 {
				throwFmt("%s: modifier %s must be applied to outputs", ev.name.string(), mod.fn.name())
			}

			o := &ev.outputs[k]

			switch mod.fn {
			case cmdFnGlobal:
				o.global = true
			case cmdFnNoAutoSrc:
				o.noauto = true
			case cmdFnNoRel:
				o.noRel = true
			case cmdFnAddToIncl:
				o.addIncl = true
			case cmdFnMain:
				// EMF_Main (devtools/ymake/macro.h): the first main output names the node
				// (FindMainElemOrDefault, devtools/ymake/model/action_graph.cpp).
				o.main = true
			case cmdFnAddToModOutputs:
				o.addToOuts = true
			default:
				o.toBinDir = true
			}

			if o.path = ev.outputPath(*o); o.path != path && ev.outputAt.on {
				ev.indexOutputs()
			}

			words[j] = ev.renamed(o.path).any()
		}
	case cmdFnCwd:
		if w, ok := ev.single(mod.fn, words); ok {
			ev.cwd = cwdANY(ev.writerText(w))
		}

		out = out[:mark]
	case cmdFnAsStdout:
		if w, ok := ev.single(mod.fn, words); ok {
			path := w.vfs()

			if path == 0 {
				ev.unsupported("stdout to a value that is not a path")
			}

			ev.stdout = path
		}

		out = out[:mark]
	case cmdFnPrnOnlyRoot:
		for j, w := range words {
			words[j] = ev.rootOf(w).any()
		}
	case cmdFnSuf:
		if len(mod.args) != 1 {
			throwFmt("%s: modifier suf expects a suffix", ev.name.string())
		}

		suffix := ev.modText(mod.args[0])

		for j, w := range words {
			words[j] = internAny(w.string() + suffix)
		}
	case cmdFnHasDefaultExt:
		if len(mod.args) != 1 {
			throwFmt("%s: modifier defext expects an extension", ev.name.string())
		}

		ext := ev.modText(mod.args[0])

		for j, w := range words {
			if s := w.string(); strings.LastIndexByte(s, '.') <= strings.LastIndexByte(s, '/') {
				words[j] = internAny(s + ext)
			}
		}
	case cmdFnComma:
		// TComma (devtools/ymake/commands/mods/internal.cpp): the value is a comma,
		// whatever the argument.
		out = append(out[:mark], internStr(",").any())
	case cmdFnCutPath:
		for j, w := range words {
			s := w.string()

			words[j] = internAny(s[strings.LastIndexByte(s, '/')+1:])
		}
	case cmdFnCutExt, cmdFnCutAllExt:
		for j, w := range words {
			words[j] = internAny(cmdCutExt(w.string(), mod.fn == cmdFnCutAllExt))
		}
	case cmdFnLastExt:
		for j, w := range words {
			words[j] = internAny(cmdLastExt(w.string()))
		}
	case cmdFnJoin:
		if len(mod.args) != 1 {
			throwFmt("%s: modifier join expects a glue", ev.name.string())
		}

		if len(words) > 1 {
			glue := ev.modText(mod.args[0])

			var b strings.Builder

			for j, w := range words {
				if j > 0 {
					b.WriteString(glue)
				}

				b.WriteString(w.string())
			}

			words[0] = internAny(b.String())
			out = out[:mark+1]
		}
	case cmdFnHideEmpty:
		if len(words) == 1 && words[0].string() == "" {
			out = out[:mark]
		}
	case cmdFnRequirements:
		if w, ok := ev.single(mod.fn, words); ok {
			ev.reqs = append(ev.reqs, ev.writerText(w))
		}

		out = out[:mark]
	case cmdFnExtFilter:
		if len(mod.args) != 1 {
			throwFmt("%s: modifier ext expects an extension", ev.name.string())
		}

		ext := ev.modText(mod.args[0])
		kept := words[:0]

		// A link keeps each kind of its global sources from all of them (TExtFilter,
		// devtools/ymake/commands/mods/paths.cpp): a value is told by the extension it was
		// classified by once rather than by its text.
		if cells, ok := extSuffixCells(ext); ok {
			for _, w := range words {
				if cells.has(w) {
					kept = append(kept, w)
				}
			}
		} else {
			for _, w := range words {
				if anyHasSuffix(w, ext) {
					kept = append(kept, w)
				}
			}
		}

		out = out[:mark+len(kept)]
	case cmdFnHide:
		out = out[:mark]
	case cmdFnQuo, cmdFnQuoteEach:
	case cmdFnTagsCut:
		// The modifier drops the tags of the peers and keeps their paths (TTagsCut,
		// devtools/ymake/commands/mods/tagged_strings.cpp); the peers ay binds carry no tags.
	case cmdFnLateOut:
		// The values are outputs of the node that follow its other outputs (TLateOut,
		// devtools/ymake/commands/mods/io.cpp; LATE_OUTS of TSubst2Json::OnCmdFinished,
		// devtools/ymake/json_subst.cpp).
		for _, w := range words {
			path := w.vfs()

			if text := w.string(); path == 0 && vfsHasPrefix(text) {
				path = internClean(text)
			} else if path == 0 {
				path = cmdKnownPath(text)
			}

			if path == 0 {
				ev.unsupported("late_out of a value that is not a path")
			}

			ev.lateOuts = append(ev.lateOuts, path)
		}

		out = out[:mark]
	case cmdFnToUpper, cmdFnToLower:
		// TToUpper and TToLower (devtools/ymake/commands/mods/strings.cpp) change the case of
		// every value.
		for j, w := range words {
			if mod.fn == cmdFnToUpper {
				words[j] = internStr(strings.ToUpper(w.string())).any()
			} else {
				words[j] = internStr(strings.ToLower(w.string())).any()
			}
		}
	case cmdFnResourceURI:
		if w, ok := ev.single(mod.fn, words); ok {
			if uri := internStr(ev.writerText(w)); !slices.Contains(ev.uris, uri) {
				ev.uris = append(ev.uris, uri)
			}
		}

		out = out[:mark]
	case cmdFnKeyValue:
		ev.setKV(words)

		out = out[:mark]
	case cmdFnOutputInclude:
		for _, w := range words {
			if path := cmdKnownPath(w.string()); path != 0 {
				w = path.any()
			}

			ev.includes = append(ev.includes, w)
		}
	case cmdFnInducedDeps:
		if len(mod.args) != 1 {
			throwFmt("%s: modifier induced_deps expects a type", ev.name.string())
		}

		kind := internStr(ev.modText(mod.args[0]))

		for _, w := range words {
			if text := w.string(); w.vfs() == 0 && vfsHasPrefix(text) {
				w = internClean(text).any()
			} else if path := cmdKnownPath(text); path != 0 {
				w = path.any()
			}

			ev.induced = append(ev.induced, TypedInclude{Type: kind, Include: IncludeDirective{kind: includeQuoted, target: includeTarget(w)}})
		}
	case cmdFnSetEnv:
		for _, w := range words {
			ev.setEnv(ev.writerText(w))
		}

		out = out[:mark]
	case cmdFnPre:
		if len(mod.args) != 1 {
			throwFmt("%s: modifier pre expects a prefix", ev.name.string())
		}

		out = ev.applyModPrefix(ev.modText(mod.args[0]), out, mark)
	case cmdFnRootRel:
		for j, w := range words {
			path := w.vfs()

			if path == 0 {
				ev.unsupported("rootrel of a value that is not a path")
			}

			words[j] = path.rel().any()
		}
	default:
		ev.unsupported("modifier " + mod.fn.name())
	}

	return out
}

// The modifier joins the prefix to the value (TString::Join in TCommandInfo::ApplyMods,
// devtools/ymake/macro_processor.cpp) and the arguments of the command are separated
// afterwards, so a prefix that ends with a space makes an argument of its own.
func (ev *CmdEval) applyModPrefix(prefix string, out []ANY, mark int) []ANY {
	words := out[mark:]

	if strings.ContainsAny(prefix, " \t") {
		// The words of the prefix come before each value (strings.Fields), the last of them
		// joined to the value unless the prefix ends with a space: a value without a space
		// is a word of its own.
		head := strings.Fields(prefix)
		tail := ""

		if strings.TrimRightFunc(prefix, unicode.IsSpace) == prefix {
			head, tail = head[:len(head)-1], head[len(head)-1]
		}

		heads := make([]ANY, len(head))

		for i, field := range head {
			heads[i] = internStr(field).any()
		}

		prefixed := slices.Clone(words)

		out = out[:mark]

		for _, w := range prefixed {
			text := w.string()

			if at, _ := separatedBySpace.index(text); at >= 0 {
				for field := range strings.FieldsSeq(prefix + text) {
					out = append(out, internStr(field).any())
				}

				continue
			}

			out = append(out, heads...)

			switch {
			case tail != "":
				out = append(out, internV(tail, text).any())
			case w.vfs() == 0 && text != "":
				out = append(out, w)
			case text != "":
				out = append(out, internStr(text).any())
			}
		}

		return out
	}

	for j, w := range words {
		words[j] = internV(prefix, w.string()).any()
	}

	return out
}

func (ev *CmdEval) ifWords(call *CmdCall, out []ANY) []ANY {
	scope := ev.bindCall(call, &cmdIfSignature)
	cond := scope.params[2].args

	if len(cond) != 1 || len(cond[0]) != 1 {
		throwFmt("%s: Bad condition shape", ev.name.string())
	}

	branch := scope.params[0].args

	if !ev.condition(cond[0][0]) {
		branch = scope.params[1].args
	}

	if ev.scalar && len(branch) != 1 {
		throwFmt("%s: unexpected multiargument evaluation", ev.name.string())
	}

	for _, arg := range branch {
		out = ev.renderArg(arg, out)
	}

	return out
}

func (ev *CmdEval) condition(t CmdTerm) bool {
	// ymake inlines the condition before it evaluates it, so a conditional may be the
	// condition of another one and the branch it selects becomes that condition (the
	// TBuiltinIf case of TCommands::Compile calls InlineScalarTerm and only then
	// TPreevaluator::EvalTerm, devtools/ymake/command_store.cpp).
	if t.kind == cmdTermCall && t.call.name == kwIF {
		scope := ev.bindCall(t.call, &cmdIfSignature)
		cond := scope.params[2].args

		if len(cond) != 1 || len(cond[0]) != 1 {
			throwFmt("%s: Bad condition shape", ev.name.string())
		}

		branch := scope.params[0].args

		if !ev.condition(cond[0][0]) {
			branch = scope.params[1].args
		}

		if len(branch) != 1 || len(branch[0]) != 1 {
			throwFmt("%s: boolean condition expected", ev.name.string())
		}

		return ev.condition(branch[0][0])
	}

	if t.kind != cmdTermXfm {
		throwFmt("%s: boolean condition expected", ev.name.string())
	}

	x := t.xfm

	var words []ANY

	if body := x.body; body.kind == cmdTermVar && !ev.defined(body) {
		words = append(words, internStr("${"+body.name.string()+"}").any())
	} else {
		words = ev.termWords(body, words)
	}

	isBool, value := false, false

	for i := len(x.mods) - 1; i >= 0; i-- {
		mod := &x.mods[i]

		switch {
		case mod.fn == cmdFnParseBool && !isBool && len(words) == 1:
			isBool, value = true, stringIsTruthy(words[0].string())
		case mod.fn == cmdFnEmpty && !isBool:
			isBool, value = true, len(words) == 0 || len(words) == 1 && x.body.kind == cmdTermText && words[0].string() == ""
		case mod.fn == cmdFnNot && isBool:
			value = !value
		case mod.fn == cmdFnParseBool || mod.fn == cmdFnEmpty || mod.fn == cmdFnNot || isBool:
			throwFmt("%s: bad argument of modifier %s in a condition", ev.name.string(), mod.fn.name())
		default:
			words = ev.applyMod(mod, words, 0)
		}
	}

	if !isBool {
		throwFmt("%s: boolean condition expected", ev.name.string())
	}

	return value
}

func (ev *CmdEval) defined(t CmdTerm) bool {
	for s := ev.scope; s >= 0; s = ev.scopes[s].base {
		for i := range ev.scopes[s].params {
			if ev.scopes[s].params[i].name == t.name {
				return true
			}
		}
	}

	if _, ok := ev.local(t.name); ok {
		return true
	}

	kind, _ := ev.lookupVar(t.env)

	return kind != envAbsent
}

func (ev *CmdEval) single(fn CmdFunc, words []ANY) (ANY, bool) {
	switch len(words) {
	case 0:
		return 0, false
	case 1:
		return words[0], true
	}

	throwFmt("%s: modifier %s does not support arrays", ev.name.string(), fn.name())

	return 0, false
}

func (ev *CmdEval) writerText(w ANY) string {
	s := w.string()

	if w.vfs() != 0 || strings.IndexByte(s, '$') < 0 || cmdRootText(s) {
		return s
	}

	return substMacroDeeply(s, nil, ev.vars, nil, &cmdWriterSubst)
}

func cmdRootText(s string) bool {
	return s == "$(S)" || s == "$(B)" || vfsHasPrefix(s)
}

func (ev *CmdEval) rootOf(w ANY) VFS {
	if s := w.string(); cmdRootText(s) {
		if cwdVFS(s).isBuild() {
			return bldRootDirVFS
		}

		return srcRootDirVFS
	}

	ev.unsupported("rootdir of a value that is not a path")

	return 0
}

func cmdCutExt(path string, all bool) string {
	slash := max(strings.LastIndexByte(path, '/'), 0)
	dot := strings.LastIndexByte(path, '.')

	if all {
		dot = strings.IndexByte(path[slash:], '.')

		if dot >= 0 {
			dot += slash
		}
	}

	if dot >= slash {
		return path[:dot]
	}

	return path
}

func cmdLastExt(path string) string {
	slash := strings.LastIndexByte(path, '/')

	if dot := strings.LastIndexByte(path, '.'); dot >= 0 && slash < dot {
		return path[dot+1:]
	}

	return ""
}

func (ev *CmdEval) inputPath(w ANY) VFS {
	if path := w.vfs(); path != 0 {
		if !path.rel().cleanPath() {
			return internClean(path.string())
		}

		return path
	}

	if w.string() == "" {
		throwFmt("%s: Unexpected empty path", ev.name.string())
	}

	if path := cmdTypedPath(w.string()); path != 0 {
		return path
	}

	return ev.host.cmdInput(w)
}

func cmdTypedPath(text string) VFS {
	if rel, ok := strings.CutPrefix(text, "$S/"); ok {
		return internClean("$(S)/" + rel)
	}

	if rel, ok := strings.CutPrefix(text, "$B/"); ok {
		return internClean("$(B)/" + rel)
	}

	return 0
}

// An include the command names resolves a path under ${ARCADIA_ROOT} or ${ARCADIA_BUILD_ROOT}
// to the typed path (TPathResolver::ResolveAsKnown, devtools/ymake/resolver/path_resolver.cpp,
// with NPath::ToYPath, devtools/ymake/common/npath.h): a variable of the root is not
// substituted in a module (InitModuleVars marks it DontExpand), so it reaches the command
// as written when a quoted transformation body names the path.
func cmdKnownPath(text string) VFS {
	if path := cmdTypedPath(text); path != 0 {
		return path
	}

	for _, root := range [...]struct{ variable, typed string }{{"${ARCADIA_ROOT}", "$(S)/"}, {"${ARCADIA_BUILD_ROOT}", "$(B)/"}} {
		if rest, ok := strings.CutPrefix(text, root.variable); ok {
			return internClean(root.typed + strings.Trim(rest, "/"))
		}
	}

	return 0
}

const cmdLinearPlaces = 16

type cmdPlaces struct {
	at map[VFS]int32
	// at holds the first place of every path collected.
	on bool
}

func (p *cmdPlaces) reset() {
	if p.on {
		clear(p.at)
		p.on = false
	}
}

func (p *cmdPlaces) start() {
	if p.at == nil {
		p.at = make(map[VFS]int32)
	}

	p.on = true
}

func (p *cmdPlaces) find(path VFS) int {
	if k, ok := p.at[path]; ok {
		return int(k)
	}

	return -1
}

// The place of the input of the path, -1 when the command has not collected it.
func (ev *CmdEval) inputPlace(path VFS) int {
	if ev.inputAt.on {
		return ev.inputAt.find(path)
	}

	for i := range ev.inputs {
		if ev.inputs[i].path == path {
			return i
		}
	}

	return -1
}

func (ev *CmdEval) addInput(input CmdInput) {
	if i := ev.inputPlace(input.path); i >= 0 {
		ev.inputs[i].text = ev.inputs[i].text && input.text

		return
	}

	ev.inputs = append(ev.inputs, input)

	switch n := len(ev.inputs); {
	case ev.inputAt.on:
		ev.inputAt.at[input.path] = int32(n - 1)
	case n > cmdLinearPlaces:
		ev.inputAt.start()

		for i := range ev.inputs {
			ev.inputAt.at[ev.inputs[i].path] = int32(i)
		}
	}
}

// The first place of an output of the path, -1 when the command has not collected one.
func (ev *CmdEval) outputPlace(path VFS) int {
	if ev.outputAt.on {
		return ev.outputAt.find(path)
	}

	return slices.IndexFunc(ev.outputs, func(output CmdOutput) bool { return output.path == path })
}

// A modifier that moves an output (noRel, resolve_to_bindir) may give two outputs one path;
// the index keeps the first place of each, as the linear search finds it.
func (ev *CmdEval) indexOutputs() {
	ev.outputAt.reset()
	ev.outputAt.start()

	for k := len(ev.outputs) - 1; k >= 0; k-- {
		ev.outputAt.at[ev.outputs[k].path] = int32(k)
	}
}

func (ev *CmdEval) outputPath(o CmdOutput) VFS {
	if path := o.name.vfs(); path != 0 {
		if path.isBuild() {
			return path
		}

		return build(path.relString())
	}

	name := o.name.string()

	if name == "" {
		throwFmt("%s: Unexpected empty path", ev.name.string())
	}

	if path := cmdTypedPath(name); path != 0 {
		return build(path.relString())
	}

	if strings.ContainsRune(name, '$') {
		ev.unsupported("an output under a root variable")
	}

	dir := ev.buildDir

	switch {
	case o.noRel:
		dir = ev.inputDir
	case o.toBinDir:
		dir = ev.instance.Path.relString()
	}

	return buildJoinClean(dir, name)
}

// An argument names an output by its coordinate, the place the output took when the
// command collected it (TCommands::Preevaluate, devtools/ymake/command_store.cpp), and
// TCommands::EvalConst reads that place in OUTPUT, which TMakeCommand::MineInputsAndOutputs
// (devtools/ymake/mkcmd.cpp) fills with the node itself first: the main output
// FindMainElemOrDefault (devtools/ymake/model/action_graph.cpp) picks, then the other
// outputs in the order they were collected. When the main output is not the first, the
// outputs up to it read as the ones a place before them, and the first as the main one;
// the command is rendered again with these renames.
func (ev *CmdEval) mainFirstRenames() [][2]VFS {
	k := slices.IndexFunc(ev.outputs, func(output CmdOutput) bool { return output.main })

	if k <= 0 {
		return nil
	}

	renames := make([][2]VFS, k+1)

	renames[0] = [2]VFS{ev.outputs[0].path, ev.outputs[k].path}

	for j := 1; j <= k; j++ {
		renames[j] = [2]VFS{ev.outputs[j].path, ev.outputs[j-1].path}
	}

	return renames
}

func (ev *CmdEval) renamed(path VFS) VFS {
	for _, rename := range ev.renames {
		if rename[0] == path {
			return rename[1]
		}
	}

	return path
}

func (ev *CmdEval) unrenamed(path VFS) VFS {
	for _, rename := range ev.renames {
		if rename[1] == path {
			return rename[0]
		}
	}

	return path
}

func (ev *CmdEval) addOutput(name ANY) VFS {
	o := CmdOutput{name: name}

	o.path = ev.outputPath(o)

	if ev.outputPlace(o.path) < 0 {
		ev.outputs = append(ev.outputs, o)

		switch n := len(ev.outputs); {
		case ev.outputAt.on:
			ev.outputAt.at[o.path] = int32(n - 1)
		case n > cmdLinearPlaces:
			ev.indexOutputs()
		}
	}

	return o.path
}

func (ev *CmdEval) setKV(words []ANY) {
	var key, value string

	switch len(words) {
	case 1:
		var ok bool

		key, value, ok = strings.Cut(words[0].string(), " ")

		if !ok {
			value = "yes"
		}
	case 2:
		key, value = words[0].string(), words[1].string()
	default:
		throwFmt("%s: bad KV item count", ev.name.string())
	}

	switch key {
	case "p":
		ev.kv.P = procKindByName(value)
	case "pc":
		ev.kv.PC = pColorByName(value)
	case "show_out":
		ev.kv.ShowOut = value == "yes"
	case "ld_test_node":
		ev.kv.LDTestNode = value == "1"
	default:
		for i := range ev.kvExts {
			if ev.kvExts[i].Key == key {
				ev.kvExts[i].Val = value

				return
			}
		}

		ev.kvExts = append(ev.kvExts, KVExt{Key: key, Val: value})
	}
}

func procKindByName(name string) ProcKind {
	for i, s := range procKindStr {
		if s == name {
			return ProcKind(i)
		}
	}

	throwFmt("unknown node kind %q", name)

	return pkNone
}

func pColorByName(name string) PColor {
	for i, s := range pColorStr {
		if s == name {
			return PColor(i)
		}
	}

	throwFmt("unknown node color %q", name)

	return pcNone
}

func (ev *CmdEval) setEnv(def string) {
	if ev.envDone {
		return
	}

	def, _ = breakQuotedExec(def, `", "`, false, 0)

	// TJsonCmdAcceptor (devtools/ymake/json_subst.cpp) splits NAME=VALUE once; a definition
	// without '=' names a variable with an empty value, an empty name ends the list.
	name, value, _ := strings.Cut(def, "=")

	if name == "" {
		ev.envDone = true

		return
	}

	value = strings.ReplaceAll(strings.ReplaceAll(value, `\\:`, ":"), `\\;`, ";")

	id := internEnv(name)

	for i := range ev.cmdEnv {
		if ev.cmdEnv[i].Name == id {
			ev.cmdEnv[i].Value = internAny(value)

			return
		}
	}

	ev.cmdEnv = append(ev.cmdEnv, EnvVar{Name: id, Value: internAny(value)})
}

func cmdValidEscape(c byte) bool {
	return c == '\'' || c == '"' || c == '\\' || c == '/'
}

func breakQuotedExec(s, delim string, allSpace bool, topQuote byte) (string, byte) {
	var b strings.Builder

	b.Grow(2 * len(s))

	copypos, spaceStart := 0, 0
	escaped, inToken, continueToken := false, false, true

	for i := 0; i < len(s); i++ {
		c := s[i]

		if c == '\\' {
			escaped = !escaped

			if !inToken {
				copypos, inToken = i, true
			}

			continue
		}

		if escaped && !cmdValidEscape(c) {
			if !continueToken {
				b.WriteString(delim)
			}

			b.WriteString(s[copypos:i])
			b.WriteByte('\\')

			copypos, escaped, continueToken = i, false, true

			continue
		}

		if c == '"' || c == '\'' {
			if (topQuote == 0 || topQuote == c) && !escaped {
				topQuote ^= c
			}

			if !inToken {
				copypos, inToken, escaped = i+1, true, false

				continue
			}

			if c == '\'' && !escaped && topQuote != '"' || c == '\'' && escaped && topQuote != '\'' ||
				c == '"' && !escaped && topQuote != '\'' || c == '"' && topQuote == '\'' {
				n := i - copypos
				unescape := c == '\'' && escaped && topQuote != '\''
				suffix := ""

				if unescape {
					n--
				}

				switch {
				case c == '"' && topQuote == '\'':
					suffix = `\"`
				case unescape:
					suffix = "'"
				}

				if n+len(suffix) == 0 {
					copypos, escaped = i+1, false

					continue
				}

				if !continueToken {
					b.WriteString(delim)
				}

				part := s[copypos : copypos+n]

				if topQuote == '\'' || c == '\'' && !escaped {
					part = strings.ReplaceAll(part, `\`, `\\`)
				}

				b.WriteString(part)
				b.WriteString(suffix)

				copypos, escaped, continueToken = i+1, false, true

				continue
			}
		}

		atSpace := c == ' ' && topQuote == 0 && !escaped

		escaped = false

		if !atSpace && !inToken {
			copypos, inToken = i, true
		}

		if atSpace && inToken {
			if i > copypos {
				if !continueToken {
					b.WriteString(delim)
				}

				b.WriteString(s[copypos:i])
			}

			continueToken, inToken, spaceStart = false, false, i
		}
	}

	if inToken || allSpace {
		start := spaceStart

		if inToken {
			start = copypos
		}

		if len(s) > start {
			if !continueToken {
				b.WriteString(delim)
			}

			if inToken {
				b.WriteString(s[copypos:])
			}
		}
	}

	if escaped {
		b.WriteByte('\\')
	}

	return b.String(), topQuote
}

func (ev *CmdEval) render(script CmdScript) {
	for _, command := range script {
		if len(command) == 1 && len(command[0]) == 1 && ev.inlineScript(command[0][0]) {
			continue
		}

		ev.renderCommand(command)
	}
}

func (ev *CmdEval) inlineScript(t CmdTerm) bool {
	switch t.kind {
	case cmdTermXfm:
		return len(t.xfm.mods) == 0 && t.xfm.body.kind == cmdTermVar && ev.inlineScript(t.xfm.body)
	case cmdTermVar:
		for s := ev.scope; s >= 0; s = ev.scopes[s].base {
			for i := range ev.scopes[s].params {
				if ev.scopes[s].params[i].name == t.name {
					return false
				}
			}
		}

		if _, ok := ev.local(t.name); ok {
			return false
		}

		id := t.env
		kind, value := ev.lookupVar(id)

		if kind == envAbsent || kind == envVFS {
			return false
		}

		ev.vars.recordResourceUse(id)

		if kind != envStr {
			value = internStr(ev.vars.string(id))
		}

		if value == 0 || value == strEmpty {
			return true
		}

		if slices.Contains(ev.expanding, id) {
			if value = ev.baseValue(id, t.name); value == 0 || value == strEmpty {
				return true
			}
		}

		ev.expanding = append(ev.expanding, id)
		ev.render(ev.ctx.cmdFragment(value).script)
		ev.expanding = ev.expanding[:len(ev.expanding)-1]

		return true
	case cmdTermCall:
		call := t.call

		if call.name == kwIF {
			scope := ev.bindCall(call, &cmdIfSignature)
			cond := scope.params[2].args

			if len(cond) != 1 || len(cond[0]) != 1 {
				throwFmt("%s: Bad condition shape", ev.name.string())
			}

			branch := scope.params[0].args

			if !ev.condition(cond[0][0]) {
				branch = scope.params[1].args
			}

			ev.render(CmdScript{branch})

			return true
		}

		program := ev.instance.Platform.conf.program
		command := program.commands[call.name.string()]
		macro := program.macros[call.name]

		if command == nil || macro == nil {
			return false
		}

		ev.scopes = append(ev.scopes, ev.bindCall(call, &macro.sig))

		saved := ev.scope

		ev.scope = len(ev.scopes) - 1
		ev.render(command.template().script)
		ev.scope = saved
		ev.scopes = ev.scopes[:len(ev.scopes)-1]

		return true
	}

	return false
}

func (ev *CmdEval) renderCommand(command CmdCommand) {
	na := ev.ctx.na

	ev.args = ev.args[:0]
	ev.cmdEnv, ev.envDone = append(ev.cmdEnv[:0], envVarsVCS...), false
	ev.cwd, ev.stdout = 0, 0
	ev.resources = ev.resources[:0]
	ev.syntactic = 0

	for _, arg := range command {
		ev.args = ev.renderArg(arg, ev.args)
	}

	if ev.syntactic == 0 {
		return
	}

	cmd := Cmd{CmdArgs: na.chunkList(na.anyList(ev.args...)), Env: na.envList(ev.cmdEnv...), Cwd: ev.cwd, Stdout: ev.stdout}

	if len(ev.resources) > 0 {
		cmd.Resources = na.strs.list(ev.resources...)
	}

	ev.cmds = append(ev.cmds, cmd)
}

func (ev *CmdEval) emit(e *EmitContext) {
	ev.emitNode(e, 0)
}

func (ev *CmdEval) node(e *EmitContext, target VFS) (NodeSpec, []NodeRef) {
	na := e.ctx.na

	if len(ev.cmds) == 0 {
		ev.unsupported("a script without commands")
	}

	var refs []NodeRef
	var binaries, sources, text []VFS

	for _, tool := range ev.tools {
		refs = append(refs, tool.ref)
		binaries = append(binaries, tool.binary)
	}

	for _, input := range ev.inputs {
		if input.path.isBuild() && !ev.auto && e.codegen.use(input.path) == nil {
			throwFmt("%s: no producer for %s", ev.name.string(), input.path.string())
		}

		sources = append(sources, input.path)

		if input.text {
			text = append(text, input.path)
		}
	}

	for _, peer := range ev.peers {
		if !slices.Contains(sources, peer) {
			sources = append(sources, peer)
		}
	}

	var deps []NodeRef

	for _, ref := range ev.peerRefs {
		if ref != 0 && !slices.Contains(deps, ref) {
			deps = append(deps, ref)
		}
	}

	outputs := na.vfs.alloc(len(ev.outputs) + 1)[:0]

	first := target

	if k := slices.IndexFunc(ev.outputs, func(output CmdOutput) bool { return output.main }); first == 0 && k >= 0 {
		first = ev.outputs[k].path
	}

	if first != 0 {
		outputs = append(outputs, first)
	}

	for _, output := range ev.outputs {
		if !output.noauto && target == 0 && !ev.auto {
			ev.unsupported("an output that is added to the module sources")
		}

		if output.path != first {
			outputs = append(outputs, output.path)
		}
	}

	na.vfs.commit(len(outputs))

	toolRefs := na.refList(refs...)

	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(ev.cmds...), Env: joinedCmdEnv(na, ev.cmds),
		Inputs:         na.rootInputList(na.vfsList(binaries...), appendRootInputRuns(nil, sources)...),
		Outputs:        outputs[:len(outputs):len(outputs)],
		KV:             e.ctx.sharedKV(ev.kv),
		DepRefs:        na.refList(deps...),
		ForeignDepRefs: toolRefs}, input: InputSpec{text: text, tools: binaries},
	}

	node.Requirements = ev.requirements()

	if len(ev.kvExts) > 0 {
		node.Extra = nodeExtraKVExts(append([]KVExt(nil), ev.kvExts...))
	}

	if len(ev.uris) > 0 {
		if node.Extra == nil {
			node.Extra = &NodeExtra{}
		}

		node.Extra.ResourceURIs = append([]STR(nil), ev.uris...)
	}

	return node, toolRefs
}

// The environment of a node is the environment of its commands, a later command overriding
// a variable an earlier one sets.
func joinedCmdEnv(na *NodeArenas, cmds []Cmd) EnvVars {
	env := cmds[0].Env

	if len(cmds) > 1 {
		joined := append(EnvVars(nil), env...)

		for _, cmd := range cmds[1:] {
			for _, v := range cmd.Env {
				if i := slices.IndexFunc(joined, func(known EnvVar) bool { return known.Name == v.Name }); i >= 0 {
					joined[i].Value = v.Value
				} else {
					joined = append(joined, v)
				}
			}
		}

		env = na.envList(joined...)
	}

	return env
}

var strFailModuleCmd = internStr("$FAIL_MODULE_CMD")

// The command of a module is compiled by TModuleBuilder::AddLinkDep
// (devtools/ymake/module_builder.cpp), and when its inputs do not resolve the module gets
// $FAIL_MODULE_CMD in its place. An input that names a directory does not resolve:
// CheckForDirectory of TActionInputResolver::Resolve
// (devtools/ymake/model_producer/action_path_resolver.cpp) reports the first one with the
// macro the command comes from, and the command of a module comes from none. No command
// ay renders allows a directory (dirallowed).
func (ev *CmdEval) renderModuleCommand(e *EmitContext, text STR) {
	ev.render(ev.ctx.cmdFragment(text).script)

	for _, input := range ev.inputs {
		v := input.path

		if !v.isSource() || e.ctx.fs.isFileVFSAny(v) {
			continue
		}

		if present, isDir := e.ctx.fs.existsID(srcRootRel, v.rel()); !present || !isDir {
			continue
		}

		link := ""

		if input.text {
			link = "$L/TEXT/"
		}

		e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: "input dependency in [unspecified macro] " + link + ymakeVFS(v) + " points to a directory and cannot be processed. Please provide a file path instead."})

		locals, peers, peerRefs := ev.locals, ev.peers, ev.peerRefs

		ev.start(ev.ctx, ev.host, ev.name)
		ev.locals, ev.peers, ev.peerRefs = locals, peers, peerRefs
		ev.render(ev.ctx.cmdFragment(strFailModuleCmd).script)

		return
	}
}

func (ev *CmdEval) emitNode(e *EmitContext, target VFS) NodeRef {
	node, toolRefs := ev.node(e, target)
	ref := e.siblingOutputRef(node.Outputs)

	if ref != 0 {
		e.emitReservedNode(node, ref)
	} else {
		ref = e.emitNode(node)
	}

	if target != 0 {
		e.register(GeneratedFileSpec{OutputPath: target, ProducerRef: ref, GeneratorRefs: toolRefs})
	}

	main := node.Outputs[0]

	for _, output := range ev.outputs {
		if output.path == target {
			continue
		}

		spec := GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: toolRefs}

		if output.path != main {
			spec.ProducerMainOut = main
		}

		e.register(spec)

		if output.addToOuts {
			e.extraOuts = append(e.extraOuts, output.path)
		}

		// TModuleBuilder::AddSource (devtools/ymake/module_builder.cpp): a GLOBAL output that
		// is an input of the module goes to its global archive when the module uses the
		// global command and the extension is in .GLOBAL_EXTS (TModuleDef::IsGlobalInput);
		// otherwise TModuleBuilder::AddDep makes it a global source of the consumers.
		if output.global {
			if rel := output.path.relString(); e.moduleInput(rel) && e.globalArchiveInput(rel) {
				e.collectObj(ref, output.path, SrcMeta{Prio: stmtPrioDefault, Global: true})
			} else {
				e.addGlobalOutput(output.path)
			}
		}
	}

	return ref
}

func (ctx *GenCtx) sharedKV(kv KV) *KV {
	if shared, ok := ctx.cmdKVs[kv]; ok {
		return shared
	}

	if ctx.cmdKVs == nil {
		ctx.cmdKVs = map[KV]*KV{}
	}

	shared := &kv

	ctx.cmdKVs[kv] = shared

	return shared
}

func (ev *CmdEval) requirements() *Requirements {
	if len(ev.reqs) == 0 {
		return nil
	}

	entries := map[string]string{}

	for _, spec := range append([]string{ev.vars.string(envDefaultRequirements)}, ev.reqs...) {
		for _, entry := range strings.Fields(spec) {
			if name, value, ok := strings.Cut(entry, ":"); ok {
				entries[name] = value
			}
		}
	}

	req := &Requirements{}

	for name, value := range entries {
		switch name {
		case "cpu", "ram", "ram_disk":
			n, err := strconv.ParseFloat(value, 64)

			if err != nil {
				throwFmt("%s: bad requirement %s:%s", ev.name.string(), name, value)
			}

			switch name {
			case "cpu":
				req.CPU = n
			case "ram":
				req.RAM = n
			default:
				req.HasRAMDisk, req.RAMDisk = true, n
			}
		case "network":
			switch value {
			case "restricted":
				req.Network = nwRestricted
			case "full":
				req.Network = nwFull
			default:
				throwFmt("%s: bad requirement network:%s", ev.name.string(), value)
			}
		default:
			ev.unsupported("requirement " + name)
		}
	}

	return req
}
