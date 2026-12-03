package main

import (
	"path/filepath"
	"slices"
	"strings"
)

func isPythonProtoModule(d *ModuleData) bool {
	return d.unit.Tag == unitTagPy3Proto || d.unit.Tag == strPyProto
}

func protoPythonVersion(d *ModuleData) string {
	if d.usePython2 {
		return "py2"
	}

	return "py3"
}

type pyPBPending struct {
	emit         *EmitContext
	ctx          *GenCtx
	instance     ModuleInstance
	scanner      *IncludeScanner
	scanCtx      *ScanContext
	cmdArgs      ArgChunks
	protoCwd     VFS
	toolInputs   []VFS
	sourceInputs []VFS
	protoInput   VFS
	outputs      []VFS
	extOut       []KVExt
	toolRefs     []NodeRef
	pyPBRef      NodeRef
}

func (p *pyPBPending) emitPending() {
	s := *p

	*p = pyPBPending{}

	imports := s.scanner.walkClosure(s.protoInput, s.scanCtx, scanDomainProto)
	buckets := imports.bucketList()
	na := s.ctx.na
	inputChunks := na.inputs.alloc(3 + len(buckets))[:0]

	inputChunks = append(inputChunks, s.toolInputs, s.sourceInputs, na.vfsList(s.protoInput))
	inputChunks = append(inputChunks, buckets...)
	na.inputs.commit(len(inputChunks))

	node := NodeSpec{Node: Node{Platform: s.instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: s.cmdArgs, Cwd: s.protoCwd.cwd(), Env: envVarsVCS}),
		Env:  envVarsVCS, Inputs: InputChunks(inputChunks[:len(inputChunks):len(inputChunks)]), Outputs: s.outputs,
		KV:        &pbKV,
		Extra:     nodeExtraKVExts(s.extOut),
		Resources: usesPython3}, input: InputSpec{roots: InputChunks(inputChunks[1:len(inputChunks):len(inputChunks)])},
	}

	if len(s.toolRefs) > 0 {
		node.ForeignDepRefs = s.toolRefs
	}

	s.emit.emitReservedNode(node, s.pyPBRef)
}

func protoPythonResourceKeyParts(instance ModuleInstance, d *ModuleData, src string) (dir, sep, base string) {
	base = strings.TrimSuffix(src, filepath.Ext(src))

	if d.pyNamespace == nil {
		return instance.Path.relString(), "/", base
	}

	if d.pyNamespace.string() == "." {
		return "", "", base
	}

	nsPath := strings.ReplaceAll(d.pyNamespace.string(), ".", "/")

	return "", "", filepath.ToSlash(filepath.Clean(nsPath + "/" + base))
}

func protoPythonNamespaceArg(d *ModuleData) string {
	if d.protoNamespace == nil {
		return "/"
	}

	return "/" + filepath.ToSlash(filepath.Clean(d.protoNamespace.string()))
}

func pyProtoLogicalModule(module, src string, scope PyScope) string {
	if scope.ModuleName != nil {
		return scope.ModuleName.string()
	}

	prefix := strings.ReplaceAll(module, "/", ".") + "."

	if scope.Namespace != nil {
		prefix = scope.Namespace.string() + "."
	}

	if scope.TopLevel {
		prefix = ""
	}

	return prefix + strings.ReplaceAll(strings.TrimSuffix(src, filepath.Ext(src)), "/", ".")
}

func pyProtoOutputToken(instance ModuleInstance, out VFS, generatedProto bool) ANY {
	if generatedProto {
		return internStr(trimModulePrefix(out.relString(), instance.Path.relString())).any()
	}

	return internV("${ARCADIA_BUILD_ROOT}/", out.relString()).any()
}

