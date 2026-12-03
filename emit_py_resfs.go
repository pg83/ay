package main

import (
	"crypto/md5"
	"encoding/binary"
	enchex "encoding/hex"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	pyResfsPackKV        = KV{P: pkPR, PC: pcYellow}
	pyResfsItemScratches = newSliceScratchPool[PyResfsItem](8)
)

const pyResfsPackMacro = "_PY3_RESFS_PACK"

type PyResfsConfig struct {
	groupSize         STR
	available         bool
	static            bool
	external          bool
	selectiveBytecode bool
	selectivePack     bool
}

func (d *ModuleData) bindPyResfs(env Environment, conf *Conf) {
	commands := conf.program.commands

	d.pyResfs.selectiveBytecode = commands["_PY3_COMPILE_SELECTIVE_BYTECODE"] != nil

	if commands[pyResfsPackMacro] == nil {
		return
	}

	d.pyResfs.available = true
	d.pyResfs.static = env.is(envPy3ResfsStatic, strYes)
	d.pyResfs.selectivePack = commands["_PY3_RESFS_PACK_SELECTIVE"] != nil
	d.pyResfs.groupSize = env.str(envPy3ResfsPackGroup)
	d.pyResfs.external = env.stringLen(envExternalPyFiles) > 0 || env.stringLen(envYaIdeVenv) > 0
	d.pyBuildNoPY = env.stringLen(envPybuildNoPy) > 0
	d.pyBuildNoPYC = env.stringLen(envPybuildNoPyc) > 0
}

func (na *NodeArenas) selectivePyExtra(enabled bool) *NodeExtra {
	if !enabled {
		return nil
	}

	extra := na.extras.one()

	*extra = NodeExtra{KVExts: na.exts.list(KVExt{Key: "selective_inputs", Val: "yes"}), UIDSalt: strSelectiveInputs}

	return extra
}

type PyResfsItem struct {
	srcx STR
	dest STR
	arg  STR
	path VFS
}

func (ps PySrc) pythonArgument() string {
	if ps.Argument != 0 {
		return ps.Argument.string()
	}

	return pluginArgLiteral(ps.Token)
}

func pyRootRelativeSourceName(module, arg string, path VFS) string {
	for _, prefix := range [...]string{"${ARCADIA_ROOT}/", "${ARCADIA_BUILD_ROOT}/"} {
		if rel, ok := strings.CutPrefix(arg, prefix); ok {
			return rel
		}
	}

	if rel, ok := strings.CutPrefix(arg, "${CURDIR}/"); ok {
		return module + "/" + rel
	}

	if path.isSource() {
		return path.relString()
	}

	return arg
}

func newPyResfsItem(module, dest, arg string, path VFS) PyResfsItem {
	name := pyRootRelativeSourceName(module, arg, path)

	if rel, ok := strings.CutPrefix(name, "${BINDIR}/"); ok {
		name = module + "/" + rel
	} else if path.isSource() {
		name = path.relString()
	}

	return PyResfsItem{
		srcx: internV(name, "-"),
		dest: internStr(dest),
		arg:  internStr(arg),
		path: path,
	}
}

func pyResfsNamespace(module string, scope PyScope) string {
	if scope.TopLevel {
		return ""
	}

	if scope.Namespace != nil {
		return scope.Namespace.string() + "."
	}

	return strings.ReplaceAll(module, "/", ".") + "."
}

func pyResfsDestination(arg, namespace string, scope PyScope) string {
	var name string

	if scope.ModuleName == nil {
		name = namespace + strings.TrimSuffix(arg, ".py")
	} else {
		name = scope.ModuleName.string()
	}

	return "py/" + strings.ReplaceAll(name, ".", "/") + ".py"
}

func (e *EmitContext) pyExtendedSourceSearch(ps PySrc) bool {
	path := ps.Path.relString()

	if !ps.Path.isSource() || e.d.noExtendedPySearch || strings.HasPrefix(path, "contrib/python") || strings.HasPrefix(path, "contrib/tools/python3") {
		return false
	}

	if ps.Existing {
		return true
	}

	arg := ps.pythonArgument()

	return strings.HasPrefix(arg, "${ARCADIA_ROOT}/") || strings.HasPrefix(arg, "${CURDIR}/")
}

func (e *EmitContext) pyExternalSource(ps PySrc) bool {
	return e.d.pyResfs.external && e.pyExtendedSourceSearch(ps)
}

func pyResfsNamespaceRoot(rel, arg string) STR {
	if strings.HasSuffix(rel, arg) {
		return internDirText(rel[:max(0, len(rel)-len(arg)-1)])
	}

	for i := utf8.RuneCountInString(arg) + 1; i > 0 && rel != ""; i-- {
		_, width := utf8.DecodeLastRuneInString(rel)

		rel = rel[:len(rel)-width]
	}

	return internDirText(rel)
}

