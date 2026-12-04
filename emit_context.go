package main

import (
	"slices"
	"strings"
)

type PeerContext struct {
	Modules           []VFS
	SearchIncludes    InputChunks
	SearchFixes       []FixID
	BuildFromInputs   InputChunks
	BuildFromPeers    []VFS
	BuildFromSearch   []FixID
	GlobalSources     []VFS
	PeerAddInclGlobal []VFS
	ResourceGlobals   []ResourceDecl
	ProtoInclude      []VFS
	FbsNamespaces     []ANY
	FlatcIncludeArgs  []ANY
	CythonInclude     []VFS
	LDFlagsGlobal     []ANY
	GoLDFlagsGlobal   []ANY
	LDResources       []STR
}

func (p *PeerContext) addSearchFix(fix FixID, buildFrom bool) {
	if fix != 0 {
		p.SearchFixes = append(p.SearchFixes, fix)
		if buildFrom {
			p.BuildFromSearch = append(p.BuildFromSearch, fix)
		}
	}
}

type EmitContext struct {
	moduleIncludeRoots []VFS
	moduleGlobals      []VFS
	ownModuleGlobals   []VFS
	moduleGlobalInputs []VFS
	globalSources      []VFS
	unknownSources     []VFS
	ctx                *GenCtx
	frame              *ModuleFrame
	scope              *CommandScope
	serial             uint32
	pyPluginOutputs    uint32
	instance           ModuleInstance
	d                  *ModuleData
	peers              *PeerContext
	scanner            *IncludeScanner
	codegen            *CodegenRegistry
	srcs               []SrcMeta
	commandHead        int
	commandQueueActive bool
	producerOutputs    map[VFS]int
	pendingProducers   int
	ros                *rosEmission
	deferCC            bool
	ccPending          []CCPending
	ccWrapper          *ccCommandWrapper
	filePending        []func()
	srcsClosed         bool
	refs               []NodeRef
	outs               []VFS
	metas              []SrcMeta
	objcopyRes         *ObjcopyEmitResult
	protoRes           *ProtoSrcsResult
	goRes              *GoSrcsResult
	goInclJoined       []ANY
	pyMetas            []PySourceMeta
	pySrcsReg          []PySrc
	pyNamespaces       []pyNamespaceEntry
	pyNamespaceHashes  []string
	pyNamespaceCmds    []STR
	resources          []ResourceEntry
	localObjs          CollectedObjs
	globalObjs         CollectedObjs
	prodPos            []ProducerPos
	prodBacking        []VFS
	prodSrcs           []SrcMeta
	prOutputs          []runOutputPlan
	pyRunOutputs       []runPythonOutputs
	runOutputFlags     []actionOutputFlags
	scInputs           []VFS
	objScratch         []ResourceItem
	rawScratch         []ResourceItem
	resItems           []ResourceItem
	dirScratch         []IncludeDirective
	resEntries         []PyGenResEntry
	resStrBuf          []byte
	prodVFS            []VFS
	cvScratch          []Closure
	peerScratch        []string
	orderedCC          []VFS
	prodOrder          []int
	prodSeqs           []int
	protoPaths         []protoPathEntry
	protoPathPos       int
	pbEmission         [3]*protoPBCommon
	protoOutputPlans   [2]protoOutputPlan
	pyPBEmission       [2]PyPBModuleEmission
	pyPBOk             [2]bool
	objcopyCtx         ObjcopyEmitCtx
	objcopyOk          bool
	pyccEmission       PyccTool
	pyccOk             bool
	protoResVal        ProtoSrcsResult

	archiveInputExts    confInputExts
	archiveGlobalExts   confInputExts
	archiveAction       bool
	sourceOutputFlags   actionOutputFlags
	actionArchiveInputs []archiveActionInput
}

type CollectedObjs struct {
	refs  []NodeRef
	outs  []VFS
	metas []SrcMeta
}

func (c CollectedObjs) reset() CollectedObjs {
	return CollectedObjs{refs: c.refs[:0], outs: c.outs[:0], metas: c.metas[:0]}
}

