package main

import (
	"path"
	"slices"
	"strings"
)

var (
	rosKV               = KV{P: pkRS, PC: pcCyan}
	rosCommandScratches = newSliceScratchPool[rosCommandScratch](1)
)

type rosEmission struct {
	env          Environment
	pathArgs     commandArgCache
	plugin       *rosPlugin
	pathPrefixes []rosPathPrefix
	variables    [][]ANY
	lastTool     ARG
	tool         VFS
	toolRef      NodeRef
}

type rosPathPrefix struct {
	text STR
	root VFS
}

func bindRosPathPrefix(env Environment, prefix STR) rosPathPrefix {
	text := compilerFlagRootValue(env.expandVariableView(prefix.string()), env)
	if vfsHasPrefix(text) {
		root := srcRootDirVFS
		if text[2] == 'B' {
			root = bldRootDirVFS
		}
		return rosPathPrefix{text: internStr(text[vfsPrefixLen:]), root: root}
	}
	return rosPathPrefix{text: internStr(text)}
}

func (p rosPathPrefix) path(base, suffix string) ANY {
	rel := internV(p.text.string(), base, suffix)
	switch p.root {
	case bldRootDirVFS:
		return rel.build().any()
	case srcRootDirVFS:
		return rel.source().any()
	default:
		return rel.any()
	}
}

func (e *EmitContext) rosCommandScope() *rosEmission {
	if e.ros != nil {
		return e.ros
	}
	env := Environment{s: &e.frame.ifEnv}
	plugin := configuredRosPlugin(e.ctx.fs)
	r := &rosEmission{env: env, plugin: plugin}

	r.pathArgs = commandArgCache{name: "_ROS__INCLUDE", arena: e.ctx.na.anys}
	if e.d.scanCtx != nil {
		for _, include := range e.d.scanCtx.rosInclude {
			r.pathArgs.values = append(r.pathArgs.values, include.rel().any())
		}
	}
	e.ros = r
	return r
}

func (r *rosEmission) bindPluginOperands() {
	r.pathPrefixes = make([]rosPathPrefix, len(r.plugin.pathPrefixes))
	for i, prefix := range r.plugin.pathPrefixes {
		r.pathPrefixes[i] = bindRosPathPrefix(r.env, prefix)
	}
	r.variables = make([][]ANY, len(r.plugin.variables))
	for i, variable := range r.plugin.variables {
		r.variables[i] = appendQuotedWords(nil, r.env.expandVariableView(r.env.string(variable)), 1)
	}
}

func (e *EmitContext) rosTool(name ARG) (NodeRef, VFS) {
	if r := e.ros; r.lastTool == name {
		return r.toolRef, r.tool
	}
	ref, file := e.tool(name)
	e.ros.lastTool, e.ros.toolRef, e.ros.tool = name, ref, file
	return ref, file
}

func rosBase(file VFS) string {
	name := path.Base(file.relString())
	return strings.TrimSuffix(name, path.Ext(name))
}

func (e *EmitContext) rosSourceCommands(meta SrcMeta, src VFS, args []ANY, call func(STR, []ANY)) {
	if meta.RosFlags&rosPluginSource != 0 {
		r := e.ros
		plan := r.plugin.plan(e.d.ros.Language, meta.RosFlags)
		if (len(plan.paths) != 0 || plan.variables) && r.pathPrefixes == nil {
			r.bindPluginOperands()
		}
		// A path can appear as an output and in several include arguments.
		var pathScratch [8]ANY
		paths := pathScratch[:0]
		if len(plan.paths) != 0 {
			base := rosBase(src)
			for _, template := range plan.paths {
				paths = append(paths, r.pathPrefixes[template.prefix].path(base, template.suffix.string()))
			}
		}
		for _, action := range plan.calls {
			args = args[:0]
			for _, operand := range action.args {
				switch operand.kind {
				case rosArgumentSource:
					args = append(args, src.any())
				case rosArgumentPath:
					args = append(args, paths[operand.value])
				case rosArgumentVariable:
					args = append(args, r.variables[operand.value]...)
				case rosArgumentLiteral:
					args = append(args, STR(operand.value).any())
				}
			}
			call(action.name, args)
		}
		return
	}

	name := meta.RosCommand.str()
	if meta.RosCommand == tokInvalid {
		name = internStr("_SRC:msg")
		if strings.HasSuffix(src.relString(), ".srv") {
			name = internStr("_SRC:srv")
		}
	}
	args = append(args, src.any())
	if meta.RosOptions != 0 {
		for option := range strings.SplitSeq(meta.RosOptions.string(), "\x00") {
			args = append(args, internAny(option))
		}
	}
	call(name, args)
}

type rosCommandOutput struct {
	path  VFS
	flags macroFlags
}

