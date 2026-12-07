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

var pyPackKV = KV{P: pkPR, PC: pcYellow}

const pyPackGroupSize = 32

type PyPackItem struct {
	srcx string
	dest string
	arg  string
	path VFS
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
		if ps.Group != group || !wanted(ps) {
			continue
		}

		module := strings.TrimSuffix(ps.Module.sharedString(), ".py")
		arg := ps.Arg.string()

		if ps.Kind == pySourceProto {
			arg = ps.Token.string()
		}

		if rest, ok := strings.CutPrefix(arg, "$(S)/"); ok {
			arg = "${ARCADIA_ROOT}/" + rest
		} else if rest, ok := strings.CutPrefix(arg, "$(B)/"); ok {
			arg = "${ARCADIA_BUILD_ROOT}/" + rest
		}

		items = append(items, PyPackItem{
			srcx: ps.Path.relString() + "-",
			dest: "py/" + strings.ReplaceAll(module, ".", "/") + ".py",
			arg:  arg,
			path: ps.Path,
		})
	}

	slices.SortStableFunc(items, func(a, b PyPackItem) int { return strings.Compare(a.dest, b.dest) })

	return items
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
	}), records)
}

func (e *EmitContext) emitPyProtoPacks(group int, event bool) {
	e.emitPyPackItems(e.pyPackItems(group, func(ps PySrc) bool {
		return ps.Kind == pySourceProto && ps.Event == event
	}), nil)
}

func (e *EmitContext) emitPyPackItems(items []PyPackItem, records []string) bool {
	d := e.d

	if d.pyBuildNoPY && d.pyBuildNoPYC {
		return false
	}

	if len(items) == 0 {
		return false
	}

	for _, item := range items {
		if item.path.isBuild() && e.codegen.use(item.path) == nil {
			throwFmt("emitPyPacks: unregistered producer for %q", item.path.string())
		}
	}

	var flags []string

	if d.pyBuildNoPY {
		flags = append(flags, "--no-py")
	}

	if d.pyBuildNoPYC {
		flags = append(flags, "--no-pyc")
	}

	na := e.ctx.na
	toolRef, toolBinary := e.tool(argToolsPyresPack)
	toolRefs := na.refList(toolRef)
	module := e.instance.Path.relString()

	for i, items := range pyPackGroups(items, e.pyPackGroupSize()) {
		if i > 0 {
			records = nil
		}

		output := build(module, "/pyres_", pyPackName(flags, items, records), ".pyres")
		args := na.anys.alloc(8 + len(flags) + 4*len(items) + len(records))[:0]

		args = append(args, toolBinary.any(), argOutput.any(), output.any(), argYaStartCommandFile.any())

		for _, flag := range flags {
			args = append(args, internAny(flag))
		}

		args = append(args, argSrcx.any())

		for _, item := range items {
			args = append(args, internAny(item.srcx))
		}

		args = append(args, argDest.any())

		for _, item := range items {
			args = append(args, internAny(item.dest))
		}

		args = append(args, argSrc.any())

		for _, item := range items {
			args = append(args, item.path.any())
		}

		args = append(args, argSrcpath.any())

		for _, item := range items {
			args = append(args, item.path.rel().any())
		}

		for _, record := range records {
			args = append(args, internAny("--kv="+record))
		}

		args = append(args, argYaEndCommandFile.any())
		na.anys.commit(len(args))

		args = args[:len(args):len(args)]

		sources := na.vfs.alloc(len(items))[:0]

		for _, item := range items {
			sources = append(sources, item.path)
		}

		na.vfs.commit(len(sources))

		sources = sources[:len(sources):len(sources)]

		inputs := na.rootInputList(na.vfsList(toolBinary), appendRootInputRuns(nil, sources)...)
		env := envVarsVCSPyHash

		ref := e.emitNode(NodeSpec{Node: Node{Platform: e.instance.Platform,
			Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(args), Env: env}),
			Env:  env, Inputs: inputs, Outputs: na.vfsList(output),
			KV:             &pyPackKV,
			ForeignDepRefs: toolRefs}, input: InputSpec{text: sources},
		})

		e.register(GeneratedFileSpec{OutputPath: output, ProducerRef: ref, GeneratorRefs: toolRefs})
		e.moduleGlobals = append(e.moduleGlobals, output)
		e.moduleGlobalInputs = append(e.moduleGlobalInputs, output)
	}

	return true
}
