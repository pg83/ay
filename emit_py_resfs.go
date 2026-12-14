package main

import (
	"crypto/md5"
	"encoding/binary"
	enchex "encoding/hex"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

const pyPackGroupSize = 32

type PyPackItem struct {
	srcx string
	dest string
	arg  string
	path VFS
	src  PySrc
}

func (e *EmitContext) pyStaticPacks() bool {
	if e.d.usePython2 {
		return false
	}

	env := Environment{s: &e.frame.ifEnv}

	return env.is(envPy3ResfsStatic, strYes)
}

func (e *EmitContext) pyPackGroupSize() int {
	env := Environment{s: &e.frame.ifEnv}

	if value := env.string(envPy3ResfsPackGroup); value != "" {
		return max(1, throw2(strconv.Atoi(value)))
	}

	return pyPackGroupSize
}

func (e *EmitContext) pyPackItems(group int, wanted func(PySrc) bool) []PyPackItem {
	var items []PyPackItem

	for _, ps := range e.pySrcsReg {
		if ps.Group != group || !wanted(ps) || ps.Mock {
			continue
		}

		arg := e.pyPluginArg(ps)

		items = append(items, PyPackItem{
			srcx: e.pyRootRelative(arg) + "-",
			dest: pyResfsDest(ps),
			arg:  arg,
			path: ps.Path,
			src:  ps,
		})
	}

	slices.SortStableFunc(items, func(a, b PyPackItem) int { return strings.Compare(a.dest, b.dest) })

	return items
}

// The argument of PY_SRCS as onpy_srcs (build/plugins/pybuild.py) gets it.
func (e *EmitContext) pyPluginArg(ps PySrc) string {
	arg := ps.written().string()

	if ps.Kind == pySourceProto {
		arg = ps.Token.string()
	}

	// ymake substitutes the variables of the module (${MODDIR}, a SET of the makefile
	// ...) in the arguments it hands to onpy_srcs (build/plugins/pybuild.py), so
	// _root_relative resolves ${MODDIR}/../x.py to the path of x.py under its root; the
	// roots stay the references the plugin knows.
	arg = strings.ReplaceAll(arg, "${MODDIR}", e.instance.Path.relString())

	if strings.Contains(arg, "${") {
		arg = e.pyExpandVariables(arg)
	}

	if rest, ok := strings.CutPrefix(arg, "$(S)/"); ok {
		arg = "${ARCADIA_ROOT}/" + rest
	} else if rest, ok := strings.CutPrefix(arg, "$(B)/"); ok {
		arg = "${ARCADIA_BUILD_ROOT}/" + rest
	}

	return arg
}

func pyResfsDest(ps PySrc) string {
	return "py/" + strings.ReplaceAll(strings.TrimSuffix(ps.Module.sharedString(), ".py"), ".", "/") + ".py"
}

func (e *EmitContext) pyExternalMock(ps PySrc) bool {
	if e.d.usePython2 || ps.Kind != pySourcePlain || srcExtClassOf(ps.Token) != srcExtPy {
		return false
	}

	env := Environment{s: &e.frame.ifEnv}

	if env.string(envExternalPyFiles) == "" && env.string(envYaIdeVenv) == "" {
		return false
	}

	return e.pyExtendedSourceSearch(ps.written().string())
}

func (e *EmitContext) pyExtendedSourceSearch(path string) bool {
	resolved, root := e.pyArcPath(path)
	arc := strings.HasPrefix(path, "${ARCADIA_ROOT}/") || strings.HasPrefix(path, "${CURDIR}/") || root == 'S'

	if !arc || e.d.noExtendedPySearch {
		return false
	}

	return root != 'S' || !strings.HasPrefix(resolved, "contrib/python") && !strings.HasPrefix(resolved, "contrib/tools/python3")
}

func (e *EmitContext) emitPyResfsMocks(group int) {
	var kvs []string
	var cmds []STR

	for _, ps := range e.pySrcsReg {
		if ps.Group != group || !ps.Mock {
			continue
		}

		kv := "resfs/src/resfs/file/" + pyResfsDest(ps) + "=" + e.pyRootrelArcSrc(ps.written().string())

		kvs = append(kvs, kv)
		cmds = append(cmds, internStr(kv))
	}

	if len(kvs) > 0 {
		e.emitKvOnlyResource(e.d.unit.HashTag, kvs, cmds)
	}
}

func (ps PySrc) written() ANY {
	if ps.Arg == 0 {
		return ps.Token
	}

	return ps.Arg
}

func (e *EmitContext) pyBytecodeSourceName(ps PySrc) string {
	return renderResourceKvCmd(e.pyRootrelArcSrc(ps.written().string()), e.instance.Path.relString())
}

func (e *EmitContext) pyRootRelative(path string) string {
	rel := e.pyRootrelArcSrc(path)

	if rest, ok := strings.CutPrefix(rel, "${BINDIR}/"); ok {
		return e.instance.Path.relString() + "/" + rest
	}

	if resolved, root := e.pyArcPath(rel); root != 0 {
		return resolved
	}

	return rel
}

func (e *EmitContext) pyRootrelArcSrc(src string) string {
	if rest, ok := strings.CutPrefix(src, "${ARCADIA_ROOT}/"); ok {
		return rest
	}

	if rest, ok := strings.CutPrefix(src, "${ARCADIA_BUILD_ROOT}/"); ok {
		return rest
	}

	if rest, ok := strings.CutPrefix(src, "${CURDIR}/"); ok {
		return e.instance.Path.relString() + "/" + rest
	}

	if resolved, root := e.pyArcPath(src); root == 'S' {
		return resolved
	}

	return src
}

func (e *EmitContext) pyArcPath(name string) (string, byte) {
	if name == "" || name[0] == '/' {
		return "", 0
	}

	module := e.instance.Path.relString()

	if vfsHasPrefix(name) {
		v := internClean(name)

		if v.isBuild() {
			return v.relString(), 'B'
		}

		return v.relString(), 'S'
	}

	if v, known := moduleRootedVFS(module, name); known {
		if v.isSource() && e.pySourceExists(v) {
			return v.relString(), 'S'
		}

		if v.isBuild() && e.pyPluginSees(v) {
			return v.relString(), 'B'
		}

		return "", 0
	}

	dirs := e.d.srcDirs

	if len(dirs) > 0 {
		dirs = dirs[1:]
	}

	if e.pySourceExists(sourceJoinClean(module, name)) {
		return sourceJoinClean(module, name).relString(), 'S'
	}

	for _, dir := range dirs {
		if dir.isBuild() {
			if candidate := buildJoinClean(dir.relString(), name); e.pyPluginSees(candidate) {
				return candidate.relString(), 'B'
			}
		} else if candidate := sourceJoinClean(dir.relString(), name); e.pySourceExists(candidate) {
			return candidate.relString(), 'S'
		}
	}

	if candidate := sourceClean(name); e.pySourceExists(candidate) {
		return candidate.relString(), 'S'
	}

	for _, candidate := range []VFS{buildJoinClean(module, name), buildClean(name)} {
		if e.pyPluginSees(candidate) {
			return candidate.relString(), 'B'
		}
	}

	return "", 0
}

func (e *EmitContext) pySourceExists(path VFS) bool {
	rel := path.relString()

	return rel != "" && rel != ".." && !strings.HasPrefix(rel, "../") && e.ctx.fs.isFileVFS(path)
}

func (e *EmitContext) pyPluginSees(path VFS) bool {
	info := e.codegen.lookup(path)

	// TPathResolver::CheckBuilt (devtools/ymake/resolver/path_resolver.cpp) finds an output in
	// the build tree when the graph has its node: a module processed before this one added it.
	// ymake processes the makefile of a module, and runs its plugins, before the modules it
	// peers, so the output of a peer reached from here is not there yet.
	return info != nil && (info.OwnerModule == e.instance.Path && info.OwnerSerial != e.frame.serial || info.OwnerSerial < e.frame.serial)
}

func pyPackGroups(items []PyPackItem, size int) [][]PyPackItem {
	var groups [][]PyPackItem

	start := 0

	for i, item := range items {
		sum := md5.Sum([]byte(item.dest))

		if binary.BigEndian.Uint32(sum[:4])%uint32(size) == 0 || i-start+1 >= 4*size {
			groups = append(groups, items[start:i+1])
			start = i + 1
		}
	}

	if start < len(items) {
		groups = append(groups, items[start:])
	}

	return groups
}

func appendPyJSONString(b []byte, s string) []byte {
	b = append(b, '"')

	plain := true

	for i := 0; i < len(s) && plain; i++ {
		c := s[i]
		plain = c >= 0x20 && c < 0x80 && c != '"' && c != '\\'
	}

	if plain {
		return append(append(b, s...), '"')
	}

	for _, r := range s {
		switch {
		case r == '"':
			b = append(b, '\\', '"')
		case r == '\\':
			b = append(b, '\\', '\\')
		case r == '\n':
			b = append(b, '\\', 'n')
		case r == '\r':
			b = append(b, '\\', 'r')
		case r == '\t':
			b = append(b, '\\', 't')
		case r == '\b':
			b = append(b, '\\', 'b')
		case r == '\f':
			b = append(b, '\\', 'f')
		case r >= 0x20 && r < 0x80:
			b = append(b, byte(r))
		case r >= 0x10000:
			hi, lo := utf16.EncodeRune(r)

			b = appendPyJSONEscape(appendPyJSONEscape(b, hi), lo)
		default:
			b = appendPyJSONEscape(b, r)
		}
	}

	return append(b, '"')
}

func appendPyJSONEscape(b []byte, r rune) []byte {
	const digits = "0123456789abcdef"

	return append(b, '\\', 'u', digits[r>>12&15], digits[r>>8&15], digits[r>>4&15], digits[r&15])
}

func appendPyJSONList(b []byte, values ...string) []byte {
	b = append(b, '[')

	for i, value := range values {
		if i > 0 {
			b = append(b, ',', ' ')
		}

		b = appendPyJSONString(b, value)
	}

	return append(b, ']')
}

// The name of a pack: the hash of its JSON text, built in buf, which is given back.
func pyPackName(buf []byte, flags []string, group []PyPackItem, records []string) (string, []byte) {
	b := appendPyJSONList(append(buf[:0], '['), flags...)

	b = append(b, ',', ' ', '[')

	for i, item := range group {
		if i > 0 {
			b = append(b, ',', ' ')
		}

		b = appendPyJSONList(b, item.srcx, item.dest, item.arg)
	}

	b = append(b, ']', ',', ' ')
	b = append(appendPyJSONList(b, records...), ']')

	sum := md5.Sum(b)

	return enchex.EncodeToString(sum[:])[:16], b
}

func (e *EmitContext) pyNamespaceRecords(namespaces []pyNamespaceEntry) []string {
	var records []string

	for i := 0; i < len(namespaces); {
		root := namespaces[i].root
		record := root.string() + "=" + namespaces[i].namespace.string()

		for i++; i < len(namespaces) && namespaces[i].root == root; i++ {
			record += ":" + namespaces[i].namespace.string()
		}

		sum := md5.Sum([]byte(record))

		records = append(records, "py/namespace/"+enchex.EncodeToString(sum[:])+"/"+record)
	}

	return records
}

func (e *EmitContext) emitPyPacks(group int, records []string) bool {
	return e.emitPyPackItems(e.pyPackItems(group, func(ps PySrc) bool {
		return ps.Kind == pySourcePlain || ps.Kind == pySourceGenerated
	}), records, e.d.pySrcGroups[group].Selective)
}

func (e *EmitContext) emitPyProtoPacks(group int, event bool) {
	e.emitPyPackItems(e.pyPackItems(group, func(ps PySrc) bool {
		return ps.Kind == pySourceProto && ps.Event == event
	}), nil, false)
}

func (e *EmitContext) emitPyPackItems(items []PyPackItem, records []string, selective bool) bool {
	d := e.d

	if d.pyBuildNoPY && d.pyBuildNoPYC {
		return false
	}

	if len(items) == 0 {
		return false
	}

	var flags []string

	if d.pyBuildNoPY {
		flags = append(flags, "--no-py")
	}

	if d.pyBuildNoPYC {
		flags = append(flags, "--no-pyc")
	}

	for i, items := range pyPackGroups(items, e.pyPackGroupSize()) {
		if i > 0 {
			records = nil
		}

		args := make([]ANY, 0, 5+len(flags)+3*len(items)+len(records))

		name, buf := pyPackName(e.ctx.resHashBuf, flags, items, records)

		e.ctx.resHashBuf = buf
		args = append(args, internV("pyres_", name, ".pyres").any())

		if len(flags) > 0 {
			args = append(args, strFlags2.any())

			for _, flag := range flags {
				args = append(args, internAny(flag))
			}
		}

		args = append(args, strSrcx.any())

		for _, item := range items {
			args = append(args, internAny(item.srcx))
		}

		args = append(args, strDest.any())

		for _, item := range items {
			args = append(args, internAny(item.dest))
		}

		args = append(args, strSrc.any())

		for _, item := range items {
			args = append(args, item.path.any())
		}

		if len(records) > 0 {
			args = append(args, strKv.any())

			for _, record := range records {
				args = append(args, internAny(record))
			}
		}

		if selective {
			e.emitConfCommand(strPy3ResfsPackSelective, args)
		} else {
			e.emitConfCommand(strPy3ResfsPack, args)
		}
	}

	return true
}

func (e *EmitContext) emitPyAssertRewrite(group int) {
	if e.d.usePython2 {
		return
	}

	env := Environment{s: &e.frame.ifEnv}

	if env.string(internEnvSTR(strPybuildNoPyc)) != "" || env.string(envExternalPyFiles) != "" ||
		env.string(envYaIdeVenv) != "" || env.string(envPy3AssertRewrite) == "no" {
		return
	}

	items := e.pyPackItems(group, func(ps PySrc) bool {
		module := strings.ReplaceAll(strings.TrimSuffix(ps.Module.sharedString(), ".py"), ".", "/")

		return (ps.Kind == pySourcePlain || ps.Kind == pySourceGenerated) && strings.HasPrefix(module, "__tests__/")
	})

	if len(items) == 0 {
		return
	}

	if e.d.pyYapycSuffix == "" {
		e.d.pyYapycSuffix = pySrcYapycSuffix(e.instance.Path.relString())
	}

	var entries []PyGenResEntry

	for _, items := range pyPackGroups(items, e.pyPackGroupSize()) {
		args := make([]ANY, 0, 3+3*len(items))

		args = append(args, strSrcx.any())

		for _, item := range items {
			args = append(args, internAny(item.srcx))
		}

		args = append(args, strSrc.any())

		for _, item := range items {
			args = append(args, item.path.any())
		}

		args = append(args, kwOUT.any())

		for _, item := range items {
			out := e.pyCompiledOut(item.src, ".yapyc3ar")
			token := item.src.Token.string()

			if item.src.Kind == pySourceGenerated {
				token = "${BINDIR}/" + trimModulePrefix(item.src.Path.relString(), e.instance.Path.relString())
			}

			if strings.Contains(token, "/") {
				token += "." + e.d.pyYapycSuffix
			}

			args = append(args, out.any())
			entries = append(entries, PyGenResEntry{token: token + ".yapyc3ar", key: item.src.Module, rewrite: true, path: out})
		}

		e.emitConfCommand(strPy3AssertRewrite, args)
	}

	// _add_py3_assert_rewrite (build/plugins/pybuild.py) hands the outputs to RESOURCE_FILES
	// by the names it gave them, 1024 files a call.
	for len(entries) > 0 {
		n := min(len(entries), 1024)

		e.resourceFiles(entries[:n:n])
		entries = entries[n:]
	}
}

// A RESOURCE_FILES call of a plugin queues the command of the resource packer, whose
// inputs are the files of the call: RecursiveAddInputs (devtools/ymake/module_builder.cpp)
// moves a command with an input that is not there yet to the back of the queue, so the
// command waits for a later command of the module that produces it.
func (e *EmitContext) resourceFiles(entries []PyGenResEntry) {
	if e.commandQueueActive {
		var pending []VFS

		for _, en := range entries {
			if _, _, candidate := e.lookupResourceInput(en.token); candidate != 0 {
				if from, declared := e.producerOutputs[candidate]; declared && from >= 0 && !e.prodPos[from].done {
					pending = append(pending, candidate)
				}
			}
		}

		if len(pending) > 0 {
			e.resourceCalls = append(e.resourceCalls, entries)
			e.prodOrder = append(e.prodOrder, len(e.prodPos))
			e.prodPos = append(e.prodPos, ProducerPos{kind: prodResourceFiles, index: len(e.resourceCalls) - 1, ins: pending})

			return
		}
	}

	e.packResourceFiles(entries)
}

func (e *EmitContext) packResourceFiles(entries []PyGenResEntry) {
	for i := range entries {
		entries[i].path = e.resourceInputPath(entries[i].token)
	}

	e.packResources(ResourcePack{DontCompress: true, Tag: e.d.unit.HashTag, Items: e.pyGenResourceItems(entries)})
}

// The variables of the module in a source argument, the roots and the directories of the
// module left as the references _root_relative and rootrel_arc_src read.
func (e *EmitContext) pyExpandVariables(arg string) string {
	var b strings.Builder

	env := Environment{s: &e.frame.ifEnv}

	for {
		start := strings.Index(arg, "${")

		if start < 0 {
			b.WriteString(arg)

			return b.String()
		}

		end := strings.IndexByte(arg[start:], '}')

		if end < 0 {
			b.WriteString(arg)

			return b.String()
		}

		name := arg[start+2 : start+end]
		b.WriteString(arg[:start])

		switch name {
		case "ARCADIA_ROOT", "ARCADIA_BUILD_ROOT", "CURDIR", "BINDIR":
			b.WriteString(arg[start : start+end+1])
		default:
			if value, ok := env.lookupENV(internEnv(name)); ok && !strings.Contains(value, "${") {
				b.WriteString(value)
			} else {
				b.WriteString(arg[start : start+end+1])
			}
		}

		arg = arg[start+end+1:]
	}
}

// A file RESOURCE_FILES (build/plugins/res.py) passes on is an input of the command of the
// resource packer (${input:__PATHS} of TObjCopyResourcePacker::Finalize,
// devtools/ymake/plugins/resource_handler/objcopy.h). TModuleResolver::ResolvePath
// (devtools/ymake/module_resolver.cpp) looks a relative name up in the source directories
// of the module and the source root, then among the outputs of the build directories, and
// a rooted name under its root; a name it does not find is reported ("cannot find source
// file") and stays unset, which the graph puts under the source directory of the module
// (TRootsOptions::RealPathRoot, devtools/ymake/options/roots_options.cpp).
func (e *EmitContext) resourceInputPath(name string) VFS {
	path, unresolved, _ := e.lookupResourceInput(name)

	if path != 0 {
		return path
	}

	module := e.instance.Path.relString()

	e.ctx.onWarn(Warn{Kind: WarnMissingSource, Where: makeFileWhere(module), Error: "cannot find source file: " + unresolved})
	e.ctx.onWarn(Warn{Kind: WarnUnknownLocation, Message: "File location still unknown: $U/" + unresolved})

	path = source(module, "/", unresolved)
	e.unknownSources = append(e.unknownSources, path)

	return path
}

// The file a resource name resolves to now, or the name as the resolver reports it and the
// output of the build tree it would take once produced.
func (e *EmitContext) lookupResourceInput(name string) (path VFS, unresolved string, candidate VFS) {
	module := e.instance.Path.relString()
	unresolved = name

	for _, root := range [...]struct{ variable, typed string }{
		{"${CURDIR}/", "$S/" + module + "/"}, {"${BINDIR}/", "$B/" + module + "/"},
		{"${ARCADIA_ROOT}/", "$S/"}, {"${ARCADIA_BUILD_ROOT}/", "$B/"}, {"$(S)/", "$S/"}, {"$(B)/", "$B/"},
	} {
		if rest, ok := strings.CutPrefix(name, root.variable); ok {
			unresolved = root.typed + rest
		}
	}

	if rest, ok := strings.CutPrefix(unresolved, "$S/"); ok {
		if e.ctx.fs.isFile(srcRootRel, rest) {
			return source(rest), unresolved, 0
		}

		return 0, unresolved, 0
	}

	if rest, ok := strings.CutPrefix(unresolved, "$B/"); ok {
		candidate = build(rest)

		if e.codegen.lookup(candidate) != nil {
			return candidate, unresolved, 0
		}

		return 0, unresolved, candidate
	}

	resolved := resolveSource(e.ctx, e.instance, name, e.d.srcDirs)

	if resolved.Existing {
		return resolved.Path, unresolved, 0
	}

	if generated := resolved.withGenerated(e.codegen, name, e.d.srcDirs); generated.isBuild() {
		return generated, unresolved, 0
	}

	return 0, unresolved, build(module, "/", name)
}
