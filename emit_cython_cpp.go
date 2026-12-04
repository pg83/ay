package main

import (
	"slices"
	"strings"
)

var (
	cythonCppKV         = KV{P: pkCY, PC: pcYellow}
	cythonInducedInputs [2][2]cythonInducedInputsEntry
)

var py3CythonOutputIncludes = []VFS{
	source("contrib/tools/cython/generated_c_headers.h"),
	source("contrib/tools/cython/generated_cpp_headers.h"),
	source("contrib/libs/python/Include/compile.h"),
	source("contrib/libs/python/Include/frameobject.h"),
	source("contrib/libs/python/Include/longintrepr.h"),
	source("contrib/libs/python/Include/pyconfig.h"),
	source("contrib/libs/python/Include/Python.h"),
	source("contrib/libs/python/Include/pythread.h"),
	source("contrib/libs/python/Include/structmember.h"),
	source("contrib/libs/python/Include/traceback.h"),
	source("contrib/libs/cxxsupp/openmp/omp.h"),
}

var py3CythonEmbeddedFiles = []string{
	"contrib/tools/cython/Cython/Utility/arrayarray.h",
	"contrib/tools/cython/Cython/Utility/AsyncGen.c",
	"contrib/tools/cython/Cython/Utility/Buffer.c",
	"contrib/tools/cython/Cython/Utility/Builtins.c",
	"contrib/tools/cython/Cython/Utility/CConvert.pyx",
	"contrib/tools/cython/Cython/Utility/CMath.c",
	"contrib/tools/cython/Cython/Utility/CommonStructures.c",
	"contrib/tools/cython/Cython/Utility/CommonTypes.c",
	"contrib/tools/cython/Cython/Utility/Complex.c",
	"contrib/tools/cython/Cython/Utility/Coroutine.c",
	"contrib/tools/cython/Cython/Utility/CpdefEnums.pyx",
	"contrib/tools/cython/Cython/Utility/CppConvert.pyx",
	"contrib/tools/cython/Cython/Utility/CppSupport.cpp",
	"contrib/tools/cython/Cython/Utility/CythonFunction.c",
	"contrib/tools/cython/Cython/Utility/Dataclasses.c",
	"contrib/tools/cython/Cython/Utility/Embed.c",
	"contrib/tools/cython/Cython/Utility/Exceptions.c",
	"contrib/tools/cython/Cython/Utility/ExtensionTypes.c",
	"contrib/tools/cython/Cython/Utility/FunctionArguments.c",
	"contrib/tools/cython/Cython/Utility/ImportExport.c",
	"contrib/tools/cython/Cython/Utility/MemoryView.pyx",
	"contrib/tools/cython/Cython/Utility/MemoryView_C.c",
	"contrib/tools/cython/Cython/Utility/ModuleSetupCode.c",
	"contrib/tools/cython/Cython/Utility/NumpyImportArray.c",
	"contrib/tools/cython/Cython/Utility/ObjectHandling.c",
	"contrib/tools/cython/Cython/Utility/Optimize.c",
	"contrib/tools/cython/Cython/Utility/Overflow.c",
	"contrib/tools/cython/Cython/Utility/Printing.c",
	"contrib/tools/cython/Cython/Utility/Profile.c",
	"contrib/tools/cython/Cython/Utility/StringTools.c",
	"contrib/tools/cython/Cython/Utility/TestCyUtilityLoader.pyx",
	"contrib/tools/cython/Cython/Utility/TestCythonScope.pyx",
	"contrib/tools/cython/Cython/Utility/TestUtilityLoader.c",
	"contrib/tools/cython/Cython/Utility/UFuncs_C.c",
	"contrib/tools/cython/Cython/Utility/arrayarray.h",
}

var py2CythonOutputIncludes = append([]VFS{
	source("contrib/tools/cython_py2/generated_c_headers.h"),
	source("contrib/tools/cython_py2/generated_cpp_headers.h"),
}, py3CythonOutputIncludes[2:]...)