func (e *EmitContext) partitionCollected() (local, global CollectedObjs) {
	local = e.localObjs
	global = e.globalObjs

	firstGlobal := -1

	for i, m := range e.metas {
		if m.Global {
			firstGlobal = i

			break
		}
	}

	if firstGlobal < 0 {
		e.localObjs = local.reset()
		e.globalObjs = global.reset()

		return CollectedObjs{refs: e.refs, outs: e.outs, metas: e.metas}, global
	}

	if n := len(e.metas); cap(local.refs) < n {
		local.refs = make([]NodeRef, 0, n)
		local.outs = make([]VFS, 0, n)
		local.metas = make([]SrcMeta, 0, n)
	}

	local.refs = append(local.refs, e.refs[:firstGlobal]...)
	local.outs = append(local.outs, e.outs[:firstGlobal]...)
	local.metas = append(local.metas, e.metas[:firstGlobal]...)

	global.refs = append(global.refs, e.refs[firstGlobal])
	global.outs = append(global.outs, e.outs[firstGlobal])
	global.metas = append(global.metas, e.metas[firstGlobal])

	for i := firstGlobal + 1; i < len(e.metas); i++ {
		m := e.metas[i]
		dst := &local

		if m.Global {
			dst = &global
		}

		dst.refs = append(dst.refs, e.refs[i])
		dst.outs = append(dst.outs, e.outs[i])
		dst.metas = append(dst.metas, m)
	}

	e.localObjs = local.reset()
	e.globalObjs = global.reset()

	return local, global
}

func newEmitContextIn(frame *ModuleFrame, ctx *GenCtx, instance ModuleInstance, d *ModuleData, peers *PeerContext) *EmitContext {
	scanner := ctx.scannerFor(instance)
	k := len(d.resources)
	prev := &frame.emitCtx

	frame.emitCtx = EmitContext{
		ctx: ctx, frame: frame, serial: frame.serial, instance: instance, d: d, peers: peers, scanner: scanner, codegen: scanner.codegen,
		resources: d.resources[:k:k],

		ccPending:         scrub(prev.ccPending),
		filePending:       scrub(prev.filePending),
		srcs:              prev.srcs[:0],
		refs:              prev.refs[:0],
		outs:              prev.outs[:0],
		metas:             prev.metas[:0],
		pyMetas:           scrub(prev.pyMetas),
		pySrcsReg:         prev.pySrcsReg[:0],
		pyNamespaces:      prev.pyNamespaces[:0],
		pyNamespaceHashes: scrub(prev.pyNamespaceHashes),
		pyNamespaceCmds:   prev.pyNamespaceCmds[:0],
		localObjs:         prev.localObjs.reset(),
		globalObjs:        prev.globalObjs.reset(),
		prodPos:           scrub(prev.prodPos),
		prodBacking:       prev.prodBacking[:0],
		prodSrcs:          prev.prodSrcs[:0],
		prOutputs:         scrub(prev.prOutputs),
		pyRunOutputs:      scrub(prev.pyRunOutputs),
		runOutputFlags:    prev.runOutputFlags[:0],
		scInputs:          prev.scInputs[:0],
		objScratch:        scrub(prev.objScratch),
		rawScratch:        scrub(prev.rawScratch),
		resItems:          scrub(prev.resItems),
		dirScratch:        prev.dirScratch[:0],
		resEntries:        scrub(prev.resEntries),
		resStrBuf:         prev.resStrBuf[:0],
		prodVFS:           prev.prodVFS[:0],
		cvScratch:         scrub(prev.cvScratch),
		peerScratch:       scrub(prev.peerScratch),
		orderedCC:         prev.orderedCC[:0],
		prodOrder:         prev.prodOrder[:0],
		prodSeqs:          prev.prodSeqs[:0],
		producerOutputs:   clearedMap(prev.producerOutputs),
		protoPaths:        prev.protoPaths[:0],

		actionArchiveInputs: scrub(prev.actionArchiveInputs),
	}

	return &frame.emitCtx
}

func (e *EmitContext) emitNode(node NodeSpec) NodeRef {
	e.resolveNodeCodegenDeps(&node)

	return e.ctx.emit.emitNodePtr(&node.Node)
}

func (e *EmitContext) emitReservedNode(node NodeSpec, ref NodeRef) {
	e.resolveNodeCodegenDeps(&node)
	e.ctx.emit.emitReservedNodePtr(&node.Node, ref)
}

func (e *EmitContext) resolveNodeCodegenDeps(node *NodeSpec) {
	if ownershipOn {
		node.Inputs.checkRoots()
	}

	e.includeNodeInputs(node)
	e.resolveNodeCodegenRefs(node)
}

