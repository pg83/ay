package main

import "strings"

var (
	archiveNameScratch []byte
	strGlobalTarget    = internStr("GLOBAL_TARGET")
	strLinkLibCmd      = "$LINK_LIB"
)

func (e *EmitContext) emitARNamed(
	instance ModuleInstance,
	archiveBaseName string,
	objRefs []NodeRef,
	objPaths []VFS,
	tc ModuleToolchain,
	emit *StreamingEmitter,
) NodeRef {
	archivePath := buildJoined(instance.Path.relString(), archiveBaseName)
	text := instance.Platform.conf.moduleCommand(e.d.confModule)
	node, buildDeps := e.composeArchive(instance, archivePath, text, strTARGET, objRefs, objPaths, tc)

	e.includeNodeInputs(&node)
	e.appendModuleOutputs(&node)
	e.resolveNodeCodegenRefs(&node)

	ref := emit.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func (e *EmitContext) emitARGlobalNamedTagged(
	instance ModuleInstance,
	archiveBaseName string,
	objRefs []NodeRef,
	objPaths []VFS,
	tc ModuleToolchain,
	emit *StreamingEmitter,
) NodeRef {
	assert(len(objRefs) == len(objPaths), "emitARGlobalNamedTagged: objRefs/objPaths length mismatch")

	archivePath := buildJoined(instance.Path.relString(), archiveBaseName)
	text := instance.Platform.conf.moduleGlobalCommand(e.d.confModule)
	node, buildDeps := e.composeArchive(instance, archivePath, text, strGlobalTarget, objRefs, objPaths, tc)

	e.includeNodeInputs(&node)
	e.resolveNodeCodegenRefs(&node)

	ref := emit.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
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

// The archive of a module is the command of the module: TModuleBuilder::AddLinkDep
// (devtools/ymake/module_builder.cpp) compiles .CMD of the module ($LINK_LIB of _LIBRARY,
// build/ymake.core.conf) for its node, and TModuleBuilder::AddGlobalDep compiles .GLOBAL_CMD
// ($GLOBAL_LINK_LIB) for its global archive. The archive is $TARGET ($GLOBAL_TARGET) and the
// members are $AUTO_INPUT. TActionGraphEncoder::SubmitAction (devtools/ymake/model/action_graph.cpp)
// makes the inputs the command names build inputs of the node, like the members, so their
// producers are build dependencies of the archive.
func (e *EmitContext) composeArchive(instance ModuleInstance, archivePath VFS, text string, target STR, objRefs []NodeRef, objPaths []VFS, tc ModuleToolchain) (NodeSpec, []NodeRef) {
	ctx, d := e.ctx, e.d
	na := ctx.na

	if instance.Platform.MSVC {
		node := composeMSVCLibNode(instance, archivePath, objRefs, objPaths, tc, na)

		return node, na.refList(node.DepRefs...)
	}

	if text == "" {
		throwFmt("gen: %s: module %s has no command for its archive", instance.Path.relString(), d.moduleStmt.Name.string())
	}

	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.locals, ev.auto = nil, false

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, d.moduleStmt.Name.str())

	targets := [1]ANY{archivePath.any()}
	members := na.anys.alloc(len(objPaths))[:0]

	for _, p := range objPaths {
		members = append(members, p.any())
	}

	na.anys.commit(len(members))

	ev.auto = true
	ev.locals = []confMacroBinding{
		{name: target, values: targets[:], bound: true},
		{name: strAutoInput, values: members[:len(members):len(members)], bound: true},
	}

	ev.renderModuleCommand(e, internStr(text))

	node, _ := ev.node(e, archivePath)

	// The members run in the order of the module after the inputs of the command, sources among
	// outputs: an input chunk keeps one root.
	objInputs := appendRootInputRuns(InputChunks(inputChunkScratches.get()), na.vfsList(objPaths...))

	node.Inputs = appendInputChunks(na, node.Inputs, objInputs)
	inputChunkScratches.put(objInputs)

	// A producer of several members is one dependency of the archive.
	objects := dedup(na.objectBuildRefs(objRefs, objPaths))
	refs := append([]NodeRef(nil), objects...)

	for _, input := range ev.inputs {
		if input.path.isBuild() {
			if info := e.codegen.lookup(input.path); info != nil {
				refs = append(refs, info.ProducerRef)
			}
		}
	}

	node.DepRefs = na.refList(objects...)

	return node, na.refList(dedupRefs(refs)...)
}
