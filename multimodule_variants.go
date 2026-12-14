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
		"CPP_PROTO": shapeLibCPP, "CPP_COW_PROTO": {kind: KindLib, language: LangCPP, alt: 1}, "JAVA_PROTO": shapeJava, "PY3_PROTO": shapeLibPy, "PY_PROTO": shapeLibPy2, "GO_PROTO": shapeLibGo,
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
	tokTsPackage.str():  notsShapes("BUILD"),
	tokTsLibrary.str():  notsShapes("BUILD"),
	tokTsProgram.str():  notsShapes("BUILD"),
	tokTsTestFor.str():  notsShapes("TS_TEST_FOR"),
	tokRosLibrary.str(): shapeTable(map[string]variantShape{
		"CPP_ROS": shapeLibCPP, "PY3_CPP_ROS": {kind: KindLib, language: LangRosBindings}, "PY3_ROS": shapeLibPy, "GO_ROS": shapeLibGo,
	}),
	tokMlaunchLibrary.str():    shapeTable(map[string]variantShape{"CPP_MLAUNCH": shapeLibCPP, "GO_MLAUNCH": shapeLibGo, "UNION_MLAUNCH": shapeLibPackage}),
	tokMlaunchComponent.str():  shapeTable(map[string]variantShape{"CPP_MLAUNCH": shapeLibCPP, "GO_MLAUNCH": shapeLibGo, "UNION_MLAUNCH": shapeLibPackage}),
	tokMlaunchPipeline.str():   shapeTable(map[string]variantShape{"PIPELINE": shapeLibCPP, "GOLAUNCH": shapeLibGo, "DEPLOY": shapeLibPackage}),
	tokSdcDiagsLibrary.str():   shapeTable(map[string]variantShape{"CPP_DIAG": shapeLibCPP, "GO_DIAG": shapeLibGo}),
	tokSdcUnion.str():          shapeTable(map[string]variantShape{"SDC_INSTALL_ALL": shapeLibCPP, "SDC_INSTALL_SHARE": shapeLibPackage}),
	tokAiPresets.str():         aiArtifactsShapes("AI_PRESETS"),
	tokAiArtifacts.str():       aiArtifactsShapes("AI_ARTIFACTS"),
	tokAiSkill.str():           aiArtifactsShapes("AI_SKILL"),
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
		"YQL_LIBRARY_STABLE": shapeLibCPP, "YQL_LIBRARY_CURRENT": {kind: KindLib, language: LangCPP, alt: 1},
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

func notsShapes(build string) map[STR]variantShape {
	return shapeTable(map[string]variantShape{build: shapeLibCPP, "TS_PREPARE_DEPS": {kind: KindLib, language: LangTSPrepare}})
}

// The multimodules ay ports, in the order Conf.derivedMultimodule tries them.
var sortedPortedMultimodules = slices.SortedFunc(maps.Keys(multimoduleShapes), func(a, b STR) int { return strings.Compare(a.string(), b.string()) })

func multimoduleOwner(stmt *ModuleStmt) STR {
	if stmt == nil {
		return 0
	}

	if stmt.Schema && stmt.Name == tokProtoLibrary {
		return strProtoSchema
	}

	if stmt.Conf != 0 {
		return stmt.Conf
	}

	return stmt.Name.str()
}

func multimoduleSub(owner STR, kind ModuleKind, language Language, alt uint8) STR {
	return shapeSub(multimoduleShapes[owner], kind, language, alt)
}

// The submodule of the multimodule with the shape, the submodules the configuration adds
// included (Conf.submoduleShapes).
func (c *Conf) submoduleSub(owner STR, kind ModuleKind, language Language, alt uint8) STR {
	return shapeSub(c.submoduleShapes(owner), kind, language, alt)
}

// The largest alternative ModuleInstance.Alt holds (two bits of the variant, instanceVariant).
const maxSubmoduleAlt = 3

// A submodule the configuration adds to a multimodule ay knows (multimodule PROTO_LIBRARY
// {module X: _CPP_PROTO {...}} in a conf file) is a module of the multimodule like any other
// for ymake (TDirParser, devtools/ymake/makefile_loader.cpp, reads the makefile for every
// submodule of the multimodule). ay processes a submodule by its module type, so a submodule
// of the configuration takes the kind and the language of a submodule it knows of the same
// type -- the same parent, whose configuration TModuleConf::Inherit
// (devtools/ymake/config/config.cpp) gives both -- as one more alternative of that kind and
// language, its own configuration on top. A submodule of a type no known submodule has
// (ROS_COMPONENT_BINARY: PROGRAM in MLAUNCH_COMPONENT, PY2_FBS: PY2_LIBRARY in FBS_LIBRARY)
// has no shape in ay.
func (c *Conf) submoduleShapes(owner STR) map[STR]variantShape {
	known := c.portedShapes(owner)

	if known == nil {
		return nil
	}

	if shapes, ok := c.shapes[owner]; ok {
		return shapes
	}

	shapes := known

	for _, tag := range c.submoduleTags(owner) {
		if _, ok := known[tag]; ok {
			continue
		}

		shape, ok := c.derivedSubmoduleShape(owner, tag, known)

		if !ok {
			continue
		}

		for _, other := range shapes {
			if other.kind == shape.kind && other.language == shape.language && other.alt >= shape.alt {
				shape.alt = other.alt + 1
			}
		}

		if shape.alt > maxSubmoduleAlt {
			continue
		}

		if len(shapes) == len(known) {
			shapes = maps.Clone(known)
		}

		shapes[tag] = shape
	}

	if c.shapes == nil {
		c.shapes = map[STR]map[STR]variantShape{}
	}

	c.shapes[owner] = shapes

	return shapes
}

