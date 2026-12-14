package main

import "strings"

var (
	extClassMatcher = buildExtClassMatcher()
	// The class of a path by its cell.
	srcExtCellClasses = buildSrcExtCellClasses()
	// For each extension of extClassMatcher, the cells of the paths that end with it.
	srcExtSuffixCells = buildSrcExtSuffixCells()
	// The cell of each path by the id of its text relative to its root: 1 + the place in
	// extClassMatcher of the longest extension the path ends with, or srcExtNoExt, with
	// srcExtTemplate for a template; srcExtUnseen before the path is classified.
	srcExtCells []uint8
)

const (
	srcExtTemplate = 0x80
	srcExtNoExt    = srcExtTemplate - 1
)

const (
	extCxxSource ExtFlags = 1 << iota
	extCCSource
	extAsmSource
	extHeader
	extCarriesIncl
	extCodegen
	extCopyAuto
	extFortranSource
)

const (
	srcExtUnseen SrcExtClass = iota
	srcExtRos
	srcExtRegular
	srcExtProto
	srcExtGztProto
	srcExtFbs
	srcExtFbs64
	srcExtEv
	srcExtRl6
	srcExtRl
	srcExtY
	srcExtCppIn
	srcExtCIn
	srcExtHIn
	srcExtSc
	srcExtCfgProto
	srcExtGperf
	srcExtFlex
	srcExtFml
	srcExtSfdl
	srcExtAsp
	srcExtHeader
	srcExtCSource
	srcExtAsm
	srcExtGo
	srcExtYasm
	srcExtCuda
	srcExtRodata
	srcExtSwg
	srcExtSsqls
	srcExtFortran
	srcExtGettext
	srcExtObject
	srcExtJar
	srcExtSo
	srcExtDll
	srcExtDylib
	srcExtJava
	srcExtPkgFake
	srcExtPy
	srcExtPyx
)

type ExtFlags uint8

type ExtClass struct {
	flags  ExtFlags
	flatc  *FlatcVariant
	srcExt SrcExtClass
}

func buildExtClassMatcher() *ExtMatcher[ExtClass] {
	m := map[string]*ExtClass{}

	get := func(ext string) *ExtClass {
		c := m[ext]

		if c == nil {
			c = &ExtClass{srcExt: srcExtRegular}
			m[ext] = c
		}

		return c
	}

	set := func(flag ExtFlags, exts ...string) {
		for _, e := range exts {
			get(e).flags |= flag
		}
	}

	set(extCxxSource, ".cpp", ".cc", ".cxx", ".C")
	set(extCCSource, ".cpp", ".cc", ".cxx", ".c")
	set(extFortranSource, ".f")
	set(extAsmSource, ".yasm", ".asm", ".s", ".S")
	set(extHeader, ".h", ".hh", ".hpp", ".cuh", ".H", ".hxx", ".xh", ".ipp", ".ixx", ".inl")
	set(extCopyAuto, ".po", ".f", ".c", ".cpp", ".cc", ".cxx", ".proto", ".ev", ".g4", ".y", ".ypp", ".rl", ".rl6", ".h.in", ".c.in", ".cpp.in")
	set(extCodegen, ".msg", ".proto", ".gztproto", ".fbs64", ".fbs", ".ev", ".cfgproto", ".rl6", ".rl", ".rl5", ".y", ".ypp", ".cpp.in", ".c.in", ".sc", ".gperf", ".lpp", ".lex", ".l", ".fml", ".sfdl", ".asp", ".swg")
	set(extCodegen, ".ssqls", ".po")

	for ext, cls := range map[string]SrcExtClass{
		".po":       srcExtGettext,
		".msg":      srcExtRos,
		".gztproto": srcExtGztProto,
		".proto":    srcExtProto,
		".fbs64":    srcExtFbs64,
		".fbs":      srcExtFbs,
		".ev":       srcExtEv,
		".rl6":      srcExtRl6,
		".rl":       srcExtRl,
		".rl5":      srcExtRl,
		".fml":      srcExtFml,
		".sfdl":     srcExtSfdl,
		".asp":      srcExtAsp,
		".y":        srcExtY,
		".ypp":      srcExtY,
		".cpp.in":   srcExtCppIn,
		".c.in":     srcExtCIn,
		".h.in":     srcExtHIn,
		".sc":       srcExtSc,
		".cfgproto": srcExtCfgProto,
		".gperf":    srcExtGperf,
		".lpp":      srcExtFlex,
		".lex":      srcExtFlex,
		".l":        srcExtFlex,
		".pxd":      srcExtHeader,
		".pxi":      srcExtHeader,
		".h":        srcExtHeader,
		".hh":       srcExtHeader,
		".hpp":      srcExtHeader,
		".cuh":      srcExtHeader,
		".H":        srcExtHeader,
		".hxx":      srcExtHeader,
		".xh":       srcExtHeader,
		".ipp":      srcExtHeader,
		".ixx":      srcExtHeader,
		".inl":      srcExtHeader,
		".c":        srcExtCSource,
		".cpp":      srcExtCSource,
		".cc":       srcExtCSource,
		".cxx":      srcExtCSource,
		".C":        srcExtCSource,
		".auxcpp":   srcExtCSource,
		".S":        srcExtAsm,
		".go":       srcExtGo,
		".s":        srcExtAsm,
		".asm":      srcExtYasm,
		".yasm":     srcExtYasm,
		".cu":       srcExtCuda,
		".rodata":   srcExtRodata,
		".swg":      srcExtSwg,
		".ssqls":    srcExtSsqls,
		".f":        srcExtFortran,
		".o":        srcExtObject,
		".obj":      srcExtObject,
		".jar":      srcExtJar,
		".so":       srcExtSo,
		".dll":      srcExtDll,
		".dylib":    srcExtDylib,
		".java":     srcExtJava,
		".pkg.fake": srcExtPkgFake,
		".py":       srcExtPy,
		".pyx":      srcExtPyx,
	} {
		get(ext).srcExt = cls
	}

	get(".fbs64").flatc = &flatcVariantFL64
	get(".fbs").flatc = &flatcVariantFL
	get(".inc")

	// The extensions a link keeps of its global sources (${ext=...:SRCS_GLOBAL},
	// build/conf/linkers/ld.conf), told from the cells of the paths (ExtCells).
	for _, ext := range []string{".a", ".ld", ".supp", ".pyplugin", ".pyres", ".sdcmeta"} {
		get(ext)
	}

	entries := make([]ExtEntry[ExtClass], 0, len(m))

	for ext, c := range m {
		if c.flags&extHeader != 0 {
			c.flags |= extCopyAuto
		}

		if c.flags&(extCCSource|extHeader|extFortranSource) != 0 || ext == ".inc" {
			c.flags |= extCarriesIncl
		}

		entries = append(entries, ExtEntry[ExtClass]{Ext: ext, Val: *c})
	}

	return newExtMatcher(entries)
}

