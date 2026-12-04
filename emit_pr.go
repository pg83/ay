package main

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

var prKV = KV{P: pkPR, PC: pcYellow, ShowOut: true}

type RunProgramAuxTool struct {
	token  string
	ref    NodeRef
	bin    VFS
	rooted bool
}

type RunProgramNodeSpec struct {
	stmt          *RunProgramStmt
	toolBinPath   VFS
	toolLDRef     NodeRef
	auxTools      []RunProgramAuxTool
	inVFSs        []VFS
	inSources     []VFS
	inBuilds      []VFS
	outVFSByToken map[ANY]VFS
	stdoutVFS     VFS
	outputs       []VFS
	command       *runProgramCommand
	closureSource []VFS
	closureBuild  []VFS
}

type runProgramCommand struct {
	args      []ANY
	outputs   []VFS
	resources []STR
}

func (spec *RunProgramNodeSpec) isOutput(v VFS) bool {
	for _, out := range spec.outVFSByToken {
		if out == v {
			return true
		}
	}

	return false
}

func (e *EmitContext) emitRunProgramStmt(stmt *RunProgramStmt, plan runOutputPlan) {
	if !e.emitRunProgram(stmt, plan) {
		return
	}

	goModule := isGoModuleType(e.d.unit.Type)
	for i, output := range plan.paths {
		flags := plan.flags[i]
		if !flags.queued() {
			continue
		}

		meta := SrcMeta{Prio: stmtPrioDefault, Seq: stmt.DeclSeq, Global: flags&outputGlobal != 0}
		ext := filepath.Ext(output.relString())
		if !e.archiveInputExts.declared() && (ext == ".o" || ext == ".obj" || ext == ".a" || ext == ".lib" && !goModule) {
			e.collectObj(e.codegen.mustInfo(output).ProducerRef, output, meta)
		}

		if goModule && strings.HasSuffix(output.relString(), ".go") {
			e.codegen.use(output)
			e.collectGoAutoSource(output, stmt.DeclSeq)

			continue
		}

		if flags&outputNoAuto == 0 && generatedOutputAutoCompiles(output.relString()) {
			meta.Source = output.any()
			e.enqueueSrc(meta)
		}
	}
}

func (e *EmitContext) prepareRunProgramOutputs(stmt *RunProgramStmt) runOutputPlan {
	locals := [...]confMacroBinding{
		nativeCommandLocal("Args", stmt.Args),
		nativeCommandLocal("Tool", []ANY{stmt.ToolPath}),
	}
	operands := runOutputOperands{
		out: stmt.OUTFiles, noAuto: stmt.OUTNoAutoFiles,
		stdout: stmt.StdoutFile, stdoutNoAuto: stmt.StdoutNoAuto,
	}
	return e.planRunOutputs("RUN_PROGRAM", operands, nil, locals[:])
}

