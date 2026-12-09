package main

import "path"

func moduleOutputPath(result *ModuleEmitResult) VFS {
	if result.ARPath != nil {
		return *result.ARPath
	}

	if result.ArchiveFile != 0 {
		return result.ArchiveFile
	}

	if result.LDPath != nil {
		return *result.LDPath
	}

	return 0
}

func (e *EmitContext) appendModulePeer(paths []VFS, result *ModuleEmitResult, capacity int) []VFS {
	output := moduleOutputPath(result)

	if output == 0 {
		return paths
	}

	info := e.codegen.moduleInputs(output)

	if info == nil || len(info.Includes) == 0 && len(info.Templates) == 0 && len(info.Globals) == 0 && len(info.CythonGlobalIncludes) == 0 {
		return paths
	}

	if paths == nil {
		paths = e.ctx.na.vfs.alloc(capacity)[:0]
	}

	return append(paths, output)
}

func (e *EmitContext) moduleCythonIncludes(peers []VFS) []VFS {
	var chunks [][]VFS

	for _, peer := range peers {
		if info := e.codegen.moduleInputs(peer); info != nil && len(info.CythonGlobalIncludes) > 0 {
			chunks = append(chunks, info.CythonGlobalIncludes)
		}
	}

	return e.ctx.na.dedupClosure(nil, chunks)
}

func (e *EmitContext) modulePeerInputs(peers []VFS) InputChunks {
	inputs := e.ctx.na.inputs.alloc(2 * len(peers))
	k := 0

	for _, peer := range peers {
		if info := e.codegen.moduleInputs(peer); info != nil {
			if len(info.Includes) > 0 {
				inputs[k] = info.Includes
				k++
			}

			// The templates of a peer are inputs of the node that builds from its output,
			// and a module does not pass them on (the .in rule of the JSON visitor works on
			// a BuildFrom edge, devtools/ymake/json_visitor.cpp).
			if len(info.Templates) > 0 {
				inputs[k] = info.Templates
				k++
			}
		}
	}

	e.ctx.na.inputs.commit(k)

	return inputs[:k:k]
}

