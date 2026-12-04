package main

import (
	"cmp"
	"crypto/md5"
	enchex "encoding/hex"
	"path"
	"slices"
	"strings"
)

var (
	genPy3RegScriptPath  = genPy3RegScriptVFS.string()
	genPy3RegScriptChunk = []VFS{genPy3RegScriptVFS}
	genPyRegScriptChunk  = []VFS{genPyRegScriptVFS}
	pyCodegenKV          = KV{P: pkPY, PC: pcYellow}
)

const b32Lower = "abcdefghijklmnopqrstuvwxyz234567"

const (
	pySourcePlain PySourceKind = iota + 1
	pySourceGenerated
	pySourceProtoInput
	pySourceProto
)

type PySourceKind uint8

type PySourceMeta struct {
	Module     STR
	Yapyc      VFS
	Scope      PyScope
	Token      ANY
	Argument   STR
	Group      int
	Kind       PySourceKind
	Event      bool
	Selective  bool
	Extended   bool
	PluginPath VFS
}

func (e *EmitContext) addPyMeta(meta PySourceMeta) uint32 {
	e.pyMetas = append(e.pyMetas, meta)

	return uint32(len(e.pyMetas))
}

func pyResourceKeyPrefix(topLevel bool, namespace *ANY, modulePath string) string {
	if topLevel {
		return ""
	}

	if namespace != nil {
		return internV(strings.ReplaceAll(strings.TrimSuffix(namespace.string(), "."), ".", "/"), "/").string()
	}

	return internV(modulePath, "/").string()
}

type PySrc struct {
	Existing bool
	Path     VFS
	PySourceMeta
}

func (e *EmitContext) pyYapycOf(ps PySrc) VFS {
	if ps.Yapyc != 0 {
		return ps.Yapyc
	}

	return e.pyYapycOutFor(ps)
}

func (e *EmitContext) resolvePythonSourceID(src STR) ResolvedSource {
	for _, dir := range e.d.srcDirs {
		if !dir.isSource() {
			continue
		}

		if present, isDir := e.ctx.fs.existsID(dir.rel(), src); present && !isDir {
			if rel := dir.rel(); rel == srcRootRel || !rel.cleanPath() {
				return ResolvedSource{Path: sourceJoinClean(dir.relString(), src.string()), Existing: true}
			}

			return ResolvedSource{Path: joinedSource(dir.rel(), src), Existing: true}
		}
	}

	return resolveSourceID(e.ctx, e.instance, src, e.d.srcDirs)
}

func (e *EmitContext) resolvePythonSource(src string) ResolvedSource {
	for _, dir := range e.d.srcDirs {
		if dir.isSource() && e.ctx.fs.isFile(dir.rel(), src) {
			return ResolvedSource{Path: sourceJoinClean(dir.relString(), src), Existing: true}
		}
	}

	return resolveSource(e.ctx, e.instance, path.Clean(src), e.d.srcDirs)
}

func resolvePySrcRelKnown(fs *Tree, srcDirs []VFS, moduleVFS VFS, target STR, srcRelClean bool) STR {
	srcRel := target.string()

	if srcRelClean {
		if resolved := fs.resolveSourceUnderClean(moduleVFS.rel(), target, true); resolved != 0 {
			return resolved
		}

		for i := 1; i < len(srcDirs); i++ {
			if resolved := fs.resolveSourceUnderClean(srcDirs[i].rel(), target, true); resolved != 0 {
				return resolved
			}
		}

		if resolved := fs.resolveSourceUnderClean(srcRootRel, target, true); resolved != 0 {
			return resolved
		}

		return internV(moduleVFS.relString(), "/", srcRel)
	}

	if len(srcDirs) > 1 && !fs.isFile(moduleVFS.rel(), srcRel) {
		for i := 1; i < len(srcDirs); i++ {
			if fs.isFile(srcDirs[i].rel(), srcRel) {
				return internV(srcDirs[i].relString(), "/", srcRel)
			}
		}
	}

	return internV(moduleVFS.relString(), "/", srcRel)
}

func pySrcYapycSuffix(modulePath string) string {
	var pathBuf [192]byte

	b := append(pathBuf[:0], "$S/"...)

	b = append(b, modulePath...)

	sum := md5.Sum(b)

	var out [4]byte

	out[0] = b32Lower[sum[0]>>3]
	out[1] = b32Lower[(sum[0]<<2|sum[1]>>6)&31]
	out[2] = b32Lower[(sum[1]>>1)&31]
	out[3] = b32Lower[(sum[1]<<4|sum[2]>>4)&31]

	return internBytes(out[:]).string()
}