func (e *EmitContext) emitRunProgram(stmt *RunProgramStmt, plan runOutputPlan) bool {
	ctx := e.ctx
	inVFSs := make([]VFS, 0, len(stmt.INFiles))
	inSources := make([]VFS, 0, len(stmt.INFiles))
	inBuilds := make([]VFS, 0, len(stmt.INFiles))

	for _, f := range stmt.INFiles {
		v := e.runProgramInputVFSOf(f)

		inVFSs = append(inVFSs, v)

		if v.isBuild() {
			inBuilds = append(inBuilds, v)
		} else {
			inSources = append(inSources, v)
		}
	}

	if e.skipDirectoryInput("RUN_PROGRAM", "", inSources) {
		return false
	}

	e.collectSCInputs(inVFSs[:len(inVFSs)-stmt.INNoParse])

	if !e.checkActionOutputs("RUN_PROGRAM", plan.paths, slices.ContainsFunc(plan.flags, actionOutputFlags.queued)) {
		return false
	}
	commandOutputs := ctx.na.vfsList(plan.paths...)
	mainOutputVFS := commandOutputs[0]

	protoImportPbH := prProtoImportPbH(ctx.parsers, inVFSs, e.dirScratch[:0])

	e.dirScratch = protoImportPbH

	tool := stmt.ToolPath.relOrSelf()

	if !tool.cleanPath() {
		tool = internStr(filepath.Clean(tool.string()))
	}

	res := e.foreignToolResult(internArgSTR(tool))

	if res.LDPath == nil {
		throwFmt("gen: tool %s has no linkable output", stmt.ToolPath.string())
	}

	auxTools := e.resolveRunProgramAuxTools(anyStrs(stmt.ToolPaths))
	generatorRefs := []NodeRef{res.LDRef}

	for _, tool := range auxTools {
		generatorRefs = append(generatorRefs, tool.ref)
	}

	generatorRefs = ctx.na.refList(dedupRefs(generatorRefs)...)

	prRef := ctx.emit.reserve()

	e.collectCPPStyleInputs(inVFSs...)

	snap := &prSnap{
		ctx:       ctx,
		scanner:   e.scanner,
		scanCtx:   e.d.scanCtx,
		inVFSs:    ctx.na.vfsList(inVFSs...),
		inSources: ctx.na.vfsList(inSources...),
		inBuilds:  ctx.na.vfsList(inBuilds...),
	}

	spec := RunProgramNodeSpec{
		stmt:          stmt,
		toolBinPath:   *res.LDPath,
		toolLDRef:     res.LDRef,
		auxTools:      auxTools,
		inVFSs:        snap.inVFSs,
		inSources:     snap.inSources,
		inBuilds:      snap.inBuilds,
		outVFSByToken: plan.byToken,
		stdoutVFS:     plan.stdout,
		outputs:       commandOutputs,
	}

	if e.archiveInputExts.declared() && slices.ContainsFunc(commandOutputs, e.archiveInputExts.accepts) {
		// AUTO_INPUT follows the order of the producer's resolved outputs.
		command := spec.renderCommand(ctx.na, Environment{s: &e.frame.ifEnv})

		spec.command = &command
		commandOutputs = command.outputs
		mainOutputVFS = commandOutputs[0]
	}

	pe := func() {
		inputClosure := prInputClosure(snap, stmt)
		inputInduced := prInputInducedIncludes(ctx, e.codegen, snap.scanner, snap.inVFSs[:len(snap.inVFSs)-stmt.INNoParse])

		if len(inputInduced[parsedIncludesAll])+len(inputInduced[parsedIncludesHeader])+len(inputInduced[parsedIncludesCpp]) > 0 {
			for _, output := range commandOutputs {
				e.codegen.inheritParsedIncludes(output, prRef, inputInduced)
			}
		}

		spec.closureSource, spec.closureBuild = inputClosure.sources, inputClosure.builds

		e.emitPR(spec, prRef)
	}

	pending := e.pendingEmit(pe)
	induced := preparedInducedIncludes(stmt.InducedDeps)

	for i, out := range commandOutputs {
		e.scanner.inheritInducedIncludes(out, induced, snap.inVFSs[:len(snap.inVFSs)-stmt.INNoParse])

		parsed := prOutputParsedIncludes(ctx.na, out.any(), stmt, protoImportPbH)
		if spec.command != nil {
			i = slices.Index(plan.paths, out)
		}
		e.registerActionOutput(GeneratedFileSpec{
			OutputPath:      out,
			BuildInputs:     snap.inVFSs,
			ProducerRef:     prRef,
			ProducerMainOut: mainOutputVFS,
			GeneratorRefs:   generatorRefs,
			ParsedIncludes:  ctx.parsers.outputIncludes(out, parsed),
			OnUse:           pending,
			OutputFlags:     plan.flags[i],
		})
	}

	for _, input := range snap.inVFSs[:len(snap.inVFSs)-stmt.INNoParse] {
		snap.scanner.discoverInput(input, snap.scanCtx)
	}

	return true
}

func prProtoImportPbH(pm *IncludeParserManager, inVFSs []VFS, dst []IncludeDirective) []IncludeDirective {
	for _, v := range inVFSs {
		if v.isSource() && srcExtClassOf(v.any()) == srcExtProto {
			dst = protoDirectPbHIncludes(pm, v.relString(), "", dst)
		}
	}

	return dst
}

