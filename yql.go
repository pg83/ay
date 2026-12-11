package main

import (
	"path"
	"strings"
)

func setupYqlModule(d *ModuleData, name TOK, env Environment) {
	d.yqlPrebuiltTool = name == tokYqlPrebuiltTool
	d.yqlStaticPrebuilt = name == tokYqlUdfContrib && d.unit.Type != tokDll
	d.yqlPrebuiltPythonUdf = name == tokPrebuiltYqlPythonUdf || name == tokPrebuiltYqlPython3Udf
	d.yqlPrebuiltAliases = name == tokYqlPrebuiltProgram || name == tokYqlUdfContrib && d.unit.Type == tokDll ||
		name == tokYqlInternalizedLibrary || d.yqlStaticPrebuilt || d.yqlPrebuiltPythonUdf

	setupYqlUdfModule(d, name, env)

	if name != tokYqlLibrary && !isYqlUdfStaticModule(name) {
		return
	}

	if d.alt != 0 {
		d.yqlCurrent = true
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

func yqlEpilogue(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	// .EPILOGUE=_YQL_INTERNALIZED_FAT_EPILOGUE of YQL_INTERNALIZED_LIBRARY_FAT
	// (build/conf/project_specific/yql_udf.conf): the exports of the C ABI are required and
	// an internalized archive keeps no shared RTTI identity for the UBSan vptr checks.
	if d.moduleStmt != nil && d.moduleStmt.Name == tokYqlInternalizedLibraryFat {
		assertMacro(modulePath, internAnys([]string{"_YQL_INTERNALIZED_EXPORTS", "YQL_EXPORT_SYMBOLS", "must", "specify", "the", "library's", "C", "ABI", "exports."}), env, onWarn)
		assertMacro(modulePath, internAnys([]string{"_YQL_FAT_SANITIZER_SUPPORTED", "Internalized", "libraries", "are", "incompatible", "with", "UBSan", "vptr", "checks."}), env, onWarn)
	}

	if !d.yqlPrebuiltAliases {
		return
	}

	instance := ModuleInstance{Path: parseModulePathVFS(modulePath), Kind: kind, Language: language, Platform: platform}

	d.yqlPrebuiltAliases = false

	if d.yqlStaticPrebuilt {
		d.yqlStaticPrebuiltEpilogue(ctx, instance, env, onWarn)

		return
	}

	prefix := env.expand(env.string(envYqlPrebuiltResourcePrefix))

	if prefix == "" {
		prefix = yqlResourcePrefix(env)
	}

	d.yqlPrebuiltResource = selectYqlPrebuiltResource(ctx, instance, env, d, onWarn, strYqlPrebuiltResources, prefix)

	if d.moduleStmt.Name == tokYqlInternalizedLibrary {
		d.yqlInternalizedEpilogue(ctx, instance, env, onWarn)

		return
	}

	if d.yqlPrebuiltResource == "" {
		if d.yqlUdfShared {
			d.peerdirs = append(d.peerdirs, internAnys(yqlUdfImplicitPeers())...)
		}

		if d.yqlPrebuiltPythonUdf {
			d.yqlPythonSourceFinalize(ctx, instance, env, onWarn)
		}

		stmts := []Stmt{}

		if suppressions := yqlSourceWords(env, envYqlSourceSuppressions); len(suppressions) > 0 {
			stmts = append(stmts, &UnknownStmt{Name: tokSuppressions, Raw: tokSuppressions.str(), Args: suppressions})
		}

		collectStmts(ctx, modulePath, instance.Kind, instance.Language, append(stmts,
			&SrcsStmt{Sources: yqlSourceWords(env, envYqlSourceSrcs)},
			&PeerdirStmt{Paths: yqlSourceWords(env, envYqlSourcePeers)},
		), env, d, onWarn, instance.Platform)

		return
	}

	collectStmts(ctx, modulePath, instance.Kind, instance.Language, []Stmt{
		&UnknownStmt{Name: tokNoPlatform, Raw: tokNoPlatform.str()},
		&SetStmt{Name: "NEED_PLATFORM_PEERDIRS", NameEnv: envNeedPlatformPeerdirs, Value: strNo, Plain: true},
		&UnknownStmt{Name: tokDisable, Args: []ANY{strCommonLinkSettings.any()}},
		&UnknownStmt{Name: tokAllocator, Raw: tokAllocator.str(), Args: []ANY{strFAKE.any()}},
	}, env, d, onWarn, instance.Platform)

	prebuilt := path.Base(yqlPrebuiltOutput(instance, d).relString()) + ".prebuilt"

	d.fromSandboxes = append(d.fromSandboxes, &FromSandboxStmt{
		DeclSeq:    d.nextDeclSeq(),
		ResourceId: internStr(d.yqlPrebuiltResource).any(), File: true,
		ArchiveExtraction: ArchiveExtraction{
			Executable: true, Prefix: ".",
			Renames: []ANY{kwRESOURCE.any()}, OUTNoAutoFiles: []ANY{internStr(prebuilt).any()},
		},
	})
}

// _YQL_INTERNALIZED_PREBUILT_EPILOGUE of build/conf/project_specific/yql_udf.conf. With a
// resource, _YQL_INTERNALIZED_PREBUILT_SELECT("yes") checks the sanitizer, fetches the
// archive with FROM_SANDBOX(FILE $Resource RENAME RESOURCE OUT_NOAUTO
// ${REALPRJNAME}.prebuilt.a) and enables _YQL_USE_STATIC_PREBUILT, which turns the .CMD of
// the module, $_YQL_STATIC_LINK_CMD, into the copy of that archive; without one,
// _YQL_INTERNALIZED_SOURCE_FINALIZE (build/plugins/yql_prebuilt.py) restores the sources and
// the peers the aliases of SRCS and PEERDIR set aside.
func (d *ModuleData) yqlInternalizedEpilogue(ctx *GenCtx, instance ModuleInstance, env Environment, onWarn func(Warn)) {
	modulePath := instance.Path.relString()

	if d.yqlPrebuiltResource == "" {
		collectStmts(ctx, modulePath, instance.Kind, instance.Language, []Stmt{
			&SrcsStmt{Sources: yqlSourceWords(env, envYqlSourceSrcs)},
			&PeerdirStmt{Paths: yqlSourceWords(env, envYqlSourcePeers)},
		}, env, d, onWarn, instance.Platform)

		return
	}

	assertMacro(modulePath, internAnys([]string{"_YQL_FAT_SANITIZER_SUPPORTED", "Internalized", "archives", "are", "incompatible", "with",
		"UBSan", "vptr", "checks.", "Set", "the", "UBSAN", "resource", "to", "None", "to", "build", "from", "sources."}), env, onWarn)

	name := env.expand(env.string(envREALPRJNAME))
	prebuilt := name + ".prebuilt.a"

	d.fromSandboxes = append(d.fromSandboxes, &FromSandboxStmt{
		DeclSeq:    d.nextDeclSeq(),
		ResourceId: internStr(d.yqlPrebuiltResource).any(), File: true,
		ArchiveExtraction: ArchiveExtraction{
			Prefix:  ".",
			Renames: []ANY{kwRESOURCE.any()}, OUTNoAutoFiles: []ANY{internStr(prebuilt).any()},
		},
	})

	path, use := internEnv("_YQL_STATIC_PREBUILT_PATH"), internEnv("_YQL_USE_STATIC_PREBUILT")

	env.setString(path, "${BINDIR}/"+prebuilt)
	instance.Platform.conf.set(env, path, &d.setVars)
	env.setBool(use, true)
	instance.Platform.conf.set(env, use, &d.setVars)
}

// The conditions of build/conf/project_specific/yql_udf.conf that set _YQL_SELECTED_RESOURCE
// and _YQL_HAVE_PLATFORM_RESOURCE: the resource of the sanitizer in use, the RELWITHDEBINFO
// one over the default when the build type asks for it, none for OPENSOURCE,
// BUILD_YQL_FROM_SOURCES or a "None" value, and only on Linux x86-64 outside the analysis
// mode. The prefix is ${toupper:REALPRJNAME}_RESOURCE.
// The archive of YQL_INTERNALIZED_LIBRARY with a resource: its .CMD, $_YQL_STATIC_LINK_CMD,
// is $_YQL_STATIC_PREBUILT_CMD once _YQL_USE_STATIC_PREBUILT is on, the copy of the fetched
// archive to $TARGET, rendered from the configuration by the command engine.
func (e *EmitContext) genYqlInternalizedArchive(archiveName string, globals []ResourceDecl) *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	text := instance.Platform.conf.moduleCommand(d.confModule)

	if text == "" {
		throwFmt("gen: %s: module %s has no .CMD", instance.Path.relString(), d.moduleStmt.Name.string())
	}

	target := buildJoined(instance.Path.relString(), e.arName(instance.Path.relString(), d.unit.ARPrefix, archiveName))
	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings = arena
		ev.locals = nil

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, d.moduleStmt.Name.str())

	targets := [1]ANY{target.any()}

	ev.locals = []confMacroBinding{{name: strTARGET, values: targets[:], bound: true}}
	ev.renderModuleCommand(e, internStr(text))

	ref := ev.emitNode(e, target)

	// EXTRALIBS of the module are its global link flags (OBJADDE_LIB_GLOBAL) whichever
	// command makes the archive, so the copy of a prebuilt archive passes them on to the link
	// of a consumer (EXTRALIBS(-lutil) of yt/yql/purecalc/io_specs/mkql/abi keeps the system
	// library the prebuilt archive needs).
	result := &ModuleEmitResult{
		ModuleStmtName: d.moduleStmt.Name, ARRef: ref, ARPath: ptr(target), LDRef: ref, LDPath: ptr(target),
		ResourceGlobalClosure: globals, TestSuites: e.styleSuites(globals), ObjAddLibsGlobal: d.objAddLibsGlobal,
	}

	ctx.memoPut(instance, result)

	return result
}

