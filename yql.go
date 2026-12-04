package main

import (
	"path"
	"strings"
)

var (
	strYqlPrebuiltFinalize     = internStr("_YQL_PREBUILT_FINALIZE")
	strYqlInternalizedFinalize = internStr("_YQL_INTERNALIZED_SOURCE_FINALIZE")
	strYqlPythonSourceFinalize = internStr("_YQL_PYTHON_UDF_SOURCE_FINALIZE")
	strYqlAddUdfDepsContrib    = internStr("_ADD_YQL_UDF_DEPS_CONTRIB")
	strYqlPrebuiltToolCmd      = internStr("$_YQL_PREBUILT_TOOL_CMD")
	strYqlPrebuiltPythonKind   = internStr("PYTHON_UDF")
	yqlPythonUdfABI            = UnknownStmt{Name: tokYqlAbiVersion, Raw: tokYqlAbiVersion.str(), Args: internAnys([]string{"2", "45", "0"})}
	envYqlSourceSrcs           = internEnv("_YQL_SOURCE_SRCS")
	envYqlSourcePeers          = internEnv("_YQL_SOURCE_PEERS")
	envYqlSourceSuppressions   = internEnv("_YQL_SOURCE_SUPPRESSIONS")
	envYqlProgramLinkCmd       = internEnv("_YQL_PROGRAM_LINK_CMD")
	envYqlUdfLinkCmd           = internEnv("YQL_UDF_LINK_CMD")
	envYqlStaticPrebuiltPath   = internEnv("_YQL_STATIC_PREBUILT_PATH")
)

func (c *Conf) yqlFatModule(declaration *ModuleStmt) *confModule {
	if declaration != nil && declaration.Name == tokYqlInternalizedLibraryFat {
		return c.module(multimoduleOwner(declaration), "")
	}

	return nil
}

func setupYqlModule(d *ModuleData, name TOK, env Environment, conf *Conf) {
	d.yqlPrebuiltTool = name == tokYqlPrebuiltTool

	if name == tokYqlPrebuiltProgram || name == tokYqlUdfContrib || isYqlPythonUdfModule(name) ||
		name == tokYqlInternalizedLibrary || name == tokYqlInternalizedLibraryFat {
		d.yqlConfigEpilogue = conf.moduleProperty(d.confModule, moduleEpilogue)
	}

	setupYqlUdfModule(d, name, env)

	if name != tokYqlLibrary && !isYqlUdfStaticModule(name) {
		return
	}

	if name == tokYqlLibrary {
		variant := "stable"

		if d.yqlCurrent {
			variant = "current"
		}

		tag := "YQL_ABI_" + strings.ToUpper(variant)

		d.unit.Type = tokLibrary
		d.unit.Tag = internStr(tag)
		d.unit.HashTag = d.unit.Tag
		d.unit.CCTag = d.unit.Tag
		d.unit.ARPrefix = "yql-abi-" + variant + "-"
		d.unit.ObjectSuffixStem = "abi_" + variant
		d.unit.GlobalARTag = internStr(tag + "_GLOBAL")
		d.cxxFlagsVar = append(d.cxxFlagsVar, internArg("-DUSE_"+strings.ToUpper(variant)+"_UDF_ABI_VERSION").any())
		env.setString(envMODULE_TAG, tag)
	} else if d.yqlCurrent {
		d.unit.Tag = strYqlUdfStaticCurrent
		d.unit.HashTag = d.unit.Tag
		d.unit.ARPrefix = "yql-abi-current-"
		d.unit.ObjectSuffixStem = "udfs.abi_current"
		d.cxxFlagsVar = append(d.cxxFlagsVar, argDuseCurrentUdfAbiVersion.any())
	}

	if d.yqlCurrent {
		setYqlCurrentPeers(d, env)
	}
}

func setYqlCurrentPeers(d *ModuleData, env Environment) {
	d.yqlCurrent = true
	env.setString(envYqlAbiPeerdirTag, "YQL_ABI_CURRENT")
	env.setString(envYqlUdfStaticPeerdirTag, "YQL_UDF_STATIC_CURRENT")
}