var py2CythonEmbeddedFiles = []string{
	"contrib/tools/cython_py2/Cython/Utility/arrayarray.h",
	"contrib/tools/cython_py2/Cython/Utility/AsyncGen.c",
	"contrib/tools/cython_py2/Cython/Utility/Buffer.c",
	"contrib/tools/cython_py2/Cython/Utility/Builtins.c",
	"contrib/tools/cython_py2/Cython/Utility/CConvert.pyx",
	"contrib/tools/cython_py2/Cython/Utility/CMath.c",
	"contrib/tools/cython_py2/Cython/Utility/CommonStructures.c",
	"contrib/tools/cython_py2/Cython/Utility/CommonTypes.c",
	"contrib/tools/cython_py2/Cython/Utility/Complex.c",
	"contrib/tools/cython_py2/Cython/Utility/Coroutine.c",
	"contrib/tools/cython_py2/Cython/Utility/CpdefEnums.pyx",
	"contrib/tools/cython_py2/Cython/Utility/CppConvert.pyx",
	"contrib/tools/cython_py2/Cython/Utility/CppSupport.cpp",
	"contrib/tools/cython_py2/Cython/Utility/CythonFunction.c",
	"contrib/tools/cython_py2/Cython/Utility/Dataclasses.c",
	"contrib/tools/cython_py2/Cython/Utility/Embed.c",
	"contrib/tools/cython_py2/Cython/Utility/Exceptions.c",
	"contrib/tools/cython_py2/Cython/Utility/ExtensionTypes.c",
	"contrib/tools/cython_py2/Cython/Utility/FunctionArguments.c",
	"contrib/tools/cython_py2/Cython/Utility/ImportExport.c",
	"contrib/tools/cython_py2/Cython/Utility/MemoryView.pyx",
	"contrib/tools/cython_py2/Cython/Utility/MemoryView_C.c",
	"contrib/tools/cython_py2/Cython/Utility/ModuleSetupCode.c",
	"contrib/tools/cython_py2/Cython/Utility/NumpyImportArray.c",
	"contrib/tools/cython_py2/Cython/Utility/ObjectHandling.c",
	"contrib/tools/cython_py2/Cython/Utility/Optimize.c",
	"contrib/tools/cython_py2/Cython/Utility/Overflow.c",
	"contrib/tools/cython_py2/Cython/Utility/Printing.c",
	"contrib/tools/cython_py2/Cython/Utility/Profile.c",
	"contrib/tools/cython_py2/Cython/Utility/StringTools.c",
	"contrib/tools/cython_py2/Cython/Utility/TestCythonScope.pyx",
	"contrib/tools/cython_py2/Cython/Utility/TestCyUtilityLoader.pyx",
	"contrib/tools/cython_py2/Cython/Utility/TestUtilityLoader.c",
	"contrib/tools/cython_py2/Cython/Utility/UFuncs_C.c",
}

func cythonDefaultOptions(p *Platform) string {
	const options = "-X legacy_implicit_noexcept=True"

	switch {
	case p.windows():
		return options + " -E UNAME_SYSNAME=Windows"
	case p.OS == OSLinux:
		return options + " -E UNAME_SYSNAME=Linux"
	case p.OS == OSDarwin:
		return options + " -E UNAME_SYSNAME=Darwin"
	}

	return options
}

type CythonStmt struct {
	Lint        bool
	Src         string
	Native      *SrcMeta
	Python3     bool
	Generated   *string
	Options     []string
	InitialPath bool
	Directives  []string
	CMode       bool
	Header      bool
	ApiHeader   bool
	Pxd         string
	Seq         int
	Tool        *CythonToolCommand
}

type CythonToolCommand struct {
	dir    ARG
	args   []ANY
	suffix string
}

func bindCythonTool(env Environment, run string) *CythonToolCommand {
	command := strings.TrimSpace(env.expandVariable(run))

	if !strings.HasPrefix(command, "${") {
		return nil
	}

	tool, ok := scanMacroRef(command, 0, true)

	if !ok || tool.flags&modTool == 0 {
		return nil
	}

	return &CythonToolCommand{
		dir:    internArg(env.expandVariable(tool.name)),
		args:   configuredCompilerFlags(command[tool.end:]+" $CYTHON_OPTIONS", env),
		suffix: env.string(internEnv("CYTHON_SUFFIX")),
	}
}