func (c *Conf) derivedSubmoduleShape(owner, tag STR, known map[STR]variantShape) (variantShape, bool) {
	module := c.module(owner, tag.string())

	if module == nil || module.parent == 0 {
		return variantShape{}, false
	}

	for _, sibling := range slices.Sorted(maps.Keys(known)) {
		if other := c.module(owner, sibling.string()); other != nil && other.parent == module.parent {
			shape := known[sibling]

			shape.alt = 0

			return shape, true
		}
	}

	return variantShape{}, false
}

func shapeSub(shapes map[STR]variantShape, kind ModuleKind, language Language, alt uint8) STR {
	var sub STR

	best := -1

	for name, shape := range shapes {
		if shape.language != language || shape.alt != alt {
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
			instance.Alt = altOf(current)
			instances = append(instances, instance)
		}
	}

	// PY3_BIN_LIB of PY3_PROGRAM (build/conf/python.conf) does not disable START_TARGET, so
	// its outputs -- the resource pack of the program sources among them -- are results of
	// the start directory as those of PY3_BIN are.
	if target.Declaration != nil && target.Declaration.Name == tokPy3Program && ctx.target.conf.hasSubmodule(tokPy3Program.str(), "PY3_BIN_LIB") {
		instance := ctx.rootInstanceForDeclarationVFS(target.Path, demand, target.Declaration)

		instance.Kind = KindLib
		instances = append(instances, instance)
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
		ctx.roots[ModuleInstance{Path: instance.Path, Kind: instance.Kind, Language: instance.Language, Platform: instance.Platform, Alt: instance.Alt}] = true
		ctx.rootPaths[instance.Path] = true

		result := genModule(ctx, instance)

		switch {
		case result.noStartTarget:
		case result.java != nil:
			ctx.emit.result(ctx.javaBuilder(result.java).use(result.java.target))
			ctx.emitGlobalResults(result)
		default:
			for _, ref := range ctx.moduleResultRefs(instance, result) {
				ctx.emit.result(ref)
			}

			ctx.emitGlobalResults(result)
		}

		results = append(results, result)
	}

	ctx.noteMultimodule(ctx.rootInstanceForDeclarationVFS(target.Path, demand, target.Declaration), target.Declaration)

	return results
}

type variantShape struct {
	kind     ModuleKind
	language Language
	alt      uint8
}

func altOf(second bool) uint8 {
	if second {
		return 1
	}

	return 0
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
		"YQL_UDF_SHARED": shapeBinCPP, "YQL_UDF_STATIC": shapeLibCPP, "YQL_UDF_STATIC_CURRENT": {kind: KindLib, language: LangCPP, alt: 1},
	})
}

func shapeTable(shapes map[string]variantShape) map[STR]variantShape {
	out := make(map[STR]variantShape, len(shapes))

	for _, sub := range slices.Sorted(maps.Keys(shapes)) {
		out[internStr(sub)] = shapes[sub]
	}

	return out
}

func (c *Conf) excludesSubmodule(tag STR) bool {
	for _, name := range strings.Fields(c.platformEnv.string(envExcludeSubmodules)) {
		if name == tag.string() {
			return true
		}
	}

	return false
}

// The submodule the first pass over the makefile of a multimodule reads: the first of
// OrderedSubModules (OrderSubModules, devtools/ymake/config/config.cpp).
func (c *Conf) firstSubmodule(owner STR) STR {
	variants, _ := c.tables.variants.get(owner)
	suffix := "__from__" + owner.string()
	first, order := STR(0), -1

	for _, variant := range variants {
		module, _ := c.tables.modules.get(variant.name)

		if module == nil || order >= 0 && module.order >= order {
			continue
		}

		if tag, ok := strings.CutSuffix(variant.value, suffix); ok {
			first, order = internStr(tag), module.order
		}
	}

	return first
}

type submoduleTags struct {
	exclude map[STR]bool
	only    bool
}

func (t submoduleTags) excludes(tag STR) bool {
	excluded, specified := t.exclude[tag]

	return excluded || t.only && !specified
}