func finishYqlModule(instance ModuleInstance, env Environment, d *ModuleData) {
	finishYqlUdfModule(instance.Path.relString(), d, env)
}

func (d *ModuleData) collectYqlAlias(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, stmt Stmt, env Environment, onWarn func(Warn), platform *Platform) bool {
	var name STR
	var args []ANY
	var line int

	switch s := stmt.(type) {
	case *SrcsStmt:
		name, args, line = kwSRCS, s.Sources, s.Line
	case *PeerdirStmt:
		if s.Implicit {
			return false
		}

		name, args, line = kwPEERDIR, s.Paths, s.Line
	case *UnknownStmt:
		if s.Name != tokSuppressions {
			return false
		}

		name, args, line = s.Raw, s.Args, s.Line
	default:
		return false
	}

	alias := platform.conf.moduleAlias(d.confModule, name)

	if alias == name {
		return false
	}

	if !dropsMacro(d, modulePath, alias, onWarn) {
		d.callYqlConfig(ctx, modulePath, kind, language, alias, expandStmtTokens(args, env), line, env, onWarn, platform)
	}

	return true
}

func (d *ModuleData) yqlEpilogue(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, onWarn func(Warn), platform *Platform) {
	if d.yqlConfigEpilogue == 0 {
		return
	}

	epilogue := d.yqlConfigEpilogue

	d.yqlConfigEpilogue = 0
	d.callYqlConfig(ctx, modulePath, kind, language, epilogue, nil, 0, env, onWarn, platform)

	if d.yqlConfigEpilogue != 0 {
		return
	}

	d.yqlPythonRegistrations = nil

	command := platform.conf.moduleProperty(d.confModule, moduleCommand).string()

	for _, variable := range [...]ENV{envPrimaryOutputValue, envYqlStaticPrebuiltPath} {
		if input := env.string(variable); input != "" && commandVariableUsage(command, env, variable) == commandVariableActive {
			d.yqlPrebuiltInput = copyFileOutputVFS(modulePath, input)

			return
		}
	}
}

