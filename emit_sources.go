package main

import (
	"fmt"
	"slices"
	"strings"
)

func (e *EmitContext) emitOneSource(meta SrcMeta) {
	if e.instance.Language == LangDocsProto {
		if srcExtClassOf(meta.Source) == srcExtProto {
			e.emitProtoDoc(e.sourceForEmission(meta))
		}

		return
	}

	e.resolveSrc(&meta)
	meta.Resolved.Path = e.sourceForEmission(meta)
	meta.Resolved.Fixed = true

	src := e.cppStyleSourceResolved(meta.Source, meta.Resolved.Path)

	meta.Source = src

	if meta.PyMeta != 0 {
		i := meta.PyMeta - 1
		py := e.pyMetas[i]

		e.pyMetas[i] = PySourceMeta{}

		if py.Kind == pySourceProtoInput {
			e.emitPyProtoSource(src, e.sourceForEmission(meta), py.Group, py.Module, py.Argument)
		} else {
			ps := PySrc{Path: src.vfs(), Existing: meta.Resolved.Existing, PySourceMeta: py}

			if e.d.pyResfs.static || e.d.pyExternalSource(ps.Extended) {
				e.collectPySource(ps)

				return
			}

			yapyc := !e.d.pyBuildNoPYC && (!isProgramModuleType(e.d.moduleStmt.Name) || pyModuleTypeUsesPython3(e.d.moduleStmt.Name) || e.d.usePython2 || e.d.pythonSourceCallback)

			if yapyc {
				tool := e.pyccTool()

				ps.Yapyc = e.pyYapycOutFor(ps)
				e.collectPySource(ps)
				e.emitPyYapyc(ps, tool)
			} else {
				e.collectPySource(ps)
			}

			if py.Kind == pySourceGenerated && !e.producersOnly() && e.d.hasPythonPayload() {
				e.packResources(ResourcePack{DontCompress: true,
					Tag: e.d.unit.HashTag, Items: e.pySrcResourceItems(e.appendPyResEntries(e.resEntries[:0], ps)),
					RawCompile: CompileSpec{ForceCxx: true, CFlags: e.instance.Platform.ForceCppFlags},
				})
			}
		}

		return
	}

	if e.producersOnly() {
		switch srcExtClassOf(src.relOrSelf().any()) {
		case srcExtCSource, srcExtRodata, srcExtCuda, srcExtYasm, srcExtAsm, srcExtGo, srcExtFortran:
			return
		}
	}

	switch srcExtClassOf(src.relOrSelf().any()) {
	case srcExtRos:
		e.emitRosSource(meta)
	case srcExtHeader:
		if meta.Compile.FlatOutput {
			throwFmt("SRC(%s) produced no outputs", src.string())
		}

		header := e.sourceForEmission(meta)

		if header.isSource() {
			e.moduleIncludeRoots = append(e.moduleIncludeRoots, header)
			e.scanner.discoverInput(header, e.d.scanCtx)
		}

		return
	case srcExtCSource:
		srcVFS := src.vfs()

		if srcVFS == 0 {
			srcVFS = e.sourceForEmission(meta)
		}

		ref, out, accepted := e.emitCCWith(srcVFS, 0, e.ccInputsForSource(meta), meta.CompileRef)

		if accepted {
			e.collectObj(ref, out, meta)
		}
	case srcExtGettext:
		input := e.sourceForEmission(meta)

		e.emitGettextSource(input, e.gettextOutput(input))
	case srcExtFortran:
		e.emitFortranSource(meta)
	case srcExtRodata:
		e.emitLibraryRodataSource(meta, e.ccInputsForSource(meta))
	case srcExtAsm:
		if isGoModuleType(e.d.unit.Type) && strings.HasSuffix(src.string(), ".s") {
			e.collectGoSource(meta, true)
		} else {
			e.emitLibraryAsmSource(meta, e.ccInputsForSource(meta))
		}
	case srcExtYasm:
		e.emitLibraryYasmSource(meta, e.ccInputsForSource(meta))
	case srcExtCuda:
		e.emitLibraryCudaSource(meta, e.ccInputsForSource(meta))
	case srcExtGztProto:
		e.emitLibraryGztProtoCompile(src)

		if !isPythonProtoModule(e.d) {
			meta.Source = e.gztGenProto(src.string()).any()

			e.enqueueSrc(meta)
		}
	case srcExtProto:
		if isGoModuleType(e.d.unit.Type) {
			e.emitGoProtoSource(meta)
		} else if isPythonProtoModule(e.d) && !meta.Auto && !meta.Global {
			first := len(e.pySrcsReg)

			e.emitPyProtoSource(src, e.sourceForEmission(meta), meta.Stmt, 0, 0)
			e.emitPyProtoGroupResources(meta.Stmt, first, false)
		} else {
			e.emitCppProtoFamilySource(meta, cppProtoSpec)
		}
	case srcExtFbs64:
		e.emitLibraryFlatcSource(meta, &flatcVariantFL64)
	case srcExtFbs:
		if e.instance.Language == LangFbsJavaNative {
			return
		}

		if isGoModuleType(e.d.unit.Type) {
			e.emitGoFlatcSource(meta)
		} else {
			e.emitLibraryFlatcSource(meta, &flatcVariantFL)
		}
	case srcExtGo:
		if isGoModuleType(e.d.unit.Type) {
			e.collectGoSource(meta, false)
		}
	case srcExtRl6:
		e.emitLibraryRagel6Source(meta)
	case srcExtY:
		e.emitBisonY(meta)
	case srcExtEv:
		if isGoModuleType(e.d.unit.Type) {
			e.emitGoEvSource(meta)
		} else if isPythonProtoModule(e.d) && !meta.Auto && !meta.Global {
			first := len(e.pySrcsReg)

			e.emitPyProtoSource(src, e.sourceForEmission(meta), meta.Stmt, 0, 0)
			e.emitPyProtoGroupResources(meta.Stmt, first, false)
		} else {
			e.emitLibraryEvSource(meta)
		}
	case srcExtRl:
		e.emitLibraryRagel5Source(meta)
	case srcExtFml:
		e.emitLibraryFmlSource(meta)
	case srcExtSfdl:
		e.emitLibrarySfdlSource(meta)
	case srcExtAsp:
		e.emitLibraryAspSource(meta)
	case srcExtFlex:
		e.emitLibraryFlexSource(meta)
	case srcExtHIn:
		e.emitLibraryHInSource(meta)
	case srcExtCppIn, srcExtCIn:
		e.emitLibraryCInSource(meta)
	case srcExtSc:
		e.emitLibrarySCSource(meta)
	case srcExtGperf:
		e.emitLibraryGperfSource(meta)
	case srcExtCfgProto:
		e.emitLibraryCfgProtoSource(meta)
	case srcExtSwg:
		e.emitLibrarySwigSource(meta)
	case srcExtSsqls:
		e.emitSsqlsSource(meta)
	default:
		if e.collectObjectSource(meta) {
			return
		}

		if meta.Global && e.collectModuleGlobalSource(meta) {
			return
		}

		if isGoModuleType(e.d.unit.Type) && src == kwCGO_EXPORT.any() {
			return
		}

		if path := meta.Resolved.Path; path.isSource() && !meta.Resolved.Existing && !e.ctx.fs.isFileVFS(path) && e.codegen.lookup(path) == nil {
			e.ctx.onWarn(Warn{Kind: WarnMissingSource, Message: "source file not found: " + path.string(), Where: makeFileWhere(e.instance.Path.relString()), Error: "cannot find source file: " + meta.Source.string()})
		}

		e.ctx.onWarn(Warn{
			Kind:    WarnBadSrc,
			Message: fmt.Sprintf("%s: can't build anything from %q", e.instance.Path.relString(), src.string()),
		})
	}
}

