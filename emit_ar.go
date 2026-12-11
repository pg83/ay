package main

import "strings"

var (
	arKV               = KV{P: pkAR, PC: pcLightRed, ShowOut: true}
	archiveNameScratch []byte
	strArTypeLLVM      = internStr(arTypeLLVM)
	strArFormatGNU     = internStr(arFormatGNU)
)

const (
	arTypeLLVM  = "LLVM_AR"
	arFormatGNU = "gnu"
)

func (e *EmitContext) emitARNamed(
	instance ModuleInstance,
	archiveBaseName string,
	objRefs []NodeRef,
	objPaths []VFS,
	arPlugin *renderedFragment,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	archivePath := buildJoined(instance.Path.relString(), archiveBaseName)
	extra := e.linkLibExtraFor(false)
	node := composeARNode(instance, archivePath, objRefs, objPaths, arPlugin, extra, tc, hostP, emit.nodeArenas())
	buildDeps := e.archiveBuildDeps(node.DepRefs, extra)

	e.includeNodeInputs(&node)
	e.appendModuleOutputs(&node)
	e.resolveNodeCodegenRefs(&node)

	ref := emit.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func (e *EmitContext) emitARNamedTagged(
	instance ModuleInstance,
	archiveBaseName string,
	tag STR,
	objRefs []NodeRef,
	objPaths []VFS,
	arPlugin *renderedFragment,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	return e.emitARNamed(instance, archiveBaseName, objRefs, objPaths, arPlugin, tc, hostP, emit)
}

func (e *EmitContext) emitARGlobalNamedTagged(
	instance ModuleInstance,
	archiveBaseName string,
	tag STR,
	objRefs []NodeRef,
	objPaths []VFS,
	arPlugin *renderedFragment,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	assert(len(objRefs) == len(objPaths), "emitARGlobalNamedTagged: objRefs/objPaths length mismatch")

	archivePath := buildJoined(instance.Path.relString(), archiveBaseName)

	return e.emitARNode(instance, archivePath, tag, objRefs, objPaths, arPlugin, tc, hostP, emit)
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

func (e *EmitContext) arName(moduleDir, prefix, name string) string {
	prefix, suffix := e.instance.Platform.archiveNaming(prefix)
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
	_, suffix := e.instance.Platform.archiveNaming(prefix)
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
	arPlugin *renderedFragment,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	extra := e.linkLibExtraFor(true)
	node := composeARNode(instance, archivePath, objRefs, objPaths, arPlugin, extra, tc, hostP, emit.nodeArenas())
	buildDeps := e.archiveBuildDeps(node.DepRefs, extra)

	e.includeNodeInputs(&node)
	e.resolveNodeCodegenRefs(&node)

	ref := emit.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func composeARNode(instance ModuleInstance, archivePath VFS, objRefs []NodeRef, objPaths []VFS, arPlugin, extraInput *renderedFragment, tc ModuleToolchain, hostP *Platform, na *NodeArenas) NodeSpec {
	if instance.Platform.MSVC {
		return composeMSVCLibNode(instance, archivePath, objRefs, objPaths, tc, na)
	}

	cmdEnv := hostP.toolEnv()
	plugin := 0

	if arPlugin != nil {
		plugin = len(arPlugin.args)
	}

	if extraInput != nil {
		plugin += len(extraInput.args)
	}

	tail := na.anys.alloc(2 + plugin + len(objPaths))[:0]

	if arPlugin != nil {
		tail = append(tail, arPlugin.args...)
	}

	tail = append(tail, arg2.any(), archivePath.any())

	for _, p := range objPaths {
		tail = append(tail, p.any())
	}

	if extraInput != nil {
		tail = append(tail, extraInput.args...)
	}

	na.anys.commit(len(tail))

	cmdArgs := na.chunkList(tc.ARCmdHead, tail[:len(tail):len(tail)])
	inputs := 1

	if arPlugin != nil {
		inputs += len(arPlugin.inputs)
	}

	if extraInput != nil {
		inputs += len(extraInput.inputs)
	}

	inputTail := na.vfs.alloc(inputs)[:0]

	inputTail = append(inputTail, buildScriptsLinkLibPy)

	if arPlugin != nil {
		inputTail = append(inputTail, arPlugin.inputs...)
	}

	if extraInput != nil {
		inputTail = append(inputTail, extraInput.inputs...)
	}

	na.vfs.commit(len(inputTail))

	inputTail = inputTail[:len(inputTail):len(inputTail)]

	// The members run in the order of the module, sources among outputs: an input chunk
	// keeps one root.
	objInputs := appendRootInputRuns(InputChunks(inputChunkScratches.get()), na.vfsList(objPaths...))
	topEnv := hostP.toolEnv()
	// A producer of several members is one dependency of the archive.
	deps := na.refList(dedup(na.objectBuildRefs(objRefs, objPaths))...)

	n := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: cmdArgs,
			Env: cmdEnv}),
		Env: topEnv, Inputs: na.rootInputList(inputTail, objInputs...), KV: &arKV,
		Outputs:   na.vfsList(archivePath),
		DepRefs:   deps,
		Resources: instance.Platform.UsesPython3Clang},
	}

	inputChunkScratches.put(objInputs)

	return n
}

// The build dependencies of an archive: its objects and the producers of the inputs
// $_LD_LINK_LIB_EXTRA_INPUT gives its command (the ${hide;input:_SDC_PCH_INPUTS} of
// GEN_PCH_FILE, build/internal/conf/project_specific/sdc/sdc.conf), which ymake makes
// EDT_BuildFrom inputs of the module command like the objects, so the tools behind them
// are configured for the host graph.
func (e *EmitContext) archiveBuildDeps(objects []NodeRef, extra *renderedFragment) []NodeRef {
	if extra == nil || len(extra.inputs) == 0 {
		return e.ctx.na.refList(objects...)
	}

	refs := append([]NodeRef(nil), objects...)

	for _, input := range extra.inputs {
		if info := e.codegen.lookup(input); info != nil {
			refs = append(refs, info.ProducerRef)
		}
	}

	return e.ctx.na.refList(dedupRefs(refs)...)
}