func (d *ModuleData) callYqlConfig(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, name STR, args []ANY, line int, env Environment, onWarn func(Warn), platform *Platform) {
	conf := platform.conf
	interpreting := d.interpreting

	d.interpreting = true

	defer func() { d.interpreting = interpreting }()

	collect := func(name STR, args []ANY) {
		var scratch [1]Stmt

		stmts := appendMacroCallStmts(scratch[:0], name, args, args, line, func(format string, a ...any) {
			throwFmt("%s: %s: "+format, append([]any{modulePath, name.string()}, a...)...)
		})

		markImplicitPeers(stmts)
		collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
	}

	var run func(STR, []ANY)

	run = func(name STR, args []ANY) {
		switch name {
		case strYqlPrebuiltFinalize:
			python := env.is(envYqlPrebuiltKind, strYqlPrebuiltPythonKind)

			if python && !interpreting {
				// Configure the selected body before applying PEERDIR variables.
				// The plugin runs after the Python registration statements.
				d.yqlConfigEpilogue = name

				return
			}

			program := env.string(envYqlPrebuiltKind) == "PROGRAM"

			if resource := env.str(envYqlPrebuiltResourceID); resource != strEmpty && resource != strNone {
				instance := ModuleInstance{Path: parseModulePathVFS(modulePath), Kind: kind, Language: language, Platform: platform}
				prebuilt := internStr(path.Base(yqlPrebuiltOutput(instance, d).relString()) + ".prebuilt")

				collect(strFromSandbox, []ANY{kwFILE.any(), resource.any(), kwRENAME.any(), kwRESOURCE.any(), kwOUT_NOAUTO.any(), prebuilt.any(), kwEXECUTABLE.any()})
				env.setVFS(envPrimaryOutputValue, copyFileOutputVFS(modulePath, prebuilt.string()))

				link := envYqlUdfLinkCmd

				if program {
					link = envYqlProgramLinkCmd
				}

				env.setStringID(link, strYqlPrebuiltToolCmd)

				return
			}

			if python {
				run(strYqlPythonSourceFinalize, nil)
			}

			if !program {
				run(strYqlAddUdfDepsContrib, nil)
			}

			run(tokSuppressions.str(), ctx.varWords(env.str(envYqlSourceSuppressions)))
			collect(kwSRCS, ctx.varWords(env.str(envYqlSourceSrcs)))
			collectStmts(ctx, modulePath, kind, language, []Stmt{&PeerdirStmt{Paths: ctx.varWords(env.str(envYqlSourcePeers)), Implicit: python}}, env, d, onWarn, platform)
		case strYqlInternalizedFinalize:
			collect(kwSRCS, ctx.varWords(env.str(envYqlSourceSrcs)))
			collect(kwPEERDIR, ctx.varWords(env.str(envYqlSourcePeers)))
		case strYqlPythonSourceFinalize:
			setup := internStr("_MAKE_YQL_PYTHON_UDF")

			if env.string(envYqlPrebuiltPythonVersion) == "3" {
				setup = internStr("_MAKE_YQL_PYTHON3_UDF")
			}

			d.callConfMacro(ctx, modulePath, kind, language, UnknownStmt{Raw: setup}, env, onWarn, platform)
			applyVarsAsMacros(ctx, modulePath, kind, language, env, d, onWarn, platform)

			if registrations := d.yqlPythonRegistrations; registrations != nil {
				for _, registration := range registrations.items {
					d.callConfMacro(ctx, modulePath, kind, language, yqlPythonUdfABI, env, onWarn, platform)
					registration.apply(modulePath, d, env, onWarn)
				}
			}
		case strAssert:
			assertMacro(modulePath, args, env, onWarn)
		case tokSuppressions.str():
			if yqlSourceSuppressions(modulePath, args, env, onWarn) {
				collect(kwGLOBAL_SRCS, args)
			}
		default:
			if macro := conf.alias(name); macro != nil && stmtKindOf(name) == 0 && !baseMacro(name) && !dirStatement(name) && !handledMacroTokens[internTokMaybeSTR(name)] {
				conf.macroCalls(macro, UnknownStmt{Raw: name, Args: args, Line: line}, env, &d.confMacroDepth, onWarn, modulePath, run)
				conf.setGuard(env, macro, &d.setVars)
			} else {
				collect(name, args)
			}
		}
	}

	run(conf.program.specializeCall(name, args), args)
}

func yqlSourceSuppressions(modulePath string, args []ANY, env Environment, onWarn func(Warn)) bool {
	switch env.string(envSANITIZER_TYPE) {
	case "leak", "address", "thread", "undefined":
	default:
		return false
	}

	for _, arg := range args {
		switch path.Base(arg.string()) {
		case "asan.supp", "tsan.supp", "lsan.supp", "ubsan.supp":
		default:
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Invalid suppression filename: " + arg.string() + " (any of the following is expected: ('asan.supp', 'tsan.supp', 'lsan.supp', 'ubsan.supp'))"})

			return false
		}
	}

	return len(args) != 0
}

func yqlPrebuiltOutput(instance ModuleInstance, d *ModuleData) VFS {
	name := prebuiltProgramName(instance, d.moduleStmt)

	if d.yqlUdfShared {
		name = dllOutputName(instance, d.moduleStmt)
	}

	return lDOutputPath(instance, name)
}

func (e *EmitContext) genYqlPrebuiltTool() *ModuleEmitResult {
	if strings.Contains(e.d.primaryOutput, "${") {
		throwFmt("gen: %s: YQL_PREBUILT_TOOL requires a resolved PRIMARY_OUTPUT", e.instance.Path.relString())
	}

	globals := e.scriptModuleResources(nil, anyStrings(e.d.peerdirs)...)

	e.emitDeclaredProducers(nil)

	var src VFS

	if e.d.primaryOutput != "" {
		src = e.resolveModuleSourceVFS(internStr(e.d.primaryOutput).any(), e.d.srcDirs)
	}

	out := lDOutputPath(e.instance, prebuiltProgramName(e.instance, e.d.moduleStmt))

	return e.genYqlPrebuiltCopy(src, out, globals, true)
}