type rosCommandAttributes struct {
	cwd ANY
	env EnvVars
}

type rosCommandExpansion struct {
	emit       *EmitContext
	planning   bool
	inputs     []VFS
	tools      []VFS
	toolRefs   []NodeRef
	outputs    []rosCommandOutput
	includes   []IncludeDirective
	resources  []STR
	attributes []rosCommandAttributes
	cwd        ANY
	vars       map[string]string
	kv         KV
	exts       []KVExt
}

func (r *rosCommandExpansion) resolve(flags macroFlags, operand ANY) ANY {
	e := r.emit
	if flags&modTool != 0 {
		name := operand.relOrSelf().string()
		if rooted, ok := moduleRootedVFS(e.instance.Path.relString(), name); ok {
			name = rooted.relString()
		}
		ref, tool := e.rosTool(internArg(cleanRel(name)))
		if !slices.Contains(r.tools, tool) {
			r.tools = append(r.tools, tool)
			r.toolRefs = append(r.toolRefs, ref)
		}
		return tool.any()
	}

	input := operand.vfs()
	if input == 0 {
		if r.planning {
			input = e.sourceInputForSchedulingOf(operand)
		} else {
			input = e.runProgramInputVFSOf(operand)
		}
	}
	if !slices.Contains(r.inputs, input) {
		r.inputs = append(r.inputs, input)
	}
	return input.any()
}

func (r *rosCommandExpansion) attribute(flags macroFlags, _ ANY, value ANY) ANY {
	switch {
	case flags&modOutput != 0:
		out := value.vfs()
		if out != 0 && out.rel().cleanPath() {
			out = out.rel().build()
		} else {
			out = copyFileOutputVFS(r.emit.instance.Path.relString(), value.string())
		}
		r.outputs = append(r.outputs, rosCommandOutput{out, flags})
		return out.any()
	case flags&modOutputInclude != 0:
		r.includes = append(r.includes, IncludeDirective{kind: includeQuoted, outputInclude: true, target: includeTarget(value)})
	case flags&modCwd != 0:
		r.cwd = value
	case flags&modEnv != 0:
		r.setEnv(value.string())
	case flags&modKeyValue != 0:
		r.exts = appendCommandKV(&r.kv, r.exts, value.string())
	}
	return value
}

func (r *rosCommandExpansion) setEnv(text string) {
	if r.vars == nil {
		r.vars = make(map[string]string)
	}
	setCommandEnvironment(r.vars, text)
}

func (r *rosCommandExpansion) endCommand() {
	r.attributes = append(r.attributes, rosCommandAttributes{r.cwd, commandEnvironment(r.vars, r.emit.ctx.na, nil)})
	r.cwd = 0
	clear(r.vars)
}

type rosCommandScratch struct {
	expansion rosCommandExpansion
	locals    [4]confMacroBinding
	bindings  [64]confMacroBinding
	arena     BumpAllocator[confMacroBinding]
	source    [1]ANY
	callArgs  [16]ANY
	words     []ANY
	files     [4]VFS
	tools     [2]VFS
	refs      [2]NodeRef
	outputs   [5]rosCommandOutput
	includes  [16]IncludeDirective
	attrs     [2]rosCommandAttributes
}

var rosBuildRoot, rosSourceRoot = [...]ANY{strB.any()}, [...]ANY{strS.any()}

func (e *EmitContext) expandRosSource(meta SrcMeta, src VFS, plan bool, visit func(*rosCommandExpansion, []ANY)) {
	r := e.rosCommandScope()
	work := rosCommandScratches.get()[:1]
	scratch := &work[0]

	defer func() {
		scratch.expansion = rosCommandExpansion{}
		clear(scratch.attrs[:])
		clear(scratch.locals[:])
		clear(scratch.bindings[:])
		rosCommandScratches.put(work)
	}()

	expansion := &scratch.expansion
	*expansion = rosCommandExpansion{emit: e, planning: plan}
	scratch.arena = BumpAllocator[confMacroBinding]{chunk: scratch.bindings[:]}
	conf := e.instance.Platform.conf
	scratch.source[0] = src.any()
	scratch.locals = [...]confMacroBinding{
		{name: internStr("SRC"), values: scratch.source[:], bound: true},
		{name: internStr("B"), values: rosBuildRoot[:], bound: true},
		{name: internStr("S"), values: rosSourceRoot[:], bound: true},
		{name: internStr(r.pathArgs.name), values: r.pathArgs.values, bound: true},
	}
	scope := commandBindings{
		env: r.env, locals: scratch.locals[:], moduleVars: scratch.locals[:], conf: conf, planning: plan, discardArgs: plan,
		resolve: expansion.resolve,
		effects: &commandEffects{attribute: expansion.attribute, endCommand: expansion.endCommand, bindings: &scratch.arena, argCache: &r.pathArgs},
	}
	if !plan && len(r.env.s.resourceBindings) != 0 {
		scope.env.resourceUses = &expansion.resources
	}

	e.rosSourceCommands(meta, src, scratch.callArgs[:0], func(name STR, args []ANY) {
		command := conf.program.commands[name.string()]
		if command == nil || command.cmd == "" {
			return
		}
		expansion.inputs, expansion.tools, expansion.toolRefs = scratch.files[:0], scratch.tools[:0], scratch.refs[:0]
		expansion.outputs, expansion.includes = scratch.outputs[:0], scratch.includes[:0]
		expansion.attributes, expansion.cwd = scratch.attrs[:0], 0
		expansion.kv, expansion.exts, expansion.resources = KV{}, expansion.exts[:0], expansion.resources[:0]
		argv := scope.appendMacroCommand(scratch.words[:0], command, args, name.string())
		if !plan {
			expansion.endCommand()
		}
		visit(expansion, argv)
		scratch.words = argv[:0]
	})
}