// The .ALIASES of a prebuilt YQL module (build/conf/project_specific/yql_udf.conf) send
// SRCS, PEERDIR and SUPPRESSIONS to the _YQL_PREBUILT_* macros, which append their arguments
// to the _YQL_SOURCE_* variables its epilogue restores when no resource is used. The
// configuration names the macro, so it runs from there; reports whether it did.
func (d *ModuleData) yqlAliasExpanded(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, macro STR, args []ANY, line int, env Environment, onWarn func(Warn), platform *Platform) bool {
	name := platform.conf.moduleAlias(d.confModule, macro)

	if name == macro || platform.conf.alias(name) == nil {
		return false
	}

	expandConfMacro(ctx, modulePath, kind, language, UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args, Line: line}, false, env, d, onWarn, platform)

	return true
}

// The values the aliases of a prebuilt YQL module set aside for its epilogue
// (_YQL_PREBUILT_SRCS, _YQL_PREBUILT_PEERDIR and _YQL_PREBUILT_SUPPRESSIONS of
// build/conf/project_specific/yql_udf.conf append to them).
func yqlSourceWords(env Environment, variable ENV) []ANY {
	return internAnys(strings.Fields(env.expand(env.string(variable))))
}

// _YQL_PREBUILT_EPILOGUE (build/conf/project_specific/yql_udf.conf): the resource prefix is
// _YQL_PREBUILT_RESOURCE_PREFIX, which DEFAULTs to ${toupper:REALPRJNAME}_RESOURCE, and
// _YQL_PREBUILT_RESOURCES assigns the _YQL_RESOURCE_* variables of the module from
// ${Prefix}_*. Its body runs here, so the conditions of the configuration above the macro
// choose the resource of the sanitizer or build type in use into _YQL_SELECTED_RESOURCE and
// tell in _YQL_HAVE_PLATFORM_RESOURCE whether the platform has one, the pair
// _YQL_PREBUILT_SELECT takes.
func selectYqlPrebuiltResource(ctx *GenCtx, instance ModuleInstance, env Environment, d *ModuleData, onWarn func(Warn), resources STR, prefix string) string {
	modulePath := instance.Path.relString()
	conf := instance.Platform.conf
	macro := conf.alias(resources)

	if macro == nil {
		throwFmt("%s: the configuration has no macro %s", modulePath, resources.string())
	}

	call := UnknownStmt{Name: internTokMaybeSTR(resources), Raw: resources, Args: []ANY{internStr(prefix).any()}}

	conf.macroCalls(macro, call, env, &d.confMacroDepth, onWarn, modulePath, func(callee STR, args []ANY) {
		stmts := appendMacroCallStmts(nil, callee, args, args, 0, func(format string, a ...any) {
			throwFmt("%s: %s: "+format, append([]any{macro.file, callee.string()}, a...)...)
		})

		collectStmts(ctx, modulePath, instance.Kind, instance.Language, stmts, env, d, onWarn, instance.Platform)
	})

	if env.expand(env.string(envYqlHavePlatformResource)) != "yes" {
		return ""
	}

	return env.expand(env.string(envYqlSelectedResource))
}

