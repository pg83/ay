package main

import (
	"fmt"
	"slices"
	"strings"
)

func (e *EmitContext) emitOneSource(meta SrcMeta) {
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
			e.emitPyProtoSource(src, e.sourceForEmission(meta), py.Group, py.Module)
		} else {
			ps := PySrc{Path: src.vfs(), Existing: meta.Resolved.Existing, PySourceMeta: py}

			if e.pyExternalMock(ps) {
				ps.Mock = true
				e.collectPySource(ps)

				return
			}

			packed := e.pyStaticPacks()
			yapyc := !packed && (!isProgramModuleType(e.d.moduleStmt.Name) || pyModuleTypeUsesPython3(e.d.moduleStmt.Name) || e.d.usePython2 || e.d.pythonSourceCallback) && (py.Kind == pySourceProto || !e.d.pyBuildNoPYC)

			if yapyc {
				tool := e.pyccTool()

				ps.Yapyc = e.pyYapycOutFor(ps)
				e.collectPySource(ps)
				e.emitPyYapyc(ps, tool)
			} else {
				e.collectPySource(ps)
			}

			if py.Kind == pySourceGenerated && !packed && !e.producersOnly() {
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

	class := srcExtClassOf(src.relOrSelf().any())

	if e.instance.Language == LangJavaNative && javaSubmoduleSource(class) {
		return
	}

	switch class {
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
			e.declaredHeaders = append(e.declaredHeaders, header)
		}

		return
	case srcExtCSource:
		srcVFS := src.vfs()

		if srcVFS == 0 {
			srcVFS = e.sourceForEmission(meta)
		}

		ref, out, accepted := e.emitCCWith(srcVFS, 0, e.ccInputsForSource(meta), meta.CompileRef)

		// The object is a member of the archive only as an input of the module: a module
		// whose .EXTS leaves .o out compiles the source and archives nothing of it.
		if accepted && e.moduleInput(out.relString()) {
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

		// The .proto the converter writes is an output of _SRC("gztproto")
		// (build/ymake.core.conf), which the module processes by its extension.
		if !isPythonProtoModule(e.d) {
			meta.Source = e.gztGenProto(src.string()).any()
			meta.Auto = true

			e.enqueueSrc(meta)
		}
	case srcExtProto:
		// _GO_PROCESS_SRCS (build/plugins/gobuild.py) gives the Go protoc command to the .proto
		// files of the SRCS of a Go module (_GO_SRCS); any other one goes through _SRC("proto").
		if isGoModuleType(e.d.unit.Type) && !meta.Auto && !meta.Direct {
			e.emitGoProtoSource(meta)
		} else if isPythonProtoModule(e.d) && !meta.Auto && !meta.Global {
			e.emitPyProtoSource(src, e.sourceForEmission(meta), meta.Stmt, 0)
			e.emitPyProtoGroupResources(meta.Stmt)
		} else if e.protoCmdConfigured() {
			e.emitProtoCmd(e.sourceForEmission(meta), meta.Seq)
			e.markProtoPendingAR()
		} else if e.descProtoCmd(envProtoCmdline) {
			e.emitDescProtoSource(meta)
		} else {
			e.emitCppProtoFamilySource(meta, cppProtoSpec)
		}
	case srcExtFbs64:
		e.emitLibraryFlatcSource(meta, &flatcVariantFL64)
	case srcExtFbs:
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
			e.emitPyProtoSource(src, e.sourceForEmission(meta), meta.Stmt, 0)
			e.emitPyProtoGroupResources(meta.Stmt)
		} else if e.descProtoCmd(envEvlogCmdline) {
			e.emitDescProtoSource(meta)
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
			// AddDep also adds a GLOBAL input that misses the global archive as a global
			// source of the module (EDT_Search2), as SRCS_GLOBAL of the linking command.
			if meta.Global && !e.globalArchiveInput(meta.Source.relOrSelf().string()) {
				e.collectModuleGlobalSource(src)
			}

			return
		}

		if meta.Global && e.collectModuleGlobalSource(src) {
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

// TModuleBuilder::AddSource (devtools/ymake/module_builder.cpp) first asks
// TModuleDef::IsInput: a file whose extension the module takes as input (.EXTS of its
// configuration) is a member of the archive, whatever produced it. TModuleBuilder::AddDep
// builds a GLOBAL one in this module only when the module does not export SRCS (.GLOBAL)
// or when it goes to the global archive (UseGlobalCmd and .GLOBAL_EXTS); otherwise the
// input reaches the linking module as a global source.
func (e *EmitContext) collectObjectSource(meta SrcMeta) bool {
	name := meta.Source.relOrSelf().string()

	if !e.moduleInput(name) {
		return false
	}

	if meta.Global && e.exportsSrcs() && !e.globalArchiveInput(name) {
		return false
	}

	input := e.sourceForEmission(meta)
	info := e.codegen.lookup(input)

	if input.isBuild() && info == nil {
		if from, later := e.producerOutputs[input]; !later || from < 0 {
			return false
		}
	}

	// A member named by its build path that only a command of the module produces is a
	// missing file when its statement adds it (statementMember); TIncFixer::Enter
	// (devtools/ymake/incl_fixer.cpp) resolves it again once the module is done, to the
	// output, which TIncFixer::ProcessNewNode does not take, and reports it.
	if input.isBuild() && (info == nil || e.noAutoOutput(input)) {
		e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: "resolved to non-configured include file : $U/" + input.relString() + " included from here: " + ymakeVFS(e.moduleMainOutput())})

		return true
	}

	if e.producersOnly() {
		return true
	}

	var ref NodeRef

	if info != nil {
		ref = info.ProducerRef
	}

	e.collectObj(ref, input, meta)

	return true
}

// The module exports SRCS to its consumers (.GLOBAL): TModuleBuilder::AddDep builds a GLOBAL
// input of such a module in it only when it goes to the global archive.
func (e *EmitContext) exportsSrcs() bool {
	return e.d.confModule != nil && e.instance.Platform.conf.exportsVariable(e.d.confModule, kwSRCS)
}

// A GLOBAL input TModuleBuilder::AddSource puts into the global archive: the module uses
// the global command and the extension is in .GLOBAL_EXTS (TModuleDef::IsGlobalInput).
func (e *EmitContext) globalArchiveInput(name string) bool {
	if e.d.confModule == nil || !e.d.useGlobalCmd(e.instance.Platform) {
		return false
	}

	global, _ := e.instance.Platform.conf.isModuleInput(e.d.confModule, name, true)

	return global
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
		if !input.isSource() {
			continue
		}

		out := na.noderefs.alloc(len(refs))[:0]

		out = append(out, refs[:i]...)

		for j := i + 1; j < len(paths); j++ {
			if !paths[j].isSource() {
				out = append(out, refs[j])
			}
		}

		na.noderefs.commit(len(out))

		return out[:len(out):len(out)]
	}

	return refs
}

// The sources the Java submodule of a multimodule gives its own commands, which its Java part
// emits: its native part compiles the rest.
func javaSubmoduleSource(class SrcExtClass) bool {
	switch class {
	case srcExtFbs, srcExtProto, srcExtEv, srcExtGztProto:
		return true
	}

	return false
}