func (e *EmitContext) resolveNodeCodegenRefs(node *NodeSpec) {
	if len(node.Resources) > 0 && e.peers != nil {
		node.ResourceGlobals = e.ctx.declSlices.internCopy(e.peers.ResourceGlobals)
	}

	resolveCodegenInputRefs(&node.Node, node.Inputs, e.codegen, e.ctx.na, node.input.root != 0)
}

func resolveCodegenInputRefs(node *Node, inputs InputChunks, reg *CodegenRegistry, na *NodeArenas, includes bool) {
	if ownershipOn {
		inputs.checkRoots()
	}

	var refs []NodeRef
	var mains []VFS

	for _, chunk := range inputs {
		if len(chunk) == 0 || chunk[0].isSource() {
			continue
		}

		for _, input := range chunk {
			var info *GeneratedFileInfo

			if includes {
				info = reg.lookupIncludeSTR(input.rel())
			} else {
				info = reg.lookupSTR(input.rel())
			}

			if info == nil {
				continue
			}

			if refs == nil {
				refs = nodeRefScratches.get()
			}

			if info.onUse() != nil {
				fireGenerated(info)
			}

			refs = append(refs, info.ProducerRef)

			if main := info.ProducerMainOut; main != 0 && main != input {
				if mains == nil {
					mains = vfsScratches.get()
				}

				mains = append(mains, main)
			}
		}
	}

	if len(mains) > 0 {
		dedupers.with(func(deduper *DeDuper) {
			for _, chunk := range node.Inputs {
				if len(chunk) == 0 || chunk[0].isSource() {
					continue
				}

				for _, input := range chunk {
					deduper.addStable(input.strID())
				}
			}

			extra := na.vfs.alloc(len(mains))[:0]

			for _, main := range mains {
				if deduper.addStable(main.strID()) {
					extra = append(extra, main)
				}
			}

			na.vfs.commit(len(extra))

			if len(extra) > 0 {
				node.Inputs = appendInputChunks(na, node.Inputs, na.inputList(extra))
			}
		})

		vfsScratches.put(mains)
	}

	if len(refs) == 0 {
		return
	}
	if slices.Equal(refs, node.DepRefs) {
		nodeRefScratches.put(refs)
		return
	}

	if len(node.DepRefs)+len(refs) <= 16 {
		out := na.noderefs.alloc(len(node.DepRefs) + len(refs))
		k := copy(out, node.DepRefs)

		for _, ref := range refs {
			seen := false

			for _, previous := range out[:k] {
				if previous == ref {
					seen = true

					break
				}
			}

			if !seen {
				out[k] = ref
				k++
			}
		}

		na.noderefs.commit(k)
		node.DepRefs = out[:k]
		nodeRefScratches.put(refs)

		return
	}

	var result []NodeRef

	dedupers.with(func(deduper *DeDuper) {
		out := na.noderefs.alloc(len(node.DepRefs) + len(refs))
		k := 0

		for _, ref := range node.DepRefs {
			deduper.addStable(ref.strID())
			out[k] = ref
			k++
		}

		for _, ref := range refs {
			if !deduper.addStable(ref.strID()) {
				continue
			}

			out[k] = ref
			k++
		}

		na.noderefs.commit(k)
		result = out[:k]
	})

	node.DepRefs = result
	nodeRefScratches.put(refs)
}