type prSnap struct {
	ctx       *GenCtx
	scanner   *IncludeScanner
	scanCtx   *ScanContext
	inVFSs    []VFS
	inSources []VFS
	inBuilds  []VFS
}

type PrInputClosure struct {
	sources []VFS
	builds  []VFS
}

func prInputClosure(s *prSnap, stmt *RunProgramStmt) PrInputClosure {
	var sources, builds []VFS

	for i, f := range stmt.INFiles[:len(stmt.INFiles)-stmt.INNoParse] {
		if s.inVFSs[i].isBuild() || !s.ctx.parsers.registry.scansIncludes(f.relOrSelf().string()) {
			continue
		}

		cv := s.scanner.walkClosure(s.inVFSs[i], s.scanCtx, scanDomainCC)

		cv.each(func(v VFS) {
			if v.isBuild() {
				builds = append(builds, v)
			} else {
				sources = append(sources, v)
			}
		})
	}

	return PrInputClosure{sources: s.ctx.na.dedupClosure(sources), builds: s.ctx.na.dedupClosure(builds)}
}

func prInputInducedIncludes(ctx *GenCtx, registry *CodegenRegistry, scanner *IncludeScanner, inputs []VFS) ParsedIncludeSet {
	var induced ParsedIncludeSet

	for _, input := range inputs {
		if input.isBuild() {
			registry.use(input)
		}
	}

	dedupers.with(func(seen *DeDuper) {
		var visit func(VFS)
		visit = func(input VFS) {
			if !seen.addStable(input.strID()) {
				return
			}

			var parsed ParsedIncludeSet

			passIncludes := false

			if input.isBuild() {
				if info := registry.lookup(input); info != nil {
					parsed = info.parsedIncludes()
				}
			} else {
				if extIsProto(input.relString()) {
					return
				}

				cached, ok := ctx.parsers.cache.parsed.get(input.rel())

				if !ok {
					return
				}

				parsed = cached.includes(ctx.parsers.cache)
				passIncludes = cached.parser == includeParserSwig
			}

			for _, bucket := range [...]ParsedIncludeBucket{parsedIncludesAll, parsedIncludesHeader, parsedIncludesCpp} {
				induced[bucket] = append(induced[bucket], parsed[bucket]...)
			}

			if passIncludes {
				if children, ok := scanner.cachedChildren(input); ok {
					for _, child := range children {
						visit(child)
					}
				}
			}
		}

		for _, input := range inputs {
			visit(input)
		}
	})

	for _, bucket := range [...]ParsedIncludeBucket{parsedIncludesAll, parsedIncludesHeader, parsedIncludesCpp} {
		if len(induced[bucket]) > 0 {
			induced[bucket] = ctx.na.dirList(induced[bucket]...)
		}
	}

	return induced
}

func prOutputParsedIncludes(na *NodeArenas, outFile ANY, stmt *RunProgramStmt, protoImportPbH []IncludeDirective) ParsedIncludeSet {
	local := na.dirs.alloc(len(stmt.OutputIncludes))[:0]

	for _, f := range stmt.OutputIncludes {
		local = append(local, IncludeDirective{kind: includeQuoted, outputInclude: true, target: includeTarget(f)})
	}

	na.dirs.commit(len(local))
	local = local[:len(local):len(local)]

	carryProtoImportPbH := !extIsPbH(outFile.string())
	compile := na.dirs.alloc(len(protoImportPbH))[:0]

	if carryProtoImportPbH {
		compile = append(compile, protoImportPbH...)
	}

	na.dirs.commit(len(compile))

	compile = compile[:len(compile):len(compile)]

	return ParsedIncludeSet{parsedIncludesLocal: local, parsedIncludesHeader: compile, parsedIncludesCpp: compile}
}

func resolveRunProgramAuxTools(ctx *GenCtx, toolPaths []string) []RunProgramAuxTool {
	return collectRunProgramAuxTools(toolPaths, ctx.toolResult)
}

func (e *EmitContext) resolveRunProgramAuxTools(toolPaths []string) []RunProgramAuxTool {
	return collectRunProgramAuxTools(toolPaths, e.foreignToolResult)
}