func buildSrcExtCellClasses() (classes [srcExtTemplate]SrcExtClass) {
	assert(len(extClassMatcher.values) < srcExtNoExt, "ext classes: more extensions than a cell holds")

	for i, c := range extClassMatcher.values {
		classes[1+i] = c.srcExt
	}

	classes[srcExtNoExt] = srcExtRegular

	return classes
}

// The cells of the paths whose text ends with an extension: those of the extensions that end
// with it, as a path is given the longest extension it ends with. An extension starts with a
// dot and holds no slash, so the text of a path ends with it exactly when the text relative
// to the root does.
type ExtCells [2]uint64

func buildSrcExtSuffixCells() []ExtCells {
	exts := extClassMatcher.exts
	cells := make([]ExtCells, len(exts))

	for i, ext := range exts {
		assert(strings.HasPrefix(ext, ".") && !strings.Contains(ext, "/"), "ext classes: an extension starts with a dot and holds no slash")

		for j, other := range exts {
			if strings.HasSuffix(other, ext) {
				cells[i][(1+j)>>6] |= 1 << ((1 + j) & 63)
			}
		}
	}

	return cells
}

// The cells of the values whose text ends with ext, when ext is an extension of
// extClassMatcher.
func extSuffixCells(ext string) (*ExtCells, bool) {
	if i, ok := extClassMatcher.key(ext); ok && len(extClassMatcher.exts[i]) == len(ext) {
		return &srcExtSuffixCells[i], true
	}

	return nil, false
}

func (c *ExtCells) has(a ANY) bool {
	cell := srcExtCell(a.relOrSelf()) &^ srcExtTemplate

	return c[cell>>6&1]&(1<<(cell&63)) != 0
}

func extHas(p string, flag ExtFlags) bool {
	c, _ := extClassMatcher.match(p)

	return c.flags&flag != 0
}

func isCxxSource(srcRel string) bool {
	return extHas(srcRel, extCxxSource)
}

func isCCSourceExt(p string) bool {
	return extHas(p, extCCSource)
}

func isNativeSourceExt(p string) bool {
	return extHas(p, extCCSource|extAsmSource|extFortranSource)
}

func isHeaderSource(srcRel string) bool {
	return extHas(srcRel, extHeader)
}

func generatedOutputCarriesIncludes(p string) bool {
	return extHas(p, extCarriesIncl)
}

func generatedOutputAutoCompiles(p string) bool {
	return isNativeSourceExt(p) || flatcVariantForExt(p) != nil || classifySrcExt(p) == srcExtGettext || extIsProto(p)
}

