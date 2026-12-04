package main

import (
	"maps"
	"slices"
	"strings"
)

var (
	shapeLibCPP     = variantShape{kind: KindLib, language: LangCPP}
	shapeBinCPP     = variantShape{kind: KindBin, language: LangCPP}
	shapeLibPy      = variantShape{kind: KindLib, language: LangPy}
	shapeLibPy2     = variantShape{kind: KindLib, language: LangPy2}
	shapeLibGo      = variantShape{kind: KindLib, language: LangGo}
	shapeJava       = variantShape{kind: KindJavaMain, language: LangJava}
	shapeLibPackage = variantShape{kind: KindLib, language: LangPackage}
)

var multimoduleShapes = map[STR]map[STR]variantShape{
	tokProtoLibrary.str(): shapeTable(map[string]variantShape{
		"CPP_PROTO": shapeLibCPP, "JAVA_PROTO": shapeJava, "PY3_PROTO": shapeLibPy, "PY_PROTO": shapeLibPy2, "GO_PROTO": shapeLibGo,
		"DESC_PROTO": {kind: KindLib, language: LangDescProto}, "DOCS_PROTO": {kind: KindLib, language: LangDocsProto},
		"TS_PROTO": {kind: KindLib, language: LangTS}, "TS_PREPARE_DEPS": {kind: KindLib, language: LangTSPrepare},
	}),
	strProtoSchema: shapeTable(map[string]variantShape{
		"CPP_PROTO_FROM_SCHEMA": shapeLibCPP, "JAVA_PROTO_FROM_SCHEMA": shapeJava, "PY3_PROTO_FROM_SCHEMA": shapeLibPy,
		"PY_PROTO_FROM_SCHEMA": shapeLibPy2, "GO_PROTO_FROM_SCHEMA": shapeLibGo, "DESC_PROTO_FROM_SCHEMA": {kind: KindLib, language: LangDescProto},
		"TS_PROTO_FROM_SCHEMA": {kind: KindLib, language: LangTS}, "TS_PREPARE_DEPS": {kind: KindLib, language: LangTSPrepare},
		"PROTO_DESCRIPTIONS_": {kind: KindLib, language: LangProtoDescriptions},
	}),
	tokFbsLibrary.str(): shapeTable(map[string]variantShape{"CPP_FBS": shapeLibCPP, "PY3_FBS": shapeLibPy, "GO_FBS": shapeLibGo, "JAVA_FBS": shapeJava}),
	tokRosLibrary.str(): shapeTable(map[string]variantShape{
		"CPP_ROS": shapeLibCPP, "PY3_CPP_ROS": {kind: KindLib, language: LangRosBindings}, "PY3_ROS": shapeLibPy, "GO_ROS": shapeLibGo,
	}),
	tokMlaunchLibrary.str():    shapeTable(map[string]variantShape{"CPP_MLAUNCH": shapeLibCPP, "GO_MLAUNCH": shapeLibGo, "UNION_MLAUNCH": shapeLibPackage}),
	tokMlaunchComponent.str():  shapeTable(map[string]variantShape{"CPP_MLAUNCH": shapeLibCPP, "GO_MLAUNCH": shapeLibGo, "UNION_MLAUNCH": shapeLibPackage}),
	tokMlaunchPipeline.str():   shapeTable(map[string]variantShape{"PIPELINE": shapeLibCPP, "GOLAUNCH": shapeLibGo, "DEPLOY": shapeLibPackage}),
	tokSdcDiagsLibrary.str():   shapeTable(map[string]variantShape{"CPP_DIAG": shapeLibCPP, "GO_DIAG": shapeLibGo}),
	tokSdcUnion.str():          shapeTable(map[string]variantShape{"SDC_INSTALL_ALL": shapeLibCPP, "SDC_INSTALL_SHARE": shapeLibPackage}),
	tokPackage.str():           shapeTable(map[string]variantShape{"PACKAGE_FINAL": shapeLibCPP, "PACKAGE_UNION": shapeLibPackage}),
	tokCrate.str():             shapeTable(map[string]variantShape{"RUST": shapeLibCPP, "RUST_HOST": {kind: KindLib, language: LangRustHost}}),
	tokPy23Library.str():       shapeTable(map[string]variantShape{"PY2": shapeLibPy2, "PY3": shapeLibCPP}),
	tokPy23NativeLibrary.str(): shapeTable(map[string]variantShape{"PY2": shapeLibPy2, "PY3": shapeLibCPP}),
	tokPy3Program.str():        shapeTable(map[string]variantShape{"PY3_BIN": shapeBinCPP, "PY3_BIN_LIB": shapeLibCPP}),
	tokSandboxTask.str():       shapeTable(map[string]variantShape{"PY2": shapeLibPy2, "SB_TASK_BIN": shapeBinCPP}),
	tokSandboxPy23Task.str():   shapeTable(map[string]variantShape{"PY2": shapeLibPy2, "PY3": shapeLibCPP, "SB_TASK_BIN": shapeBinCPP}),
	tokSandboxPy233Task.str():  shapeTable(map[string]variantShape{"PY2": shapeLibPy2, "PY3": shapeLibCPP, "SB_TASK_BIN": shapeBinCPP}),
	tokSandboxPy3Task.str():    shapeTable(map[string]variantShape{"PY3": shapeLibCPP, "SB_TASK_BIN": shapeBinCPP}),
	tokYqlUdf.str():            yqlUdfShapes(),
	tokYqlUdfYdb.str():         yqlUdfShapes(),
	tokYqlUdfContrib.str():     yqlUdfShapes(),
	tokYqlLibrary.str(): shapeTable(map[string]variantShape{
		"YQL_LIBRARY_STABLE": shapeLibCPP, "YQL_LIBRARY_CURRENT": {kind: KindLib, language: LangCPP, yqlCurrent: true},
	}),
	tokDllJava.str():                        shapeTable(map[string]variantShape{"JNI_DLL": shapeLibCPP, "JAR_COMPILATION": shapeJava}),
	tokDynamicLibrary.str():                 shapeTable(map[string]variantShape{"DLL_BIN": shapeBinCPP, "DLL_LIB": shapeLibCPP}),
	tokJavaLibrary.str():                    javaLibraryShapes(),
	tokJavaLibrarySplit.str():               javaLibraryShapes(),
	tokJavaProgram.str():                    javaProgramShapes(),
	tokJavaAnnotationProcessor.str():        javaProgramShapes(),
	tokJavaContribProgram.str():             javaProgramShapes(),
	tokJavaContribAnnotationProcessor.str(): javaProgramShapes(),
	tokJunit5.str():                         javaTestShapes("JUNIT5_JAR_COMPILATION"),
	tokJunit6.str():                         javaTestShapes("JUNIT6_JAR_COMPILATION"),
	tokJtest.str():                          javaTestShapes("JTEST_JAR_COMPILATION"),
	tokJtestFor.str():                       javaTestShapes("JTEST_FOR_JAR_COMPILATION"),
	tokDocs.str(): shapeTable(map[string]variantShape{
		"DOCSBOOK": shapeBinCPP, "DOCSLIB": {kind: KindDocsLib, language: LangCPP},
		"DOCSLIB_INTERNAL": {kind: KindDocsInternal, language: LangCPP}, "DOCSLIB_EXTERNAL": shapeLibCPP,
	}),
}