func (d *ModuleData) bindCythonCommands(ctx *GenCtx, instance ModuleInstance, env Environment, onWarn func(Warn)) {
	d.cythonOptions = internAnys(strings.Fields(env.string(envCythonOptions)))

	var bound [2]bool
	var tools [2]*CythonToolCommand
	var seen, argumentBodies []STR

	modulePath := instance.Path.relString()
	platform := instance.Platform

	for _, stmt := range d.cythonCpp {
		variant := btoi(stmt.Header)

		if !bound[variant] {
			run := "$RUN_CYTHON_SCRIPT"

			if stmt.Header {
				run = "$RUN_CYTHON_SCRIPT_H"
			}

			tools[variant] = bindCythonTool(env, run)
			bound[variant] = true
		}

		stmt.Tool = tools[variant]

		if stmt.Native == nil && !stmt.InitialPath {
			continue
		}

		name := stmt.configuredMacro()
		first := !slices.Contains(seen, name)

		// SRC and BUILDWITH_CYTHON expand their bodies at the declaration.
		// PY_SRCS invokes the configured Cython action during module completion.
		if stmt.InitialPath && (first || slices.Contains(argumentBodies, name)) {
			if macro := platform.conf.alias(name); macro != nil {
				perSource := !first || macro.bodyUsesArguments(env)

				if first && perSource {
					argumentBodies = append(argumentBodies, name)
				}

				var scratch [16]ANY
				src := internAny(stmt.Src)
				args := append(scratch[:0], src, src)

				if perSource {
					if _, ok := resolveCythonPxd(ctx, instance, stmt.Pxd); ok {
						args[1] = internAny(stmt.Pxd)
					}

					args = d.appendCythonOptions(args, ctx.fs, instance.Path, stmt)
				}

				d.bodyDirCall(ctx, modulePath, instance.Kind, instance.Language, name, macro, args, env, onWarn, platform)
			}
		}

		if first {
			seen = append(seen, name)
			d.statementCommandDirs(ctx, modulePath, instance.Kind, instance.Language, &UnknownStmt{Raw: name}, env, onWarn, platform)
		}
	}
}

func (stmt *CythonStmt) configuredMacro() STR {
	if stmt.Native != nil {
		return internStr("_SRC:pyx")
	}

	name := "_BUILDWITH_CYTHON_CPP"

	if stmt.CMode {
		name = "_BUILDWITH_CYTHON_C"
	}

	switch {
	case stmt.ApiHeader:
		return internV(name, "_API_H")
	case stmt.Header:
		return internV(name, "_H")
	default:
		return internV(name, "_DEP")
	}
}

type CythonStmtPlan struct {
	source            ResolvedSource
	stmt              *CythonStmt
	generatedExplicit bool
	generatedVFS      VFS
	headerVFS         []VFS
	cyRef             NodeRef
	scriptInputs      []VFS
	emittedInputs     []VFS
	infos             []*GeneratedFileInfo
}