func (e *EmitContext) emitModuleNode(node NodeSpec, useGlobals bool) NodeRef {
	buildDeps := e.ctx.na.refList(node.DepRefs...)

	var peers []VFS

	if e.peers != nil {
		peers = e.peers.Modules
	}

	e.includeNodeInputs(&node)
	node.Inputs = e.appendModuleInputs(node.Inputs, peers, useGlobals)
	e.appendModuleOutputs(&node)
	e.resolveNodeCodegenRefs(&node)

	ref := e.ctx.emit.emitNodePtr(&node.Node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func (e *EmitContext) appendModuleInputs(inputs InputChunks, modules []VFS, useGlobals bool) InputChunks {
	peers := e.modulePeerInputs(modules)
	count := len(inputs) + len(peers)

	if useGlobals && len(e.moduleGlobalInputs) > 0 {
		count += len(e.moduleGlobalInputs)
	}

	if count == len(inputs) {
		return inputs
	}

	var result InputChunks

	dedupers.with(func(dd *DeDuper) {
		out := e.ctx.na.inputs.alloc(count)
		k := copy(out, inputs)

		for _, chunk := range inputs {
			for _, input := range chunk {
				dd.addStable(input.strID())
			}
		}

		for _, chunk := range peers {
			if unseen := e.ctx.na.filterSeen(dd, chunk); len(unseen) > 0 {
				out[k] = unseen
				k++
			}
		}

		if useGlobals {
			if unseen := e.ctx.na.filterSeen(dd, e.moduleGlobalInputs); len(unseen) > 0 {
				k = len(appendRootInputRuns(out[:k], unseen))
			}
		}

		e.ctx.na.inputs.commit(k)
		result = out[:k:k]
	})

	return result
}

func (e *EmitContext) collectPeerModuleGlobals() {
	var peers, inputs [][]VFS

	if e.peers != nil {
		for _, peer := range e.peers.Modules {
			if info := e.codegen.moduleInputs(peer); info != nil && info.PassPeers && len(info.Globals) > 0 {
				peers = append(peers, info.Globals)
				inputs = append(inputs, info.GlobalInputs)
			}
		}
	}

	if len(peers) == 0 {
		e.moduleGlobals = e.ctx.na.dedupClosure(e.moduleGlobals)
		e.moduleGlobalInputs = e.ctx.na.dedupClosure(e.moduleGlobalInputs)

		return
	}

	if len(e.moduleGlobals) > 0 {
		peers = append(peers, e.moduleGlobals)
		inputs = append(inputs, e.moduleGlobalInputs)
	}

	e.moduleGlobals = e.ctx.na.dedupClosure(nil, peers)
	e.moduleGlobalInputs = e.ctx.na.dedupClosure(nil, inputs)
}

func (e *EmitContext) collectModuleGlobalSource(src ANY) bool {
	switch path.Ext(src.string()) {
	case ".a", ".lib", ".mf", ".supp", ".sbom", ".ld", ".sdcmeta", ".pyplugin", ".pyres":
	default:
		return false
	}

	input := e.moduleSourceVFS(src)

	if input.isSource() {
		sc := e.scanner.getScanCtx(e.d.scanCtx, scanDomainCC, nil)
		closure := sc.closureOf(input)

		e.scanner.putScanCtx(sc)
		e.moduleGlobals = append(e.moduleGlobals, input)
		e.moduleGlobalInputs = append(e.moduleGlobalInputs, closure.self)

		for _, bucket := range closure.bucketList() {
			e.moduleGlobalInputs = append(e.moduleGlobalInputs, bucket...)
		}
	}

	return true
}

func (d *ModuleData) useGlobalCmd(p *Platform) bool {
	switch d.unit.Type {
	case tokPy2Library, tokPy3Library, tokPy23Library:
		return true
	}

	return !p.windows() || isPythonProtoModule(d)
}

func (d *ModuleData) fakeModuleSet() bool {
	value, ok := d.setVars.get(strFakeModule), d.setVars.has(strFakeModule)

	return ok && stringIsTruthy(value.string())
}

// A module with nothing to build is marked fake, and then it has no archive, only when it
// asks for a fake source: TModuleBuilder::InterpretMakefile marks the module fake for
// "!HasBuildFrom && NEED_ADD_FAKE_SRC" (devtools/ymake/module_builder.cpp), and
// GEN_PCH_FILE of build/internal/conf/project_specific/sdc/sdc.conf turns the request off
// so that a header-only producer of a precompiled header keeps its archive, with the
// header as an input of it.
func (d *ModuleData) fakeSourceDisabled() bool {
	value, ok := d.setVars.get(strNeedAddFakeSrc), d.setVars.has(strNeedAddFakeSrc)

	return ok && !stringIsTruthy(value.string())
}

func (e *EmitContext) moduleIsFake(result *ModuleEmitResult) bool {
	if e.d.fakeModuleSet() {
		return true
	}

	if e.d.fakeSourceDisabled() {
		return false
	}

	return result.ARRef == 0 && result.LDRef == 0
}

func (e *EmitContext) publishModuleIncludes(result *ModuleEmitResult) {
	output := moduleOutputPath(result)

	if output == 0 && e.instance.Kind == KindForeignDescent {
		output = lDOutputPath(e.instance, dllOutputName(e.instance, e.d.moduleStmt))
	}

	if output == 0 {
		return
	}

	var peerInputs InputChunks

	passPeers := !isProgramModuleType(e.d.unit.Type) && !isDllModuleType(e.d.unit.Type)

	if value, ok := e.d.setVars.get(strPassPeers), e.d.setVars.has(strPassPeers); ok {
		passPeers = stringIsTruthy(value.string())
	}

	if passPeers && e.peers != nil {
		count := len(e.peers.Modules)

		peerInputs = e.ctx.na.inputs.alloc(count)[:0]

		for _, peer := range e.peers.Modules {
			if info := e.codegen.moduleInputs(peer); info != nil {
				peerInputs = append(peerInputs, info.Includes)
			}
		}

		e.ctx.na.inputs.commit(len(peerInputs))

		peerInputs = peerInputs[:len(peerInputs):len(peerInputs)]
	}

	globals := e.ctx.na.dedupClosure(e.moduleGlobals, [][]VFS{e.globalSources})

	var cythonPeers [][]VFS

	if e.peers != nil && len(e.peers.CythonInclude) > 0 {
		cythonPeers = append(cythonPeers, e.peers.CythonInclude)
	}

	cythonIncludes := e.ctx.na.dedupClosure(e.d.cythonAddInclGlobal, cythonPeers)

	if len(e.moduleIncludeRoots) == 0 && len(peerInputs) == 0 && len(globals) == 0 && len(cythonIncludes) == 0 {
		return
	}

	ownIncludes := e.ctx.na.vfs.alloc(len(e.moduleIncludeRoots))[:0]

	for _, root := range e.moduleIncludeRoots {
		if root.isBuild() {
			ownIncludes = append(ownIncludes, root)
		}
	}

	e.ctx.na.vfs.commit(len(ownIncludes))

	ownIncludes = ownIncludes[:len(ownIncludes):len(ownIncludes)]

	if len(ownIncludes) == 0 && len(peerInputs) == 0 && len(globals) == 0 && len(cythonIncludes) == 0 {
		return
	}

	includes := e.ctx.na.dedupClosure(ownIncludes, peerInputs)

	e.codegen.setModuleInputs(output, e.d.moduleStmt.Name, includes, globals, e.moduleGlobalInputs, cythonIncludes, passPeers)
}

func (e *EmitContext) globalPlugins() []VFS {
	return e.moduleGlobalsWithExt(".pyplugin")
}

func (e *EmitContext) globalPluginInputs() []VFS {
	return e.moduleGlobalsWithExt(".pyres")
}

func (e *EmitContext) moduleGlobalsWithExt(ext string) []VFS {
	var found []VFS

	for _, input := range e.moduleGlobals {
		if path.Ext(input.relString()) == ext {
			found = append(found, input)
		}
	}

	return found
}

func (e *EmitContext) emitLDPlugins() {
	for _, name := range e.d.ldPlugins {
		src := e.moduleSourceVFS(name)
		dst := build(e.instance.Path.relString(), "/", name.string(), ".pyplugin")
		ref := e.ctx.emit.reserve()
		instance := e.instance

		instance.Platform = e.ctx.target

		node := composeCPNode(instance, src, dst, nil, e.d.tc, e.ctx.scripts, e.ctx.na)

		e.ctx.emit.emitReservedNode(node, ref)

		e.register(GeneratedFileSpec{OutputPath: dst, PrimaryInput: src, ProducerRef: ref})
		e.moduleGlobals = append(e.moduleGlobals, dst)
		e.moduleGlobalInputs = append(e.moduleGlobalInputs, dst)
		e.moduleIncludeRoots = append(e.moduleIncludeRoots, dst)
	}
}

func (e *EmitContext) publishOwnModuleIncludedDeps() *ModuleIncludedDeps {
	stmt := e.d.moduleStmt

	if !isProgramModuleType(stmt.Name) && !isDllModuleType(stmt.Name) {
		return nil
	}

	name := programBinaryName(e.instance, stmt)

	if isDllModuleType(stmt.Name) {
		name = dllOutputName(e.instance, stmt)
	}

	var inputs []VFS
	var refs []NodeRef

	for i, meta := range e.metas {
		if meta.Global {
			inputs = append(inputs, e.outs[i])
			refs = append(refs, e.refs[i])
		}
	}

	if len(inputs) == 0 {
		return nil
	}

	deps := &ModuleIncludedDeps{Inputs: e.ctx.na.vfsList(inputs...), Refs: e.ctx.na.refList(e.ctx.na.objectBuildRefs(refs, inputs)...)}

	e.codegen.forwardModuleIncludedDeps(lDOutputPath(e.instance, name), deps)

	return deps
}