const defaultProtoVariants = 1<<LangCPP | 1<<LangJava | 1<<LangPy | 1<<LangGo | 1<<LangDescProto

func multimoduleOwner(stmt *ModuleStmt) STR {
	if stmt == nil {
		return 0
	}

	if stmt.Schema && stmt.Name == tokProtoLibrary {
		return strProtoSchema
	}

	if stmt.confName != 0 {
		return stmt.confName
	}

	return stmt.Name.str()
}

func multimoduleSub(owner STR, kind ModuleKind, language Language, yqlCurrent bool) STR {
	var sub STR

	best := -1

	for name, shape := range multimoduleShapes[owner] {
		if shape.language != language || shape.yqlCurrent != yqlCurrent {
			continue
		}

		score := 0

		if shape.kind == kind {
			score = 2
		} else if (shape.kind == KindLib) == (kind == KindLib) {
			score = 1
		}

		if score > best {
			sub, best = name, score
		}
	}

	return sub
}

func applyMultimoduleVariantTags(v UnknownStmt, d *ModuleData) {
	name := d.multimodule

	if name == 0 {
		name = tokProtoLibrary
	}

	shapes := multimoduleShapes[name.str()]

	if v.Name == tokOnlyTags {
		d.moduleVariants = 0
	}

	for _, arg := range v.Args {
		if shape, ok := shapes[arg.str()]; ok {
			if resolveModuleUnit(name, KindLib, shape.language).NoStartTarget {
				continue
			}

			if v.Name == tokExcludeTags {
				d.moduleVariants &^= 1 << shape.language
			} else {
				d.moduleVariants |= 1 << shape.language
			}
		}
	}
}

func (ctx *GenCtx) selectPythonProgramVariants(instance ModuleInstance, d *ModuleData, variants []confPeerVariant) uint16 {
	owner := tokPy3Program.str()
	shapes := multimoduleShapes[owner]
	platform := instance.Platform

	var selected uint16
	var excluded []string
	first := true

	for _, variant := range variants {
		shape, ok := shapes[variant.sub]

		if !ok {
			continue
		}

		if first {
			first = false

			// Tag directives take effect during the first configured variant's parse.
			if instance.Kind != shape.kind {
				instance.Kind, instance.Language = shape.kind, shape.language

				return genSiblingModule(ctx, instance).ModuleVariants
			}

			excluded = strings.Fields(platform.ifEnv.string(envExcludeSubmodules))
		}

		if !configuredVariantEnabled(d, platform.conf.module(owner, variant.sub.string()), excluded) {
			continue
		}

		selected |= 1 << shape.kind
	}

	return selected
}