// A registration REGISTER_YQL_PYTHON_UDF recorded for the source fallback of a prebuilt
// Python UDF module.
type YqlPythonRegistration struct {
	name     string
	resource string
	libra    string
	line     int
}

// _YQL_PYTHON_UDF_SOURCE_FINALIZE (build/plugins/yql_python_udf.py): the sources of a
// prebuilt Python UDF module need the python of its version (_MAKE_YQL_PYTHON_UDF or
// _MAKE_YQL_PYTHON3_UDF of build/conf/project_specific/yql_udf.conf) and the registrations
// the module recorded.
func (d *ModuleData) yqlPythonSourceFinalize(ctx *GenCtx, instance ModuleInstance, env Environment, onWarn func(Warn)) {
	modulePath := instance.Path.relString()
	macro := strMakeYqlPythonUdf

	if env.expand(env.string(envYqlPrebuiltPythonVersion)) == "3" {
		macro = strMakeYqlPython3Udf
	}

	expandConfMacro(ctx, modulePath, instance.Kind, instance.Language, UnknownStmt{
		Name: internTokMaybeSTR(macro), Raw: macro,
	}, false, env, d, onWarn, instance.Platform)

	registrations := d.yqlPythonRegistrations
	d.yqlPrebuiltPythonUdf = false

	for _, registration := range registrations {
		registerYqlPythonUdf(ctx.fs, modulePath, UnknownStmt{
			Name: tokRegisterYqlPythonUdf, Raw: tokRegisterYqlPythonUdf.str(), Line: registration.line,
			Args: internAnys([]string{"NAME", registration.name, "RESOURCE_NAME", registration.resource, "ADD_LIBRA_MODULES", registration.libra}),
		}, d, env, onWarn)
	}
}

