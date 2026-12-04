package main

import (
	"slices"
	"strings"
)

var (
	pyRunKV      = KV{P: pkPY, PC: pcYellow, ShowOut: true}
	luaRunKV     = KV{P: pkLU, PC: pcYellow, ShowOut: true}
	debVersionKV = KV{P: pkCL, PC: pcYellow}
)

func (e *EmitContext) emitRunPythonStmt(rp *RunPythonStmt) {
	var resourceUses []STR

	if e.peers != nil {
		value := resourceGlobalTokenValue(rp.Args, e.peers.ResourceGlobals)

		rp.Args, resourceUses = value.Args, value.Resources
		value = resourceGlobalTokenValue(rp.EnvPairs, e.peers.ResourceGlobals)
		rp.EnvPairs = value.Args
		resourceUses = resourceKeyUnion(resourceUses, value.Resources)
	}

	var registered [8]*GeneratedFileInfo
	for _, info := range e.emitRunPython(rp, resourceUses, registered[:0]) {
		path := info.OutputPath
		out := path.relString()
		flags := info.OutputFlags

		if isGoModuleType(e.d.unit.Type) && strings.HasSuffix(out, ".go") {
			e.codegen.use(path)
			e.collectGoAutoSource(path, rp.DeclSeq)

			continue
		}

		if flags&outputNoAuto != 0 {
			continue
		}

		global := flags&outputGlobal != 0
		switch {
		case !e.archiveInputExts.declared() && extIsArchiveMember(out):
			if !e.producersOnly() {
				e.collectObj(info.ProducerRef, path, SrcMeta{Prio: stmtPrioDefault, Seq: rp.DeclSeq, Global: global})
			}
		case isNativeSourceExt(out) || isCodegenProducingSrc(out):
			e.enqueueSrc(SrcMeta{Source: path.any(), Prio: stmtPrioDefault, Auto: true, Global: global})
		}
	}
}