func (e *EmitContext) includeNodeInputs(node *NodeSpec) {
	if node.regularChunks == 0 {
		node.setRegularInputs(len(node.Inputs))
	}

	if node.input.root == 0 || node.input.root != node.input.existingSource || len(node.input.roots) != 0 {
		e.checkDeclaredInputs(node)
	}

	if node.input.root != 0 {
		cl, _ := e.scanner.closure(node.input.root)

		if !e.d.dontResolveIncludes {
			e.scanner.deferClosure(&node.Node, cl, fixIncludes)
		}

		if info := e.codegen.lookup(node.input.root); info != nil {
			if info.includedInputs() != nil {
				e.scanner.addInputFix(&node.Node, node.input.root, fixIncludedSources)
			}
			if deps := info.buildFromDeps(); deps != nil && len(deps.TemplateRoots) > 0 {
				e.scanner.addInputFix(&node.Node, node.input.root, fixBuildFromSources)
			}
		}

		if len(node.input.roots) == 0 {
			e.deferInputLoops(&node.Node)

			return
		}
	}

	explicitRoots := node.input.roots != nil

	if !explicitRoots {
		node.input.roots = node.Inputs
	}

	var extra []Closure
	var included InputChunks
	var templates, textTemplates []VFS
	var depRefs, depRefsOne []NodeRef

	defer func() {
		if extra != nil {
			clear(extra)
			closureScratches.put(extra)
		}

		if depRefs != nil {
			refScratches.put(depRefs[:0])
		}

		if included != nil {
			clear(included)
			inputChunkScratches.put(included)
		}
	}()

	for _, chunk := range node.Inputs {
		if len(chunk) == 0 || chunk[0].isSource() {
			continue
		}

		for _, input := range chunk {
			if info := e.codegen.lookup(input); info != nil {
				if inputs := info.includedBuildInputs(); len(inputs) > 0 {
					// Tool edges carry the tool itself. An explicit input edge
					// can also refer to the same output.
					if slices.Contains(node.ForeignDepRefs, info.ProducerRef) &&
						!(explicitRoots && slices.ContainsFunc(node.input.roots, func(roots []VFS) bool {
							return slices.Contains(roots, input)
						})) {
						continue
					}

					if included == nil {
						included = inputChunkScratches.get()
					}

					included = append(included, inputs)
				}
			}
		}
	}

	for _, chunk := range node.input.roots {
		for _, input := range chunk {
			if deps := e.codegen.moduleIncludedDeps(input); deps != nil && (explicitRoots || !deps.BuildFromOnly) {
				if len(deps.TemplateRoots) > 0 {
					e.scanner.addInputFix(&node.Node, input, fixBuildFromSources)
				}

				if len(deps.Inputs) > 0 {
					if included == nil {
						included = inputChunkScratches.get()
					}

					included = append(included, deps.Inputs)
				}

				switch {
				case len(deps.Refs) == 0:
				case depRefs != nil:
					depRefs = append(depRefs, deps.Refs...)
				case depRefsOne == nil:
					depRefsOne = deps.Refs
				default:
					depRefs = append(append(refScratches.get(), depRefsOne...), deps.Refs...)
				}
			}

			template := srcIsTemplate(input)
			text := input.isSource() && slices.Contains(node.input.text, input)

			if template {
				if text {
					textTemplates = append(textTemplates, input)
				} else {
					templates = append(templates, input)
				}
			}

			var info *GeneratedFileInfo

			if input.isBuild() {
				info = e.codegen.lookup(input)

				if info != nil && info.onUse() != nil {
					e.touchFbsNativeInput(info)
				}
			}

			if info != nil || input.isSource() && !text {
				cl := e.inputClosure(input)

				if !e.d.dontResolveIncludes {
					e.scanner.deferClosure(&node.Node, cl, fixIncludes)
				}

				if cl.buckets != nil || cl.self != input {
					if extra == nil {
						extra = closureScratches.get()
					}

					extra = append(extra, cl)
				}

				if info := e.codegen.lookup(input); info != nil && info.includedInputs() != nil {
					e.scanner.addInputFix(&node.Node, input, fixIncludedSources)
				}
			}
		}
	}

	if depRefs != nil {
		node.DepRefs = e.ctx.na.refsJoined(node.DepRefs, depRefs)
	} else if depRefsOne != nil {
		if len(node.DepRefs) == 0 {
			node.DepRefs = depRefsOne
		} else {
			node.DepRefs = e.ctx.na.refsJoined(node.DepRefs, depRefsOne)
		}
	}

	if len(templates)+len(textTemplates) > 0 && len(node.Outputs) == 1 {
		e.codegen.forwardTemplateInputs(node.Outputs[0], e.ctx.na.vfsList(templates...), e.ctx.na.vfsList(textTemplates...))
	}

	e.deferInputLoops(&node.Node)

	if len(extra)+len(included) == 0 {
		return
	}

	dedupers.with(func(dd *DeDuper) {
		bound := len(node.Inputs) + len(included)

		for _, cl := range extra {
			bound += 1 + len(cl.bucketList())
		}

		chunks := e.ctx.na.inputs.alloc(bound)[:0]

		for _, chunk := range node.Inputs {
			chunks = append(chunks, chunk)

			for _, input := range chunk {
				dd.addStable(input.strID())
			}
		}

		for _, bucket := range included {
			if unseen := e.ctx.na.filterSeen(dd, bucket); len(unseen) > 0 {
				chunks = append(chunks, unseen)
			}
		}

		for _, cl := range extra {
			if cl.self != 0 && dd.addStable(cl.self.strID()) {
				chunks = append(chunks, e.ctx.na.vfsList(cl.self))
			}

			for _, bucket := range cl.bucketList() {
				if unseen := e.ctx.na.filterSeen(dd, bucket); len(unseen) > 0 {
					chunks = append(chunks, unseen)
				}
			}
		}

		e.ctx.na.inputs.commit(len(chunks))
		node.Inputs = chunks[:len(chunks):len(chunks)]
	})
}