func (e *EmitContext) emitPyResfsSources(sources []PySrc, selective bool) bool {
	d := e.d
	pack := d.pyResfs.static && (!d.pyBuildNoPY || !d.pyBuildNoPYC)

	if !pack && !d.pyResfs.external {
		return false
	}

	module := e.instance.Path.relString()
	items := pyResfsItemScratches.get()
	namespaces := e.pyNamespaces[:0]

	var mocks []ResourceItem
	var namespace string
	var scope PyScope
	var scopeKnown bool

	for _, ps := range sources {
		if ps.Kind == pySourceProto {
			continue
		}

		extended := e.pyExtendedSourceSearch(ps)
		external := d.pyResfs.external && extended

		if !pack && !external {
			continue
		}

		if !scopeKnown || scope != ps.Scope {
			scopeKnown, scope = true, ps.Scope

			if scope.ModuleName == nil {
				namespace = pyResfsNamespace(module, scope)
			}
		}

		arg := ps.pythonArgument()
		dest := pyResfsDestination(arg, namespace, scope)

		if pack && extended && scope.ModuleName == nil {
			value := namespace

			if value == "" {
				value = "."
			}

			root := pyResfsNamespaceRoot(pyRootRelativeSourceName(module, arg, ps.Path), arg)

			namespaces = append(namespaces, pyNamespaceEntry{root, internStr(value)})
		}

		if external {
			kv := "resfs/src/resfs/file/" + dest + "=" + pyRootRelativeSourceName(module, arg, ps.Path)

			mocks = append(mocks, ResourceItem{Path: "-", Key: kv, Cmd: internStr(kv)})
		} else {
			if !ps.Existing && ps.Path.isSource() && !slices.Contains(e.unknownSources, ps.Path) {
				e.ctx.onWarn(Warn{
					Kind: WarnMissingSource, Message: "source file not found: " + ps.Path.string(),
					Where: makeFileWhere(module), Error: "cannot find source file: " + e.unresolvedSourceName(ps.Path),
				})
			}

			items = append(items, newPyResfsItem(module, dest, arg, ps.Path))
		}
	}

	e.pyNamespaces = namespaces

	if len(mocks) > 0 {
		e.packResources(ResourcePack{Tag: d.unit.HashTag, DontCompress: true, Items: mocks})
	}

	if len(items) > 0 {
		e.emitPyResfsPacks(items, pyResfsNamespaceRecords(namespaces), selective)
	}

	pyResfsItemScratches.put(items)

	return len(items) > 0
}

func pyResfsNamespaceRecords(entries []pyNamespaceEntry) []string {
	sortPyNamespaces(entries)
	entries = slices.Compact(entries)
	var records []string

	for i := 0; i < len(entries); {
		root := entries[i].root

		var record strings.Builder

		record.WriteString(root.string())
		record.WriteByte('=')
		record.WriteString(entries[i].namespace.string())
		i++

		for i < len(entries) && entries[i].root == root {
			record.WriteByte(':')
			record.WriteString(entries[i].namespace.string())
			i++
		}

		value := record.String()
		digest := md5.Sum(strBytes(value))

		records = append(records, "py/namespace/"+enchex.EncodeToString(digest[:])+"/"+value)
	}

	return records
}

func (e *EmitContext) emitPyResfsProtos(sources []PySrc) {
	module := e.instance.Path.relString()
	items := pyResfsItemScratches.get()

	for _, event := range []bool{false, true} {
		items = items[:0]

		for _, ps := range sources {
			if ps.Kind == pySourceProto && ps.Event == event {
				name := strings.TrimSuffix(ps.Module.string(), ".py")
				dest := "py/" + strings.ReplaceAll(name, ".", "/") + ".py"

				items = append(items, newPyResfsItem(module, dest, ps.pythonArgument(), ps.Path))
			}
		}

		e.emitPyResfsPacks(items, nil, false)
	}

	pyResfsItemScratches.put(items)
}

func pyResfsGroupSize(value STR) uint64 {
	if value.isEmpty() {
		return 32
	}

	size, err := strconv.ParseInt(strings.TrimSpace(value.string()), 10, 64)

	if parse, ok := err.(*strconv.NumError); ok && parse.Err != strconv.ErrRange {
		throwFmt("invalid PY3_RESFS_PACK_GROUP: %q", value.string())
	}

	return uint64(min(max(1, size), math.MaxUint32+1))
}

func (e *EmitContext) emitPyResfsPacks(items []PyResfsItem, records []string, selective bool) {
	d := e.d

	if len(items) == 0 || d.pyBuildNoPY && d.pyBuildNoPYC {
		return
	}

	size := pyResfsGroupSize(d.pyResfs.groupSize)
	flags := ""

	if d.pyBuildNoPY {
		flags = "--no-py"
	} else if d.pyBuildNoPYC {
		flags = "--no-pyc"
	}

	slices.SortStableFunc(items, func(a, b PyResfsItem) int { return strings.Compare(a.dest.string(), b.dest.string()) })

	ref, tool := e.tool(argToolsPyresPack)
	toolRefs := e.ctx.na.refList(ref)

	var jsonBuf []byte

	start := 0

	for i, item := range items {
		digest := md5.Sum(strBytes(item.dest.string()))
		end := i + 1
		boundary := uint64(binary.BigEndian.Uint32(digest[:4]))%size == 0

		if boundary || uint64(end-start) >= 4*size || end == len(items) {
			jsonBuf = appendPyResfsJSON(jsonBuf[:0], flags, items[start:end], records)

			sum := md5.Sum(jsonBuf)

			var name [16]byte

			enchex.Encode(name[:], sum[:8])
			e.emitPyResfsPack(bytesString(name[:]), flags, items[start:end], records, tool, toolRefs, selective)
			start, records = end, nil
		}
	}
}