func collectRunProgramAuxTools(toolPaths []string, resolve func(ARG) *ModuleEmitResult) []RunProgramAuxTool {
	if len(toolPaths) == 0 {
		return nil
	}

	out := make([]RunProgramAuxTool, 0, len(toolPaths))
	seen := make(map[string]struct{}, len(toolPaths))

	for _, toolPath := range toolPaths {
		if _, dup := seen[toolPath]; dup {
			continue
		}

		seen[toolPath] = struct{}{}

		rooted := vfsHasPrefix(toolPath)
		modulePath := toolPath

		if rooted {
			modulePath = intern(toolPath).relString()
		}

		res := resolve(internArg(filepath.Clean(modulePath)))

		if res.LDPath == nil {
			throwFmt("gen: tool %s has no linkable output", modulePath)
		}

		out = append(out, RunProgramAuxTool{
			token:  toolPath,
			ref:    res.LDRef,
			bin:    *res.LDPath,
			rooted: rooted,
		})
	}

	return out
}

func prAuxToolTokens(tools []RunProgramAuxTool) []PrFileToken {
	toks := make([]PrFileToken, 0, len(tools))

	for _, tool := range tools {
		if !tool.rooted {
			toks = append(toks, PrFileToken{token: tool.token, rooted: tool.bin.string(), vfs: tool.bin})
		}
	}

	sort.SliceStable(toks, func(i, j int) bool {
		return len(toks[i].token) > len(toks[j].token)
	})

	return toks
}

func replaceAuxToolArg(arg ANY, tools []PrFileToken) (ANY, bool) {
	rooted, file, whole := rootBareFileArg(arg.string(), tools)

	if file == 0 {
		return arg, false
	}

	if whole {
		return file.any(), true
	}

	return internStr(rooted).any(), true
}

func (e *EmitContext) runProgramInputVFSOf(input ANY) VFS {
	if v := input.vfs(); v != 0 && v.rel().cleanPath() {
		return e.requireProducedInput("IN", "", v)
	}

	if s := input.str(); s != 0 && s.cleanPath() && !vfsHasPrefix(s.string()) {
		return e.ctx.programInputVFSID(e.instance, e.d.srcDirs, s)
	}

	return e.runProgramInputVFS(input.string())
}

func (e *EmitContext) runProgramInputVFS(rel string) VFS {
	if vfsHasPrefix(rel) {
		return e.requireProducedInput("IN", rel, copyFileInputVFS(e.ctx.fs, e.instance.Path, rel))
	}

	return e.ctx.programInputVFS(e.instance, e.d.srcDirs, rel)
}

func (ctx *GenCtx) programInputVFS(instance ModuleInstance, srcDirs []VFS, rel string) VFS {
	if vfsHasPrefix(rel) {
		return internClean(rel)
	}

	registry := ctx.scannerForPlatform(instance.Platform).codegen
	buildVFS := buildJoinClean(instance.Path.relString(), rel)

	if registry.lookup(buildVFS) != nil {
		return buildVFS
	}

	if ctx.fs.isFile(srcRootRel, rel) {
		return sourceClean(rel)
	}

	if rootBuild := buildClean(rel); registry.use(rootBuild) != nil {
		return rootBuild
	}

	return resolveSourceOrGeneratedVFS(ctx, instance, rel, srcDirs)
}

func (ctx *GenCtx) programInputVFSID(instance ModuleInstance, srcDirs []VFS, rel STR) VFS {
	registry := ctx.scannerForPlatform(instance.Platform).codegen

	if info := registry.lookupSplit(instance.Path, rel); info != nil {
		return info.OutputPath
	}

	if src := rel.source(); ctx.fs.isFileVFS(src) {
		return src
	}

	if rootBuild := rel.build(); registry.use(rootBuild) != nil {
		return rootBuild
	}

	return resolveSourceOrGeneratedID(ctx, instance, rel, srcDirs)
}