func (e *EmitContext) planCythonCpp(outputsOnly bool) []CythonStmtPlan {
	ctx, instance, d := e.ctx, e.instance, e.d

	if len(d.cythonCpp) == 0 {
		return nil
	}

	plans := make([]CythonStmtPlan, 0, len(d.cythonCpp))

	for _, stmt := range d.cythonCpp {
		generatedExplicit := stmt.Generated != nil
		legacyPy2Suffix := d.usePython2

		if stmt.Native != nil {
			legacyPy2Suffix = !d.usePython3 && !stmt.Python3
		}

		cythonSuffix := ""

		if stmt.Tool != nil {
			cythonSuffix = stmt.Tool.suffix
		} else if legacyPy2Suffix {
			cythonSuffix = ".py2"
		}

		generated := stmt.Src + d.cc.objSufDot() + cythonSuffix + cythonOutExt(stmt.CMode)

		if stmt.Native != nil {
			generated = e.moduleSourceRel(stmt.Native.Source) + d.cc.objSufDot() + cythonSuffix + ".cpp"
		}

		if stmt.Header {
			ext := ".cpp"

			if stmt.CMode {
				ext = ".c"
			}

			generated = relStem(stmt.Src) + cythonSuffix + ext
		}

		if generatedExplicit {
			generated = *stmt.Generated
		}

		generatedVFS := build(instance.Path.relString(), "/", generated)

		var headerVFS []VFS

		if stmt.Header {
			base := dirPrefix(instance.Path) + relStem(stmt.Src) + cythonSuffix

			headerVFS = append(headerVFS, build(base, ".h"))

			if stmt.ApiHeader {
				headerVFS = append(headerVFS, build(base, "_api.h"))
			}
		}

		plans = append(plans, CythonStmtPlan{
			stmt: stmt, generatedExplicit: generatedExplicit,
			generatedVFS: generatedVFS, headerVFS: headerVFS,
		})
		if outputsOnly {
			continue
		}

		var scriptInputs, emittedInputs []VFS

		if stmt.Tool == nil {
			scriptInputs, emittedInputs = cythonCppInducedInputs(stmt.CMode, stmt.usesPython2(d))
		}

		cyRef := ctx.emit.reserve()

		var infos []*GeneratedFileInfo

		if stmt.Header {
			headerInduced := dedup(emittedInputs)
			headerParsed := ctx.na.dirs.alloc(len(headerInduced))[:0]

			for _, v := range headerInduced {
				headerParsed = append(headerParsed, IncludeDirective{kind: includeQuoted, target: includeTarget(v.rel().any())})
			}

			ctx.na.dirs.commit(len(headerParsed))
			headerParsed = headerParsed[:len(headerParsed):len(headerParsed)]

			for _, h := range headerVFS {
				infos = append(infos, e.register(GeneratedFileSpec{
					OutputPath:      h,
					ProducerRef:     cyRef,
					ParsedIncludes:  ParsedIncludeSet{parsedIncludesLocal: headerParsed},
					ProducerMainOut: generatedVFS,
				}))
			}
		}

		plan := &plans[len(plans)-1]
		plan.cyRef, plan.scriptInputs = cyRef, scriptInputs
		plan.emittedInputs, plan.infos = emittedInputs, infos
	}

	return plans
}