// The default resource prefix of the YQL epilogues, ${toupper:REALPRJNAME}_RESOURCE.
func yqlResourcePrefix(env Environment) string {
	return strings.ToUpper(env.expand(env.string(envREALPRJNAME))) + "_RESOURCE"
}

// _YQL_STATIC_PREBUILT_EPILOGUE (build/conf/project_specific/yql_udf.conf) of the static
// modules of YQL_UDF_CONTRIB: their resources are the ${Prefix}_*_STATIC ones, UBSan rejects
// a cached archive, and _YQL_STATIC_PREBUILT_SELECT either fetches
// ${REALPRJNAME}.prebuilt.a with the peer, the entry point and the cached registrator of
// such an archive, or restores the sources and the peers the aliases set aside. The macro
// runs from the configuration, so its statements are the ones ymake executes.
func (d *ModuleData) yqlStaticPrebuiltEpilogue(ctx *GenCtx, instance ModuleInstance, env Environment, onWarn func(Warn)) {
	modulePath := instance.Path.relString()
	d.yqlPrebuiltResource = selectYqlPrebuiltResource(ctx, instance, env, d, onWarn, strYqlStaticPrebuiltResources, yqlResourcePrefix(env))

	assertMacro(modulePath, append([]ANY{strYqlStaticUbsanResourceSupported.any()}, internAnys(strings.Fields(
		"UBSan is incompatible with internalized UDF archives. Set the UDF UBSAN_STATIC resource to None to build from sources."))...), env, onWarn)

	args := []ANY{
		internStr(env.expand(env.string(envYqlHavePlatformResource))).any(),
		internStr(env.expand(env.string(envYqlSelectedResource))).any(),
	}

	expandConfMacro(ctx, modulePath, instance.Kind, instance.Language, UnknownStmt{
		Name: internTokMaybeSTR(strYqlStaticPrebuiltSelect), Raw: strYqlStaticPrebuiltSelect, Args: args,
	}, false, env, d, onWarn, instance.Platform)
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
	ctx, d, na := e.ctx, e.d, e.ctx.na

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

	ref := e.emitModuleNode(NodeSpec{Node: node}, true)

	result := &ModuleEmitResult{
		ModuleStmtName: d.moduleStmt.Name, LDRef: ref, LDPath: ptr(out),
		ResourceGlobalClosure: globals, TestSuites: e.styleSuites(globals),
	}

	if !d.yqlUdfShared {
		result.ARRef, result.ARPath, result.isPROGRAM = ref, ptr(out), true
	}

	ctx.memoPut(e.instance, result)

	return result
}

// YQL_PYTHON_UDF, YQL_PYTHON3_UDF and their PREBUILT_ counterparts of
// build/conf/project_specific/yql_udf.conf: a shared Python UDF module.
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
	d.usePython3 = name == tokYqlPython3Udf || name == tokPrebuiltYqlPython3Udf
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