func (e *EmitContext) emitRunPython(stmt *RunPythonStmt, resourceUses []STR, registered []*GeneratedFileInfo) []*GeneratedFileInfo {
	ctx, instance, d := e.ctx, e.instance, e.d
	auxTools := resolveRunProgramAuxTools(ctx, anyStrs(stmt.ToolPaths))
	scriptVFS := copyFileInputVFSOf(ctx.fs, instance.Path, stmt.ScriptPath)
	inVFSByToken := make(map[ANY]VFS, len(stmt.INFiles))
	inVFSs := make([]VFS, 0, len(stmt.INFiles))
	inSources := make([]VFS, 0, len(stmt.INFiles))
	inBuilds := make([]VFS, 0, len(stmt.INFiles))

	for _, f := range stmt.INFiles {
		vfs := e.runProgramInputVFS(f.string())

		inVFSByToken[f] = vfs
		inVFSs = append(inVFSs, vfs)

		if vfs.isBuild() {
			inBuilds = append(inBuilds, vfs)
		} else {
			inSources = append(inSources, vfs)
		}
	}

	if e.skipDirectoryInput("RUN_PYTHON3", "", inSources) {
		return nil
	}

	e.collectSCInputs(inVFSs[:len(inVFSs)-stmt.INNoParse])

	outVFSByToken := make(map[ANY]VFS, len(stmt.OUTFiles)+len(stmt.OUTNoAutoFiles)+len(stmt.OUTGlobalFiles)+1)
	declaredOutputs := [...][]ANY{stmt.OUTFiles, stmt.OUTNoAutoFiles, stmt.OUTGlobalFiles}

	for _, group := range declaredOutputs {
		for _, f := range group {
			outVFSByToken[f] = copyFileOutputVFS(instance.Path.relString(), f.string())
		}
	}

	var stdoutVFS *VFS

	if stmt.StdoutFile != nil {
		vfs := copyFileOutputVFS(instance.Path.relString(), stmt.StdoutFile.string())

		stdoutVFS = &vfs
		outVFSByToken[*stmt.StdoutFile] = vfs
	}

	outputTokens := make([]ANY, 0, len(outVFSByToken))

	addOutput := func(token ANY) {
		if !slices.Contains(outputTokens, token) {
			outputTokens = append(outputTokens, token)
		}
	}

	for _, arg := range stmt.Args {
		if _, ok := outVFSByToken[arg]; ok {
			addOutput(arg)
		}
	}

	for _, list := range declaredOutputs {
		for _, token := range list {
			addOutput(token)
		}
	}

	if stmt.StdoutFile != nil {
		addOutput(*stmt.StdoutFile)
	}

	outputs := ctx.na.vfs.alloc(len(outputTokens))[:0]

	for _, token := range outputTokens {
		outputs = append(outputs, outVFSByToken[token])
	}

	ctx.na.vfs.commit(len(outputs))
	outputs = outputs[:len(outputs):len(outputs)]

	var outputFlagsBuf [8]actionOutputFlags
	outputFlags := outputFlagsBuf[:0]
	if len(outputs) > cap(outputFlags) {
		outputFlags = make([]actionOutputFlags, len(outputs))
	} else {
		outputFlags = outputFlags[:len(outputs)]
	}
	e.runPythonOutputFlags(stmt, outputTokens, outputs, outputFlags)
	if !slices.ContainsFunc(outputFlags, actionOutputFlags.queued) {
		e.skipCommandOutputs(nil)
		return nil
	}
	if e.skipCommandOutputs(outputs) {
		return nil
	}

	hasCCShard, _ := splitCodegenDetect(stmt)

	var splitSrcs []VFS

	if hasCCShard {
		splitSrcs = e.splitCodegenSrcs(stmt)
	}

	pyRef := ctx.emit.reserve()

	e.collectCPPStyleInputs(scriptVFS)
	e.collectCPPStyleInputs(inVFSs...)

	interp := d.cc.TC.Python3
	kv := &pyRunKV
	resources := resourceKeyUnion(usesPython3, resourceUses)

	if stmt.KV != nil {
		kv = stmt.KV
	}

	var interpInput *VFS
	var toolRefs []NodeRef

	if stmt.Lua {
		luaLDRef, luaBinVFS := e.tool(argToolsLua)

		interp = luaBinVFS.any()
		interpInput = &luaBinVFS
		toolRefs = depRefs(luaLDRef)
		kv = &luaRunKV
		resources = resourceUses
	}

	for _, tool := range auxTools {
		toolRefs = append(toolRefs, tool.ref)
	}

	toolRefs = ctx.na.refList(dedupRefs(toolRefs)...)

	directSources := ctx.na.vfs.alloc(1 + len(inSources))[:0]

	if scriptVFS.isSource() {
		directSources = append(directSources, scriptVFS)
	}

	directSources = append(directSources, inSources...)
	ctx.na.vfs.commit(len(directSources))
	directSources = directSources[:len(directSources):len(directSources)]

	directBuilds := ctx.na.vfs.alloc(2 + len(inBuilds) + len(auxTools))[:0]

	if interpInput != nil {
		directBuilds = append(directBuilds, *interpInput)
	}

	for _, tool := range auxTools {
		directBuilds = append(directBuilds, tool.bin)
	}

	toolEnd := len(directBuilds)

	if scriptVFS.isBuild() {
		directBuilds = append(directBuilds, scriptVFS)
	}

	directBuilds = append(directBuilds, inBuilds...)
	ctx.na.vfs.commit(len(directBuilds))
	directBuilds = directBuilds[:len(directBuilds):len(directBuilds)]

	inSnapVFSs := make([]VFS, 0, len(stmt.INFiles))

	for _, f := range stmt.INFiles {
		inSnapVFSs = append(inSnapVFSs, inVFSByToken[f])
	}

	snap := &pyRunSnap{
		ctx:      ctx,
		instance: instance,
		scanner:  e.scanner,
		scanCtx:  d.scanCtx,
		inVFSs:   ctx.na.vfsList(inSnapVFSs...),
	}

	for _, input := range snap.inVFSs[:len(snap.inVFSs)-stmt.INNoParse] {
		snap.scanner.discoverInput(input, snap.scanCtx)
	}

	pe := func() {
		e.emitPYRun(stmt, scriptVFS, inVFSByToken, outVFSByToken, stdoutVFS, outputs, directSources, directBuilds, directBuilds[toolEnd:],
			e.textInputSources(snap.inVFSs, len(snap.inVFSs)-stmt.INNoParse), pyRef, interp, toolRefs, auxTools, kv, resources)
	}

	pending := e.pendingEmit(pe)
	induced := preparedInducedIncludes(stmt.InducedDeps)

	for i, token := range outputTokens {
		out := outputs[i]
		parsed := e.pyEmitsIncludes(stmt, token.string(), splitSrcs, hasCCShard)

		e.scanner.inheritInducedIncludes(out, induced, snap.inVFSs[:len(snap.inVFSs)-stmt.INNoParse])

		info := e.register(GeneratedFileSpec{
			OutputPath:      out,
			ProducerRef:     pyRef,
			ProducerMainOut: outputs[0],
			GeneratorRefs:   toolRefs,
			ParsedIncludes:  ctx.parsers.outputIncludes(out, ParsedIncludeSet{parsedIncludesLocal: parsed}),
			OnUse:           pending,
			OutputFlags:     outputFlags[i],
		})
		if flags := info.OutputFlags; flags.queued() && (flags&outputNoAuto == 0 || isGoModuleType(e.d.unit.Type)) {
			registered = append(registered, info)
		}
	}

	return registered
}