func (e *EmitContext) emitCythonCppPlanned(plans []CythonStmtPlan) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	scanCtx := d.scanCtx

	for i := range plans {
		p := &plans[i]
		stmt := p.stmt
		generatedExplicit := p.generatedExplicit
		generatedVFS := p.generatedVFS
		headerVFS := p.headerVFS
		srcVFS := p.source.withGenerated(e.codegen, stmt.Src, e.d.srcDirs)
		sourceInputs := e.scanner.cythonPyxLangClosure(srcVFS, scanCtx)
		cyRef := p.cyRef
		emitsIncludes := p.emittedInputs
		pxdVFS, pxdOK := resolveCythonPxd(ctx, instance, stmt.Pxd)

		var pxdInputs []VFS

		if pxdOK {
			pxdInputs = e.scanner.cythonPyxLangClosure(pxdVFS, scanCtx)
		}

		var induced []IncludeDirective

		for _, input := range sourceInputs {
			induced = append(induced, e.scanner.parsedBucketForInput(input, parsedIncludesCpp, nil)...)
		}

		for _, input := range pxdInputs {
			induced = append(induced, e.scanner.parsedBucketForInput(input, parsedIncludesCpp, nil)...)
		}

		parsed := na.dirs.alloc(len(emitsIncludes) + len(induced))[:0]

		for _, include := range emitsIncludes {
			parsed = append(parsed, IncludeDirective{kind: includeQuoted, target: includeTarget(include.rel().any())})
		}

		parsed = append(parsed, induced...)

		na.dirs.commit(len(parsed))
		parsed = parsed[:len(parsed):len(parsed)]

		objSuf := STR(0)

		if !stmt.CMode && !generatedExplicit {
			objSuf = d.unit.ObjSuf
		}

		env := envVarsVCS

		var sourceFlags []ANY

		if stmt.Native != nil {
			sourceFlags = stmt.Native.Compile.CFlags
		}

		options := d.cythonOptions

		if stmt.Tool != nil {
			options = stmt.Tool.args
		}

		cmdArgs := na.anys.alloc(11 + len(options) + len(stmt.Options) + len(stmt.Directives) + len(d.cythonAddIncl) + len(e.peers.CythonInclude) + len(sourceFlags))[:0]
		legacyTool := stmt.Tool == nil

		if legacyTool {
			cmdArgs = append(cmdArgs, d.tc.Python3)

			if stmt.usesPython2(d) {
				cmdArgs = append(cmdArgs, argSContribToolsCythonPy2CythonPy.any())
			} else {
				cmdArgs = append(cmdArgs, argSContribToolsCythonCythonPy.any())
			}
		} else {
			cmdArgs = append(cmdArgs, 0) // The tool output is bound when this producer is used.
		}

		cmdArgs = append(cmdArgs, options...)
		cmdArgs = d.appendCythonOptions(cmdArgs, ctx.fs, instance.Path, stmt)

		if !stmt.CMode {
			cmdArgs = append(cmdArgs, argCplus.any())
		}

		cmdArgs = append(cmdArgs,
			argIB.any(),
			argIS.any(),
		)

		cmdArgs = appendCythonAddIncl(cmdArgs, d.cythonAddIncl, ctx.inclArgs)
		cmdArgs = appendCythonAddIncl(cmdArgs, e.peers.CythonInclude, ctx.inclArgs)

		cmdArgs = append(cmdArgs,
			srcVFS.any(),
			argDashO.any(),
			generatedVFS.any(),
		)

		cmdArgs = append(cmdArgs, sourceFlags...)

		na.anys.commit(len(cmdArgs))

		cmdArgs = cmdArgs[:len(cmdArgs):len(cmdArgs)]

		outputs := na.vfsList(append([]VFS{generatedVFS}, headerVFS...)...)
		buildInputs := sourceInputs

		if legacyTool {
			buildInputs = na.dedupClosure(p.scriptInputs, [][]VFS{sourceInputs})
		}

		if pxdOK {
			buildInputs = na.dedupClosure(buildInputs, [][]VFS{pxdInputs})
		}

		var textInputs []VFS
		var resources []STR

		if legacyTool {
			textInputs = e.textInputSources(concat(sourceInputs, pxdInputs, p.scriptInputs), len(sourceInputs)+len(pxdInputs))
			resources = usesPython3
		}

		var generated *GeneratedFileInfo

		pe := func() {
			var inputs, roots InputChunks
			var toolRefs []NodeRef

			if legacyTool {
				inputs = na.rootInputList(buildInputs)
			} else {
				// The target tool supplies the induced includes and output name.
				// Graph binding provides the host executable for selected commands.
				tool := e.foreignToolResult(stmt.Tool.dir)

				if tool.LDPath == nil {
					throwFmt("gen: tool %s has no linkable output", stmt.Tool.dir.string())
				}

				bin := *tool.LDPath
				cmdArgs[0] = bin.any()
				toolRefs = na.refList(tool.LDRef)
				generated.GeneratorRefs = toolRefs

				for _, info := range p.infos {
					info.GeneratorRefs = toolRefs
				}

				// A direct tool dependency contributes its executable. Only the
				// source inputs carry the included dependencies of their producers.
				toolInput := na.srcChunk(bin)
				chunks := na.inputs.alloc(1 + len(buildInputs))
				chunks[0] = toolInput
				inputs = appendRootInputRuns(chunks[:1], buildInputs)
				na.inputs.commit(len(inputs))
				inputs = inputs[:len(inputs):len(inputs)]
				roots = inputs[1:]
			}

			e.emitReservedNode(NodeSpec{Node: Node{Platform: instance.Platform,
				Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(cmdArgs),
					Env: env}),
				Env: env, Inputs: inputs, Outputs: outputs,
				KV:             &cythonCppKV,
				Resources:      resources,
				ForeignDepRefs: toolRefs}, input: InputSpec{roots: roots, text: textInputs},
			}, cyRef)
		}

		pending := e.pendingEmit(pe)

		for _, output := range outputs {
			e.scanner.inheritInducedIncludes(output, nil, sourceInputs)
		}

		generated = e.register(GeneratedFileSpec{
			OutputPath:     generatedVFS,
			BuildInputs:    buildInputs,
			ProducerRef:    cyRef,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: parsed},
			OnUse:          pending,
		})

		for _, info := range p.infos {
			rare := info.rareFields()

			rare.OnUse = pending
			rare.BuildInputs = buildInputs
		}

		meta := SrcMeta{Prio: stmtPrioDefault}

		if stmt.Native != nil {
			meta = *stmt.Native
		}

		meta.Source = generatedVFS.any()
		meta.Compile = CompileSpec{ObjSuf: objSuf}
		e.enqueueSrc(meta)
	}
}