func (e *EmitContext) collectPySrcGroup(gi int, group PySrcGroup) (hasProto, rewriteProto bool) {
	instance, d := e.instance, e.d
	module := instance.Path.relString()
	keyPrefix := ""

	for si, decl := range group.Srcs {
		src := decl.Token
		scope := group.Scopes[si]

		if !d.pyResfs.static && (si == 0 || group.Scopes[si-1] != scope) {
			keyPrefix = pyResourceKeyPrefix(scope.TopLevel, scope.Namespace, module)
		}

		if srcExtClassOf(src) == srcExtProto || srcExtClassOf(src) == srcExtEv {
			logical := pyProtoLogicalModule(module, src.string(), scope)

			if isPythonProtoModule(d) && scope.ModuleName == nil {
				logical = strings.ReplaceAll(logical, "-", "_")
			}

			e.emitOneSource(SrcMeta{
				Source: src, Resolved: decl.Resolved, Prio: stmtPrioDefault,
				PyMeta: e.addPyMeta(PySourceMeta{Module: internStr(logical), Argument: decl.Argument, Group: gi, Kind: pySourceProtoInput}),
			})

			hasProto = true
			rewriteProto = rewriteProto || d.pyResfs.assertRewrite && strings.HasPrefix(logical, pyTestModulePrefix)

			continue
		}

		token, argument := src, decl.Argument
		resolved := decl.Resolved
		pluginPath := e.pyPluginPath(decl)
		extended := d.pyExtendedSource(pluginPath)
		external := d.pyExternalSource(extended)

		if !external && !resolved.Fixed {
			if d.pyResfs.available {
				if input := e.pyResolvedPath(src.str(), resolved, e.codegen.infoCount); input != 0 {
					resolved.Path = input
					resolved.Existing = input.isSource()
				}
			} else if resolved.GeneratedDirs > 1 {
				resolved.Path = resolved.withGeneratedDirs(e.codegen, src.string(), d.srcDirs)
				resolved.Existing = resolved.Existing && resolved.Path.isSource()
			}
		}

		path := resolved.Path
		kind := pySourcePlain

		if !group.SourceRoot && src.vfs().isBuild() && !d.usePython2 {
			kind = pySourceGenerated
			token = internStr(trimModulePrefix(path.relString(), module)).any()

			if argument == 0 && (d.pyResfs.static || d.pyResfs.selectiveBytecode || d.pyResfs.assertRewrite && scope.TestModule) {
				argument = internStr(pluginArgLiteral(src))
			}
		} else if !d.pyResfs.available && !external && !resolved.Existing && !resolved.Fixed {
			rel := src.str()

			if !pathIsClean(rel.string()) {
				rel = internStr(cleanRel(rel.string()))
			}

			if e.codegen.lookupSplit(instance.Path, rel) != nil {
				path = build(module, "/", rel.string())
			}
		}

		var resourceKey STR

		if !d.pyResfs.static {
			resourceKey = e.pyModuleKey(keyPrefix, scope, token.string())
		}

		e.emitOneSource(SrcMeta{
			Source: path.any(), Resolved: ResolvedSource{Path: path, Existing: resolved.Existing, Fixed: true}, Prio: stmtPrioDefault,
			PyMeta: e.addPyMeta(PySourceMeta{
				Module:     resourceKey,
				Scope:      scope,
				Token:      token,
				Argument:   argument,
				Group:      gi,
				Kind:       kind,
				Selective:  group.SelectiveInputs,
				Extended:   extended,
				PluginPath: pluginPath,
			}),
		})
	}

	return hasProto, rewriteProto
}

func (e *EmitContext) pyModuleKey(keyPrefix string, scope PyScope, src string) STR {
	if scope.ModuleName != nil {
		if e.d.usePython2 {
			return scope.ModuleName.str()
		}

		return internV(scope.ModuleName.string(), ".py")
	}

	if !e.d.usePython2 {
		return internV(keyPrefix, src)
	}

	if (isProgramModuleType(e.d.moduleStmt.Name) || e.d.yqlPythonUdf) && (src == "__main__.py" || strings.HasSuffix(src, "/__main__.py")) {
		return strMain
	}

	return pythonModuleNameSTR(e.instance.Path.relString(), src, scope.TopLevel, scope.Namespace)
}

func (e *EmitContext) pyYapycExt() string {
	if e.d.usePython2 {
		return ".yapyc"
	}

	return ".yapyc3"
}

func (e *EmitContext) collectPySource(ps PySrc) {
	e.pySrcsReg = append(e.pySrcsReg, ps)
}

