package main

import (
	"slices"
	"strings"
)

var (
	arKV                   = KV{P: pkAR, PC: pcLightRed, ShowOut: true}
	archiveNameScratch     []byte
	envLinkLib             = internEnv("LINK_LIB")
	envGlobalLinkLib       = internEnv("GLOBAL_LINK_LIB")
	strArchiveTarget       = internStr("TARGET")
	strGlobalArchiveTarget = internStr("GLOBAL_TARGET")
	strArchiveAutoInput    = internStr("AUTO_INPUT")
	strArchiveGenerateMF   = internStr("_LD_LIB_GENERATE_MF")
	strArchiveToolchainEnv = internStr("TOOLCHAIN_ENV")
	strArchivePython       = internStr("YMAKE_PYTHON3")
	strArchiveTool         = internStr("AR_TOOL")
)

func (e *EmitContext) emitARNamed(
	instance ModuleInstance,
	archivePath VFS,
	objRefs []NodeRef,
	objPaths []VFS,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	node := e.composeARNode(instance, archivePath, false, objRefs, objPaths, tc, hostP, emit.nodeArenas())
	buildDeps := node.DepRefs

	e.includeNodeInputs(&node)
	e.resolveNodeCodegenRefs(&node)
	e.appendModuleExtraOutputs(&node.Node)

	ref := emit.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func (e *EmitContext) emitARGlobalNamedTagged(
	instance ModuleInstance,
	archiveBaseName string,
	tag STR,
	objRefs []NodeRef,
	objPaths []VFS,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	assert(len(objRefs) == len(objPaths), "emitARGlobalNamedTagged: objRefs/objPaths length mismatch")

	archivePath := buildJoined(instance.Path.relString(), archiveBaseName)

	return e.emitARNode(instance, archivePath, tag, objRefs, objPaths, tc, hostP, emit)
}

func archiveTailFor(moduleDir string) string {
	moduleDir = cleanRel(moduleDir)

	tail := moduleDir

	for i, slashes := len(moduleDir)-1, 0; i >= 0; i-- {
		if moduleDir[i] == '/' {
			slashes++

			if slashes == 3 {
				tail = moduleDir[i+1:]

				break
			}
		}
	}

	return tail
}

func archiveNameWithPrefix(moduleDir, prefix string) string {
	tail := archiveTailFor(moduleDir)
	b := append(archiveNameScratch[:0], prefix...)

	for i := 0; i < len(tail); i++ {
		c := tail[i]

		if c == '/' {
			c = '-'
		}

		b = append(b, c)
	}

	b = append(b, ".a"...)
	archiveNameScratch = b

	return internBytes(b).string()
}

func (e *EmitContext) appendArchiveTail(moduleDir string) {
	tail := archiveTailFor(moduleDir)

	for i := 0; i < len(tail); i++ {
		c := tail[i]

		if c == '/' {
			c = '-'
		}

		e.resStrBuf = append(e.resStrBuf, c)
	}
}

func (e *EmitContext) archiveAffixes(prefix string) (string, string) {
	prefix, suffix := e.instance.Platform.archiveNaming(prefix)
	if e.instance.configuredVariant != 0 {
		env := Environment{s: &e.frame.ifEnv}
		if v, ok := env.lookupENV(envMODULE_PREFIX); ok {
			prefix = env.expand(v)
		}
		if v, ok := env.lookupENV(envMODULE_SUFFIX); ok {
			suffix = env.expand(v)
		}
	}
	return prefix, suffix
}

func (e *EmitContext) arName(moduleDir, prefix, name string) string {
	prefix, suffix := e.archiveAffixes(prefix)
	start := len(e.resStrBuf)

	if name != "" {
		e.resStrBuf = append(e.resStrBuf, prefix...)
		e.resStrBuf = append(e.resStrBuf, name...)
	} else {
		e.resStrBuf = append(e.resStrBuf, prefix...)
		e.appendArchiveTail(moduleDir)
	}

	e.resStrBuf = append(e.resStrBuf, suffix...)

	return bytesString(e.resStrBuf[start:])
}

func (e *EmitContext) globalArName(moduleDir, prefix, name string) string {
	base := e.arName(moduleDir, prefix, name)
	_, suffix := e.archiveAffixes(prefix)
	start := len(e.resStrBuf)

	e.resStrBuf = append(e.resStrBuf, base[:len(base)-len(suffix)]...)
	e.resStrBuf = append(e.resStrBuf, ".global"...)
	e.resStrBuf = append(e.resStrBuf, suffix...)

	return bytesString(e.resStrBuf[start:])
}

func archiveNameWithPrefixOrName(p *Platform, moduleDir, prefix, name string) string {
	prefix, suffix := p.archiveNaming(prefix)

	if name != "" {
		return prefix + name + suffix
	}

	return strings.TrimSuffix(archiveNameWithPrefix(moduleDir, prefix), ".a") + suffix
}

func globalArchiveNameWithPrefixOrName(p *Platform, moduleDir, prefix, name string) string {
	base := archiveNameWithPrefixOrName(p, moduleDir, prefix, name)
	_, suffix := p.archiveNaming(prefix)

	return base[:len(base)-len(suffix)] + ".global" + suffix
}

func (e *EmitContext) emitARNode(
	instance ModuleInstance,
	archivePath VFS,
	tag STR,
	objRefs []NodeRef,
	objPaths []VFS,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	node := e.composeARNode(instance, archivePath, true, objRefs, objPaths, tc, hostP, emit.nodeArenas())
	buildDeps := node.DepRefs

	e.includeNodeInputs(&node)
	e.resolveNodeCodegenRefs(&node)

	ref := emit.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func (e *EmitContext) composeARNode(instance ModuleInstance, archivePath VFS, global bool, objRefs []NodeRef, objPaths []VFS, tc ModuleToolchain, hostP *Platform, na *NodeArenas) NodeSpec {
	if instance.Platform.MSVC {
		return composeMSVCLibNode(instance, archivePath, objRefs, objPaths, tc, na)
	}

	cmdEnv := hostP.toolEnv()
	deps := na.archiveBuildRefs(objRefs, objPaths)
	args, inputs, deps, tools := e.bindArchiveCommand(global, archivePath, objPaths, deps, tc.Python3, tc.AR, na)
	var inputChunks [4][]VFS
	chunks := appendRootInputRuns(inputChunks[:0], inputs)
	chunks = na.inputs.list(appendRootInputRuns(chunks, na.vfsList(objPaths...))...)

	return NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: args, Env: cmdEnv}),
		Env:  cmdEnv, Inputs: chunks, KV: &arKV,
		Outputs: na.vfsList(archivePath),
		DepRefs: deps, ForeignDepRefs: tools,
		Resources: instance.Platform.UsesPython3Clang},
	}
}

