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

func pyPackName(flags []string, group []PyPackItem, records []string) string {
	b := appendPyJSONList([]byte{'['}, flags...)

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

	return enchex.EncodeToString(sum[:])[:16]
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

		args = append(args, internV("pyres_", pyPackName(flags, items, records), ".pyres").any())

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

	for len(entries) > 0 {
		n := min(len(entries), 1024)

		e.packResources(ResourcePack{DontCompress: true, Tag: e.d.unit.HashTag, Items: e.pyGenResourceItems(entries[:n])})
		entries = entries[n:]
	}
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