func (scanner *IncludeScanner) cythonPyxLangClosure(src VFS, cfg *ScanContext) []VFS {
	sc := scanner.getFileScanCtx(src, cfg, scanDomainCython, scanner.parsers.registry.defaultParser)

	defer scanner.putScanCtx(sc)

	seen := make(map[VFS]struct{})

	var out []VFS

	var visit func(v VFS)

	visit = func(v VFS) {
		if _, ok := seen[v]; ok {
			return
		}

		seen[v] = struct{}{}
		out = append(out, v)

		children := sc.resolvedChildren(v)

		scanner.reportDiagnostics(children.Diagnostics)

		for _, ch := range children.Paths {
			if isCythonLangFile(ch.relString()) {
				visit(ch)

				continue
			}
		}
	}

	visit(src)

	return out
}

func isCythonLangFile(rel string) bool {
	return strings.HasSuffix(rel, ".pyx") || strings.HasSuffix(rel, ".pxd") || strings.HasSuffix(rel, ".pxi") || strings.HasSuffix(rel, ".py")
}

func cythonCppInducedInputs(cMode, py2 bool) (toolInputs, emittedInputs []VFS) {
	script, outputIncludes, embedded := contribToolsCythonCythonPy, py3CythonOutputIncludes, py3CythonEmbeddedFiles

	if py2 {
		script, outputIncludes, embedded = contribToolsCythonPy2CythonPy, py2CythonOutputIncludes, py2CythonEmbeddedFiles
	}

	cache := &cythonInducedInputs[btoi(cMode)][btoi(py2)]

	if cache.built {
		return cache.tool, cache.emitted
	}

	toolInputs = []VFS{script}
	emittedInputs = nil

	for i, v := range outputIncludes {
		if i == 1 && cMode {
			continue
		}

		emittedInputs = append(emittedInputs, v)
	}

	for _, rel := range embedded {
		v := source(rel)

		toolInputs = append(toolInputs, v)
		emittedInputs = append(emittedInputs, v)
	}

	*cache = cythonInducedInputsEntry{tool: toolInputs, emitted: emittedInputs, built: true}

	return toolInputs, emittedInputs
}

type cythonInducedInputsEntry struct {
	tool, emitted []VFS
	built         bool
}

func btoi(b bool) int {
	if b {
		return 1
	}

	return 0
}

func resolveCythonPxd(ctx *GenCtx, instance ModuleInstance, pxdRel string) (VFS, bool) {
	if pxdRel == "" {
		return 0, false
	}

	if ctx.fs.isFile(instance.Path.rel(), pxdRel) {
		return sourceJoined(instance.Path.relString(), pxdRel), true
	}

	return 0, false
}

func appendCythonAddIncl(cmdArgs []ANY, addIncl []VFS, memo InclArgMemo) []ANY {
	for _, path := range addIncl {
		cmdArgs = append(cmdArgs, memo.arg(path).any())
	}

	return cmdArgs
}

func (stmt *CythonStmt) usesPython2(d *ModuleData) bool {
	return d.usePython2 || stmt.Native != nil && !d.usePython3 && !stmt.Python3
}

func cythonOutExt(cMode bool) string {
	if cMode {
		return ".c"
	}

	return ".cpp"
}

func (d *ModuleData) appendCythonOptions(args []ANY, fs *Tree, module VFS, stmt *CythonStmt) []ANY {
	args = appendInternAnys(args, stmt.Options)

	if stmt.InitialPath {
		rel := d.cythonRootRelArcSrc(fs, module, stmt.Src)

		args = append(args, internAny("-X"), internV("set_initial_path=", rel).any())
	}

	return appendInternAnys(args, stmt.Directives)
}

func (d *ModuleData) cythonRootRelArcSrc(fs *Tree, module VFS, src string) string {
	if rooted, ok := moduleRootedVFS(module.relString(), src); ok {
		return rooted.relString()
	}

	if fs.isFile(module.rel(), src) {
		return sourceJoinClean(module.relString(), src).relString()
	}

	for _, dir := range d.srcDirs {
		if dir != module && dir.isSource() && fs.isFile(dir.rel(), src) {
			return sourceJoinClean(dir.relString(), src).relString()
		}
	}

	if fs.isFile(srcRootRel, src) {
		return sourceClean(src).relString()
	}

	return src
}