func (e *EmitContext) emitPyProtoOutputs(src string, srcGroup int, outputs []VFS, generatedProto bool, logicalModule STR, argument string) {
	instance, d := e.instance, e.d
	keyDir, keySep, keyBase := protoPythonResourceKeyParts(instance, d, src)

	for i, suffix := range pyProtoSuffixes(d, extIsEv(src)) {
		key := keyDir + keySep + keyBase + suffix

		if logicalModule != 0 {
			key = logicalModule.string() + strings.TrimSuffix(suffix, filepath.Ext(suffix))

			if !d.usePython2 {
				key += ".py"
			}
		} else {
			key = strings.ReplaceAll(key, "-", "_")

			if d.usePython2 {
				key = strings.ReplaceAll(strings.TrimSuffix(key, ".py"), "/", ".")
			}
		}

		out := outputs[i]

		var packArgument STR

		if generatedProto && (d.pyResfs.static || d.pyResfs.assertRewrite && strings.HasPrefix(key, pyTestModulePrefix)) {
			packArgument = internV(strings.TrimSuffix(argument, filepath.Ext(argument)), "__intpy3__", suffix)
		}

		e.emitOneSource(SrcMeta{
			Source: out.any(), Prio: stmtPrioDefault,
			PyMeta: e.addPyMeta(PySourceMeta{
				Module:   internStr(key),
				Token:    pyProtoOutputToken(instance, out, generatedProto),
				Argument: packArgument,
				Group:    srcGroup,
				Kind:     pySourceProto,
				Event:    extIsEv(src),
			}),
		})
	}
}

type PyPBModuleEmission struct {
	toolInputs     []VFS
	toolRefs       []NodeRef
	mypyRef        NodeRef
	mypyBinary     VFS
	pluginRefs     []NodeRef
	pluginBinaries []VFS
	suffixes       []string
	head           []ANY
	mid            []ANY
	tail           []ANY
}

func (e *EmitContext) pyProtoIncludePlan() []VFS {
	return concat(dedup(e.d.protoIncludeLocal), e.peers.ProtoInclude)
}

func (e *EmitContext) newPyPBModuleEmission(event bool) *PyPBModuleEmission {
	mode := 0

	if event {
		mode = 1
	}

	if e.pyPBOk[mode] {
		return &e.pyPBEmission[mode]
	}

	e.pyPBOk[mode] = true

	ctx, _, d := e.ctx, e.instance, e.d
	pe := &e.pyPBEmission[mode]
	protoInclude := e.pyProtoIncludePlan()

	*pe = PyPBModuleEmission{}

	protoc := argContribToolsProtoc

	if d.usePython2 {
		protoc = argContribToolsProtocOld
	}

	protocLDRef, protocBinary := e.tool(protoc)
	plugins := d.pyProtoPlugins
	mypy := d.pyProtoMypy && !event

	if event {
		plugins = nil
	}

	for _, plugin := range plugins {
		ref, binary := e.tool(internArg(plugin.ToolPath))

		pe.pluginRefs = append(pe.pluginRefs, ref)
		pe.pluginBinaries = append(pe.pluginBinaries, binary)
	}

	if mypy {
		pe.mypyRef, pe.mypyBinary = e.tool(argContribPythonMypyProtobufBinProtocGenMypy)
	}

	suffixes := pyProtoSuffixes(d, event)

	if mypy {
		suffixes = append(suffixes, "_pb2.pyi")
	}

	pe.suffixes = suffixes

	protoRoot := protoPythonOutputRoot(d)
	na := ctx.na
	head := na.anys.alloc(6 + len(suffixes))[:0]

	head = append(head,
		d.tc.Python3,
		pbPyWrapperVFS.any(),
		argPyVer.any(), internStr(protoPythonVersion(d)).any(),
		argSuffixes.any(),
	)

	head = appendInternAnys(head, suffixes)
	head = append(head, argInput.any())
	na.anys.commit(len(head))
	pe.head = head[:len(head):len(head)]

	mid := na.anys.alloc(15 + len(protoInclude) + len(d.protocFlags))[:0]

	mid = append(mid,
		argNs.any(), internStr(protoPythonNamespaceArg(d)).any(),
		arg2.any(),
		protocBinary.any(),
		internV("-I=./", protoRoot).any(),
		internV("-I=$(S)/", protoRoot).any(),
		argIB2.any(),
		argIS3.any(),
	)

	for _, p := range protoInclude {
		mid = append(mid, internV("-I=", p.string()).any())
	}

	mid = append(mid,
		argIB2.any(),
		argISContribLibsProtobufSrc.any(),
		internV("--python_out=$(B)/", protoRoot).any(),
	)

	mid = appendAnyLists(mid, d.protocFlags)
	na.anys.commit(len(mid))
	pe.mid = mid[:len(mid):len(mid)]

	tail := na.anys.alloc(2 * (len(plugins) + 1))[:0]

	for i, plugin := range plugins {
		binary := pe.pluginBinaries[i]

		tail = append(tail,
			internV("--plugin=protoc-gen-", plugin.Name, "=", binary.prefix(), binary.relString()).any(),
			internV("--", plugin.Name, "_out=$(B)/", protoRoot).any(),
		)
	}

	if mypy {
		tail = append(tail,
			internV("--plugin=protoc-gen-mypy=", pe.mypyBinary.prefix(), pe.mypyBinary.relString()).any(),
			internV("--mypy_out=$(B)/", protoRoot).any(),
		)
	}

	na.anys.commit(len(tail))
	pe.tail = tail[:len(tail):len(tail)]

	toolRefs := na.noderefs.alloc(1 + len(pe.pluginRefs) + 1)[:0]

	if protocLDRef != 0 {
		toolRefs = append(toolRefs, protocLDRef)
	}

	for _, r := range pe.pluginRefs {
		if r != 0 {
			toolRefs = append(toolRefs, r)
		}
	}

	if pe.mypyBinary != 0 && pe.mypyRef != 0 {
		toolRefs = append(toolRefs, pe.mypyRef)
	}

	na.noderefs.commit(len(toolRefs))

	toolRefs = toolRefs[:len(toolRefs):len(toolRefs)]

	toolInputs := na.vfs.alloc(1 + len(pe.pluginBinaries) + 1)[:0]

	toolInputs = append(toolInputs, protocBinary)
	toolInputs = append(toolInputs, pe.pluginBinaries...)

	if pe.mypyBinary != 0 {
		toolInputs = append(toolInputs, pe.mypyBinary)
	}

	na.vfs.commit(len(toolInputs))
	toolInputs = toolInputs[:len(toolInputs):len(toolInputs)]
	pe.toolRefs, pe.toolInputs = toolRefs, toolInputs

	return pe
}