func (e *EmitContext) runPythonOutputFlags(stmt *RunPythonStmt, tokens []ANY, outputs []VFS, flags []actionOutputFlags) {
	var stdout, stdoutNoAuto []ANY
	if stmt.StdoutFile != nil {
		if stmt.StdoutNoAuto {
			stdoutNoAuto = []ANY{*stmt.StdoutFile}
		} else {
			stdout = []ANY{*stmt.StdoutFile}
		}
	}

	name := "RUN_PYTHON3"
	if stmt.Lua {
		name = "RUN_LUA"
	}
	locals := [...]confMacroBinding{
		nativeCommandLocal("OUT", stmt.OUTFiles),
		nativeCommandLocal("OUT_NOAUTO", stmt.OUTNoAutoFiles),
		nativeCommandLocal("OUT_GLOBAL", stmt.OUTGlobalFiles),
		nativeCommandLocal("STDOUT", stdout),
		nativeCommandLocal("STDOUT_NOAUTO", stdoutNoAuto),
		nativeCommandLocal("Args", stmt.Args),
		nativeCommandLocal("ScriptPath", []ANY{stmt.ScriptPath}),
	}
	for i := range flags {
		flags[i] = outputUndeclared
	}
	if e.visitConfiguredOutputs(name, locals[:], func(out VFS, declared actionOutputFlags) {
		if i := slices.Index(outputs, out); i >= 0 {
			flags[i] = flags[i]&^outputUndeclared | declared
		}
	}) {
		return
	}
	for i, token := range tokens {
		flags[i] = 0
		if slices.Contains(stmt.OUTGlobalFiles, token) {
			flags[i] |= outputGlobal
		}
		if slices.Contains(stmt.OUTNoAutoFiles, token) || stmt.StdoutNoAuto && stmt.StdoutFile != nil && token == *stmt.StdoutFile {
			flags[i] |= outputNoAuto
		}
	}
}

type pyRunSnap struct {
	ctx      *GenCtx
	instance ModuleInstance
	scanner  *IncludeScanner
	scanCtx  *ScanContext
	inVFSs   []VFS
}

func splitCodegenDetect(stmt *RunPythonStmt) (hasCCShard bool, hasHeader bool) {
	for _, f := range stmt.OUTNoAutoFiles {
		if isCCSourceExt(f.string()) {
			hasCCShard = true
		}

		if isHeaderSource(f.string()) {
			hasHeader = true
		}
	}

	return
}

func (e *EmitContext) splitCodegenSrcs(stmt *RunPythonStmt) []VFS {
	ctx, _, _ := e.ctx, e.instance, e.d
	reg := e.codegen
	seen := make(map[VFS]struct{}, 32)

	var sources []VFS

	addSource := func(v VFS) {
		if _, dup := seen[v]; dup {
			return
		}

		seen[v] = struct{}{}
		sources = append(sources, v)
	}

	addInducedSources := func(deps []TypedInclude) {
		for _, dep := range deps {
			if dep.Type == strH {
				continue
			}

			if v := dep.Include.target.vfs(); v != 0 {
				if v.isSource() && ctx.fs.isFileVFS(v) {
					addSource(v)
				}

				continue
			}
		}
	}

	for _, f := range stmt.INFiles {
		vfs := e.runProgramInputVFS(f.string())

		if info := reg.use(vfs); info != nil {
			for _, gref := range info.GeneratorRefs {
				if tool, ok := ctx.moduleByRef.get(gref); ok {
					addInducedSources(tool.InducedDeps)
				}
			}
		}
	}

	return sources
}

func (e *EmitContext) pyEmitsIncludes(stmt *RunPythonStmt, outFile string, splitSrcs []VFS, splitHasCCShard bool) []IncludeDirective {
	carries := generatedOutputCarriesIncludes(outFile) || isCodegenProducingSrc(outFile)

	if !carries && len(stmt.OutputIncludes) == 0 {
		return nil
	}

	if splitHasCCShard {
		if isCCSourceExt(outFile) || isHeaderSource(outFile) {
			includes := e.ctx.na.dirs.alloc(len(splitSrcs) + len(stmt.OutputIncludes))[:0]

			for _, src := range splitSrcs {
				includes = append(includes, IncludeDirective{kind: includeQuoted, target: includeTarget(src.rel().any())})
			}

			includes = appendOutputIncludeDirectives(includes, stmt.OutputIncludes)
			e.ctx.na.dirs.commit(len(includes))

			return includes[:len(includes):len(includes)]
		}
	}

	capacity := len(stmt.OutputIncludes)

	if carries {
		capacity += 1 + len(stmt.INFiles)
	}

	includes := appendOutputIncludeDirectives(e.ctx.na.dirs.alloc(capacity)[:0], stmt.OutputIncludes)

	e.ctx.na.dirs.commit(len(includes))

	return includes[:len(includes):len(includes)]
}