func (spec RunProgramNodeSpec) renderCommand(na *NodeArenas, dirs Environment) runProgramCommand {
	stmt := spec.stmt
	var resourceUses []STR
	var args []ANY

	dirs.resourceUses = &resourceUses

	if stmt.CallArgs != nil {
		value := compilerCommandFlags(stmt.Args, dirs)
		args = value.Args
		resourceUses = resourceKeyUnion(resourceUses, value.Resources)
	} else {
		args = expandTokens(stmt.Args, dirs, false, tokenExpandFinal)
	}

	induced := inducedDepsArgs(stmt.InducedDeps)
	cmdArgs := na.anys.alloc(1 + len(args) + len(induced))[:0]
	cmdArgs = append(cmdArgs, spec.toolBinPath.any())

	fileTokens := prBareFileTokens(stmt, spec.inVFSs, spec.outVFSByToken)
	auxToolTokens := prAuxToolTokens(spec.auxTools)
	outputs := na.vfs.alloc(len(spec.outputs))[:0]
	emittedOut := map[VFS]bool{}

	appendOutput := func(v VFS) {
		if !emittedOut[v] {
			emittedOut[v] = true
			outputs = append(outputs, v)
		}
	}

	for _, aTok := range args {
		key, toolReplaced := replaceAuxToolArg(aTok, auxToolTokens)

		if !toolReplaced {
			if rooted, file, whole := rootBareFileArg(aTok.string(), fileTokens); file != 0 {
				if spec.isOutput(file) {
					appendOutput(file)
				}

				if whole {
					cmdArgs = append(cmdArgs, file.any())

					continue
				}

				key = internStr(rooted).any()
			}
		}

		cmdArgs = append(cmdArgs, key)
	}

	cmdArgs = append(cmdArgs, induced...)
	na.anys.commit(len(cmdArgs))

	for _, output := range spec.outputs {
		appendOutput(output)
	}

	na.vfs.commit(len(outputs))

	return runProgramCommand{args: cmdArgs[:len(cmdArgs):len(cmdArgs)], outputs: outputs[:len(outputs):len(outputs)], resources: resourceUses}
}