func (e *EmitContext) pyYapycOutFor(ps PySrc) VFS {
	if ps.Kind == pySourceProto {
		rel := ps.Path.relString()
		token := strings.TrimPrefix(ps.Token.string(), "${ARCADIA_BUILD_ROOT}/")

		if strings.Contains(token, "/") {
			if e.d.pyYapycSuffix == "" {
				e.d.pyYapycSuffix = pySrcYapycSuffix(e.instance.Path.relString())
			}

			return build(rel, ".", e.d.pyYapycSuffix, e.pyYapycExt())
		}

		return build(rel, e.pyYapycExt())
	}

	module := e.instance.Path.relString()
	srcRel := ps.Token.string()

	if rooted, ok := moduleRootedVFS(module, srcRel); ok {
		suffix := e.pyYapycExt()

		if strings.Contains(srcRel, "/") {
			return build(rooted.relString(), ".", e.d.pyYapycSuffix, suffix)
		}

		return build(rooted.relString(), suffix)
	}

	clean := ps.Kind != pySourceGenerated && e.instance.Path.rel().cleanPath() && ps.Token.str().cleanPath()

	if ps.Kind == pySourceGenerated {
		srcRel = trimModulePrefix(ps.Path.relString(), module)
	}

	if ps.Kind == pySourceGenerated || strings.Contains(srcRel, "/") {
		return pyYapycPath(module, srcRel, clean, ".", e.d.pyYapycSuffix, e.pyYapycExt())
	}

	return pyYapycPath(module, srcRel, clean, e.pyYapycExt())
}

func pyYapycPath(module, src string, clean bool, suffix ...string) VFS {
	n := len(module) + 1 + len(src)

	for _, part := range suffix {
		n += len(part)
	}

	block := internTable.bytes.alloc(n)
	k := copy(block, module)

	block[k] = '/'
	k++
	k += copy(block[k:], src)

	for _, part := range suffix {
		k += copy(block[k:], part)
	}

	if clean || pathIsClean(bytesString(block[:k])) {
		return internBlock(block, k).build()
	}

	return build(path.Clean(bytesString(block[:k])))
}

func (e *EmitContext) appendPyResEntries(out []PyGenResEntry, ps PySrc) []PyGenResEntry {
	d := e.d

	if !d.hasPythonPayload() {
		return out
	}

	switch ps.Kind {
	case pySourceProto:
		if e.codegen.use(ps.Path) == nil {
			throwFmt("appendPyResEntries: unregistered proto producer for %q", ps.Path.string())
		}

		token := ps.Token.string()

		if !d.pyBuildNoPY {
			out = append(out, PyGenResEntry{token: token, key: ps.Module, path: ps.Path})
		}

		if !d.pyBuildNoPYC {
			yapycOut := e.pyYapycOf(ps)
			if strings.HasPrefix(token, "${ARCADIA_BUILD_ROOT}/") {
				token = e.resStr2("${ARCADIA_BUILD_ROOT}/", yapycOut.relString())
			} else {
				token = e.resStr2(token, strings.TrimPrefix(yapycOut.relString(), ps.Path.relString()))
			}
			out = append(out, PyGenResEntry{token: token, key: ps.Module, yapyc: true, path: yapycOut})
		}

		return out
	case pySourceGenerated:
		info := e.codegen.use(ps.Path)

		if info == nil {
			throwFmt("appendPyResEntries: unregistered producer for %q", ps.Path.string())
		}

		if !d.pyBuildNoPY {
			out = append(out, PyGenResEntry{token: ps.Token.string(), key: ps.Module, path: ps.Path})
		}

		if !d.pyBuildNoPYC {
			yapycOut := e.pyYapycOf(ps)

			out = append(out, PyGenResEntry{token: e.resStr2("${ARCADIA_BUILD_ROOT}/", yapycOut.relString()), key: ps.Module, yapyc: true, path: yapycOut})
		}

		return out
	}

	srcRel := ps.Token.string()
	suffix := e.pyYapycExt()

	if d.usePython2 && ps.Path.isBuild() {
		e.pySourceProducer(ps)
	}

	if strings.Contains(srcRel, "/") {
		suffix = "." + d.pyYapycSuffix + suffix
	}

	pySource := ps.Path

	if !d.pyBuildNoPY {
		out = append(out, PyGenResEntry{token: srcRel, key: ps.Module, path: pySource})
	}

	if !d.pyBuildNoPYC {
		entry := PyGenResEntry{token: e.resStr2(srcRel, suffix), key: ps.Module, yapyc: true, path: e.pyYapycOf(ps)}

		if d.pyResfs.available && strings.HasPrefix(ps.pythonArgument(), "${ARCADIA_ROOT}/") {
			entry.token = e.resStr2("${ARCADIA_BUILD_ROOT}/", entry.path.relString())
		} else if rooted, ok := moduleRootedVFS(e.instance.Path.relString(), entry.token); ok {
			entry.path = rooted
		}

		out = append(out, entry)
	}

	return out
}