func configuredVariantEnabled(d *ModuleData, module *confModule, excluded []string) bool {
	tags := protoVariantTags{selected: d.excludeTags, only: d.onlyTags}
	return tags.enabled(module, excluded)
}

func (c *Conf) variantInstance(instance ModuleInstance, owner STR, variant confPeerVariant, index int) (ModuleInstance, bool) {
	if shape, ok := multimoduleShapes[owner][variant.sub]; ok {
		instance.Kind, instance.Language, instance.YqlCurrent = shape.kind, shape.language, shape.yqlCurrent
		instance.configuredVariant = 0
		return instance, true
	}
	if owner != tokProtoLibrary.str() && owner != strProtoSchema {
		return instance, false
	}

	// An extension of the configured native proto template uses the same
	// source and archive machinery, with its own module bindings and identity.
	native := c.module(owner, multimoduleSub(owner, KindLib, LangCPP, false).string())
	module := c.module(owner, variant.sub.string())
	if native != nil && native.parent != 0 && module.isStaticLibrary() {
		for base := module; base != nil && base.parent != 0 && base.parent != base.name; base = c.module(base.parent, "") {
			if base.parent == native.parent {
				instance.Kind, instance.Language = KindLib, LangCPP
				instance.configuredVariant = uint16(index + 1)
				return instance, true
			}
		}
	}

	return instance, false
}

func (instance ModuleInstance) configuredSubmodule(owner STR) *confModule {
	variant := instance.Platform.conf.peerVariants(owner)[instance.configuredVariant-1]
	return instance.Platform.conf.module(owner, variant.sub.string())
}

type protoVariantTags struct {
	selected map[STR]bool
	only     bool
}

var defaultProtoTags protoVariantTags

func (s *protoVariantTags) enabled(module *confModule, excluded []string) bool {
	omitted, specified := s.selected[module.sub]
	return !omitted && !slices.Contains(excluded, module.sub.string()) &&
		(specified || !s.only && module.ownAttrs&moduleOmitIncludeTag == 0)
}

func (dir *DirEvaluation) storeProtoTags(data *ModuleData) {
	dir.protoTags = &defaultProtoTags
	if data.onlyTags || len(data.excludeTags) != 0 {
		dir.protoTags = &protoVariantTags{selected: maps.Clone(data.excludeTags), only: data.onlyTags}
	}
}

func (ctx *GenCtx) configuredProtoTags(instance ModuleInstance, declaration *ModuleStmt) *protoVariantTags {
	dir := ctx.dirEntry(instance.Path, instance.Platform)
	if dir.protoTags != nil {
		return dir.protoTags
	}

	conf := instance.Platform.conf
	owner := multimoduleOwner(declaration)
	first := conf.peerVariants(owner)[0]
	seed, ok := conf.variantInstance(instance, owner, first, 0)
	if !ok {
		return &defaultProtoTags
	}

	frame := ctx.pushFrame()
	defer ctx.popFrame()
	frame.entry = moduleEntry{instance: seed, dir: dir, declaration: declaration, declared: true, discovering: true}
	env := buildIfEnvInto(&frame.ifEnv, seed)
	data := collectModuleInto(ctx, seed, moduleStmts(ctx, instance.Path.relString()), env, func(Warn) {}, &frame.d, nil)
	if dir.protoTags == nil {
		dir.storeProtoTags(data)
	}

	return dir.protoTags
}

func (ctx *GenCtx) protoVariantEnabled(instance ModuleInstance, declaration *ModuleStmt, data *ModuleData) bool {
	owner := multimoduleOwner(declaration)
	conf := instance.Platform.conf
	if len(conf.peerVariants(owner)) == 0 {
		return true
	}

	module := conf.module(owner, multimoduleSub(owner, instance.Kind, instance.Language, false).string())
	if instance.configuredVariant != 0 {
		module = instance.configuredSubmodule(owner)
	}
	if module == nil || module.sub == 0 {
		return false
	}

	tags := ctx.configuredProtoTags(instance, declaration)
	if data != nil {
		data.onlyTags = tags.only
		clear(data.excludeTags)
		if data.excludeTags == nil && len(tags.selected) != 0 {
			data.excludeTags = make(map[STR]bool, len(tags.selected))
		}
		maps.Copy(data.excludeTags, tags.selected)
	}
	return tags.enabled(module, strings.Fields(instance.Platform.ifEnv.string(envExcludeSubmodules)))
}