func (na *NodeArenas) archiveBuildRefs(refs []NodeRef, paths []VFS) []NodeRef {
	if len(refs) == 0 {
		return nil
	}

	block := na.noderefs.alloc(len(refs))[:0:len(refs)]
	var previous NodeRef
	for i, path := range paths {
		if !path.isSource() {
			ref := refs[i]
			if ref != 0 && ref != previous {
				block = append(block, ref)
			}
			previous = ref
		}
	}
	na.noderefs.commit(len(block))
	return block[:len(block):len(block)]
}

type archiveCommandPlan struct {
	plan       *commandPlan
	configured bool
}

func (e *EmitContext) bindArchiveCommand(global bool, archive VFS, objPaths []VFS, deps []NodeRef, python ANY, archiver VFS, na *NodeArenas) (ArgChunks, []VFS, []NodeRef, []NodeRef) {
	command, target := envLinkLib, strArchiveTarget
	if global {
		command, target = envGlobalLinkLib, strGlobalArchiveTarget
	}
	env := Environment{s: &e.frame.ifEnv}
	conf := e.instance.Platform.conf
	prepared := &conf.archiveCommands[btoi(global)]
	if !prepared.configured {
		toolVars := []STR{strArchivePython, strArchiveTool}
		params := commandPlanParams{
			scalars:        append(toolVars, target),
			firstPerAction: len(toolVars),
			files:          strArchiveAutoInput,
			empty:          []STR{strArchiveGenerateMF, strArchiveToolchainEnv},
		}
		prepared.plan = conf.state.prepareCommand(env, command, params, modOutput)
		prepared.configured = true
	}
	if p := prepared.plan; p.matches(env) {
		var argvScratch [4]ANY
		var inputScratch [4]VFS
		var depScratch [4]NodeRef
		argv := argvScratch[:0]
		inputs := archiveCommandInputs{paths: inputScratch[:0], producers: depScratch[:0]}
		for _, operand := range p.inputs {
			argv = append(argv, inputs.resolveInput(e, operand, objPaths, deps))
		}
		scalars := [...]ANY{python, archiver.any(), archive.any()}
		return p.bind(env, na, scalars[:], objPaths, argv), na.vfsList(inputs.paths...), inputs.buildDeps(na, deps), nil
	}
	return e.bindArchiveRecipe(command, target, archive, objPaths, deps, python, archiver, na)
}