type PyccTool struct {
	refs      []NodeRef
	head      []ANY
	binaries  []VFS
	resources []STR
}

func (e *EmitContext) pyccTool() PyccTool {
	if !e.pyccOk {
		e.pyccEmission = e.newPyccTool()
		e.pyccOk = true
	}

	return e.pyccEmission
}

func (e *EmitContext) newPyccTool() PyccTool {
	ctx := e.ctx
	na := ctx.na

	if e.d.usePython2 {
		path := argToolsPy2cc

		if e.d.useLightPy2cc {
			path = argToolsPy2ccStage0
		}

		ref, binary := e.tool(path)

		return PyccTool{refs: na.refList(ref), head: na.anyList(binary.any()), binaries: na.vfsList(binary)}
	}

	py3ccLDRef, py3ccBinary := e.tool(argToolsPy3cc)
	py3ccSlowLDRef, py3ccSlowBin := e.tool(argToolsPy3ccSlow)

	return PyccTool{
		refs:      na.refList(py3ccLDRef, py3ccSlowLDRef),
		head:      ctx.py3ccHead(py3ccBinary, py3ccSlowBin),
		binaries:  na.vfsList(py3ccBinary, py3ccSlowBin),
		resources: usesPython3,
	}
}

func (e *EmitContext) pySourceProducer(ps PySrc) *GeneratedFileInfo {
	info := e.codegen.use(ps.Path)

	if e.d.usePython2 && ps.Path.isBuild() && info == nil {
		throwFmt("PY_SRCS: cannot find source file: %s", ps.Path.string())
	}

	return info
}

func (e *EmitContext) py2BytecodeSourceName(ps PySrc) string {
	token := ps.Token.string()

	if strings.HasPrefix(token, "${BINDIR}/") {
		return renderResourceKvCmd(token, e.instance.Path.relString())
	}

	if ps.Path.isSource() {
		return ps.Path.relString()
	}

	if rooted, ok := moduleRootedVFS(e.instance.Path.relString(), token); ok {
		return rooted.relString()
	}

	return token
}

func (e *EmitContext) emitPyYapyc(ps PySrc, tool PyccTool) {
	ctx, instance := e.ctx, e.instance
	na := ctx.na
	srcAbs := ps.Path
	toolRefs := tool.refs
	env := envVarsVCSPyHash
	outputPath := e.pyYapycOf(ps)

	if info := e.codegen.lookup(outputPath); info != nil {
		if info.OwnerModule == instance.Path && info.OwnerSerial == e.frame.serial && e.duplicatePySource(ps) {
			ctx.onWarn(Warn{Kind: WarnDupSrc, Where: makeFileWhere(instance.Path.relString()), Error: ymakeVFS(outputPath) + " was already added in this project. Skip command: 0"})
		}

		return
	}

	var cmdArgs ArgChunks
	var nodeInputs InputChunks
	var generatorRefs []NodeRef
	var closure Closure

	if ps.Kind == pySourceProto {
		info := e.codegen.use(ps.Path)

		if info == nil {
			throwFmt("emitPyYapyc: unregistered proto producer for %q", ps.Path.string())
		}

		token := strings.TrimPrefix(ps.Token.string(), "${ARCADIA_BUILD_ROOT}/")

		cmdArgs = na.chunkList(tool.head,
			na.anyList(internV(token, "-").any(), ps.Path.any(), outputPath.any()))

		nodeInputs = na.inputList(tool.binaries, na.vfsList(ps.Path))
	} else {
		var genInfo *GeneratedFileInfo

		if ps.Kind == pySourceGenerated {
			genInfo = e.codegen.use(ps.Path)

			if genInfo == nil {
				throwFmt("emitPyYapyc: unregistered generated producer for %q", ps.Path.string())
			}
		} else {
			genInfo = e.pySourceProducer(ps)
		}

		var sourceName string

		switch {
		case e.d.usePython2:
			sourceName = e.py2BytecodeSourceName(ps)
		case e.d.pyResfs.available:
			module := instance.Path.relString()

			sourceName = renderResourceKvCmd(pluginRootRelativeSourceName(module, ps.pythonArgument(), ps.PluginPath), module)
		case ps.Kind == pySourceGenerated || genInfo == nil:
			sourceName = srcAbs.relString()
		default:
			sourceName = ps.Token.string()
		}

		cmdArgs = na.chunkList(tool.head,
			na.anyList(internV(sourceName, "-").any(), srcAbs.any(), outputPath.any()))

		if genInfo != nil {
			closure = e.inputClosure(srcAbs)

			buckets := closure.bucketList()
			chunks := na.inputs.alloc(3 + len(buckets))[:0]

			chunks = append(chunks, tool.binaries, na.vfsList(srcAbs))
			chunks = append(chunks, buckets...)

			if main := genInfo.ProducerMainOut; main != 0 && main != srcAbs {
				chunks = append(chunks, na.vfsList(main))
			}

			na.inputs.commit(len(chunks))
			nodeInputs = chunks[:len(chunks):len(chunks)]
		} else {
			nodeInputs = na.inputList(tool.binaries, na.srcChunk(srcAbs))
		}

		generatorRefs = toolRefs
	}

	input := InputSpec{root: closure.self}

	if ps.Existing {
		input.existingSource = ps.Path
	}

	// A grouped producer's main output is a direct input alongside the
	// generated Python source. Keep the include closure scoped to the source.
	if input.root == 0 {
		input.roots = nodeInputs[1:]
	}

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: cmdArgs, Env: env}),
		Env:  env, Inputs: nodeInputs, Outputs: na.vfsList(outputPath),
		KV:             &pyCodegenKV,
		Extra:          na.selectivePyExtra(ps.Selective && e.d.pyResfs.selectiveBytecode),
		ForeignDepRefs: toolRefs,
		Resources:      tool.resources}, input: input,
	}

	pyRef := e.emitNode(node)

	e.register(GeneratedFileSpec{
		OutputPath:    outputPath,
		ProducerRef:   pyRef,
		GeneratorRefs: generatorRefs,
	})
}