func (e *EmitContext) emitPyProtoSource(srcTok ANY, protoSrcVFS VFS, srcGroup int, logicalModule, originalPath STR) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	src := e.moduleSourceName(srcTok)
	event := extIsEv(src)
	generatedProto := protoSrcVFS.isBuild()
	argument := originalPath.string()

	if argument == "" && generatedProto && (d.pyResfs.static || d.pyResfs.assertRewrite && strings.HasPrefix(logicalModule.string(), pyTestModulePrefix)) {
		argument = pluginArgLiteral(srcTok)
	}

	if event {
		src = srcTok.string()
	}

	pe := e.newPyPBModuleEmission(event)
	scanCtx := d.scanCtx
	protoRel := e.protoSourceRel(protoSrcVFS.any())
	protoRelPath := protoRel.string()
	protoBase := strings.TrimSuffix(protoRelPath, filepath.Ext(protoRelPath))
	internal := "__int" + protoPythonVersion(d) + "__"
	pyOut := build(protoBase, internal, pe.suffixes[0])
	outputs := na.vfs.alloc(len(pe.suffixes))[:0]

	for _, suffix := range pe.suffixes {
		outputs = append(outputs, build(protoBase, internal, suffix))
	}

	na.vfs.commit(len(outputs))
	outputs = outputs[:len(outputs):len(outputs)]

	shared := e.codegen.lookup(pyOut)

	if shared != nil && !slices.ContainsFunc(outputs, func(out VFS) bool { return e.codegen.lookup(out) == nil }) {
		e.emitPyProtoOutputs(src, srcGroup, outputs, generatedProto, logicalModule, argument)

		return
	}

	relChunk := na.anyList(protoRel.any())
	chunks := na.chunks.alloc(5)[:0]

	chunks = append(chunks, pe.head, relChunk, pe.mid, relChunk)

	if len(pe.tail) > 0 {
		chunks = append(chunks, pe.tail)
	}

	na.chunks.commit(len(chunks))

	cmdArgs := ArgChunks(chunks[:len(chunks):len(chunks)])
	protoCwd := srcRootDirVFS

	if generatedProto {
		e.codegen.use(protoSrcVFS)
		protoCwd = bldRootDirVFS
	}

	sourceInputsHead := na.vfs.alloc(2)[:0]

	sourceInputsHead = append(sourceInputsHead, pbPyWrapperVFS)

	if !generatedProto {
		sourceInputsHead = append(sourceInputsHead, protoSrcVFS)
	}

	na.vfs.commit(len(sourceInputsHead))
	sourceInputsHead = sourceInputsHead[:len(sourceInputsHead):len(sourceInputsHead)]

	protoBaseName := filepath.Base(protoBase)
	extOut := na.exts.alloc(len(outputs))[:0]

	for i, out := range outputs {
		keyStart := len(e.resStrBuf)

		e.resStrBuf = append(e.resStrBuf, "ext_out_name_for_"...)
		e.resStrBuf = append(e.resStrBuf, filepath.Base(out.relString())...)

		key := internBytes(e.resStrBuf[keyStart:])
		valStart := len(e.resStrBuf)

		e.resStrBuf = append(e.resStrBuf, protoBaseName...)
		e.resStrBuf = append(e.resStrBuf, pe.suffixes[i]...)

		val := internBytes(e.resStrBuf[valStart:])

		e.resStrBuf = e.resStrBuf[:keyStart]
		extOut = append(extOut, KVExt{Key: key.string(), Val: val.string()})
	}

	na.exts.commit(len(outputs))
	extOut = extOut[:len(outputs):len(outputs)]

	next := pyPBPending{
		emit: e, ctx: ctx, instance: instance, scanner: e.scanner, scanCtx: scanCtx,
		cmdArgs: cmdArgs, protoCwd: protoCwd,
		toolInputs: pe.toolInputs, sourceInputs: sourceInputsHead, protoInput: protoSrcVFS,
		outputs: outputs, extOut: extOut,
		toolRefs: pe.toolRefs,
	}

	if shared != nil {
		e.extendSharedPyProto(shared, next)
		e.emitPyProtoOutputs(src, srcGroup, outputs, generatedProto, logicalModule, argument)

		return
	}

	pyPBRef := ctx.emit.reserve()
	pending := na.pyPB.one()

	next.pyPBRef = pyPBRef
	*pending = next

	pyPBPE := e.pendingEmitter(pending)

	for _, out := range outputs {
		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: pyPBRef, OnUse: pyPBPE})
	}

	e.codegen.setMainOut(pyPBRef, outputs)

	e.emitPyProtoOutputs(src, srcGroup, outputs, generatedProto, logicalModule, argument)
}

