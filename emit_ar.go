package main

import (
	"slices"
	"strings"
)

var (
	arKV                   = KV{P: pkAR, PC: pcLightRed, ShowOut: true}
	archiveNameScratch     []byte
	strArTypeLLVM          = internStr(arTypeLLVM)
	strArFormatGNU         = internStr(arFormatGNU)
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

const (
	arTypeLLVM  = "LLVM_AR"
	arFormatGNU = "gnu"
)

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
	node := e.composeARNode(instance, archivePath, false, objRefs, objPaths, tc, hostP, emit.nodeArenas())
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
	node := e.composeARNode(instance, archivePath, true, objRefs, objPaths, tc, hostP, emit.nodeArenas())
	buildDeps := e.ctx.na.refList(node.DepRefs...)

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
	deps := na.refList(na.objectBuildRefs(objRefs, objPaths)...)
	args, inputs, deps, tools := e.bindArchiveCommand(global, archivePath, objPaths, deps, tc, na)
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

func (e *EmitContext) bindArchiveCommand(global bool, archive VFS, objPaths []VFS, deps []NodeRef, tc ModuleToolchain, na *NodeArenas) (ArgChunks, []VFS, []NodeRef, []NodeRef) {
	command, target := envLinkLib, strArchiveTarget
	if global {
		command, target = envGlobalLinkLib, strGlobalArchiveTarget
	}

	var members [16]ANY
	objects := slices.Grow(members[:0], len(objPaths))
	for _, path := range objPaths {
		objects = append(objects, path.any())
	}

	var inputScratch [4]VFS
	var depScratch, toolScratch [4]NodeRef
	inputs, producers := inputScratch[:0], depScratch[:0]
	tools := toolScratch[:0]
	locals := [...]confMacroBinding{
		{name: target, values: []ANY{archive.any()}, bound: true},
		{name: strArchiveAutoInput, values: objects, bound: true},
		{name: strArchivePython, values: []ANY{tc.Python3}, bound: true},
		{name: strArchiveTool, values: []ANY{tc.AR.any()}, bound: true},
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
			var path VFS
			if flags&modTool != 0 {
				var producer NodeRef
				producer, path = e.tool(internArgSTR(operand.relOrSelf()))
				if !slices.Contains(tools, producer) {
					tools = append(tools, producer)
				}
			} else {
				path = e.configuredCommandInput(operand)
				if info := e.codegen.lookup(path); info != nil && info.ProducerRef != 0 &&
					!slices.Contains(deps, info.ProducerRef) && !slices.Contains(producers, info.ProducerRef) {
					producers = append(producers, info.ProducerRef)
				}
			}

			if !slices.Contains(inputs, path) && !slices.Contains(objPaths, path) {
				inputs = append(inputs, path)
			}
			return path.any()
		},
		effects: &commandEffects{attribute: func(flags macroFlags, _ ANY, value ANY) ANY {
			if flags&modOutput != 0 {
				return copyFileOutputVFS(e.instance.Path.relString(), value.string()).any()
			}
			return value
		}},
	}

	var words [24]ANY
	args := scope.appendRef(words[:0], &macroRef{name: command.string()})
	if len(producers) != 0 {
		// These producers are direct build dependencies, including hidden inputs.
		deps = na.refsJoined(deps, producers)
	}

	var chunks ArgChunks
	if n := len(tc.ARCmdHead); len(args) >= n && slices.Equal(args[:n], tc.ARCmdHead) {
		chunks = na.chunkList(tc.ARCmdHead, na.anyList(args[n:]...))
	} else {
		chunks = na.chunkList(na.anyList(args...))
	}

	return chunks, na.vfsList(inputs...), deps, na.refList(tools...)
}
