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
	Module STR
	Yapyc  VFS
	Scope  PyScope
	Token  ANY
	Arg    ANY
	Group  int
	Kind   PySourceKind
	Event  bool
	Mock   bool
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

// The input of a command of PY_SRCS (build/plugins/pybuild.py) is resolved as any source of the
// module (TModuleResolver::ResolveSourcePath, devtools/ymake/module_resolver.cpp): the directory
// of the module, then the SRCDIR directories in their order -- a build one has the outputs
// produced by then -- then the source root.
func (e *EmitContext) resolvePythonSourceID(src STR) ResolvedSource {
	return resolveSourceID(e.ctx, e.instance, src, e.d.srcDirs)
}

func (e *EmitContext) resolvePythonSource(src string) ResolvedSource {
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

func (e *EmitContext) collectPySrcGroup(gi int, group PySrcGroup) {
	instance, d := e.instance, e.d
	module := instance.Path.relString()

	var scope PyScope

	keyPrefix := ""

	for si, decl := range group.Srcs {
		src := decl.Token

		if si == 0 || group.Scopes[si] != scope {
			scope = group.Scopes[si]
			keyPrefix = pyResourceKeyPrefix(scope.TopLevel, scope.Namespace, module)
		}

		if srcExtClassOf(src) == srcExtProto || srcExtClassOf(src) == srcExtEv {
			logical := pyProtoLogicalModule(module, src.string(), scope)

			if isPythonProtoModule(d) && scope.ModuleName == nil {
				logical = strings.ReplaceAll(logical, "-", "_")
			}

			e.emitOneSource(SrcMeta{
				Source: src, Resolved: decl.Resolved, Prio: stmtPrioDefault,
				PyMeta: e.addPyMeta(PySourceMeta{Module: internStr(logical), Group: gi, Kind: pySourceProtoInput}),
			})

			continue
		}

		token, arg := src, src
		resolved := decl.Resolved

		if si < len(group.Args) {
			arg = group.Args[si]
		}

		if resolved.GeneratedDirs > 1 {
			resolved.Path = resolved.withGeneratedDirs(e.codegen, src.string(), d.srcDirs)
			resolved.Existing = resolved.Existing && resolved.Path.isSource()
		}

		path := resolved.Path
		kind := pySourcePlain

		if !group.SourceRoot && src.vfs().isBuild() && !d.usePython2 {
			kind = pySourceGenerated
			token = internStr(trimModulePrefix(path.relString(), module)).any()
		} else if !resolved.Existing && !resolved.Fixed {
			rel := src.str()

			if !pathIsClean(rel.string()) {
				rel = internStr(cleanRel(rel.string()))
			}

			if e.codegen.lookupSplit(instance.Path, rel) != nil {
				path = build(module, "/", rel.string())
			} else if root, ok := buildRootCandidate(rel.string()); ok && e.codegen.lookup(root) != nil {
				path = root
			}
		}

		e.emitOneSource(SrcMeta{
			Source: path.any(), Resolved: ResolvedSource{Path: path, Existing: resolved.Existing, Fixed: true}, Prio: stmtPrioDefault,
			PyMeta: e.addPyMeta(PySourceMeta{
				Module: e.pyModuleKey(keyPrefix, scope, token.string()),
				Scope:  scope,
				Token:  token,
				Arg:    arg,
				Group:  gi,
				Kind:   kind,
			}),
		})
	}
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
	e.pySrcsReg = append(e.pySrcsReg, PySrc{Path: ps.Path, PySourceMeta: ps.PySourceMeta})
}

func (e *EmitContext) pyYapycOutFor(ps PySrc) VFS {
	return e.pyCompiledOut(ps, e.pyYapycExt())
}

func (e *EmitContext) pyCompiledOut(ps PySrc, ext string) VFS {
	if ps.Kind == pySourceProto {
		rel := ps.Path.relString()
		token := strings.TrimPrefix(ps.Token.string(), "${ARCADIA_BUILD_ROOT}/")

		if strings.Contains(token, "/") {
			if e.d.pyYapycSuffix == "" {
				e.d.pyYapycSuffix = pySrcYapycSuffix(e.instance.Path.relString())
			}

			return build(rel, ".", e.d.pyYapycSuffix, ext)
		}

		return build(rel, ext)
	}

	module := e.instance.Path.relString()
	srcRel := ps.Token.string()

	if rooted, ok := moduleRootedVFS(module, srcRel); ok {
		suffix := ext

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
		return pyYapycPath(module, srcRel, clean, ".", e.d.pyYapycSuffix, ext)
	}

	return pyYapycPath(module, srcRel, clean, ext)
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

	switch ps.Kind {
	case pySourceProto:
		rel := ps.Path.relString()

		if e.codegen.use(ps.Path) == nil {
			throwFmt("appendPyResEntries: unregistered proto producer for %q", ps.Path.string())
		}

		token := ps.Token.string()
		yapycOut := e.pyYapycOf(ps)

		if !strings.HasPrefix(token, "${ARCADIA_BUILD_ROOT}/") {
			return append(out,
				PyGenResEntry{token: token, key: ps.Module, path: ps.Path},
				PyGenResEntry{token: e.resStr2(token, strings.TrimPrefix(yapycOut.relString(), rel)), key: ps.Module, yapyc: true, path: yapycOut})
		}

		return append(out,
			PyGenResEntry{token: token, key: ps.Module, path: ps.Path},
			PyGenResEntry{token: e.resStr2("${ARCADIA_BUILD_ROOT}/", yapycOut.relString()), key: ps.Module, yapyc: true, path: yapycOut})
	case pySourceGenerated:
		info := e.codegen.use(ps.Path)

		if info == nil {
			throwFmt("appendPyResEntries: unregistered producer for %q", ps.Path.string())
		}

		out = append(out, PyGenResEntry{token: ps.Token.string(), key: ps.Module, path: ps.Path})

		if !d.pyBuildNoPYC {
			yapycOut := e.pyYapycOf(ps)

			out = append(out, PyGenResEntry{token: e.resStr2("${ARCADIA_BUILD_ROOT}/", yapycOut.relString()), key: ps.Module, yapyc: true, path: yapycOut})
		}

		return out
	}

	srcRel := ps.Token.string()
	suffix := e.pyYapycExt()

	if d.usePython2 && ps.Path.isBuild() && (!d.pyBuildNoPY || !d.pyBuildNoPYC) {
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
		dst := srcRel

		// onpy_srcs (build/plugins/pybuild.py) moves the bytecode of a ${ARCADIA_ROOT}/ source
		// to the build root (to_build_root): the resource reads the generated file from there.
		// ay keeps the root of such a source written as $(S)/.
		if rest, ok := strings.CutPrefix(srcRel, "${ARCADIA_ROOT}/"); ok {
			dst = "${ARCADIA_BUILD_ROOT}/" + rest
		} else if rest, ok := strings.CutPrefix(srcRel, "$(S)/"); ok {
			dst = "$(B)/" + rest
		}

		entry := PyGenResEntry{token: e.resStr2(dst, suffix), key: ps.Module, yapyc: true, path: e.pyYapycOf(ps)}

		if rooted, ok := moduleRootedVFS(e.instance.Path.relString(), entry.token); ok {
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
		var moduleName string

		if ps.Kind == pySourceGenerated {
			genInfo = e.codegen.use(ps.Path)

			if genInfo == nil {
				throwFmt("emitPyYapyc: unregistered generated producer for %q", ps.Path.string())
			}

			moduleName = e.resStr2(e.pyBytecodeSourceName(ps), "-")
		} else {
			genInfo = e.pySourceProducer(ps)

			if e.d.usePython2 {
				moduleName = e.resStr2(e.py2BytecodeSourceName(ps), "-")
			} else {
				moduleName = e.resStr2(e.pyBytecodeSourceName(ps), "-")
			}
		}

		cmdArgs = na.chunkList(tool.head,
			na.anyList(internStr(moduleName).any(), srcAbs.any(), outputPath.any()))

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

	var existingSource VFS

	if ps.Existing {
		existingSource = ps.Path
	}

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: cmdArgs, Env: env}),
		Env:  env, Inputs: nodeInputs, Outputs: na.vfsList(outputPath),
		KV:             &pyCodegenKV,
		ForeignDepRefs: toolRefs,
		Resources:      tool.resources}, input: InputSpec{roots: nodeInputs[1:], root: closure.self, existingSource: existingSource},
	}

	if ps.Kind != pySourceProto && ps.Group < len(e.d.pySrcGroups) && e.d.pySrcGroups[ps.Group].Selective {
		node.Extra = nodeExtraKVExts([]KVExt{{Key: "selective_inputs", Val: "yes"}})
	}

	pyRef := e.emitNode(node)

	e.register(GeneratedFileSpec{
		OutputPath:    outputPath,
		ProducerRef:   pyRef,
		GeneratorRefs: generatorRefs,
	})
}