func (e *EmitContext) genYqlPrebuiltCopy(src, out VFS, globals []ResourceDecl, toolchainSbom bool) *ModuleEmitResult {
	ref := e.emitYqlPrebuiltCopy(src, out, toolchainSbom)

	result := &ModuleEmitResult{
		ModuleStmtName: e.d.moduleStmt.Name, LDRef: ref, LDPath: ptr(out),
		ResourceGlobalClosure: globals, TestSuites: e.styleSuites(globals),
	}

	if !e.d.yqlUdfShared {
		result.ARRef, result.ARPath, result.isPROGRAM = ref, ptr(out), true
	}

	e.ctx.memoPut(e.instance, result)

	return result
}

func (e *EmitContext) emitYqlPrebuiltCopy(src, out VFS, toolchainSbom bool) NodeRef {
	ctx, na := e.ctx, e.ctx.na

	var refs []NodeRef

	copyArgs := []string{"copy", out.string()}
	chunks := make(InputChunks, 0, 3)

	if src != 0 {
		if info := e.codegen.use(src); info != nil {
			refs = append(refs, info.ProducerRef)
		}

		copyArgs = []string{"copy", src.string(), out.string()}
		chunks = append(chunks, na.vfsList(src))
	}

	chunks = append(chunks, ctx.scripts[copyFsToolsVFS.rel()])

	if toolchainSbom && sbomActive(ctx, e.instance) {
		if ref, path := pythonToolchainSbomComponent(ctx, e.instance.Platform); ref != nil {
			chunks = append(chunks, na.vfsList(*path))
			refs = append(refs, *ref)
		}
	}

	inputs := na.inputList(chunks[0], chunks[1:]...)

	refs = na.refList(refs...)

	node := Node{
		Platform: e.instance.Platform,
		Cmds:     na.cmdList(e.pythonScriptCmd("fs_tools.py", copyArgs...)),
		Env:      envVarsVCS, KV: &resourcesKV, Outputs: na.vfsList(out), Inputs: inputs, DepRefs: refs, Resources: usesPython3,
	}

	return e.emitModuleNode(NodeSpec{Node: node}, true)
}

func isYqlPythonUdfModule(name TOK) bool {
	switch name {
	case tokYqlPythonUdf, tokYqlPython3Udf, tokPrebuiltYqlPythonUdf, tokPrebuiltYqlPython3Udf:
		return true
	}

	return false
}

func setupYqlUdfModule(d *ModuleData, name TOK, env Environment) {
	python := isYqlPythonUdfModule(name)

	if !python && !((name == tokYqlUdf || name == tokYqlUdfContrib) && d.unit.Type == tokDll) {
		return
	}

	d.yqlUdfShared = true
	d.yqlPythonUdf = python
	d.cxxFlags = append(d.cxxFlags, argDbuildUdf.any())
	d.ldPlugins = append(d.ldPlugins, strYqlEssentialsPublicUdfServiceDropPolicyGlobalsPy.any())
	env.setDefaultString(envYqlUdfExport, "$(S)/yql/essentials/public/udf/udfs_exports.exports")

	if python {
		env.setDefaultString(envYqlPythonUdfExport, "$(S)/yql/essentials/udfs/common/python/python_udf/python_udfs_exports.exports")
	}
}

func finishYqlUdfModule(modulePath string, d *ModuleData, env Environment) {
	if !d.yqlUdfShared {
		return
	}

	d.yqlUdfProbe = !(env.bool(envSANITIZER_TYPE) || env.is(envUSE_ARCADIA_PYTHON, strNo) || env.is(envUdfNoProbe, strYes) ||
		env.is(envMUSL, strYes) || env.is(envCppAnalysisMode, strYes))

	if d.exportsScript == nil && !env.bool(envOS_WINDOWS) {
		id := envYqlUdfExport

		if d.yqlPythonUdf {
			id = envYqlPythonUdfExport
		}

		if exports := env.string(id); exports != "" {
			if rooted, ok := moduleRootedVFS(modulePath, exports); ok {
				exports = rooted.relString()
			}

			d.exportsScript = ptr(internStr(exports).any())
		}
	}
}