func (e *EmitContext) emitPySrcGroupObjcopy(sources []PySrc, group PySrcGroup, namespacePacked bool) {
	d := e.d

	if !namespacePacked {
		e.emitPyNamespaceForGroup(sources, group)
	}

	if d.pyResfs.static || !d.hasPythonPayload() {
		return
	}

	entries := e.resEntries[:0]
	rows := 0

	flush := func() {
		e.resEntries = retainMaxLen(e.resEntries, entries)

		if len(entries) > 0 {
			e.packResources(ResourcePack{DontCompress: true, Tag: d.unit.HashTag, Items: e.pySrcResourceItems(entries)})
		}

		entries = entries[:0]
		rows = 0
	}

	for _, ps := range sources {
		if ps.Kind != pySourcePlain || d.pyExternalSource(ps.Extended) {
			continue
		}

		entries = e.appendPyResEntries(entries, ps)
		rows++

		if rows == 1024 {
			flush()
		}
	}

	flush()
}

func (e *EmitContext) collectPyProtoGroupResEntries(group int, event bool) ([]PyGenResEntry, []int) {
	entries := e.resEntries[:0]

	var ends []int

	rows := 0

	for _, ps := range e.pySrcsReg {
		if ps.Kind == pySourceProto && ps.Group == group {
			if ps.Event != event {
				continue
			}

			entries = e.appendPyResEntries(entries, ps)
			rows++

			if rows == 1024 {
				ends = append(ends, len(entries))
				rows = 0
			}
		}
	}

	if rows > 0 || len(ends) == 0 {
		ends = append(ends, len(entries))
	}

	e.resEntries = retainMaxLen(e.resEntries, entries)

	return entries, ends
}

func (e *EmitContext) packPyProtoResEntries(entries []PyGenResEntry) ([]NodeRef, []VFS) {
	if len(entries) == 0 {
		return nil, nil
	}

	return e.packResources(ResourcePack{DontCompress: true,
		Tag: e.d.unit.HashTag, Items: e.pySrcResourceItems(entries),
		RawCompile: CompileSpec{
			ForceCxx: true,
			ObjSuf:   pyProtoAuxObjSuf(e.d),
			CFlags:   e.instance.Platform.ForceCppFlags,
		},
	})
}

func (e *EmitContext) emitPyProtoGroupResources(group, first int, rewrite bool) ([]NodeRef, []VFS) {
	if !e.d.hasPythonPayload() {
		return nil, nil
	}

	if e.d.pyResfs.static || rewrite {
		e.emitPyResfsProtos(e.pySrcsReg[first:], rewrite)
	}

	if e.d.pyResfs.static {
		return nil, nil
	}

	var refs []NodeRef
	var outputs []VFS

	for _, event := range []bool{false, true} {
		entries, ends := e.collectPyProtoGroupResEntries(group, event)
		lo := 0

		for _, hi := range ends {
			groupRefs, groupOutputs := e.packPyProtoResEntries(entries[lo:hi])

			refs = append(refs, groupRefs...)
			outputs = append(outputs, groupOutputs...)
			lo = hi
		}
	}

	return refs, outputs
}

type pyNamespaceEntry struct {
	root      STR
	namespace STR
}

func sortPyNamespaces(namespaces []pyNamespaceEntry) {
	slices.SortFunc(namespaces, func(a, b pyNamespaceEntry) int {
		if c := strings.Compare(a.root.string(), b.root.string()); c != 0 {
			return c
		}

		return cmp.Compare(a.namespace.string(), b.namespace.string())
	})
}