func appendPyResfsJSON(buf []byte, flag string, items []PyResfsItem, records []string) []byte {
	buf = append(buf, "[["...)

	if flag != "" {
		buf = appendString(buf, flag)
	}

	buf = append(buf, "], ["...)

	for i, item := range items {
		if i > 0 {
			buf = append(buf, ", "...)
		}

		buf = append(buf, '[')
		buf = appendPyResfsJSONText(buf, item.srcx.string())
		buf = append(buf, ", "...)
		buf = appendPyResfsJSONText(buf, item.dest.string())
		buf = append(buf, ", "...)
		buf = appendPyResfsJSONText(buf, item.arg.string())
		buf = append(buf, ']')
	}

	buf = append(buf, "], ["...)

	for i, record := range records {
		if i > 0 {
			buf = append(buf, ", "...)
		}

		buf = appendPyResfsJSONText(buf, record)
	}

	return append(buf, "]]"...)
}

func appendPyResfsJSONText(buf []byte, value string) []byte {
	buf = append(buf, '"')

	start := 0

	for i := 0; i < len(value); {
		if value[i] < 0x7f {
			i++

			continue
		}

		buf = appendStringEscapedBody(buf, value[start:i])

		r, width := utf8.DecodeRuneInString(value[i:])

		if r > 0xffff {
			high, low := utf16.EncodeRune(r)

			buf = appendPyJSONUnicode(buf, high)
			r = low
		}

		buf = appendPyJSONUnicode(buf, r)
		i += width
		start = i
	}

	return append(appendStringEscapedBody(buf, value[start:]), '"')
}

func appendPyJSONUnicode(buf []byte, r rune) []byte {
	return append(buf, '\\', 'u', hex[r>>12], hex[(r>>8)&15], hex[(r>>4)&15], hex[r&15])
}

func (e *EmitContext) emitPyResfsPack(name, flag string, items []PyResfsItem, records []string, tool VFS, toolRefs []NodeRef, selective bool) {
	na := e.ctx.na
	out := buildJoined(e.instance.Path.relString(), "pyres_"+name+".pyres")

	if info := e.codegen.lookup(out); info != nil {
		if info.OwnerModule == e.instance.Path && info.OwnerSerial == e.frame.serial {
			e.ctx.onWarn(Warn{Kind: WarnDupSrc, Where: makeFileWhere(e.instance.Path.relString()), Error: ymakeVFS(out) + " was already added in this project. Skip command: 0"})
		}

		return
	}

	args := na.anys.alloc(10 + 4*len(items) + len(records))[:0]

	args = append(args, tool.any(), argOutput.any(), out.any(), argYaStartCommandFile.any())

	if flag != "" {
		args = append(args, internStr(flag).any())
	}

	args = append(args, strSrcx.any())

	for _, item := range items {
		args = append(args, item.srcx.any())
	}

	args = append(args, strDest.any())

	for _, item := range items {
		args = append(args, item.dest.any())
	}

	inputs := na.vfs.alloc(1 + len(items))[:0]

	inputs = append(inputs, tool)
	args = append(args, argSrc.any())

	dedupers.with(func(seen *DeDuper) {
		seen.addStable(tool.strID())

		for _, item := range items {
			args = append(args, item.path.any())

			if seen.addStable(item.path.strID()) {
				inputs = append(inputs, item.path)
			}
		}
	})

	na.vfs.commit(len(inputs))
	args = append(args, strSrcpath.any())

	for _, item := range items {
		args = append(args, item.path.rel().any())
	}

	for _, record := range records {
		args = append(args, internV("--kv=", record).any())
	}

	args = append(args, argYaEndCommandFile.any())
	na.anys.commit(len(args))

	env := envVarsVCSPyHash

	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(args[:len(args):len(args)]), Env: env}), Env: env,
		Inputs: na.rootInputList(inputs[:len(inputs):len(inputs)]), Outputs: na.vfsList(out), ForeignDepRefs: toolRefs,
		KV: &pyResfsPackKV, Extra: na.selectivePyExtra(selective && e.d.pyResfs.selectivePack),
	}}

	e.resolveNodeCodegenRefs(&node)

	ref := e.ctx.emit.emitNodePtr(&node.Node)

	e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, GeneratorRefs: toolRefs})
	e.moduleGlobals = append(e.moduleGlobals, out)
	e.moduleGlobalInputs = append(e.moduleGlobalInputs, out)
}