func (e *EmitContext) emitPR(spec RunProgramNodeSpec, id NodeRef) {
	instance := e.instance
	stmt := spec.stmt
	na := e.ctx.na
	env := envVarsVCS
	dirs := Environment{s: &e.frame.ifEnv}

	if e.ctx.frameDepth > 0 {
		dirs = Environment{s: &e.ctx.frames[e.ctx.frameDepth-1].ifEnv}
	}

	var resourceUses []STR
	dirs.resourceUses = &resourceUses

	envPairs := stmt.EnvPairs

	if stmt.CallArgs != nil {
		value := compilerCommandFlags(stmt.EnvPairs, dirs)

		envPairs = value.Args
		resourceUses = resourceKeyUnion(resourceUses, value.Resources)
	} else {
		envPairs = expandTokens(stmt.EnvPairs, dirs, false, tokenExpandFinal)
	}

	if len(envPairs) > 0 {
		block := na.envs.alloc(1 + len(envPairs))[:0]

		block = append(block, envVarsVCS...)

		for _, kv := range envPairs {
			parts := strings.SplitN(kv.string(), "=", 2)

			if len(parts) == 2 {
				block = append(block, EnvVar{Name: internEnv(parts[0]), Value: internStr(parts[1]).any()})
			} else {
				block = append(block, EnvVar{Name: internEnv(kv.string()), Value: strEmpty.any()})
			}
		}

		na.envs.commit(len(block))

		env = EnvVars(block[:len(block):len(block)])
	}

	command := spec.command

	if command == nil {
		rendered := spec.renderCommand(na, dirs)
		command = &rendered
	}

	resourceUses = resourceKeyUnion(resourceUses, command.resources)
	outputs := command.outputs

	e.codegen.setMainOut(id, outputs)

	tools := na.vfs.alloc(1 + len(spec.auxTools))[:0]

	tools = append(tools, spec.toolBinPath)

	for _, tool := range spec.auxTools {
		tools = append(tools, tool.bin)
	}

	na.vfs.commit(len(tools))
	tools = tools[:len(tools):len(tools)]

	inputNode := NodeSpec{Node: Node{Inputs: na.inputList(tools, spec.inSources, spec.inBuilds), Outputs: outputs}, input: InputSpec{roots: na.inputList(spec.inVFSs), text: e.textInputSources(spec.inVFSs, len(spec.inVFSs)-stmt.INNoParse)}}

	e.includeNodeInputs(&inputNode)

	var inputs InputChunks

	dedupers.with(func(deduper *DeDuper) {
		chunks := na.inputs.alloc(len(inputNode.Inputs) + 2)[:0]

		for _, chunk := range inputNode.Inputs {
			chunks = append(chunks, na.filterSeen(deduper, chunk))
		}

		chunks = append(chunks, na.filterSeen(deduper, spec.closureSource), na.filterSeen(deduper, spec.closureBuild))
		na.inputs.commit(len(chunks))
		inputs = chunks[:len(chunks):len(chunks)]
	})

	toolRefs := na.noderefs.alloc(len(spec.auxTools) + 1)[:0]

	for _, tool := range spec.auxTools {
		if tool.ref != 0 {
			toolRefs = append(toolRefs, tool.ref)
		}
	}

	if spec.toolLDRef != 0 {
		toolRefs = append(toolRefs, spec.toolLDRef)
	}

	na.noderefs.commit(len(toolRefs))

	toolRefs = toolRefs[:len(toolRefs):len(toolRefs)]

	cmd := Cmd{
		CmdArgs: na.chunkList(command.args),
		Env:     env, Resources: resourceUses,
	}

	cmd.Stdout = spec.stdoutVFS

	if stmt.CWD != nil {
		cmd.Cwd = cwdANY(expandToken((*stmt.CWD).string(), dirs, tokenExpandFinal))
	}

	kv := stmt.KV

	if kv == nil {
		kv = &prKV
	}

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(cmd),
		Env:  env, Inputs: inputs, Outputs: outputs,
		KV:             kv,
		ForeignDepRefs: toolRefs,
		DepRefs:        inputNode.DepRefs,
		regularChunks:  inputNode.regularChunks}, input: InputSpec{roots: inputNode.input.roots, text: inputNode.input.text},
	}

	if fixes := inputNode.inputFixes(); fixes != nil {
		node.Node.extra().InputFixes = fixes
	}

	e.resolveNodeCodegenRefs(&node)
	e.ctx.emit.emitReservedNodePtr(&node.Node, id)
}

type PrFileToken struct {
	token  string
	rooted string
	vfs    VFS
}

func prBareFileTokens(stmt *RunProgramStmt, inVFSs []VFS, outVFSByToken map[ANY]VFS) []PrFileToken {
	toks := make([]PrFileToken, 0, len(stmt.INFiles)+len(stmt.OUTFiles)+len(stmt.OUTNoAutoFiles))

	add := func(tok ANY, vfs VFS) {
		if vfs == 0 || tok.vfs() != 0 {
			return
		}

		t := tok.string()

		toks = append(toks, PrFileToken{token: t, rooted: vfs.string(), vfs: vfs})
	}

	for i, f := range stmt.INFiles {
		add(f, inVFSs[i])
	}

	for _, f := range stmt.OUTFiles {
		add(f, outVFSByToken[f])
	}

	for _, f := range stmt.OUTNoAutoFiles {
		add(f, outVFSByToken[f])
	}

	sort.SliceStable(toks, func(i, j int) bool {
		return len(toks[i].token) > len(toks[j].token)
	})

	return toks
}

func rootBareFileArg(arg string, toks []PrFileToken) (rooted string, file VFS, whole bool) {
	for _, c := range toks {
		idx := strings.Index(arg, c.token)

		if idx < 0 {
			continue
		}

		end := idx + len(c.token)
		beforeOK := idx == 0 || isBareTokenBoundary(arg[idx-1])
		afterOK := end == len(arg) || isBareTokenBoundary(arg[end])

		if beforeOK && afterOK {
			if idx == 0 && end == len(arg) {
				return "", c.vfs, true
			}

			return arg[:idx] + c.rooted + arg[end:], c.vfs, false
		}
	}

	return arg, 0, false
}

func isBareTokenBoundary(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		return false
	case c == '.', c == '_', c == '-', c == '"', c == '/':
		return false
	}

	return true
}