func registerYqlPythonUdf(fs *Tree, modulePath string, stmt UnknownStmt, d *ModuleData, env Environment, onWarn func(Warn)) {
	name, resource, libra := "CustomPython", "", "no"
	queue := d.yqlPrebuiltPythonUdf

	for i := 0; i < len(stmt.Args); i += 2 {
		if i+1 == len(stmt.Args) {
			throwFmt("REGISTER_YQL_PYTHON_UDF: %s requires a value", stmt.Args[i].string())
		}

		value := stmt.Args[i+1].string()

		switch key := stmt.Args[i].string(); key {
		case "NAME":
			name = value
		case "RESOURCE_NAME":
			resource = value
		case "ADD_LIBRA_MODULES":
			libra = value
		default:
			throwFmt("REGISTER_YQL_PYTHON_UDF: unknown option %s", key)
		}
	}

	if name != "Python3" && name != "Python2" && name != "ArcPython2" && !strings.HasPrefix(name, "SystemPython") && !strings.Contains(name, "CustomPython") {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Invalid python UDF module name"})
	}

	if resource == "" {
		resource = name
	}

	// REGISTER_YQL_PYTHON_UDF (build/plugins/yql_python_udf.py): a module whose
	// _YQL_PREBUILT_KIND is PYTHON_UDF records the registration in
	// _YQL_PYTHON_REGISTRATIONS, and _YQL_PYTHON_UDF_SOURCE_FINALIZE replays them when the
	// epilogue falls back to the sources.
	if queue {
		d.yqlPythonRegistrations = append(d.yqlPythonRegistrations, YqlPythonRegistration{name: name, resource: resource, libra: libra, line: stmt.Line})

		return
	}

	addLibra := libra == "yes"

	if addLibra && !env.is(envOPENSOURCE, strEmpty) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Libra modules are not supported in opensource python UDFs"})

		addLibra = false
	}

	d.macroCalls = append(d.macroCalls, UnknownStmt{Name: tokYqlAbiVersion, Raw: tokYqlAbiVersion.str(), Args: internAnys([]string{"2", "45", "0"})})
	d.macroPeerdirs = append(d.macroPeerdirs, internAnys([]string{"yql/essentials/udfs/common/python/python_udf", "yql/essentials/public/udf"})...)

	includes := []string{"yql/essentials/udfs/common/python/python_udf/python_udf.h", "yql/essentials/public/udf/udf_registrator.h"}
	flag := "0"

	if addLibra {
		flag = "1"
		d.macroPeerdirs = append(d.macroPeerdirs, internAnys([]string{"quality/user_sessions/libra_arc/noyql", "yql/udfs/quality/libra/module"})...)
		includes = append(includes, "yql/udfs/quality/libra/module/module.h")
	}

	flavor := "System"

	// register_python_udf (build/plugins/yql_python_udf.py) reads the two variables as
	// strings: only "yes" selects the Arcadia python and its runtime.
	if env.is(envUSE_ARCADIA_PYTHON, strYes) {
		flavor = "Arcadia"

		dir := env.string(envYqlPythonDir)

		if dir == "" {
			dir = "yql/essentials/udfs/common/python"
		}

		peers := []string{"library/python/runtime", path.Join(dir, "main")}

		if env.is(envPYTHON3, strYes) {
			peers = []string{"library/python/runtime_py3", "yql/essentials/udfs/common/python/main_py3"}
		}

		d.macroPeerdirs = append(d.macroPeerdirs, internAnys(peers)...)
	}

	output := name + ".yql_python_udf.cpp"

	d.runPython = append(d.runPython, &RunPythonStmt{
		ScriptPath: strBuildScriptsGenYqlPythonUdfPy.any(),
		Args:       internAnys([]string{flavor, name, resource, output, flag}),
		OUTFiles:   internAnys([]string{output}), OutputIncludes: internAnys(includes), Line: stmt.Line,
		DeclSeq: d.nextDeclSeq(),
	})
}

