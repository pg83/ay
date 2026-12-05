package main

import (
	"path"
	"slices"
	"strings"
)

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

func (e *EmitContext) appendModulePeer(paths []VFS, output VFS, info *ModuleInputInfo, capacity int) []VFS {
	if info == nil || len(info.Includes) == 0 && info.Globals == nil && len(info.CythonGlobalIncludes) == 0 {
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

func (e *EmitContext) modulePeerInputs(peers []VFS, buildFrom InputChunks) InputChunks {
	if len(peers) == 0 {
		return buildFrom
	}

	inputs := e.ctx.na.inputs.alloc(len(peers) + len(buildFrom))
	k := 0

	for _, peer := range peers {
		if info := e.codegen.moduleInputs(peer); info != nil {
			if len(info.Includes) > 0 {
				inputs[k] = info.Includes
				k++
			}
		}
	}

	k += copy(inputs[k:], buildFrom)
	e.ctx.na.inputs.commit(k)

	return inputs[:k:k]
}

func (e *EmitContext) emitModuleNode(node NodeSpec, useGlobals bool) NodeRef {
	buildDeps := e.ctx.na.refList(node.DepRefs...)

	// ymake follows module-to-file Search2 edges for global sources when
	// reporting required tools. Peer search inputs are appended separately.
	if useGlobals && len(e.moduleGlobals) > 0 {
		refs := nodeRefScratches.get()

		for _, input := range e.moduleGlobals {
			if info := e.codegen.lookup(input); info != nil {
				refs = append(refs, info.ProducerRef)
			}
		}

		if len(refs) > 0 {
			buildDeps = e.ctx.na.uniqueRefs(buildDeps, refs)
		}

		nodeRefScratches.put(refs)
	}

	var peers []VFS
	var buildFrom InputChunks

	if e.peers != nil {
		peers = e.peers.Modules
		buildFrom = e.peers.BuildFromInputs
		e.deferBuildFromSources(&node.Node, e.peers.BuildFromPeers)
		e.deferBuildFromSearch(&node.Node, e.peers.BuildFromSearch)
	}

	e.includeNodeInputs(&node)
	node.Inputs = e.appendModuleInputs(node.Inputs, peers, buildFrom, useGlobals)
	e.resolveNodeCodegenRefs(&node)
	e.appendModuleExtraOutputs(&node.Node)

	ref := e.ctx.emit.emitNodePtr(&node.Node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	return ref
}

func (e *EmitContext) visitModuleExtraOutput(output VFS) {
	// The visitor records reached outputs before the remaining Search edges.
	unvisited := e.moduleExtraOutputs[e.extraOutputsSeen:]
	if index := slices.Index(unvisited, output); index >= 0 {
		copy(unvisited[1:index+1], unvisited[:index])
		unvisited[0] = output
		e.extraOutputsSeen++
	}
}

func (e *EmitContext) appendModuleExtraOutputs(node *Node) {
	if len(e.moduleExtraOutputs) == 0 {
		return
	}

	var paths [4]VFS
	var producers [4]NodeRef
	inputs, refs := paths[:0], producers[:0]

	for _, output := range e.moduleExtraOutputs {
		if !slices.Contains(node.Outputs, output) {
			node.Outputs = append(node.Outputs, output)
		}

		info := e.codegen.lookup(output)
		if info == nil || info.ProducerRef == 0 {
			continue
		}

		// The visitor reports the producer of a visited add_to_outs file.
		// Looking up its registered action keeps unused declarations lazy.
		producer := e.ctx.emit.nodes.s[info.ProducerRef]
		if producer == nil || len(producer.Cmds) == 0 {
			continue
		}

		main := info.ProducerMainOut
		if main == 0 {
			main = producer.Outputs[0]
		}
		if !slices.Contains(inputs, main) && !slices.ContainsFunc(node.Inputs, func(chunk []VFS) bool {
			return slices.Contains(chunk, main)
		}) {
			inputs = append(inputs, main)
		}
		if !slices.Contains(node.DepRefs, info.ProducerRef) && !slices.Contains(refs, info.ProducerRef) {
			refs = append(refs, info.ProducerRef)
		}
	}

	na := e.ctx.na
	if len(inputs) > 0 {
		node.Inputs = appendInputChunks(na, node.Inputs, na.inputList(na.vfsList(inputs...)))
	}
	if len(refs) > 0 {
		node.DepRefs = na.refsJoined(node.DepRefs, refs)
	}
}

func (e *EmitContext) deferBuildFromSources(node *Node, peers []VFS) {
	for _, peer := range peers {
		e.scanner.addInputFix(node, peer, fixBuildFromSources)
	}
}

func (e *EmitContext) deferBuildFromSearch(node *Node, peers []FixID) {
	if len(peers) == 0 {
		return
	}

	e.scanner.fixer.addNodeFix(node, e.scanner.searchInputFix(nil, peers))
}

func (e *EmitContext) appendModuleInputs(inputs InputChunks, modules []VFS, buildFrom InputChunks, useGlobals bool) InputChunks {
	peers := e.modulePeerInputs(modules, buildFrom)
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
	// Retain the module's direct global edges before merging peer inputs.
	if len(e.ownModuleGlobals) == 0 {
		e.ownModuleGlobals = e.moduleGlobals
	} else {
		e.ownModuleGlobals = append(e.ownModuleGlobals, e.moduleGlobals...)
	}

	var peers, inputs [][]VFS

	if e.peers != nil {
		for _, peer := range e.peers.Modules {
			if info := e.codegen.moduleInputs(peer); info != nil && info.PassPeers && info.Globals != nil {
				peers = append(peers, info.Globals.Paths)
				inputs = append(inputs, info.Globals.Inputs)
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

func (e *EmitContext) collectModuleGlobalSource(meta SrcMeta) bool {
	src := meta.Source

	switch path.Ext(src.string()) {
	case ".pyres":
		input := meta.Resolved.Path

		if input.isSource() && !meta.Resolved.Existing {
			return false
		}

		e.requireProducedInput("GLOBAL_SRCS", src.string(), input)
		e.moduleGlobals = append(e.moduleGlobals, input)
		e.moduleGlobalInputs = append(e.moduleGlobalInputs, input)

		return true
	case ".a", ".lib", ".mf", ".supp", ".sbom", ".ld", ".sdcmeta", ".pyplugin":
	default:
		return false
	}

	input := e.moduleSourceVFS(src)

	if input.isSource() {
		e.addModuleGlobalInput(input)
	}

	return true
}

func (e confInputExts) accepts(input VFS) bool {
	if e.all {
		return true
	}

	if len(e.names) == 0 {
		return false
	}

	_, ok := e.names[strings.TrimPrefix(path.Ext(input.relString()), ".")]

	return ok
}

func (e *EmitContext) collectExplicitArchiveInput(meta SrcMeta) bool {
	// Direct SRCS inputs are resolved before ymake runs the action queue.
	if meta.ByExtension || !e.archiveInputExts.accepts(meta.Resolved.Path) {
		return false
	}
	if e.frame.entry.compileVariant != nil {
		return true
	}

	input := e.sourceForEmission(meta)

	if input.isBuild() {
		if info := e.codegen.lookup(input); info != nil {
			e.collectArchiveInput(input, info.ProducerRef, meta)
		} else {
			e.warnUnconfiguredSource(input)
		}
	} else if meta.Resolved.Existing {
		e.collectArchiveInput(input, 0, meta)
	} else {
		e.ctx.onWarn(Warn{Kind: WarnMissingSource, Message: "source file not found: " + input.string(),
			Where: makeFileWhere(e.instance.Path.relString()), Error: "cannot find source file: " + meta.Source.string()})
	}

	return true
}

type archiveActionInput struct {
	info *GeneratedFileInfo
	meta SrcMeta
}

func (e *EmitContext) registerArchiveInput(info *GeneratedFileInfo) {
	// QueueCommandOutputs skips temporary outputs before AddSource checks the module's extensions.
	if info != nil && info.ProducerRef != 0 && info.OutputFlags.queued() && e.archiveInputExts.accepts(info.OutputPath) {
		e.actionArchiveInputs = append(e.actionArchiveInputs, archiveActionInput{info: info})
	}
}

func (e *EmitContext) collectActionArchiveInputs() {
	inputs := e.actionArchiveInputs
	e.actionArchiveInputs = inputs[:0]
	for _, input := range inputs {
		info := input.info
		meta := input.meta
		meta.Global = info.OutputFlags&outputGlobal != 0
		e.collectArchiveInput(info.OutputPath, info.ProducerRef, meta)
	}
	clear(inputs)
}

func (e *EmitContext) collectStandaloneActionOutput(info *GeneratedFileInfo) {
	if !info.OutputFlags.queued() {
		return
	}

	// Some plugin actions are submitted after the extension queue has drained.
	input := info.OutputPath
	meta := SrcMeta{Global: info.OutputFlags&outputGlobal != 0}
	if e.archiveInputExts.declared() {
		if e.archiveInputExts.accepts(input) {
			e.collectArchiveInput(input, info.ProducerRef, meta)
		}
		return
	}

	exts, _ := e.instance.Platform.conf.moduleInputExts(e.d.confModule)
	if exts.declared() && !exts.accepts(input) {
		return
	}
	if meta.Global {
		e.addModuleGlobalInput(input)
	} else {
		e.appendObject(info.ProducerRef, input, meta)
	}
}

func (e *EmitContext) collectArchiveInput(input VFS, ref NodeRef, meta SrcMeta) {
	if meta.Global && !e.archiveGlobalExts.accepts(input) {
		e.addModuleGlobalInput(input)
		return
	}

	e.appendObject(ref, input, meta)
}

func (e *EmitContext) addModuleGlobalInput(input VFS) {
	e.moduleGlobals = append(e.moduleGlobals, input)

	if !input.isSource() {
		e.moduleGlobalInputs = append(e.moduleGlobalInputs, input)
		return
	}

	sc := e.scanner.getScanCtx(e.d.scanCtx, scanDomainCC, nil)
	closure := sc.closureOf(input)

	e.scanner.putScanCtx(sc)
	e.moduleGlobalInputs = append(e.moduleGlobalInputs, closure.self)

	for _, bucket := range closure.bucketList() {
		e.moduleGlobalInputs = append(e.moduleGlobalInputs, bucket...)
	}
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

func (e *EmitContext) moduleIsFake(result *ModuleEmitResult) bool {
	if e.d.fakeModuleSet() {
		return true
	}

	if value, ok := e.d.setVars.get(strNeedAddFakeSrc), e.d.setVars.has(strNeedAddFakeSrc); ok && !stringIsTruthy(value.string()) {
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

	// An Include peer contributes to the include closure. A BuildFrom peer
	// contributes to the module command, and PassPeers also exports its closure.
	searchIncludes, searchFix := e.moduleSearchIncludes(result.SearchScope, passPeers || !e.d.confModule.has(moduleBuildFromPeers))
	hasSearch := len(searchIncludes) > 0 || searchFix != 0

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

	globals := e.moduleGlobals

	if len(e.globalSources) > 0 {
		globals = e.ctx.na.dedupClosure(globals, [][]VFS{e.globalSources})
	}

	var cythonPeers [][]VFS

	if e.peers != nil && len(e.peers.CythonInclude) > 0 {
		cythonPeers = append(cythonPeers, e.peers.CythonInclude)
	}

	cythonIncludes := e.ctx.na.dedupClosure(e.d.cythonAddInclGlobal, cythonPeers)

	if len(e.moduleIncludeRoots) == 0 && len(peerInputs) == 0 && len(globals) == 0 && len(cythonIncludes) == 0 && !hasSearch {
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

	if len(ownIncludes) == 0 && len(peerInputs) == 0 && len(globals) == 0 && len(cythonIncludes) == 0 && !hasSearch {
		return
	}

	includes := e.ctx.na.dedupClosure(ownIncludes, peerInputs)
	inputs := ModuleInputInfo{Includes: includes, SearchFix: searchFix, CythonGlobalIncludes: cythonIncludes, PassPeers: passPeers}

	if len(searchIncludes) > 0 {
		inputs.SearchIncludes = e.ctx.na.inputs.one()
		*inputs.SearchIncludes = searchIncludes
	}

	if len(globals) > 0 {
		inputs.Globals = e.ctx.na.moduleGlobals.one()
		*inputs.Globals = ModuleGlobalInfo{Paths: globals, Inputs: e.moduleGlobalInputs, Own: e.ownModuleGlobals}
	}

	e.codegen.setModuleInputs(output, e.d.moduleStmt.Name, inputs)
}

func (e *EmitContext) moduleSearchIncludes(scope *CommandScope, passPeerIncludes bool) ([]VFS, FixID) {
	var peers InputChunks
	var peerFixes []FixID

	if passPeerIncludes && e.peers != nil {
		peers = e.peers.SearchIncludes
		peerFixes = e.peers.SearchFixes
	}

	if scope == nil && len(peers) == 0 && len(peerFixes) == 0 {
		return nil, 0
	}

	if e.instance.Platform.Flags[envSANDBOXING] != strYes {
		return nil, 0
	}

	// TJSONVisitor visits source Search edges in full-input mode. Their
	// generated inputs travel as IncludedDeps until a BuildFrom consumes them.
	if scope == nil {
		fix := e.scanner.searchInputFix(nil, peerFixes)
		if len(peers) == 1 {
			return peers[0], fix
		}

		return e.ctx.na.dedupClosure(nil, peers), fix
	}

	inputs := scope.scanner.collectSearchIncludes(scope.headers, e.d.scanCtx, vfsScratches.get())
	result := e.ctx.na.dedupClosure(inputs, peers)
	vfsScratches.put(inputs)

	// FindLostIncludes can settle an include already reached by compilation
	// after the module's Search edge was configured.
	roots := vfsScratches.get()
	for _, root := range scope.headers {
		if cl, ok := scope.scanner.closure(root); ok && cl.incomplete {
			roots = append(roots, root)
		}
	}
	fix := scope.scanner.searchInputFix(e.ctx.na.vfsList(roots...), peerFixes)
	vfsScratches.put(roots)

	return result, fix
}

func (e *EmitContext) linkerPluginPaths() (plugins []VFS) {
	for _, input := range e.moduleGlobals {
		if path.Ext(input.relString()) == ".pyplugin" {
			plugins = append(plugins, input)
		}
	}

	return plugins
}

func (e *EmitContext) emitLDPlugins() {
	for _, name := range e.d.ldPlugins {
		src := e.moduleSourceVFS(name)
		dst := build(e.instance.Path.relString(), "/", name.string(), ".pyplugin")

		if info := e.codegen.lookup(dst); info == nil || info.OwnerModule != e.instance.Path || info.OwnerSerial == e.frame.serial || info.PrimaryInput != src {
			ref := e.ctx.emit.reserve()
			instance := e.instance

			instance.Platform = e.ctx.target

			node := composeCPNode(instance, src, dst, nil, e.d.tc, e.ctx.scripts, e.ctx.na)

			e.ctx.emit.emitReservedNode(node, ref)
			e.register(GeneratedFileSpec{OutputPath: dst, PrimaryInput: src, ProducerRef: ref})
		}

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
