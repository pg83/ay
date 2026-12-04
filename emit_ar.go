package main

import (
	"slices"
	"strings"
)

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

func configuredArchivePlugin(env Environment, plugin STR) STR {
	// LINK_LIB and GLOBAL_LINK_LIB share _LD_ARCHIVER. Its active command
	// determines whether the final _AR_PLUGIN value is an archive input.
	command := substMacroDeeply(env.string(envLdArchiver), nil, env, nil, &substPolicy{command: true, keepModifiers: true})

	for ref := range macroRefs(command) {
		if !ref.raw && ref.flags&(modInput|modHide) == modInput && ref.name == envArPlugin.string() {
			return env.expandVariableSTR(plugin.string())
		}
	}

	return 0
}

func (e *EmitContext) emitARNamed(
	instance ModuleInstance,
	archiveBaseName string,
	objRefs []NodeRef,
	objPaths []VFS,
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	archivePath := buildJoined(instance.Path.relString(), archiveBaseName)
	node := e.composeARNode(instance, archivePath, objRefs, objPaths, tc, hostP, emit.nodeArenas())
	buildDeps := e.ctx.na.refList(node.DepRefs...)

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
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	return e.emitARNamed(instance, archiveBaseName, objRefs, objPaths, tc, hostP, emit)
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
	tc ModuleToolchain,
	hostP *Platform,
	emit *StreamingEmitter,
) NodeRef {
	node := e.composeARNode(instance, archivePath, objRefs, objPaths, tc, hostP, emit.nodeArenas())
	buildDeps := e.ctx.na.refList(node.DepRefs...)

	e.includeNodeInputs(&node)
	e.resolveNodeCodegenRefs(&node)

	ref := emit.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func (e *EmitContext) composeARNode(instance ModuleInstance, archivePath VFS, objRefs []NodeRef, objPaths []VFS, tc ModuleToolchain, hostP *Platform, na *NodeArenas) NodeSpec {
	if instance.Platform.MSVC {
		return composeMSVCLibNode(instance, archivePath, objRefs, objPaths, tc, na)
	}

	var plugin VFS

	if name := e.d.arPlugin; name != 0 {
		plugin = e.resolveModuleSourceVFS(name.any(), e.d.srcDirs)
		plugin = e.requireProducedInput("AR_PLUGIN", name.string(), plugin)
	}

	cmdEnv := hostP.toolEnv()
	tail := na.anys.alloc(4 + len(objPaths))[:0]

	if plugin != 0 {
		tail = append(tail, argPlugin.any(), plugin.any())
	}

	tail = append(tail, arg2.any(), archivePath.any())

	for _, p := range objPaths {
		tail = append(tail, p.any())
	}

	na.anys.commit(len(tail))

	cmdArgs := na.chunkList(tc.ARCmdHead, tail[:len(tail):len(tail)])
	inputTail := na.vfs.alloc(2)[:0]

	inputTail = append(inputTail, buildScriptsLinkLibPy)

	if plugin != 0 && !slices.Contains(objPaths, plugin) {
		inputTail = append(inputTail, plugin)
	}

	na.vfs.commit(len(inputTail))

	inputTail = inputTail[:len(inputTail):len(inputTail)]

	objInputs := na.vfsList(objPaths...)
	topEnv := hostP.toolEnv()
	deps := na.refList(na.objectBuildRefs(objRefs, objPaths)...)

	if plugin.isBuild() {
		// Keep the producer among the archive's direct build dependencies.
		if info := e.codegen.lookup(plugin); info != nil && info.ProducerRef != 0 && !slices.Contains(deps, info.ProducerRef) {
			deps = na.refsJoined(deps, []NodeRef{info.ProducerRef})
		}
	}

	n := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: cmdArgs,
			Env: cmdEnv}),
		Env: topEnv, Inputs: na.rootInputList(inputTail, objInputs), KV: &arKV,
		Outputs:   na.vfsList(archivePath),
		DepRefs:   deps,
		Resources: instance.Platform.UsesPython3Clang},
	}

	return n
}