// YQL_INTERNALIZED_LIBRARY_FAT (build/conf/project_specific/yql_udf.conf) is a FAT_OBJECT
// whose .CMD, $LINK_FAT_OBJECT, the module replaces while _YQL_INTERNALIZE_LIBRARY_DIRECT is
// on: internalize_library.py archives the objects of the module ($AUTO_INPUT), the global
// sources of its closure ($_LD_LINK_FAT_SRCS_GLOBALS_NO_WA, the .a and .o of SRCS_GLOBAL)
// and the archives of its peers ($PEERS) into ${output;suf=_internalized.a:REALPRJNAME},
// with $TARGET as an alias, keeping the C ABI symbols YQL_EXPORT_SYMBOLS names in
// $_YQL_INTERNALIZED_EXPORTS. The command is rendered from the configuration.
//
// A module that does not build from its peers (.PEERDIR_POLICY=as_include) gets neither
// $PEERS nor $SRCS_GLOBAL (TModuleRestorer::UpdateLocalVarsFromModule,
// devtools/ymake/module_restorer.cpp, fills them only for a module that uses its peers) and
// is a static library its consumers link with its peers.
func (e *EmitContext) genYqlInternalizedFat(archiveName string, local CollectedObjs,
	peerArchiveRefs []NodeRef, peerArchivePaths []VFS, peerGlobalRefs []NodeRef, peerGlobalPaths []VFS,
	globalRefs []NodeRef, globalOutputs []VFS, globals []ResourceDecl, library *ModuleEmitResult) *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	text := instance.Platform.conf.moduleCommand(d.confModule)
	usesPeers := d.conf.moduleUsesPeers(d.confModule)
	ownGlobalRefs, ownGlobalOutputs, closureGlobals := globalRefs, globalOutputs, e.moduleGlobals

	if !usesPeers {
		peerArchiveRefs, peerArchivePaths, peerGlobalRefs, peerGlobalPaths = nil, nil, nil, nil
		globalRefs, globalOutputs, closureGlobals = nil, nil, nil
	}

	if text == "" {
		throwFmt("gen: %s: module %s has no .CMD", instance.Path.relString(), d.moduleStmt.Name.string())
	}

	target := buildJoined(instance.Path.relString(), e.arName(instance.Path.relString(), d.unit.ARPrefix, archiveName))
	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings = arena
		ev.locals = nil

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, d.moduleStmt.Name.str())

	targets := [1]ANY{target.any()}
	auto := make([]ANY, 0, len(local.outs))

	for _, out := range local.outs {
		auto = append(auto, out.any())
	}

	srcsGlobal := make([]ANY, 0, len(globalOutputs)+len(peerGlobalPaths)+len(closureGlobals))

	for _, out := range concat(globalOutputs, peerGlobalPaths, closureGlobals) {
		srcsGlobal = append(srcsGlobal, out.any())
	}

	peerArgs := make([]ANY, 0, len(peerArchivePaths))

	for _, peer := range peerArchivePaths {
		peerArgs = append(peerArgs, peer.any())
	}

	// The objects, the global archives and the peer archives the command names are its
	// inputs, as the module structure makes them in ymake.
	ev.peers = concat(local.outs, globalOutputs, peerGlobalPaths, peerArchivePaths, closureGlobals)
	ev.locals = []confMacroBinding{
		{name: strTARGET, values: targets[:], bound: true},
		{name: strAutoInput, values: auto, bound: true},
		{name: strSrcsGlobal, values: srcsGlobal, bound: true},
		{name: strPeers, values: peerArgs, bound: true},
	}

	ev.renderModuleCommand(e, internStr(text))

	node, toolRefs := ev.node(e, target)

	node.DepRefs = ctx.na.refList(dedupRefs(concat(local.refs, globalRefs, peerGlobalRefs, peerArchiveRefs))...)
	node.input.link = true

	buildDeps := ctx.na.refList(node.DepRefs...)
	ref := e.emitNode(node)

	e.codegen.moduleBuildDeps.put(ref, buildDeps)

	for i, out := range node.Outputs {
		spec := GeneratedFileSpec{OutputPath: out, ProducerRef: ref, GeneratorRefs: toolRefs}

		if i > 0 {
			spec.ProducerMainOut = node.Outputs[0]
		}

		e.register(spec)
	}

	// TModule::ImportPeerdirPolicy (devtools/ymake/module_state.cpp) lets a module take only
	// a static library or a proxy library as a peer, so a module that builds from its peers is
	// not a library anyone can PEERDIR, and it does not pass its peers.
	result := &ModuleEmitResult{
		ModuleStmtName: d.moduleStmt.Name, ResourceGlobalClosure: globals, TestSuites: e.styleSuites(globals), isPROGRAM: usesPeers,
	}

	if !usesPeers {
		result = library
		result.GlobalObjectRefs, result.GlobalObjectPaths = ownGlobalRefs, ownGlobalOutputs
	}

	result.ARRef, result.ARPath, result.LDRef, result.LDPath, result.ArchiveFile = ref, ptr(target), ref, ptr(target), target

	ctx.memoPut(instance, result)

	return result
}
