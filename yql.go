package main

import (
	"path"
	"strings"
)

type yqlPrebuiltSources struct {
	srcs          []ANY
	peers         []ANY
	registrations []yqlPythonRegistration
}

var (
	strYqlPrebuiltPythonKind = internStr("PYTHON_UDF")
	yqlPythonUdfABI          = UnknownStmt{Name: tokYqlAbiVersion, Raw: tokYqlAbiVersion.str(), Args: internAnys([]string{"2", "45", "0"})}
)

func setupYqlModule(d *ModuleData, name TOK, env Environment) {
	d.yqlPrebuiltTool = name == tokYqlPrebuiltTool

	if name == tokYqlPrebuiltProgram || name == tokYqlUdfContrib && d.unit.Type == tokDll ||
		name == tokPrebuiltYqlPythonUdf || name == tokPrebuiltYqlPython3Udf {
		d.yqlPrebuilt = &yqlPrebuiltSources{}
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

func yqlEpilogue(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	sources := d.yqlPrebuilt

	d.yqlPrebuilt = nil

	if d.yqlPythonUdf {
		d.callConfMacro(ctx, modulePath, kind, language, UnknownStmt{Raw: internStr("_YQL_PREBUILT_EPILOGUE")}, env, onWarn, platform)

		if !env.is(envYqlPrebuiltResourceID, strNone) {
			d.yqlPrebuiltResource = env.string(envYqlPrebuiltResourceID)
		}
	} else {
		d.yqlPrebuiltResource = selectYqlPrebuiltResource(modulePath, env, d)
	}

	if d.yqlPrebuiltResource == "" {
		if d.yqlPythonUdf && env.is(envYqlPrebuiltKind, strYqlPrebuiltPythonKind) {
			setup := internStr("_MAKE_YQL_PYTHON_UDF")

			if env.string(envYqlPrebuiltPythonVersion) == "3" {
				setup = internStr("_MAKE_YQL_PYTHON3_UDF")
			}

			d.callConfMacro(ctx, modulePath, kind, language, UnknownStmt{Raw: setup}, env, onWarn, platform)
			applyVarsAsMacros(ctx, modulePath, kind, language, env, d, onWarn, platform)

			for _, registration := range sources.registrations {
				d.callConfMacro(ctx, modulePath, kind, language, yqlPythonUdfABI, env, onWarn, platform)
				registration.apply(modulePath, d, env, onWarn)
			}
		}

		if d.yqlPythonUdf {
			d.callConfMacro(ctx, modulePath, kind, language, UnknownStmt{Raw: internStr("_ADD_YQL_UDF_DEPS_CONTRIB")}, env, onWarn, platform)
		} else if d.yqlUdfShared {
			d.peerdirs = append(d.peerdirs, internAnys(yqlUdfImplicitPeers())...)
		}

		collectStmts(ctx, modulePath, kind, language, []Stmt{
			&SrcsStmt{Sources: sources.srcs},
			&PeerdirStmt{Paths: sources.peers, Implicit: d.yqlPythonUdf},
		}, env, d, onWarn, platform)

		return
	}

	if !d.yqlPythonUdf {
		collectStmts(ctx, modulePath, kind, language, []Stmt{
			&UnknownStmt{Name: tokNoPlatform, Raw: tokNoPlatform.str()},
			&SetStmt{Name: "NEED_PLATFORM_PEERDIRS", NameEnv: envNeedPlatformPeerdirs, Value: strNo, Plain: true},
			&UnknownStmt{Name: tokDisable, Args: []ANY{strCommonLinkSettings.any()}},
			&UnknownStmt{Name: tokAllocator, Raw: tokAllocator.str(), Args: []ANY{strFAKE.any()}},
		}, env, d, onWarn, platform)
	}

	instance := ModuleInstance{Path: parseModulePathVFS(modulePath), Kind: kind, Language: language, Platform: platform}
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

func selectYqlPrebuiltResource(modulePath string, env Environment, d *ModuleData) string {
	if env.bool(envOPENSOURCE) || env.bool(envBuildYqlFromSources) {
		return ""
	}

	variant := "DEFAULT"

	switch sanitizer := env.string(envSANITIZER_TYPE); sanitizer {
	case "":
	case "address":
		variant = "ASAN"
	case "memory":
		variant = "MSAN"
	case "thread":
		variant = "TSAN"
	case "undefined":
		variant = "UBSAN"
	default:
		return ""
	}

	name := path.Base(modulePath)

	if d.yqlUdfShared {
		name = javaRealPrjName(modulePath, javaNameTwoDirs)
	}

	if len(d.moduleStmt.Args) > 0 {
		name = d.moduleStmt.Args[0].string()
	}

	resource := env.string(internEnv(strings.ToUpper(name) + "_RESOURCE_" + variant))

	if resource == "" || resource == "None" {
		return ""
	}

	return resource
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
		if d.yqlPrebuilt != nil {
			d.yqlPrebuilt.registrations = append(d.yqlPrebuilt.registrations, registration)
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