func (ctx *GenCtx) protoDependencyInstances(instance ModuleInstance, declaration *ModuleStmt) []ModuleInstance {
	owner := multimoduleOwner(declaration)
	conf := instance.Platform.conf
	variants := conf.peerVariants(owner)
	if len(variants) == 0 {
		return nil
	}

	tags := ctx.configuredProtoTags(instance, declaration)
	excluded := strings.Fields(instance.Platform.ifEnv.string(envExcludeSubmodules))
	var instances []ModuleInstance
	for i, variant := range variants {
		if !tags.enabled(conf.module(owner, variant.sub.string()), excluded) {
			continue
		}
		if candidate, ok := conf.variantInstance(instance, owner, variant, i); ok {
			instances = append(instances, candidate)
		}
	}
	return instances
}

func (ctx *GenCtx) genMultimoduleTargets(target DiscoveredModule, variants uint16, demand ModuleDemand) []*ModuleEmitResult {
	var results []*ModuleEmitResult
	var instances []ModuleInstance

	if target.Declaration != nil && isSandboxPythonTask(target.Declaration.Name) {
		instance := ctx.rootInstanceForDeclarationVFS(target.Path, demand, target.Declaration)

		for _, sub := range sandboxPythonTaskInstances(instance, target.Declaration.Name) {
			if (sub.Kind != instance.Kind || sub.Language != instance.Language) && variants&sandboxPythonTaskVariantBit(sub) != 0 {
				instances = append(instances, sub)
			}
		}

		variants = 0
	}

	if target.Declaration != nil && target.Declaration.Name == tokYqlUdf {
		instance := ctx.rootInstanceForDeclarationVFS(target.Path, demand, target.Declaration)

		instance.Kind = KindLib

		for _, current := range []bool{false, true} {
			instance.YqlCurrent = current
			instances = append(instances, instance)
		}
	}

	if target.Declaration != nil && target.Declaration.Name == tokPy3Program {
		if variants&(1<<KindLib) != 0 {
			instance := ctx.rootInstanceForDeclarationVFS(target.Path, demand, target.Declaration)

			instance.Kind = KindLib
			instances = append(instances, instance)
		}

		variants = 0
	}

	for _, language := range []Language{LangJava, LangPy, LangPy2, LangGo, LangDescProto, LangDocsProto, LangTS, LangRosBindings, LangPackage} {
		if variants&(1<<language) == 0 {
			continue
		}

		instance := ctx.rootInstanceForDeclarationVFS(target.Path, demand, target.Declaration)

		instance.Language = language

		if language == LangJava {
			instance.Kind = KindJavaMain
		}

		instances = append(instances, instance)
	}

	for _, instance := range instances {
		ctx.roots[ModuleInstance{Path: instance.Path, Kind: instance.Kind, Language: instance.Language, Platform: instance.Platform, YqlCurrent: instance.YqlCurrent}] = true
		ctx.rootPaths[instance.Path] = true

		result := genModule(ctx, instance)

		if result.java != nil {
			ref := ctx.javaBuilder(result.java).use(result.java.target)

			ctx.emit.result(ref)
		} else {
			ctx.emitStartModuleResults(instance, result)
		}

		results = append(results, result)
	}

	return results
}

type variantShape struct {
	kind       ModuleKind
	language   Language
	yqlCurrent bool
}

func javaLibraryShapes() map[STR]variantShape {
	return shapeTable(map[string]variantShape{"FULL_JAR_COMPILATION": {kind: KindJavaFull, language: LangJava}, "IJAR": {kind: KindJavaIJar, language: LangJava}})
}

func javaProgramShapes() map[STR]variantShape {
	return shapeTable(map[string]variantShape{"JAR_RUNNABLE": {kind: KindJavaRunnable, language: LangJava}, "JAR_COMPILATION": {kind: KindJavaCompilation, language: LangJava}})
}

func javaTestShapes(compilation string) map[STR]variantShape {
	return shapeTable(map[string]variantShape{"JAR_TESTABLE": {kind: KindJavaTestable, language: LangJava}, compilation: {kind: KindJavaCompilation, language: LangJava}})
}

func yqlUdfShapes() map[STR]variantShape {
	return shapeTable(map[string]variantShape{
		"YQL_UDF_SHARED": shapeBinCPP, "YQL_UDF_STATIC": shapeLibCPP, "YQL_UDF_STATIC_CURRENT": {kind: KindLib, language: LangCPP, yqlCurrent: true},
	})
}

func shapeTable(shapes map[string]variantShape) map[STR]variantShape {
	out := make(map[STR]variantShape, len(shapes))

	for _, sub := range slices.Sorted(maps.Keys(shapes)) {
		out[internStr(sub)] = shapes[sub]
	}

	return out
}