type archiveCommandInputs struct {
	paths     []VFS
	producers []NodeRef
	tools     []NodeRef
}

func (in *archiveCommandInputs) resolveInput(e *EmitContext, operand ANY, objPaths []VFS, deps []NodeRef) ANY {
	path := e.configuredCommandInput(operand)
	if info := e.codegen.lookup(path); info != nil && info.ProducerRef != 0 &&
		!slices.Contains(deps, info.ProducerRef) && !slices.Contains(in.producers, info.ProducerRef) {
		in.producers = append(in.producers, info.ProducerRef)
	}
	in.recordPath(path, objPaths)
	return path.any()
}

func (in *archiveCommandInputs) recordPath(path VFS, objPaths []VFS) {
	if !slices.Contains(in.paths, path) && !slices.Contains(objPaths, path) {
		in.paths = append(in.paths, path)
	}
}

func (in *archiveCommandInputs) buildDeps(na *NodeArenas, deps []NodeRef) []NodeRef {
	if len(in.producers) != 0 {
		// These producers are direct build dependencies, including hidden inputs.
		return na.refsJoined(deps, in.producers)
	}
	return deps
}

func (e *EmitContext) bindArchiveRecipe(command ENV, target STR, archive VFS, objPaths []VFS, deps []NodeRef, python ANY, archiver VFS, na *NodeArenas) (ArgChunks, []VFS, []NodeRef, []NodeRef) {
	var members [16]ANY
	objects := slices.Grow(members[:0], len(objPaths))
	for _, path := range objPaths {
		objects = append(objects, path.any())
	}

	var inputScratch [4]VFS
	var depScratch, toolScratch [4]NodeRef
	inputs := archiveCommandInputs{paths: inputScratch[:0], producers: depScratch[:0], tools: toolScratch[:0]}
	locals := [...]confMacroBinding{
		{name: target, values: []ANY{archive.any()}, bound: true},
		{name: strArchiveAutoInput, values: objects, bound: true},
		{name: strArchivePython, values: []ANY{python}, bound: true},
		{name: strArchiveTool, values: []ANY{archiver.any()}, bound: true},
		// Archive emission supplies the tool environment and omits the manifest command.
		{name: strArchiveGenerateMF, bound: true},
		{name: strArchiveToolchainEnv, bound: true},
	}
	scope := commandBindings{
		env:        Environment{s: &e.frame.ifEnv},
		conf:       e.instance.Platform.conf,
		locals:     locals[:],
		moduleVars: locals[:],
		resolve: func(flags macroFlags, operand ANY) ANY {
			if flags&modTool == 0 {
				return inputs.resolveInput(e, operand, objPaths, deps)
			}
			producer, path := e.tool(internArgSTR(operand.relOrSelf()))
			if !slices.Contains(inputs.tools, producer) {
				inputs.tools = append(inputs.tools, producer)
			}
			inputs.recordPath(path, objPaths)
			return path.any()
		},
		effects: &commandEffects{attributeFlags: modOutput, attribute: func(flags macroFlags, _ ANY, value ANY) ANY {
			if flags&modOutput != 0 {
				return copyFileOutputVFS(e.instance.Path.relString(), value.string()).any()
			}
			return value
		}},
	}

	var words [24]ANY
	recipe := commandRef{macroRef: macroRef{name: command.string()}, nameID: command.str(), envID: command}
	args := scope.appendRef(words[:0], &recipe)
	chunks := na.chunkList(na.anyList(args...))

	return chunks, na.vfsList(inputs.paths...), inputs.buildDeps(na, deps), na.refList(inputs.tools...)
}