func (e *EmitContext) emitPySrcGroupObjcopy(gi int, group PySrcGroup) {
	_, instance, d := e.ctx, e.instance, e.d

	if len(d.pySrcs) == 0 {
		return
	}

	namespaceEnabled := !d.pyNamespacePython2 && !d.noExtendedPySearch &&
		!strings.HasPrefix(instance.Path.relString(), "contrib/python") &&
		!strings.HasPrefix(instance.Path.relString(), "contrib/tools/python3")

	e.emitPyResfsMocks(gi)
	e.emitPyAssertRewrite(gi)

	if e.pyStaticPacks() {
		var records []string

		if namespaceEnabled {
			records = e.pyNamespaceRecords(e.pyGroupNamespaces(gi))
		}

		if !e.emitPyPacks(gi, records) && namespaceEnabled {
			e.emitPyNamespaceForGroup(gi, group)
		}

		return
	}

	if namespaceEnabled {
		e.emitPyNamespaceForGroup(gi, group)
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

	for _, ps := range e.pySrcsReg {
		if ps.Kind != pySourcePlain || ps.Group != gi || ps.Mock {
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

func (e *EmitContext) emitPyProtoGroupResources(group int) ([]NodeRef, []VFS) {
	var refs []NodeRef
	var outputs []VFS

	if e.pyStaticPacks() {
		e.emitPyProtoPacks(group, false)
		e.emitPyProtoPacks(group, true)

		return nil, nil
	}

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

func (e *EmitContext) emitPyNamespaceForGroup(groupIndex int, group PySrcGroup) ([]NodeRef, []VFS) {
	instance := e.instance
	h := md5.New()
	hasPy := false

	for si, decl := range group.Srcs {
		src := decl.Token
		srcRel := src.string()

		if !extIsPy(srcRel) {
			continue
		}

		hasPy = true

		h.Write([]byte(group.Scopes[si].moduleName(instance.Path.relString(), srcRel)))
	}

	namespaces := e.pyGroupNamespaces(groupIndex)

	if !hasPy || len(namespaces) == 0 {
		return nil, nil
	}

	var digest [md5.Size]byte
	var hexDigest [2 * md5.Size]byte
	enchex.Encode(hexDigest[:], h.Sum(digest[:0]))

	modListMD5 := bytesString(hexDigest[:])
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

func (e *EmitContext) pyGroupNamespaces(groupIndex int) []pyNamespaceEntry {
	instance := e.instance
	namespaces := e.pyNamespaces[:0]

	var nsValue STR
	var nsScope *ANY

	nsKnown, nsTop := false, false

	for _, ps := range e.pySrcsReg {
		if ps.Group != groupIndex || ps.Kind != pySourcePlain || srcExtClassOf(ps.Token) != srcExtPy || ps.Scope.ModuleName != nil {
			continue
		}

		// onpy_srcs (build/plugins/pybuild.py) records the namespace of a file that its own
		// resolution finds in the source tree (is_extended_source_search_enabled), under the
		// root of that path (rootrel_arc_src): the plugin runs with the makefile, when only the
		// outputs of the modules processed before are known, not those of the peers.
		srcRel := e.pyPluginArg(ps)

		if !e.pyExtendedSourceSearch(srcRel) {
			continue
		}

		if !nsKnown || ps.Scope.TopLevel != nsTop || ps.Scope.Namespace != nsScope {
			nsKnown, nsTop, nsScope = true, ps.Scope.TopLevel, ps.Scope.Namespace
			nsValue = pythonModuleNameSTR(instance.Path.relString(), "", nsTop, nsScope)

			if nsValue.isEmpty() {
				nsValue = str4
			}
		}

		resolvedRel := e.pyRootrelArcSrc(srcRel)
		root := resolvedRel[:max(len(resolvedRel)-len(srcRel)-1, 0)]
		entry := pyNamespaceEntry{internDirText(root), nsValue}

		if !slices.Contains(namespaces, entry) {
			namespaces = append(namespaces, entry)
		}
	}

	slices.SortFunc(namespaces, func(a, b pyNamespaceEntry) int {
		if c := strings.Compare(a.root.string(), b.root.string()); c != 0 {
			return c
		}

		return cmp.Compare(a.namespace.string(), b.namespace.string())
	})

	e.pyNamespaces = namespaces

	return namespaces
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
	_, _, d := e.ctx, e.instance, e.d
	item := *d.importMask.resource
	env := Environment{s: &e.frame.ifEnv}
	raw := env.string(envImportMaskVariable)

	item.ExpandedCmd = legacyConfigurationCommand(item.Key, env, e.instance.Platform.ifEnv, importMaskVariable, raw, d.importMask.base.string())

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
	produced := e.codegen.lookup(regCppVFS) != nil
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
	end := registration.CFlagsStart
	spec := CompileSpec{ObjSuf: d.unit.ObjSuf, EnvCFlags: d.cc.CFlags[:end:end]}

	e.register(GeneratedFileSpec{
		OutputPath:  regCppVFS,
		ProducerRef: pyRef,
	})

	e.enqueueBodySrc(SrcMeta{
		Source: regCppVFS.any(), Prio: stmtPrioDefault, Global: true,
		Compile: spec,
	}, produced)
}

type PyGenResEntry struct {
	token   string
	key     STR
	yapyc   bool
	rewrite bool
	path    VFS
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

	// RESOURCE_FILES (build/plugins/res.py) skips a file whose resfs/file/ key the call
	// already has, with a warning.
	var seen *DeDuper

	if len(entries) > 1 {
		seen = dedupers.get()

		defer dedupers.put(seen)
	}

	for _, en := range entries {
		keyStart := len(buf)

		buf = append(buf, "resfs/file/py/"...)
		buf = append(buf, strings.ReplaceAll(strings.TrimSuffix(en.key.sharedString(), ".py"), ".", "/")...)
		buf = append(buf, ".py"...)

		if en.yapyc {
			buf = append(buf, ".yapyc3"...)
		}

		if en.rewrite {
			buf = append(buf, ".yapyc3ar"...)
		}

		if seen != nil && !seen.add(internBytes(buf[keyStart:]).strID()) {
			e.ctx.onWarn(Warn{Kind: WarnPlugin, Message: "Duplicated resource file " + en.token + " in RESOURCE_FILES() macro. Skipped it."})
			buf = buf[:keyStart]

			continue
		}

		key := bytesString(buf[keyStart:])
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

		cmd := internBytes(buf[cmdStart:])

		buf = buf[:cmdStart]

		kvItem := ResourceItem{Path: "-", Key: kvHash, Cmd: cmd, DontParse: true}
		fileItem := ResourceItem{Path: en.token, Key: key, DontParse: true}

		kvItem.setInput(en.path)
		fileItem.setInput(en.path)

		if info := e.codegen.lookup(en.path); info != nil && info.ProducerMainOut != 0 {
			fileItem.AuxBuilds = e.ctx.na.vfsList(info.ProducerMainOut)
		}

		items = append(items, kvItem, fileItem)
	}

	e.resStrBuf = buf
	e.resItems = retainMaxLen(e.resItems, items)

	return items
}

func (e *EmitContext) resolvePythonDeclaration(src ANY, sourceRoot bool) ResolvedSource {
	if sourceRoot && srcExtClassOf(src) != srcExtProto && srcExtClassOf(src) != srcExtEv {
		return e.resolveDeclaredSource(source(e.instance.Path.relString(), "/", src.string()).any())
	}

	if src.vfs() != 0 || srcExtClassOf(src) == srcExtProto || srcExtClassOf(src) == srcExtEv {
		return e.resolveDeclaredSource(src)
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

func (e *EmitContext) duplicatePySource(ps PySrc) bool {
	registered := e.pySrcsReg

	if len(registered) > 0 {
		registered = registered[:len(registered)-1]
	}

	return slices.ContainsFunc(registered, func(prev PySrc) bool { return prev.Path == ps.Path && prev.Kind == ps.Kind })
}