func (e *EmitContext) extendSharedPyProto(shared *GeneratedFileInfo, next pyPBPending) {
	ref := shared.ProducerRef
	old, waiting := shared.onUse().pendingEmitter().(*pyPBPending)
	outputs, extOut := next.outputs, next.extOut

	if node := e.ctx.emit.nodes.s[ref]; !waiting && node != nil {
		outputs, extOut = mergePyProtoOutputs(outputs, extOut, node.Outputs, node.kvExts())
	} else if waiting {
		outputs, extOut = mergePyProtoOutputs(outputs, extOut, old.outputs, old.extOut)
	}

	next.outputs, next.extOut, next.pyPBRef = outputs, extOut, ref

	use := shared.onUse()

	if waiting {
		*old = next
	} else {
		pending := e.ctx.na.pyPB.one()

		*pending = next
		use = e.pendingEmitter(pending)
	}

	for _, out := range outputs {
		if e.codegen.lookup(out) == nil {
			e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, OnUse: use})
		}
	}

	e.codegen.setMainOut(ref, outputs)

	if !waiting {
		use.fire()
	}
}

func mergePyProtoOutputs(outputs []VFS, extOut []KVExt, previous []VFS, previousExt []KVExt) ([]VFS, []KVExt) {
	merged := slices.Clone(outputs)
	mergedExt := slices.Clone(extOut)

	for i, out := range previous {
		if !slices.Contains(merged, out) {
			merged = append(merged, out)

			if i < len(previousExt) {
				mergedExt = append(mergedExt, previousExt[i])
			}
		}
	}

	return merged, mergedExt
}

func protoPythonOutputRoot(d *ModuleData) string {
	if d.protoNamespace != nil {
		root := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(d.protoNamespace.string())), "/")

		if root != "." && root != "" {
			return root
		}
	}

	return ""
}