func (e *EmitContext) rosSourcePosition(meta SrcMeta) ([]VFS, []VFS, int32) {
	if e.d.ros == nil {
		return nil, e.srcInsCandidate(meta.Source), 0
	}

	src := e.schedulingSourceANY(meta.Source, meta.Resolved)
	var storage [8]VFS
	var noAutoStorage [2]VFS
	inputs := storage[:0]
	noAuto := noAutoStorage[:0]
	mark := len(e.prodVFS)
	e.expandRosSource(meta, src, true, func(cmd *rosCommandExpansion, _ []ANY) {
		for _, out := range cmd.outputs {
			if out.flags&(modNoAuto|modTmp) != 0 {
				noAuto = append(noAuto, out.path)
			} else {
				e.prodVFS = append(e.prodVFS, out.path)
			}
		}
		for _, input := range cmd.inputs {
			if input.isBuild() && !slices.Contains(inputs, input) {
				inputs = append(inputs, input)
			}
		}
	})
	autoOutputs := int32(len(e.prodVFS) - mark)
	e.prodVFS = append(e.prodVFS, noAuto...)
	outputs := e.prodVFSTake(mark)
	mark = len(e.prodVFS)
	e.prodVFS = append(e.prodVFS, inputs...)
	return outputs, e.prodVFSTake(mark), autoOutputs
}

type rosImportedMessage struct {
	dir, name string
}

func (e *EmitContext) emitRosSource(meta SrcMeta) {
	ctx, d := e.ctx, e.d
	reportNoOutputs := func() {
		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()),
			Error: "macro 8 resulted in no outputs, can't add to graph"})
	}
	if d.ros == nil {
		reportNoOutputs()

		return
	}

	src := e.sourceForEmission(meta)
	r := e.rosCommandScope()
	closure := e.scanner.walkClosure(src, d.scanCtx, scanDomainRos)
	var importStorage [8]rosImportedMessage
	imports := importStorage[:0]

	if d.ros.Language == LangCPP || d.ros.Language == LangRosBindings {
		children, _ := e.scanner.cachedChildren(src)
		for _, dep := range children {
			dir := path.Dir(dep.relString())
			kind := path.Base(dir)
			if kind == "msg" || kind == "srv" && r.plugin.services {
				dir = path.Dir(dir)
			}
			imports = append(imports, rosImportedMessage{dir: cleanRel(dir), name: rosBase(dep)})
		}
	}

	base := rosBase(src)
	mapImports := rosSplitGeneration(r.env)
	service := strings.HasSuffix(src.relString(), ".srv")
	emitted := false
	e.expandRosSource(meta, src, false, func(cmd *rosCommandExpansion, args []ANY) {
		if len(cmd.outputs) == 0 {
			return
		}
		emitted = true
		e.emitRosAction(meta, cmd, args, closure, base, mapImports, service, imports)
	})
	if !emitted {
		reportNoOutputs()
	}
}