func isCodegenProducingSrc(srcRel string) bool {
	return extHas(srcRel, extCodegen)
}

func isSourceEligibleForCopyAuto(srcRel string) bool {
	return extHas(srcRel, extCopyAuto)
}

func flatcVariantForExt(p string) *FlatcVariant {
	c, _ := extClassMatcher.match(p)

	return c.flatc
}

func classifySrcExt(s string) SrcExtClass {
	c, ok := extClassMatcher.match(s)

	if !ok {
		return srcExtRegular
	}

	return c.srcExt
}

func extIsProto(p string) bool {
	return strings.HasSuffix(p, ".proto")
}

func extIsEv(p string) bool {
	return strings.HasSuffix(p, ".ev")
}

func extIsGztproto(p string) bool {
	return strings.HasSuffix(p, ".gztproto")
}

func extIsCfgproto(p string) bool {
	return strings.HasSuffix(p, ".cfgproto")
}

func extIsPbH(p string) bool {
	return strings.HasSuffix(p, ".pb.h")
}

func extIsPy(p string) bool {
	return strings.HasSuffix(p, ".py")
}

func extIsPyi(p string) bool {
	return strings.HasSuffix(p, ".pyi")
}

func extIsPyx(p string) bool {
	return strings.HasSuffix(p, ".pyx")
}

func extIsSwg(p string) bool {
	return strings.HasSuffix(p, ".swg")
}

func extIsLua(p string) bool {
	return strings.HasSuffix(p, ".lua")
}

func extIsTemplateIn(p string) bool {
	return strings.HasSuffix(p, ".in")
}

func extIsPicObject(p string) bool {
	return strings.HasSuffix(p, ".pic.o")
}

func extIsArchiveMember(p string) bool {
	return strings.HasSuffix(p, ".a") || strings.HasSuffix(p, ".o")
}

// An output of a command that is an input of the module is a member of its archive
// (TModuleBuilder::AddSource checks TModuleDef::IsInput before anything else, even for a
// noauto output, devtools/ymake/module_builder.cpp); a module the configuration does not
// declare keeps the members ay always gave it.
func (e *EmitContext) moduleInput(path string) bool {
	// The Go sources of a Go module are inputs of its compile command, which ay feeds
	// from the Go source path of the module, not from the list of archive members.
	if isGoModuleType(e.d.unit.Type) && (strings.HasSuffix(path, ".go") || strings.HasSuffix(path, ".gosrc")) {
		return false
	}

	if e.d.confModule != nil {
		if input, known := e.instance.Platform.conf.isModuleInput(e.d.confModule, path, false); known {
			return input
		}
	}

	return extIsArchiveMember(path)
}

func extIsCOrHeaderSource(p string) bool {
	return strings.HasSuffix(p, ".cpp") || strings.HasSuffix(p, ".cc") ||
		strings.HasSuffix(p, ".cxx") || strings.HasSuffix(p, ".c") ||
		strings.HasSuffix(p, ".h") || strings.HasSuffix(p, ".hpp") ||
		strings.HasSuffix(p, ".hxx")
}

type SrcExtClass uint8

func srcExtClassOf(id ANY) SrcExtClass {
	return srcExtCellClasses[srcExtCell(id.relOrSelf())&^srcExtTemplate]
}

func srcIsTemplate(v VFS) bool {
	return srcExtCell(v.rel())&srcExtTemplate != 0
}

func srcExtCell(rel STR) uint8 {
	if int(rel) < len(srcExtCells) {
		if c := srcExtCells[rel]; c != uint8(srcExtUnseen) {
			return c
		}
	}

	return classifySrcExtCell(rel)
}

func classifySrcExtCell(rel STR) uint8 {
	s := rel.string()
	c := uint8(srcExtNoExt)

	if i, ok := extClassMatcher.key(s); ok {
		c = uint8(1 + i)
	}

	if extIsTemplateIn(s) {
		c |= srcExtTemplate
	}

	for int(rel) >= len(srcExtCells) {
		grown := len(srcExtCells) * 2

		if grown <= int(rel) {
			grown = int(rel) + 1
		}

		next := make([]uint8, grown)

		copy(next, srcExtCells)
		srcExtCells = next
	}

	srcExtCells[rel] = c

	return c
}

func isCodegenProducingSrcID(id ANY) bool {
	switch srcExtClassOf(id) {
	case srcExtGettext, srcExtRos, srcExtProto, srcExtGztProto, srcExtFbs, srcExtFbs64, srcExtEv, srcExtCfgProto, srcExtRl6, srcExtRl, srcExtY, srcExtCppIn, srcExtCIn, srcExtSc, srcExtGperf, srcExtFlex, srcExtFml, srcExtSfdl, srcExtAsp, srcExtSwg, srcExtSsqls:
		return true
	}

	return false
}