func (e *EmitContext) textInputSources(inputs []VFS, parsedCount int) []VFS {
	text := e.ctx.na.vfs.alloc(len(inputs) - parsedCount)[:0]

	for _, input := range inputs[parsedCount:] {
		if input.isSource() && !slices.Contains(inputs[:parsedCount], input) {
			text = append(text, input)
		}
	}

	e.ctx.na.vfs.commit(len(text))

	return text[:len(text):len(text)]
}

func (e *EmitContext) inputClosure(input VFS) Closure {
	cl := e.includeClosure(input)

	e.scanner.reportClosureDiagnostics(input, cl)

	return cl
}

func (e *EmitContext) moduleScanCtx() *ScanContext {
	if e.d.scanCtx == nil {
		e.d.scanCtx = newScanContext(e.ctx.na, e.ctx.parsers, nil, nil, nil, includeScannerBasePaths(e.instance.Platform))
		e.d.scanCtx.dontResolveIncludes = e.d.dontResolveIncludes
	}

	return e.d.scanCtx
}

func (e *EmitContext) includeClosure(input VFS) Closure {
	e.moduleScanCtx()

	cl, cached := e.scanner.closure(input)
	deferredSource := false

	if cached && cl.incomplete && input.isSource() && e.d.dontResolveIncludes {
		entry, _ := e.codegen.files.get1(input)

		deferredSource = entry.Deferred
	}

	if !cached || cl.incomplete && !deferredSource {
		cl = e.scanner.scanClosureWithDefaultParser(input, e.d.scanCtx, scanDomainCC, nil)
	}

	return cl
}

func (e *EmitContext) resStr2(a, b string) string {
	start := len(e.resStrBuf)

	e.resStrBuf = append(e.resStrBuf, a...)
	e.resStrBuf = append(e.resStrBuf, b...)

	return bytesString(e.resStrBuf[start:])
}

func (e *EmitContext) collectObj(ref NodeRef, out VFS, meta SrcMeta) {
	if e.archiveAction {
		for i := range e.actionArchiveInputs {
			input := &e.actionArchiveInputs[i]
			if input.info.OutputPath == out && input.info.ProducerRef == ref {
				// An object producer can attach source metadata to its registered output.
				input.meta = meta
				return
			}
		}
		if e.archiveInputExts.accepts(out) {
			// Compound producers can submit direct outputs before reserving a compile.
			// Route those outputs before collecting the reserved object.
			if len(e.actionArchiveInputs) != 0 {
				e.collectActionArchiveInputs()
			}
			e.collectArchiveInput(out, ref, meta)
		}
		return
	}

	e.appendObject(ref, out, meta)
}

func (e *EmitContext) appendObject(ref NodeRef, out VFS, meta SrcMeta) {
	if isPythonProtoModule(e.d) && meta.Global {
		if e.objcopyRes == nil {
			e.objcopyRes = &ObjcopyEmitResult{}
		}

		e.objcopyRes.Refs = append(e.objcopyRes.Refs, ref)
		e.objcopyRes.Outputs = append(e.objcopyRes.Outputs, out)

		return
	}

	e.refs = append(e.refs, ref)
	e.outs = append(e.outs, out)
	e.metas = append(e.metas, meta)
}

func (e *EmitContext) enqueueSrc(meta SrcMeta) {
	if e.instance.Language == LangDocsProto && srcExtClassOf(meta.Source) != srcExtProto {
		return
	}

	for _, input := range e.actionArchiveInputs {
		if input.info.OutputPath == meta.Source.vfs() {
			return
		}
	}

	meta.Resolved = ResolvedSource{}
	assert(!e.srcsClosed, "enqueueSrc after source queue closed")

	if isPythonProtoModule(e.d) {
		meta.Stmt = -len(e.d.srcs) - len(e.srcs) - 1
	}

	if cap(e.srcs) == 0 {
		e.srcs = make([]SrcMeta, 0, len(e.d.srcs)+8)
	}

	e.srcs = append(e.srcs, meta)

	if e.commandQueueActive && e.deferCC {
		e.queueSource(len(e.srcs) - 1)
	}
}