// TDirParser::RefineSubModules (devtools/ymake/makefile_loader.cpp) reads ONLY_TAGS,
// INCLUDE_TAGS and EXCLUDE_TAGS on the first pass over the makefile of a multimodule only,
// the pass of its first submodule; the submodules that pass leaves out are erased before the
// others are read, so a tag statement a later submodule reaches does not count.
func (ctx *GenCtx) submoduleTagRules(instance ModuleInstance, owner, tag STR, d *ModuleData, stmts []Stmt) submoduleTags {
	first := instance.Platform.conf.firstSubmodule(owner)

	if first == 0 || first == tag || !stmtsMayRefineTags(stmts) {
		return submoduleTags{exclude: d.excludeTags, only: d.onlyTags}
	}

	if rules, ok := ctx.firstPassTagRules(instance, owner, first, stmts); ok {
		return rules
	}

	return submoduleTags{exclude: d.excludeTags, only: d.onlyTags}
}

// The tag rules the pass of the first submodule over the makefile leaves, or false for a first
// submodule the configuration gives no shape.
func (ctx *GenCtx) firstPassTagRules(instance ModuleInstance, owner, first STR, stmts []Stmt) (submoduleTags, bool) {
	shape, ok := instance.Platform.conf.submoduleShapes(owner)[first]

	if !ok {
		return submoduleTags{}, false
	}

	sibling := instance

	sibling.Kind, sibling.Language, sibling.Alt, sibling.Demand = shape.kind, shape.language, shape.alt, demandNone

	if rules, ok := ctx.firstPassTags[sibling]; ok {
		return rules, true
	}

	where := ctx.whereModule

	ctx.whereModule = sibling.Path

	defer func() { ctx.whereModule = where }()

	frame := ctx.pushFrame()

	defer ctx.popFrame()

	env := buildIfEnvInto(&frame.ifEnv, sibling)

	frame.entry = moduleEntry{instance: sibling, dir: ctx.dirEntry(sibling.Path, sibling.Platform), discovering: true, firstPass: true}
	macroAudit.muted.Add(1)

	defer macroAudit.muted.Add(-1)

	collectModuleInto(ctx, sibling, stmts, env, func(Warn) {}, &frame.d, nil)

	rules := submoduleTags{exclude: maps.Clone(frame.d.excludeTags), only: frame.d.onlyTags}

	if ctx.firstPassTags == nil {
		ctx.firstPassTags = map[ModuleInstance]submoduleTags{}
	}

	ctx.firstPassTags[sibling] = rules

	return rules, true
}

// Whether the tags of a multimodule leave a submodule out before its makefile is read for it:
// TDirParser::ProcessStatement (devtools/ymake/makefile_loader.cpp) erases the submodules
// missing from the tags the first pass leaves -- the configuration's .INCLUDE_TAG ones, refined
// by ONLY_TAGS, INCLUDE_TAGS and EXCLUDE_TAGS of the makefile, less EXCLUDE_SUBMODULES -- and
// reads the makefile again only for the rest. Only the makefile names tag statements, so a
// makefile that names none, and includes no file that may, leaves out the submodules
// .INCLUDE_TAG=no marks. False when the submodule must be read to tell: the first one, which
// the first pass reads whatever its tags, and the Java ones and those of a sandbox task, which
// choose their variants by rules of their own.
func (ctx *GenCtx) tagsLeaveOut(instance ModuleInstance, name TOK, owner STR) bool {
	conf := instance.Platform.conf
	tag := conf.submoduleSub(owner, instance.Kind, instance.Language, instance.Alt)
	first := conf.firstSubmodule(owner)

	if tag == 0 || first == 0 || first == tag || instance.Language == LangJava || isSandboxPythonTask(name) {
		return false
	}

	if conf.excludesSubmodule(tag) {
		return true
	}

	stmts := moduleStmts(ctx, instance.Path.relString())

	if !stmtsMayRefineTags(stmts) {
		return slices.Contains(conf.defaultOffTags(owner), tag)
	}

	rules, ok := ctx.firstPassTagRules(instance, owner, first, stmts)

	return ok && rules.excludes(tag)
}

// Whether a makefile may refine the submodules of its multimodule: it names a tag statement
// or includes a file, which may.
func stmtsMayRefineTags(stmts []Stmt) bool {
	for _, s := range stmts {
		switch v := s.(type) {
		case *IncludeStmt:
			return true
		case *IfStmt:
			if stmtsMayRefineTags(v.Then) || stmtsMayRefineTags(v.Else) {
				return true
			}
		case *UnknownStmt:
			switch v.Name {
			case tokOnlyTags, tokIncludeTags, tokExcludeTags:
				return true
			}

			if stmtsMayRefineTags(v.Body) {
				return true
			}
		}
	}

	return false
}
