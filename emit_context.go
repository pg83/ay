package main

import "slices"

type PeerContext struct {
	Modules           []VFS
	GlobalSources     []VFS
	SelfAddInclGlobal []VFS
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

type EmitContext struct {
	moduleIncludeRoots []VFS
	cythonTools        map[VFS]*cythonToolBinding
	compiledSources    []VFS
	// The descriptors of a DESC_PROTO submodule.
	desc *descProtoState
	// The include closures of the sources the module compiles, which checkMissingPeerdirs reads.
	includeClosures    []Closure
	declaredHeaders    []VFS
	moduleGlobals      []VFS
	moduleGlobalInputs []VFS
	globalSources      []VFS
	unknownSources     []VFS
	ctx                *GenCtx
	frame              *ModuleFrame
	scope              *CommandScope
	serial             uint32
	instance           ModuleInstance
	d                  *ModuleData
	peers              *PeerContext
	scanner            *IncludeScanner
	codegen            *CodegenRegistry
	srcs               []SrcMeta
	commandHead        int
	commandQueueActive bool
	resourceCalls      [][]PyGenResEntry
	producerOutputs    map[VFS]int
	pendingProducers   int
	rosRendered        map[int]*ConfProduced
	goVetted           *GoVet
	deferCC            bool
	ccPending          []CCPending
	filePending        []func()
	srcsClosed         bool
	cmdTools           map[ARG]CmdTool
	foreignCmdTools    bool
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
	scInputs           []VFS
	objScratch         []ResourceItem
	rawScratch         []ResourceItem
	resItems           []ResourceItem
	dirScratch         []IncludeDirective
	resEntries         []PyGenResEntry
	resStrBuf          []byte
	prodVFS            []VFS
	ccWrappers         map[VFS]*renderedFragment
	sharedScope        *SharedCompileScope
	directPeerOutputs  []VFS
	cvScratch          []Closure
	peerScratch        []string
	orderedCC          []VFS
	prodOrder          []int
	prodSeqs           []int
	protoPaths         []protoPathEntry
	protoPathPos       int
	pbEmission         [3]PbModuleEmission
	pbEmissionOk       [3]bool
	pyPBEmission       [2]PyPBModuleEmission
	pyPBOk             [2]bool
	objcopyCtx         ObjcopyEmitCtx
	objcopyOk          bool
	pyccEmission       PyccTool
	pyccOk             bool
	protoResVal        ProtoSrcsResult
	commandOutputs     map[VFS]bool
	extraOuts          []VFS
	usedExtraOuts      []VFS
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
		includeClosures:   scrub(prev.includeClosures),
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
		scInputs:          prev.scInputs[:0],
		objScratch:        scrub(prev.objScratch),
		rawScratch:        scrub(prev.rawScratch),
		resItems:          scrub(prev.resItems),
		dirScratch:        prev.dirScratch[:0],
		resEntries:        scrub(prev.resEntries),
		resStrBuf:         prev.resStrBuf[:0],
		prodVFS:           prev.prodVFS[:0],
		ccWrappers:        clearedMap(prev.ccWrappers),
		cvScratch:         scrub(prev.cvScratch),
		peerScratch:       scrub(prev.peerScratch),
		orderedCC:         prev.orderedCC[:0],
		prodOrder:         prev.prodOrder[:0],
		prodSeqs:          prev.prodSeqs[:0],
		producerOutputs:   clearedMap(prev.producerOutputs),
		protoPaths:        prev.protoPaths[:0],
		commandOutputs:    clearedMap(prev.commandOutputs),
	}

	return &frame.emitCtx
}

func (e *EmitContext) emitNode(node NodeSpec) NodeRef {
	e.resolveNodeCodegenDeps(&node)

	return e.ctx.emit.emitNodePtr(&node.Node)
}

// TNodeAddCtx::AddOutput (devtools/ymake/add_node_context_inline.h) keeps one node per
// output path: an output that a sibling submodule of the same makefile has already added
// is that node, the module that adds it again assembles its command there (SetReassemble),
// so the last one wins, and TModule::AddEntry (devtools/ymake/module_state.cpp) records it
// among the own entries of both, where TActionGraphEncoder::SubmitAction
// (devtools/ymake/model/action_graph.cpp) finds a second submission of one module. The
// node of the sibling, or 0; the registry keeps the sibling as the owner, so the outputs
// are noted as own entries of this module.
func (e *EmitContext) siblingOutputRef(outputs []VFS) NodeRef {
	info := e.codegen.lookup(outputs[0])

	if info == nil || info.InputsOnly || info.ProducerRef == 0 || info.OwnerModule != e.instance.Path || info.OwnerSerial == e.frame.serial {
		return 0
	}

	if e.commandOutputs == nil {
		e.commandOutputs = map[VFS]bool{}
	}

	for _, out := range outputs {
		e.commandOutputs[out] = true
	}

	return info.ProducerRef
}