func (e *EmitContext) producersOnly() bool {
	return e.instance.Demand == demandNone && (e.instance.Kind == KindForeignDescent || e.instance.Language == LangFbsJavaNative)
}

func (e *EmitContext) register(info GeneratedFileSpec) *GeneratedFileInfo {
	info.OwnerModule = e.instance.Path
	info.OwnerChain = e.frame.owned
	info.OwnerSerial = e.serial
	info.OutputFlags |= e.sourceOutputFlags

	if info.OutputFlags.queued() {
		e.collectScriptOutput(info.OutputPath)
	}

	generated := e.codegen.register(info)
	if e.archiveAction {
		e.registerArchiveInput(generated)
	}

	return generated
}

func (e *EmitContext) collectScriptOutput(output VFS) {
	if e.instance.Language == LangDocsProto && !strings.HasSuffix(output.relString(), ".md") {
		return
	}

	if e.d.docs != nil || isUnionModule(e.d.moduleStmt.Name) || e.d.moduleStmt.Name == tokPackageFinal || e.d.moduleStmt.Name == tokCiGroup || e.d.moduleStmt.Name == tokGenLibrary {
		e.outs = append(e.outs, output)
	}
}

func (e *EmitContext) appendModuleOutputs(node *NodeSpec) {
	for _, meta := range e.metas {
		if src := meta.Source.vfs(); src != 0 && src.isBuild() {
			if info := e.codegen.lookup(src); info != nil && info.OwnerModule == e.instance.Path && len(info.moduleOutputs()) > 0 {
				node.Outputs = append(node.Outputs, info.moduleOutputs()...)
			}
		}
	}
}

func (e *EmitContext) pendingEmit(fn func()) *PendingEmit {
	p := e.ctx.na.pending.one()

	*p = PendingEmit{fn: fn, frame: e.frame, publication: e.ctx.emit.pendingPublication()}
	e.frame.pending++

	return p
}

func (e *EmitContext) pendingEmitter(emitter pendingEmitter) *PendingEmit {
	p := e.ctx.na.pending.one()

	*p = PendingEmit{emitter: emitter, frame: e.frame, publication: e.ctx.emit.pendingPublication()}
	e.frame.pending++

	return p
}

func (e *EmitContext) emit() {
	d := e.d
	name := d.moduleStmt.Name
	archived := !e.producersOnly() && !isLinkingModuleType(name) && !isGoModuleType(name)

	if archived && name != tokCudaDeviceLinkLibrary && name != tokResourcesLibrary {
		e.archiveInputExts, e.archiveGlobalExts = e.instance.Platform.conf.moduleInputExts(d.confModule)
	}

	e.ownModuleGlobals = e.emitSdcMetas(archived)
	e.globalSources = dedup(e.peers.GlobalSources, e.ownModuleGlobals)
	e.deferCC = true
	e.initCCWrapper()

	cythonPlans := e.planCythonCpp(false)

	if d.ros != nil && d.ros.Language == LangGo {
		e.emitRosEmpty()
	}

	e.emitPyFbsGroups()

	e.emitDeclaredProducers(cythonPlans)
	e.registerSCInputs()

	var pyProtoResources *ObjcopyEmitResult

	finalized := e.producersOnly()

	for {
		e.drainCommands(cythonPlans, e.prodSrcs)

		if finalized {
			break
		}

		finalized = true

		if d.moduleStmt.Name == tokProtoLibrary {
			pyProtoResources = e.preparePyProtoLibraryResources()
		}

		e.flushGoCgo2()
		e.flushGoSrcs()
	}

	e.srcsClosed = true
	e.commandQueueActive = false
	e.deferCC = false

	for _, complete := range e.filePending {
		complete()
	}

	e.filePending = scrub(e.filePending)

	e.emitPendingCC()

	if pyProtoResources != nil {
		e.protoRes = e.emitPyProtoLibraryResult(pyProtoResources)
	}
}

func (e *EmitContext) deferInputLoops(node *Node) {
	for _, output := range node.Outputs {
		if info := e.codegen.lookup(output); info != nil && len(info.inputLoopSources()) > 0 {
			e.scanner.addInputFix(node, output, fixInputLoop)
		}
	}
}