func (e *EmitContext) emitPyNamespaceForGroup(sources []PySrc, group PySrcGroup) ([]NodeRef, []VFS) {
	instance := e.instance
	namespaces := e.pyNamespaces[:0]

	var nsValue STR
	var nsScope *ANY

	nsKnown, nsTop := false, false

	for _, ps := range sources {
		if !ps.Extended || ps.Scope.ModuleName != nil {
			continue
		}

		srcRel := ps.Token.string()

		if !nsKnown || ps.Scope.TopLevel != nsTop || ps.Scope.Namespace != nsScope {
			nsKnown, nsTop, nsScope = true, ps.Scope.TopLevel, ps.Scope.Namespace
			nsValue = pythonModuleNameSTR(instance.Path.relString(), "", nsTop, nsScope)

			if nsValue.isEmpty() {
				nsValue = str4
			}
		}

		root := pyResfsNamespaceRoot(ps.PluginPath.relString(), srcRel)
		entry := pyNamespaceEntry{root, nsValue}

		if !slices.Contains(namespaces, entry) {
			namespaces = append(namespaces, entry)
		}
	}

	e.pyNamespaces = namespaces

	if len(namespaces) == 0 {
		return nil, nil
	}

	h := md5.New()
	for si, decl := range group.Srcs {
		if srcExtClassOf(decl.Token) == srcExtPy {
			h.Write([]byte(group.Scopes[si].moduleName(instance.Path.relString(), decl.Token.string())))
		}
	}

	var digest [md5.Size]byte
	var hexDigest [2 * md5.Size]byte
	enchex.Encode(hexDigest[:], h.Sum(digest[:0]))

	modListMD5 := bytesString(hexDigest[:])

	sortPyNamespaces(namespaces)

	kvsHash, kvsCmd := e.pyNamespaceHashes[:0], e.pyNamespaceCmds[:0]

	for i := 0; i < len(namespaces); {
		root := namespaces[i].root
		start := len(e.resStrBuf)

		e.resStrBuf = append(e.resStrBuf, "py/namespace/"...)
		e.resStrBuf = append(e.resStrBuf, modListMD5...)
		e.resStrBuf = append(e.resStrBuf, '/')
		e.resStrBuf = append(e.resStrBuf, root.string()...)
		e.resStrBuf = append(e.resStrBuf, '=', '"')

		valueStart := len(e.resStrBuf)

		for {
			e.resStrBuf = append(e.resStrBuf, namespaces[i].namespace.string()...)
			i++

			if i == len(namespaces) || namespaces[i].root != root {
				break
			}

			e.resStrBuf = append(e.resStrBuf, ':')
		}

		valueEnd := len(e.resStrBuf)

		e.resStrBuf = append(e.resStrBuf, '"')
		kvsHash = append(kvsHash, bytesString(e.resStrBuf[start:]))
		kvsCmd = append(kvsCmd, internV(bytesString(e.resStrBuf[start:valueStart-1]), bytesString(e.resStrBuf[valueStart:valueEnd])))
	}

	e.pyNamespaceHashes, e.pyNamespaceCmds = kvsHash, kvsCmd

	return e.emitKvOnlyResource(e.d.unit.HashTag, kvsHash, kvsCmd)
}

func (e *EmitContext) emitPyMainObjcopy() ([]NodeRef, []VFS) {
	_, _, d := e.ctx, e.instance, e.d
	kv := "PY_MAIN=" + d.pyMain.string()
	refs, outs := e.emitKvOnlyResource(d.unit.HashTag, []string{kv}, []STR{internStr(kv)})

	if d.extraPytestBins > 0 && len(outs) != 0 {
		e.ctx.onWarn(Warn{Kind: WarnDupSrc, Where: makeFileWhere(e.instance.Path.relString()), Error: ymakeVFS(outs[0]) + " was already added in this project. Skip command: 0"})
	}

	return refs, outs
}

func (e *EmitContext) emitNoCheckImportsObjcopy() ([]NodeRef, []VFS) {
	d := e.d
	item := *d.importMask.resource

	if item.ExpandedCmd.Args == nil {
		item.ExpandedCmd = d.compilePythonImportMask(item.Key, Environment{s: &e.frame.ifEnv}, e.instance.Platform.ifEnv, nil)
	}

	return e.packResources(ResourcePack{Tag: d.unit.HashTag, DontCompress: true, Items: []ResourceItem{item}})
}

func pyProtoAuxObjSuf(d *ModuleData) STR {
	if d.unit.Tag == unitTagPy3Proto {
		return tagPy3
	}

	return d.unit.ObjSuf
}