func (e *EmitContext) collectObjectSource(meta SrcMeta) bool {
	input := meta.Resolved.Path
	configured := e.archiveInputExts.declared()

	if configured {
		if !e.archiveInputExts.accepts(input) {
			return false
		}
	} else if name := input.relString(); !strings.HasSuffix(name, ".o") && !strings.HasSuffix(name, ".obj") {
		return false
	}

	info := e.codegen.lookup(input)

	if input.isBuild() && info == nil {
		return false
	}

	if input.isBuild() && e.noAutoOutput(input) {
		e.warnUnconfiguredSource(input)

		return true
	}

	if e.producersOnly() {
		return true
	}

	var ref NodeRef

	if info != nil {
		ref = info.ProducerRef
	}

	if configured {
		e.collectArchiveInput(input, ref, meta)
	} else {
		e.collectObj(ref, input, meta)
	}

	return true
}

func (e *EmitContext) warnUnconfiguredSource(input VFS) {
	e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: "resolved to non-configured include file : $U/" + input.relString() + " included from here: " + ymakeVFS(e.moduleMainOutput())})
}

func (e *EmitContext) noAutoOutput(v VFS) bool {
	module := e.instance.Path.relString()

	declared := func(files []ANY, stdout *ANY, stdoutNoAuto bool) bool {
		if stdoutNoAuto && stdout != nil && copyFileOutputVFS(module, stdout.string()) == v {
			return true
		}

		return slices.ContainsFunc(files, func(f ANY) bool { return copyFileOutputVFS(module, f.string()) == v })
	}

	for _, stmt := range e.d.runPrograms {
		if declared(stmt.OUTNoAutoFiles, stmt.StdoutFile, stmt.StdoutNoAuto) {
			return true
		}
	}

	for _, stmt := range e.d.runPython {
		if declared(stmt.OUTNoAutoFiles, stmt.StdoutFile, stmt.StdoutNoAuto) {
			return true
		}
	}

	return false
}

func (na *NodeArenas) objectBuildRefs(refs []NodeRef, paths []VFS) []NodeRef {
	for i, input := range paths {
		if !input.isSource() && (i == 0 || refs[i] != refs[i-1]) {
			continue
		}

		out := na.noderefs.alloc(len(refs))[:0]

		out = append(out, refs[:i]...)

		for j := i; j < len(paths); j++ {
			if !paths[j].isSource() && (len(out) == 0 || out[len(out)-1] != refs[j]) {
				out = append(out, refs[j])
			}
		}

		na.noderefs.commit(len(out))

		return out[:len(out):len(out)]
	}

	return refs
}