func (e *EmitContext) emitRosAction(meta SrcMeta, command *rosCommandExpansion, args []ANY, closure Closure, base string, mapImports, service bool, imports []rosImportedMessage) {
	na := e.ctx.na
	var outs [5]VFS
	outputs := outs[:0]
	for _, output := range command.outputs {
		outputs = append(outputs, output.path)
	}
	outputs = na.vfsList(outputs...)
	var cmds [2]Cmd
	commands := cmds[:0]
	for _, attrs := range command.attributes {
		section, rest := splitCommandArgs(args)
		if len(section) > 0 {
			commands = append(commands, Cmd{CmdArgs: e.rosArgChunks(section), Cwd: attrs.cwd, Env: attrs.env})
		}
		args = rest
	}

	toolRefs := na.refList(command.toolRefs...)
	var inputs [8]VFS
	files := append(append(inputs[:0], command.tools...), command.inputs...)
	var kv *KV
	switch command.kv {
	case rosKV:
		kv = &rosKV
	case KV{}:
	default:
		kv = ptr(command.kv)
	}
	node := NodeSpec{
		Node: Node{Platform: e.instance.Platform, Env: envVarsVCS, KV: kv, ForeignDepRefs: toolRefs,
			Cmds: na.cmdList(commands...), Outputs: outputs, Resources: na.strs.list(command.resources...),
			Inputs: na.rootInputList(na.vfsList(files...), closure.bucketList()...)},
		input: InputSpec{roots: na.rootInputList(na.vfsList(command.inputs...), closure.bucketList()...)},
	}
	if len(command.exts) != 0 {
		node.Node.Extra = nodeExtraKVExts(na.exts.list(command.exts...))
	}
	ref, pending := e.reserveRosAction(node)

	configured := command.includes
	var grouped ParsedIncludeSet
	if !mapImports {
		grouped = e.rosParsedIncludes(configured, imports, ".h")
	} else {
		grouped = e.rosParsedIncludes(configured, nil, "")
	}
	for _, output := range command.outputs {
		out := output.path
		parsed := grouped
		if mapImports && len(imports) > 0 {
			suffix, matched := strings.CutPrefix(path.Base(out.relString()), base)
			if matched && service {
				// The wrapper receives message types through the service part headers.
				suffix, matched = strings.CutPrefix(suffix, "Request")
				if !matched {
					suffix, matched = strings.CutPrefix(suffix, "Response")
				}
			}
			if matched && (suffix == ".h" || suffix == "_zero_copy.h" || suffix == "_ros_converter.h") {
				parsed = e.rosParsedIncludes(configured, imports, suffix)
			}
		}
		flags := actionOutputModifiers(output.flags)
		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, ProducerMainOut: outputs[0],
			GeneratorRefs: toolRefs, OnUse: pending, ParsedIncludes: parsed, OutputFlags: flags})
		if flags&(outputNoAuto|outputTemporary) != 0 {
			continue
		}
		if isCCSourceExt(out.relString()) {
			child := meta
			child.Source = out.any()
			child.Global = flags&outputGlobal != 0
			e.enqueueSrc(child)
		} else if e.d.ros.Language == LangGo && strings.HasSuffix(out.relString(), ".go") {
			e.collectGoAutoSource(out, meta.Seq)
		}
	}
}

func (e *EmitContext) rosArgChunks(args []ANY) ArgChunks {
	na := e.ctx.na
	paths := e.ros.pathArgs.args
	if len(paths) > 0 {
		start := slices.Index(args, paths[0])
		end := start + len(paths)
		if start >= 0 && end <= len(args) && slices.Equal(args[start:end], paths) {
			return na.chunkList(na.anyList(args[:start]...), paths, na.anyList(args[end:]...))
		}
	}
	return na.chunkList(na.anyList(args...))
}

func (e *EmitContext) reserveRosAction(node NodeSpec) (NodeRef, *PendingEmit) {
	ref := e.ctx.emit.reserve()

	return ref, e.pendingEmit(func() { e.emitReservedNode(node, ref) })
}

func (e *EmitContext) rosParsedIncludes(configured []IncludeDirective, imports []rosImportedMessage, suffix string) ParsedIncludeSet {
	arena := e.ctx.na.dirs
	includes := arena.alloc(len(configured) + len(imports))[:0]
	includes = append(includes, configured...)

	for _, msg := range imports {
		var header STR
		if msg.dir == "" {
			header = internV(msg.name, suffix)
		} else {
			header = internV(msg.dir, "/", msg.name, suffix)
		}
		includes = append(includes, IncludeDirective{kind: includeQuoted, target: includeTarget(header.any())})
	}

	arena.commit(len(includes))

	return ParsedIncludeSet{parsedIncludesLocal: includes[:len(includes):len(includes)]}
}

func (e *EmitContext) emitRosEmpty() {
	na := e.ctx.na
	out := build(e.instance.Path.relString(), "/empty.go")
	script := buildScriptsWriterPy
	ref := e.ctx.emit.reserve()
	inputs := append([]VFS{script}, e.ctx.scripts[script.rel()]...)
	node := NodeSpec{Node: Node{Platform: e.instance.Platform, Env: envVarsVCS, KV: &rosKV, Resources: usesPython3, Inputs: na.rootInputList(na.vfsList(inputs...)), Outputs: na.vfsList(out), Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(e.d.tc.Python3, script.any(), strFile.any(), out.any(), strContent.any(), strPackageGenerated.any())), Env: envVarsVCS})}}
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })

	e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, OnUse: pending})
	e.collectGoAutoSource(out, 0)
}