func appendOutputIncludeDirectives(includes []IncludeDirective, outputIncludes []ANY) []IncludeDirective {
	for _, f := range outputIncludes {
		if vfsHasPrefix(f.string()) {
			f = f.vfs().rel().any()
		}

		includes = append(includes, IncludeDirective{kind: includeQuoted, target: includeTarget(f)})
	}

	return includes
}

func tokenVFSByText(tokens []ANY, byToken map[ANY]VFS, text string) (VFS, bool) {
	for _, t := range tokens {
		if t.string() == text {
			vfs, ok := byToken[t]

			return vfs, ok
		}
	}

	return 0, false
}

func (e *EmitContext) emitPYRun(
	stmt *RunPythonStmt,
	scriptVFS VFS,
	inVFSByToken map[ANY]VFS,
	outVFSByToken map[ANY]VFS,
	stdoutVFS *VFS,
	outputs []VFS,
	directSources []VFS,
	directBuilds []VFS,
	dataBuilds []VFS,
	textInputs []VFS,
	id NodeRef,
	interp ANY,
	toolRefs []NodeRef,
	auxTools []RunProgramAuxTool,
	kv *KV,
	resources []STR,
) NodeRef {
	na := e.ctx.na
	env := envVarsVCS

	if len(stmt.EnvPairs) > 0 {
		block := na.envs.alloc(1 + len(stmt.EnvPairs))[:0]

		block = append(block, envVarsVCS...)

		for _, kv := range stmt.EnvPairs {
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

	induced := inducedDepsArgs(stmt.InducedDeps)
	cmdArgs := na.anys.alloc(2 + len(stmt.Args) + len(induced))[:0]

	cmdArgs = append(cmdArgs, interp, scriptVFS.any())

	auxToolTokens := prAuxToolTokens(auxTools)

	for _, aTok := range stmt.Args {
		if value, replaced := replaceAuxToolArg(aTok, auxToolTokens); replaced {
			cmdArgs = append(cmdArgs, value)

			continue
		}

		a := aTok.string()

		if a == "${ARCADIA_ROOT}" {
			cmdArgs = append(cmdArgs, argS.any())

			continue
		}

		if vfs, ok := inVFSByToken[aTok]; ok && !strings.HasPrefix(a, "-") && !strings.Contains(a, "=") {
			cmdArgs = append(cmdArgs, vfs.any())

			continue
		} else if vfs, ok := outVFSByToken[aTok]; ok && !strings.HasPrefix(a, "-") && !strings.Contains(a, "=") {
			cmdArgs = append(cmdArgs, vfs.any())

			continue
		} else if k, val, ok := strings.Cut(a, "="); ok && !strings.HasPrefix(a, "-") {
			if vfs, ok := tokenVFSByText(stmt.INFiles, inVFSByToken, val); ok {
				cmdArgs = append(cmdArgs, internV(k, "=", vfs.prefix(), vfs.relString()).any())

				continue
			}
		}

		cmdArgs = append(cmdArgs, aTok)
	}

	cmdArgs = append(cmdArgs, induced...)
	na.anys.commit(len(cmdArgs))

	cmdArgs = cmdArgs[:len(cmdArgs):len(cmdArgs)]

	inputs := na.inputs.alloc(2)[:0]

	if len(directSources) > 0 {
		inputs = append(inputs, directSources)
	}

	if len(directBuilds) > 0 {
		inputs = append(inputs, directBuilds)
	}

	na.inputs.commit(len(inputs))

	inputChunks := InputChunks(inputs[:len(inputs):len(inputs)])

	var stdoutPath VFS

	if stdoutVFS != nil {
		stdoutPath = *stdoutVFS
	}

	cmd := Cmd{CmdArgs: na.chunkList(cmdArgs), Env: env}

	if stdoutPath != 0 {
		cmd.Stdout = stdoutPath
	}

	if stmt.CWD != nil {
		cmd.Cwd = cwdANY((*stmt.CWD).string())
	}

	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(cmd),
		Env:  env, Inputs: inputChunks, KV: kv,
		Outputs:        outputs,
		ForeignDepRefs: toolRefs,
		Resources:      resources}, input: InputSpec{roots: na.inputList(directSources, dataBuilds), text: textInputs},
	}

	e.emitReservedNode(node, id)

	return id
}