func (e *EmitContext) emitPyRegistration(registration PyRegistration) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	arg := registration.Name
	regCpp := arg.string() + ".reg3.cpp"
	script, scriptChunk := genPy3RegScriptVFS, genPy3RegScriptChunk

	if d.usePython2 {
		regCpp = arg.string() + ".reg.cpp"
		script, scriptChunk = genPyRegScriptVFS, genPyRegScriptChunk
	}

	regCppVFS := build(instance.Path.relString(), "/", regCpp)
	env := envVarsVCS

	pyCmdArgs := na.anyList(
		d.tc.Python3,
		script.any(),
		arg.any(),
		regCppVFS.any(),
	)

	pyNode := NodeSpec{Node: Node{Platform: ctx.target,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(pyCmdArgs), Env: env}),
		Env:  env, Inputs: na.inputList(scriptChunk), Outputs: na.vfsList(regCppVFS),
		KV:        &pyCodegenKV,
		Resources: usesPython3},
	}

	pyRef := e.emitNode(pyNode)
	spec := CompileSpec{ObjSuf: d.unit.ObjSuf}

	if end := registration.CFlagsStart; end < len(d.cc.CFlags) {
		spec.EnvCFlags = d.cc.CFlags[:end:end]
	}

	e.register(GeneratedFileSpec{
		OutputPath:  regCppVFS,
		ProducerRef: pyRef,
	})

	e.enqueueSrc(SrcMeta{
		Source: regCppVFS.any(), Prio: stmtPrioDefault, Global: true,
		Compile: spec,
	})
}

type PyGenResEntry struct {
	token string
	key   STR
	yapyc bool
	path  VFS
}

func (e *EmitContext) pyResourceCommand(value string) STR {
	value = renderResourceKvCmd(value, e.instance.Path.relString())
	value = strings.ReplaceAll(value, "${ARCADIA_ROOT}", "$(S)")
	value = strings.ReplaceAll(value, "${ARCADIA_BUILD_ROOT}", "$(B)")

	return internStr(value)
}

func (e *EmitContext) pySrcResourceItems(entries []PyGenResEntry) []ResourceItem {
	if !e.d.usePython2 {
		return e.pyGenResourceItems(entries)
	}

	items := e.resItems[:0]
	buf := e.resStrBuf

	for _, en := range entries {
		keyStart := len(buf)

		if en.yapyc {
			buf = append(buf, "/py_code/"...)
		} else {
			buf = append(buf, "/py_modules/"...)
		}

		buf = append(buf, en.key.sharedString()...)

		key := bytesString(buf[keyStart:])
		fileItem := ResourceItem{Path: en.token, Key: key, Cmd: e.pyResourceCommand(key)}

		fileItem.setInput(en.path)
		items = append(items, fileItem)

		if en.yapyc {
			continue
		}

		hashStart := len(buf)

		buf = append(buf, "resfs/src/"...)
		buf = append(buf, key...)
		buf = append(buf, "=${rootrel;context=TEXT;input=TEXT:\""...)
		buf = append(buf, en.token...)
		buf = append(buf, "\"}"...)

		kvHash := bytesString(buf[hashStart:])
		cmdStart := len(buf)

		buf = append(buf, "resfs/src/"...)
		buf = append(buf, key...)
		buf = append(buf, '=')
		buf = append(buf, en.path.relString()...)

		cmd := e.pyResourceCommand(string(buf[cmdStart:]))

		buf = buf[:cmdStart]

		kvItem := ResourceItem{Path: "-", Key: kvHash, Cmd: cmd, DontParse: true}

		kvItem.setInput(en.path)
		items = append(items, kvItem)
	}

	e.resStrBuf = buf
	e.resItems = retainMaxLen(e.resItems, items)

	return items
}

func (e *EmitContext) pyGenResourceItems(entries []PyGenResEntry) []ResourceItem {
	items := e.resItems[:0]
	buf := e.resStrBuf
	need := 2 * len(entries)

	if cap(items) < need {
		items = make([]ResourceItem, 0, need)
	}

	for _, en := range entries {
		keyStart := len(buf)

		buf = append(buf, "resfs/file/py/"...)
		buf = append(buf, strings.ReplaceAll(strings.TrimSuffix(en.key.sharedString(), ".py"), ".", "/")...)
		buf = append(buf, ".py"...)

		if en.yapyc {
			buf = append(buf, ".yapyc3"...)
		}

		key := bytesString(buf[keyStart:])
		items, buf = appendPyResfsFile(items, buf, key, en.token, en.path)
	}

	e.resStrBuf = buf
	e.resItems = retainMaxLen(e.resItems, items)

	return items
}