type yqlPythonRegistration struct {
	name     string
	resource string
	addLibra bool
	line     int
}

type yqlPythonRegistrations struct {
	items []yqlPythonRegistration
}

func registerYqlPythonUdf(modulePath string, stmt UnknownStmt, d *ModuleData, env Environment, onWarn func(Warn)) {
	registration := yqlPythonRegistration{name: "CustomPython", line: stmt.Line}

	for i := 0; i < len(stmt.Args); i += 2 {
		if i+1 == len(stmt.Args) {
			throwFmt("REGISTER_YQL_PYTHON_UDF: %s requires a value", stmt.Args[i].string())
		}

		value := stmt.Args[i+1].string()

		switch key := stmt.Args[i].string(); key {
		case "NAME":
			registration.name = value
		case "RESOURCE_NAME":
			registration.resource = value
		case "ADD_LIBRA_MODULES":
			registration.addLibra = value == "yes"
		default:
			throwFmt("REGISTER_YQL_PYTHON_UDF: unknown option %s", key)
		}
	}

	name := registration.name

	if name != "Python3" && name != "Python2" && name != "ArcPython2" && !strings.HasPrefix(name, "SystemPython") && !strings.Contains(name, "CustomPython") {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Invalid python UDF module name"})
	}

	if registration.resource == "" {
		registration.resource = name
	}

	if env.is(envYqlPrebuiltKind, strYqlPrebuiltPythonKind) {
		if d.yqlConfigEpilogue != 0 {
			if d.yqlPythonRegistrations == nil {
				d.yqlPythonRegistrations = &yqlPythonRegistrations{}
			}

			items := &d.yqlPythonRegistrations.items
			*items = append(*items, registration)
		}

		return
	}

	d.macroCalls = append(d.macroCalls, yqlPythonUdfABI)
	registration.apply(modulePath, d, env, onWarn)
}

func (r yqlPythonRegistration) apply(modulePath string, d *ModuleData, env Environment, onWarn func(Warn)) {
	if r.addLibra && !env.is(envOPENSOURCE, strEmpty) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Libra modules are not supported in opensource python UDFs"})

		r.addLibra = false
	}

	d.macroPeerdirs = append(d.macroPeerdirs, internAnys([]string{"yql/essentials/udfs/common/python/python_udf", "yql/essentials/public/udf"})...)

	includes := []string{"yql/essentials/udfs/common/python/python_udf/python_udf.h", "yql/essentials/public/udf/udf_registrator.h"}
	flag := "0"

	if r.addLibra {
		flag = "1"
		d.macroPeerdirs = append(d.macroPeerdirs, internAnys([]string{"quality/user_sessions/libra_arc/noyql", "yql/udfs/quality/libra/module"})...)
		includes = append(includes, "yql/udfs/quality/libra/module/module.h")
	}

	flavor := "System"

	if env.is(envUSE_ARCADIA_PYTHON, strYes) {
		flavor = "Arcadia"

		if env.is(envPYTHON3, strYes) {
			d.macroPeerdirs = append(d.macroPeerdirs, internAnys([]string{"library/python/runtime_py3", "yql/essentials/udfs/common/python/main_py3"})...)
		} else {
			dir := env.string(envYqlPythonDir)

			if dir == "" {
				dir = "yql/essentials/udfs/common/python"
			}

			d.macroPeerdirs = append(d.macroPeerdirs, internAnys([]string{"library/python/runtime", path.Join(dir, "main")})...)
		}
	}

	output := r.name + ".yql_python_udf.cpp"

	d.runPython = append(d.runPython, &RunPythonStmt{
		ScriptPath: strBuildScriptsGenYqlPythonUdfPy.any(),
		Args:       internAnys([]string{flavor, r.name, r.resource, output, flag}),
		OUTFiles:   internAnys([]string{output}), OutputIncludes: internAnys(includes), Line: r.line,
		DeclSeq: d.nextDeclSeq(),
	})
}