func (e *EmitContext) emitReservedNode(node NodeSpec, ref NodeRef) {
	e.resolveNodeCodegenDeps(&node)
	e.ctx.emit.emitReservedNodePtr(&node.Node, ref)
}

func (e *EmitContext) resolveNodeCodegenDeps(node *NodeSpec) {
	if ownershipOn {
		node.Inputs.checkRoots()
	}

	if len(e.extraOuts) > len(e.usedExtraOuts) {
		e.useExtraOuts(node.Inputs)
	}

	e.includeNodeInputs(node)
	e.resolveNodeCodegenRefs(node)
}

func (e *EmitContext) resolveNodeCodegenRefs(node *NodeSpec) {
	if len(node.Resources) > 0 && e.peers != nil {
		node.ResourceGlobals = e.ctx.declSlices.internCopy(e.peers.ResourceGlobals)
	}

	resolveCodegenInputRefs(&node.Node, node.Inputs, e.codegen, e.ctx.na, node.input.root != 0, node.input.tools, node.input.link)
}

func resolveCodegenInputRefs(node *Node, inputs InputChunks, reg *CodegenRegistry, na *NodeArenas, includes bool, tools []VFS, link bool) {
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
			if slices.Contains(tools, input) {
				continue
			}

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

			if main := info.ProducerMainOut; main != 0 && main != input && !(link && searchLinkInputOmitted(main)) {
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

	if node.input.root != 0 {
		e.checkDeclaredInputs(node)

		cl, _ := e.scanner.closure(node.input.root)

		if !e.d.dontResolveIncludes {
			e.scanner.deferClosure(&node.Node, cl, fixIncludes)
		}

		if info := e.codegen.lookup(node.input.root); info != nil && info.includedInputs() != nil {
			e.scanner.addInputFix(&node.Node, node.input.root, fixIncludedSources)
		}

		e.deferInputLoops(&node.Node)

		return
	}

	if node.input.roots == nil {
		node.input.roots = node.Inputs
	}

	e.checkDeclaredInputs(node)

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
			if slices.Contains(node.input.tools, input) {
				continue
			}

			if info := e.codegen.lookup(input); info != nil {
				if inputs := info.includedBuildInputs(); len(inputs) > 0 {
					if included == nil {
						included = inputChunkScratches.get()
					}

					included = append(included, inputs)
				}
			}
		}
	}

	for i, chunk := range node.input.roots {
		// The outputs of the peers of a link come first (InputSpec.peerChunk).
		peers := i == 0 && node.input.peerChunk

		for _, input := range chunk {
			if slices.Contains(node.input.tools, input) {
				continue
			}

			if deps := e.codegen.moduleIncludedDeps(input); deps != nil {
				if included == nil {
					included = inputChunkScratches.get()
				}

				included = append(included, deps.Inputs)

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

			// A peer output the node reaches through other peers brings its included deps
			// (the included build inputs above) and not what its inputs include. The output
			// of a module is no generated file of its own (InputsOnly), so the direct peers
			// are looked through only for one that would be expanded.
			if (info != nil || input.isSource() && !text) && !(peers && !slices.Contains(node.input.directPeerOutputs, input)) {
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

// A source that the body of a macro adds, like SRCS(GLOBAL $Func.reg3.cpp) of _PY3_REGISTER.
// The module builder processes the body before the call itself
// (TModuleBuilder::ProcessConfigMacroCalls, devtools/ymake/module_builder.h), so the compile of
// the source is queued ahead of the command that generates it, and
// TModuleBuilder::RecursiveAddInputs (devtools/ymake/module_builder.cpp) moves a command whose
// input is not produced yet to the back of the queue, where enqueueSrc puts it. The compile
// keeps its place when a module processed before has already produced the source: PY3_BIN_LIB
// for PY3_BIN.
func (e *EmitContext) enqueueBodySrc(meta SrcMeta, produced bool) {
	e.enqueueSrc(meta)

	if produced && e.commandQueueActive && e.deferCC {
		last := len(e.prodOrder) - 1
		queued := e.prodOrder[last]

		copy(e.prodOrder[e.commandHead+1:], e.prodOrder[e.commandHead:last])
		e.prodOrder[e.commandHead] = queued
	}
}

func (e *EmitContext) producersOnly() bool {
	return e.instance.Demand == demandNone && (e.instance.Kind == KindForeignDescent || e.instance.Language == LangJavaNative)
}

func (e *EmitContext) register(info GeneratedFileSpec) *GeneratedFileInfo {
	info.OwnerModule = e.instance.Path
	info.OwnerChain = e.frame.owned
	info.OwnerSerial = e.frame.serial

	e.collectScriptOutput(info.OutputPath)

	return e.codegen.register(info)
}

func (e *EmitContext) collectScriptOutput(output VFS) {
	if e.collectsScriptOutputs() {
		e.outs = append(e.outs, output)
	}
}

// A module whose every registered output is an input of its node (.EXTS=.* of UNION,
// PACKAGE ...), which register collects.
func (e *EmitContext) collectsScriptOutputs() bool {
	return e.d.docs != nil || isUnionModule(e.d.moduleStmt.Name) || e.d.moduleStmt.Name == tokPackageFinal || e.d.moduleStmt.Name == tokCiGroup || e.d.moduleStmt.Name == tokGenLibrary
}

// The outputs a command of the module adds to the outputs of the module (add_to_outs). The
// module node also depends on the node that produces them, which renders the main output of
// that node among its inputs: TJSONVisitor::PrepareLeaving (devtools/ymake/json_visitor.cpp)
// adds the out-together dependency of an extra output to the NodeDeps of the module, and
// TJSONRenderer::FillRegularInputs (devtools/ymake/export_json.cpp) renders every NodeDep as
// an input.
//
// A link leaves out such a main output when it is a generated header or source, and the
// dependency that brings only it: the comparison with ya drops them from the reference links
// (refLinkKinds, refLinkPrunedExts, dev/norm/normalize.go), as with the generated files the
// declared headers of its peers include (publishSearchIncludedDeps).
func (e *EmitContext) appendModuleOutputs(node *NodeSpec) {
	for _, meta := range e.metas {
		if src := meta.Source.vfs(); src != 0 && src.isBuild() {
			if info := e.codegen.lookup(src); info != nil && info.OwnerModule == e.instance.Path && len(info.moduleOutputs()) > 0 {
				node.Outputs = append(node.Outputs, info.moduleOutputs()...)

				if linkNode(node.KV) && searchLinkInputOmitted(src) {
					continue
				}

				node.Inputs = append(node.Inputs[:len(node.Inputs):len(node.Inputs)], e.ctx.na.vfsList(src))
				node.DepRefs = append(node.DepRefs[:len(node.DepRefs):len(node.DepRefs)], info.ProducerRef)
			}
		}
	}

	if len(e.extraOuts) > 0 {
		e.appendExtraOuts(node)
	}
}

// An output a command of the module adds to the outputs of the module (add_to_outs) that a
// command of the module takes as its input is UsedAsInput (TActionGraphEncoder::SubmitAction,
// devtools/ymake/model/action_graph.cpp) and gets no Search edge of the module: the walk of
// the module reaches it through that command, in the order the commands are submitted.
func (e *EmitContext) useExtraOuts(inputs InputChunks) {
	for _, chunk := range inputs {
		if len(chunk) == 0 || chunk[0].isSource() {
			continue
		}

		for _, input := range chunk {
			if slices.Contains(e.extraOuts, input) && !slices.Contains(e.usedExtraOuts, input) {
				e.usedExtraOuts = append(e.usedExtraOuts, input)
			}
		}
	}
}

// The outputs of the module the commands of its engine add (add_to_outs): TJSONVisitor
// (devtools/ymake/json_visitor.cpp) adds an extra output of the module (IsExtraOut) to the
// outputs of the module node when it leaves the file in the walk of the module, and the
// out-together dependency of the file, the node that produces it, to the dependencies of the
// module. The walk reaches the outputs commands of the module take as inputs through those
// commands and the others by the Search edges TModuleBuilder::RecursiveAddInputs
// (devtools/ymake/module_builder.cpp) adds after the commands for the outputs of the module
// nothing uses, in the order they were added.
func (e *EmitContext) appendExtraOuts(node *NodeSpec) {
	extras := slices.Clone(e.usedExtraOuts)

	for _, output := range e.extraOuts {
		if !slices.Contains(extras, output) {
			extras = append(extras, output)
		}
	}

	for _, output := range extras {
		info := e.codegen.lookup(output)

		if info == nil || slices.Contains(node.Outputs, output) {
			continue
		}

		node.Outputs = append(node.Outputs, output)

		if info.onUse() != nil {
			fireGenerated(info)
		}

		main := info.ProducerMainOut

		if main == 0 {
			main = output
		}

		if linkNode(node.KV) && searchLinkInputOmitted(main) || slices.Contains(node.DepRefs, info.ProducerRef) {
			continue
		}

		node.Inputs = append(node.Inputs[:len(node.Inputs):len(node.Inputs)], e.ctx.na.vfsList(main))
		node.DepRefs = append(node.DepRefs[:len(node.DepRefs):len(node.DepRefs)], info.ProducerRef)
	}
}

// The nodes the comparison with ya treats as links (refLinkKinds, dev/norm/normalize.go).
func linkNode(kv *KV) bool {
	if kv == nil {
		return false
	}

	switch kv.P {
	case pkLD, pkUD, pkPK, pkGO, pkJV:
		return true
	}

	return false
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

	e.globalSources = dedup(e.peers.GlobalSources, e.emitSdcMetas(archived))
	e.deferCC = true

	cythonPlans := e.planCythonCpp()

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

	for _, cc := range e.ccPending {
		if binding := e.cythonTools[cc.src]; binding != nil {
			e.bindCythonTool(binding)
		}

		e.emitCCWith(cc.src, cc.out, cc.inputs, cc.ref)
	}

	e.ccPending = scrub(e.ccPending)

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