func appendPyResfsFile(items []ResourceItem, buf []byte, key, token string, input VFS) ([]ResourceItem, []byte) {
	hashStart := len(buf)

	buf = append(buf, "resfs/src/"...)
	buf = append(buf, key...)
	buf = append(buf, "=${rootrel;context=TEXT;input=TEXT:\""...)
	buf = append(buf, token...)
	buf = append(buf, "\"}"...)

	kvHash := bytesString(buf[hashStart:])
	cmdStart := len(buf)

	buf = append(buf, "resfs/src/"...)
	buf = append(buf, key...)
	buf = append(buf, '=')
	buf = append(buf, input.relString()...)

	cmd := internBytes(buf[cmdStart:])

	kvItem := ResourceItem{Path: "-", Key: kvHash, Cmd: cmd, DontParse: true}
	fileItem := ResourceItem{Path: token, Key: key, DontParse: true}

	kvItem.setInput(input)
	fileItem.setInput(input)

	return append(items, kvItem, fileItem), buf[:cmdStart]
}

func (e *EmitContext) resolvePythonDeclaration(src ANY, sourceRoot bool) ResolvedSource {
	if sourceRoot && srcExtClassOf(src) != srcExtProto && srcExtClassOf(src) != srcExtEv {
		return e.resolveDeclaredSource(source(e.instance.Path.relString(), "/", src.string()).any())
	}

	if v := src.vfs(); e.d.pyResfs.available && v != 0 && !v.rel().cleanPath() {
		src = internClean(src.string()).any()
	}

	if src.vfs() != 0 || srcExtClassOf(src) == srcExtProto || srcExtClassOf(src) == srcExtEv {
		return e.resolveDeclaredSource(src)
	}

	if e.d.pyResfs.available {
		// Record the source match and the preceding build directories. The two
		// lookups below can then check those directories with different views of
		// the registry without having to search the source tree again.
		return resolveSourceIDInDirs(e.ctx, e.instance, src.str(), e.d.srcDirs, true)
	}

	if e.d.usePython2 {
		if v, ok := moduleRootedANY(e.instance.Path, src); ok {
			return e.resolveDeclaredSource(v.any())
		}
	}

	if s := src.str(); s != 0 && s.cleanPath() && !strHasDollar(src) {
		return e.resolvePythonSourceID(s)
	}

	return e.resolvePythonSource(src.string())
}

func (e *EmitContext) resolvePyGroupSource(decl *DeclaredSource, sourceRoot bool) ResolvedSource {
	if decl.Resolved.Path == 0 {
		decl.Resolved = e.resolvePythonDeclaration(decl.Token, sourceRoot)
	}

	return decl.Resolved
}

func (e *EmitContext) pyPluginPath(decl DeclaredSource) VFS {
	resolved := decl.Resolved

	if e.d.pyResfs.available && !resolved.Fixed {
		return e.pyResolvedPath(decl.Token.str(), resolved, e.pyPluginOutputs)
	}

	if v := decl.Token.vfs(); resolved.Existing || v != 0 && v.isSource() {
		return resolved.Path
	}

	arg := decl.Argument.string()
	if arg == "" {
		arg = decl.Token.string()
	}

	if strings.HasPrefix(arg, "${ARCADIA_ROOT}/") || strings.HasPrefix(arg, "${CURDIR}/") {
		return resolved.Path
	}

	return 0
}

// Follow ResolveSourcePath's order: the module source directory, SRCDIRs,
// the source root, the module build directory and finally the build root.
func (e *EmitContext) pyResolvedPath(token STR, resolved ResolvedSource, generatedThrough uint32) VFS {
	if resolved.Fixed {
		return resolved.Path
	}

	if generatedThrough != 0 && resolved.GeneratedDirs > 1 {
		for _, dir := range e.d.srcDirs[1:resolved.GeneratedDirs] {
			if dir.isBuild() {
				if info := e.codegen.lookupSplit(dir, token); info != nil && info.id <= generatedThrough {
					return info.OutputPath
				}
			}
		}
	}

	if resolved.Existing {
		return resolved.Path
	}

	if generatedThrough != 0 {
		if info := e.codegen.lookupSTR(resolved.Path.rel()); info != nil && info.id <= generatedThrough {
			return info.OutputPath
		}

		if info := e.codegen.lookupSplit(bldRootDirVFS, token); info != nil && info.id <= generatedThrough {
			return info.OutputPath
		}
	}

	return 0
}

func (e *EmitContext) duplicatePySource(ps PySrc) bool {
	registered := e.pySrcsReg

	if len(registered) > 0 {
		registered = registered[:len(registered)-1]
	}

	return slices.ContainsFunc(registered, func(prev PySrc) bool { return prev.Path == ps.Path && prev.Kind == ps.Kind })
}
