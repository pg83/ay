package main

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

var (
	javaDetekt             = &javaLinter{name: internStr("detekt"), wrapper: internStr("tools/detekt_linter/wrapper.py"), resourcePeer: "build/platform/java/detekt", resource: internStr("DETEKT_RESOURCE_GLOBAL")}
	srcJavaStyleMigrations = source(javaStyleMigrations)
)

var javaStyleConfigs = map[string]string{
	"base":     "/yandex_checks.xml",
	"strict":   "/yandex_checks_strict.xml",
	"extended": "/yandex_checks_extended.xml",
	"library":  "/yandex_checks_library.xml",
}

const (
	javaStyleMigrations = "build/rules/jstyle/migrations.yaml"
	javaStyleRunnerLib  = "$(JSTYLE_LIB)"
	javaStyleServerEnv  = "YA_CORE_TMP_PATH=$(RESOURCE_ROOT)/tests/jstyle_server"
)

type javaLinter struct {
	name         STR
	wrapper      STR
	resourcePeer string
	resource     STR
}

type javaCustomLint struct {
	linter      *javaLinter
	configTypes []string
}

func (ctx *GenCtx) javaTestSuites(jm *JavaModule) []*TestSuite {
	var suites []*TestSuite

	switch jm.unit.kind {
	case juJar:
		suites = append(suites, ctx.javaKtlintSuite(jm), ctx.javaStyleSuite(jm))
	case juTest:
		suites = append(suites, ctx.javaJunitSuite(jm))
	}

	if (jm.unit.kind == juJar || jm.unit.kind == juExternal) && jm.data.validateData {
		globals := ctx.javaResourceGlobals(jm)

		suites = append(suites, ctx.dataValidationSuite(jm.path.rel(), jm.data.test.data, jm.data.testEnv, globals, jm.data.sbrUIDExt), ctx.sandboxValidationSuite(jm.path.rel(), jm.data.fromSandboxes, jm.data.testEnv, globals, jm.data.sbrUIDExt))
	}

	if jm.checksClasspathClash() {
		suites = append(suites, ctx.javaClasspathClashSuite(jm))
	}

	for _, l := range jm.data.customLints {
		suites = append(suites, ctx.javaCustomLintSuite(jm, l))
	}

	active := suites[:0]

	for _, s := range suites {
		if s != nil {
			active = append(active, s)
		}
	}

	return active
}

func (ctx *GenCtx) javaCheckSourceDir(jm *JavaModule, dir string) VFS {
	if dir == "." {
		dir = jm.dir
	}

	if rooted, ok := moduleRootedVFS(jm.dir, dir); ok {
		return rooted
	}

	spelling := dir

	if strings.HasPrefix(spelling, "./") && len(spelling) > 2 {
		spelling = strings.TrimPrefix(spelling[2:], "/")
	}

	spelling = strings.ReplaceAll(spelling, "\\", "/")

	if strings.HasSuffix(spelling, "/") && !strings.Contains(spelling, "..") && !strings.Contains(spelling, "/./") && !strings.Contains(spelling, "//") {
		return jm.path
	}

	dirs := append(slices.Clone(jm.data.srcDirs), v, jm.path.rel().build(), bld)

	for _, base := range dirs {
		rel := path.Join(base.relString(), spelling)

		if base.isSource() {
			if present, _ := ctx.fs.exists(srcRootRel, rel); present {
				return source(rel)
			}
		} else if ctx.javaReg(jm).lookup(build(rel)) != nil {
			return build(rel)
		}
	}

	return jm.path
}

func (ctx *GenCtx) javaSrcDirsTestData(jm *JavaModule) []ANY {
	var out []ANY

	for _, spec := range jm.data.javaSrcs {
		dir := ctx.javaCheckSourceDir(jm, spec.srcDir)

		if dir.isSource() {
			out = append(out, dir.rel().sourceClean().any())
		}
	}

	return out
}

func sortedUnique(in []string) []string {
	out := slices.Clone(in)

	slices.Sort(out)

	return slices.Compact(out)
}

func sortedUniqueSTR(in []STR) []STR {
	out := slices.Clone(in)

	slices.SortFunc(out, func(a, b STR) int { return strings.Compare(a.string(), b.string()) })

	return slices.Compact(out)
}

func sortedUniqueVFS(in []VFS) []VFS {
	out := slices.Clone(in)

	slices.SortFunc(out, vfsCompare)

	return slices.Compact(out)
}

func (ctx *GenCtx) javaSuiteBase(jm *JavaModule, name, testType, ciType STR) *TestSuite {
	return &TestSuite{
		p:           jm.instance.Platform,
		projectPath: jm.path.rel(),
		name:        name,
		testType:    testType,
		ciType:      ciType,
		size:        strSmall,
		timeout:     60,
		globals:     ctx.javaResourceGlobals(jm),
		runInputs:   []VFS{jm.path},
	}
}

func (ctx *GenCtx) javaProducer(jm *JavaModule, out VFS) NodeRef {
	return ctx.javaReg(jm).use(out).ProducerRef
}

func (ctx *GenCtx) javaStyleSuite(jm *JavaModule) *TestSuite {
	d := jm.data
	dirs := ctx.javaSrcDirsTestData(jm)

	if d.lintLevel == "none" || d.noLint == "none" || len(d.javaSrcs) == 0 {
		return nil
	}

	srclst := build(jm.dir, "/lint-java.srclst")
	s := ctx.javaSuiteBase(jm, strJavaStyle, strJavaStyle2, strStyle)

	s.timeout = 240
	s.requirements = map[string]string{"ram": "16"}
	s.supportsTestParameters = true
	s.relatedPaths = append([]ANY{srcJavaStyleMigrations.any()}, sortedUniqueByText(dirs)...)
	s.runInputs = append(s.runInputs, srclst)
	s.deps = []NodeRef{ctx.javaProducer(jm, srclst)}
	s.env = append(slices.Clone(d.testEnv), javaStyleServerEnv)

	if len(d.testEnv) != 0 {
		s.env = append(s.env, javaStyleServerEnv)
	}

	javaArg := testArg(ctx.javaStyleJDK(jm) + "/bin/java")
	configArg := testArg(javaStyleConfigs[d.lintLevel])
	srclstArg := testArg(srclst.string() + "::$(S)")

	s.runCmd = func(work string, _ TestChunk) []ANY {
		args := []ANY{testToolHostPathArg, strRunJavastyle.any(), strSourceRoot2.any(), strS.any(), strTracePath.any(), testArg(work + "/ytest.report.trace"),
			strOutPath.any(), testArg(work + "/testing_out_stuff"), strJava.any(), javaArg,
			strRunnerLibPath.any(), internStr(javaStyleRunnerLib).any(), strConfigXml.any(), configArg, strVerbose.any(),
			strModulo.any(), strOne.any(), strModuloIndex.any(), strZero.any()}

		if ctx.tests.jstyleServer {
			args = append(args, strUseJstyleServer.any())
		}

		return append(args, strJstyleMigrations.any(), srcJavaStyleMigrations.any(), srclstArg)
	}

	return s
}

func (ctx *GenCtx) javaKtlintSuite(jm *JavaModule) *TestSuite {
	d := jm.data

	if !d.withKotlin || d.noLint != "" {
		return nil
	}

	folder := "ktlint"

	if d.ktlintOld {
		folder = "ktlint_old"
	}

	editorconfigPath := "$(S)/build/platform/java/" + folder + "/.editorconfig"
	binary := "$(" + strings.ToUpper(folder) + ")/run.bat"
	srclist := build(jm.dir, "/all-kt-sources.txt")
	s := ctx.javaSuiteBase(jm, strKtlint, strKtlint, strStyle)
	dirs := []ANY{testArg(editorconfigPath)}

	if !d.ktlintSkipSourceDirs {
		dirs = append(dirs, ctx.javaSrcDirsTestData(jm)...)
	}

	s.timeout = 120
	s.requirements = map[string]string{"cpu": "2"}
	s.relatedPaths = append([]ANY{jm.path.any(), editorconfig.any()}, sortedUniqueByText(dirs)...)
	s.runInputs = append(s.runInputs, srclist)
	s.projectBuildDeps = true
	s.deps = []NodeRef{ctx.javaProducer(jm, srclist)}
	s.env = slices.Clone(d.testEnv)

	binaryArg, editorconfigArg := testArg(binary), testArg(editorconfigPath)

	s.runCmd = func(work string, _ TestChunk) []ANY {
		return []ANY{testToolHostPathArg, strRunKtlintTest.any(), strSrclistPath.any(), srclist.any(), strBinary.any(), binaryArg,
			strTracePath.any(), testArg(work + "/ytest.report.trace"), strSourceRoot2.any(), strS.any(), strBuildRoot2.any(), strB.any(),
			strProjectPath.any(), jm.path.rel().any(), strOutputDir.any(), testArg(work + "/testing_out_stuff"), strEditorconfig.any(), editorconfigArg}
	}

	return s
}

func javaMacroKeyword(args []string, keyword string, others ...string) []string {
	var out []string

	in := false

	for _, a := range args {
		switch {
		case a == keyword:
			in = true
		case slices.Contains(others, a):
			in = false
		case in:
			out = append(out, a)
		}
	}

	return out
}

func (ctx *GenCtx) javaKotlinLintFiles(jm *JavaModule) []VFS {
	args := jm.data.collectKotlinLint

	if args == nil {
		return nil
	}

	var patterns []string

	dirs := javaMacroKeyword(args, "DIRS", "DIRS_RECURSE")

	if len(dirs) == 0 {
		patterns = append(patterns, "*.kt")
	}

	for _, d := range dirs {
		patterns = append(patterns, "$(S)/"+styleSourcePath(jm.dir, d)+"/*.kt")
	}

	for _, d := range javaMacroKeyword(args, "DIRS_RECURSE", "DIRS") {
		patterns = append(patterns, "$(S)/"+styleSourcePath(jm.dir, d)+"/**/*.kt")
	}

	ex := newJavaExcludeMatcher(jm.dir, []string{"ya.make", "canondata/**"})

	var files []VFS

	for _, p := range patterns {
		for _, f := range ctx.javaGlob(jm.dir, jm.path.rel(), p, ex) {
			files = append(files, f.source())
		}
	}

	return sortedUniqueVFS(files)
}

func (ctx *GenCtx) javaCustomLintSuite(jm *JavaModule, l javaCustomLint) *TestSuite {
	files := ctx.javaKotlinLintFiles(jm)

	if len(files) == 0 {
		return nil
	}

	inc, _ := ctx.autoincludeIdx.lintersMakeIncFor(jm.dir)
	configs := make([]string, 0, len(l.configTypes))

	for _, c := range l.configTypes {
		configs = append(configs, path.Join(path.Dir(inc.relString()), c))
	}

	check := StyleCheck{Name: l.linter.name, Wrapper: l.linter.wrapper, Resource: l.linter.resource, Files: files, ExtraConfigs: configs}
	s := ctx.styleSuite(check, jm.path.rel(), slices.Clone(jm.data.testEnv), styleCheckResources(check, ctx.javaResourceGlobals(jm)))

	s.p = jm.instance.Platform

	return s
}

func (jm *JavaModule) junitTestJar() VFS {
	if jm.data.unittestDir == "" {
		return build(jm.dir, "/", jm.name, ".jar")
	}

	testJar := build(jm.data.unittestMod)

	for _, peer := range jm.managedPeers {
		if peer.dir == jm.data.unittestDir {
			testJar = peer.target
		}
	}

	return testJar
}

func (ctx *GenCtx) javaJunitSuite(jm *JavaModule) *TestSuite {
	d := jm.data
	t := d.test

	if cp := t.classpathCmdType; cp != "" && cp != "MANIFEST" && cp != "COMMAND_FILE" && cp != "LIST" {
		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(jm.dir), Error: "Invalid dart field value DartValueError('$S/" + jm.dir + ": TEST_JAVA_CLASSPATH_CMD_TYPE(" + cp + ") are invalid. Choose argument from MANIFEST, COMMAND_FILE or LIST)'), field JAVA_CLASSPATH_CMD_TYPE"})

		return nil
	}

	testJar := jm.junitTestJar()
	cpf := build(strings.TrimSuffix(testJar.relString(), path.Ext(testJar.relString())), ".test.cpf")
	closure := ctx.javaManagedPeersClosure(jm)
	globals := ctx.javaGlobals(jm)
	jdk := "JDK" + d.jdkReal
	jdkForTests, ok := globals[internedV(jdk, "_FOR_TESTS")]

	if !ok {
		jdkForTests = globals[interned(jdk)]
	}

	s := ctx.javaSuiteBase(jm, internStr(path.Base(path.Dir(jm.dir))+"-"+path.Base(jm.dir)), strJava5, strTest)

	s.size = internStr(cmp.Or(t.size, "small"))
	s.timeout = testSizeTimeout(s.size)

	if t.timeout != "" {
		s.timeout, _ = strconv.Atoi(t.timeout)
	}

	s.recipes = testRecipes(t.recipes)
	s.depends = t.depends
	s.data = sortedUnique(normalizedTestData(t.data))
	s.dockerImages = sortedUnique(t.dockerImages)
	s.tags = sortedUnique(t.tags)
	s.requirements = testRequirementsOf(t.requirements)
	s.env = slices.Clone(d.testEnv)
	s.supportsCanonization = true
	s.canonicalData = true
	s.supportsTestParameters = true
	s.smoothShutdown = []string{"SIGUSR1"}
	s.split = 1

	if t.cwd != "" {
		s.runCwd = source(t.cwd).string()
	}

	if t.forkMode != "" {
		s.split = 10
	}

	if t.splitFactor != "" {
		s.split, _ = strconv.Atoi(t.splitFactor)
	}

	data := []string{"build/scripts/run_junit.py", "build/scripts/unpacking_jtest_runner.py", jm.dir}

	for _, e := range t.data {
		if rel, ok := strings.CutPrefix(strings.TrimRight(e, "/"), "arcadia/"); ok {
			data = append(data, path.Clean(rel))
		}
	}

	for _, rel := range sortedUnique(data) {
		s.relatedPaths = append(s.relatedPaths, source(rel).any())
	}

	classpath := make([]ANY, 0, ctx.javaManagedLen(jm))
	testDeps := make([]JavaClosureEntry, 0, ctx.javaManagedLen(jm))

	for e := range closure {
		if srcExtClassOf(e.path.any()) == srcExtJar {
			classpath = append(classpath, e.path.rel().any())
			testDeps = append(testDeps, e)
		}
	}

	var libpath []string

	for _, p := range ctx.javaUnmanageablePeersClosure(jm) {
		f := javaForeignFileName(p)

		switch path.Ext(f.relString()) {
		case ".so", ".dll", ".dylib":
			testDeps = append(testDeps, JavaClosureEntry{path: f, foreign: p.res})
		}

		if srcExtClassOf(f.any()) == srcExtSo {
			libpath = append(libpath, "$(B)/"+path.Dir(f.relString()))
		}
	}

	deps := ctx.javaBuilder(jm)

	deps.closure(slices.Values(testDeps), len(testDeps))

	s.projectBuildDeps = true
	s.deps = deps.deps

	py := strTestYMakePython3.any()

	s.prepare = [][]ANY{
		{py, buildScriptsMkdirPy.any(), internStr(path.Dir(cpf.string())).any()},
		append(append([]ANY{py, buildScriptsWriterPy.any(), strFile.any(), cpf.any(), strM.any(), strYaStartCommandFile.any()},
			classpath...), strYaEndCommandFile.any()),
	}

	for _, f := range []string{"mkdir.py", "run_junit.py", "writer.py", "process_command_files.py"} {
		s.prepareInputs = append(s.prepareInputs, source("build/scripts/", f))
	}

	jvm := []string{"-Dfile.encoding=utf8", "-Dya.make", "-DARCADIA_BUILD_ROOT=$(B)", "-DARCADIA_ROOT=$(S)",
		"-DBINDIR=$(B)/" + jm.dir, "-DCURDIR=$(S)/" + jm.dir, "-ea"}

	vars := strings.NewReplacer("${CURDIR}", "$(S)/"+jm.dir, "${ARCADIA_ROOT}", "$(S)", "${BINDIR}", "$(B)/"+jm.dir, "${ARCADIA_BUILD_ROOT}", "$(B)")

	for _, a := range d.jvmArgs {
		jvm = append(jvm, vars.Replace(a))
	}

	jvm = append(jvm, "-DJAVA="+jdkForTests.string()+"/bin/java")

	props := javaTestProperties(t.systemProperties)
	cpType := strings.ToLower(cmp.Or(t.classpathCmdType, "MANIFEST"))
	workers := 0

	if value := t.parallelWorkers; value != "" {
		value = strings.ToLower(value)

		if value == "auto" || value == "all" {
			value = cmp.Or(s.requirements["cpu"], "1")
		}

		workers = throw2(strconv.Atoi(value))

		if workers <= 0 {
			throwFmt("PARALLEL_TESTS_WITHIN_NODE expects auto or a positive integer, got %s", value)
		}
	}

	cpTypeArg, propsArg := testArg(cpType), testArg(props)
	jarBin, javaBin := testArg(jdkForTests.string()+"/bin/jar"), testArg(jdkForTests.string()+"/bin/java")
	cpfArg := testArg("@" + cpf.string())
	jvmArgs := testArgs(jvm)

	var libArgs []ANY

	if len(libpath) != 0 {
		libs := strings.Join(dedupKeepOrder(libpath), ":")

		libArgs = []ANY{testArg("-Djava.library.path=" + libs), testArg("-Djna.library.path=" + libs)}
	}

	s.runCmd = func(work string, chunk TestChunk) []ANY {
		trace := testArg(work + "/ytest.report.trace")

		args := []ANY{py, buildScriptsRunJunitPy.any(), py, buildScriptsUnpackingJtestRunnerPy.any(),
			strClasspathOptionType.any(), cpTypeArg, strTraceFile.any(), trace,
			strJarBinary.any(), jarBin, strTestsJarPath.any(), testJar.any(), javaBin,
			testArg("-Djava.io.tmpdir=" + work + "/tests_tmp_dir")}

		args = append(args, libArgs...)
		args = append(args, jvmArgs...)

		args = append(args, strClasspath.any(), cpfArg, strRuYandexDevtoolsTestRunner.any(), strTestsJar.any(), testJar.any(),
			strSourceRoot2.any(), testSourceRootArg, strModulo.any(), testArg(strconv.Itoa(chunk.split)), strModuloIndex.any(), testArg(strconv.Itoa(chunk.index)))

		if t.experimentalFork {
			args = append(args, strExperimentalFork.any())
		}

		args = append(args, strBuildRoot2.any(), testBuildRootArg, strSandboxResourcesRoot.any(), testArg(work), strTestOutputsRoot.any(), testArg(work+"/testing_out_stuff"),
			strOutput.any(), trace)

		if t.forkMode == "subtests" {
			args = append(args, strForkSubtests.any())
		}

		args = append(args, strRunnerLogPath.any(), testArg(work+"/testing_out_stuff/run.log"), strProperties.any(), propsArg)

		if workers > 1 {
			args = append([]ANY{testToolHostPathArg, strRunJtest.any(), strWorkerCount.any(), testArg(strconv.Itoa(workers)),
				strTempTracefileDir.any(), testArg(work + "/temporary_traces")}, args...)
		}

		return args
	}

	return s
}

func javaTestProperties(args []string) string {
	props := []map[string]string{}

	for i := 0; i+1 < len(args); i += 2 {
		if args[i] == "FILE" {
			props = append(props, map[string]string{"type": "file", "path": "${ARCADIA_ROOT}/" + args[i+1]})
		} else {
			props = append(props, map[string]string{"type": "inline", "key": args[i], "value": args[i+1]})
		}
	}

	return base64.StdEncoding.EncodeToString(throw2(json.Marshal(props)))
}

func (ctx *GenCtx) javaUnmanageablePeersClosure(jm *JavaModule) []javaForeignPeer {
	if jm.unmanageableDone {
		return jm.unmanageableDart
	}

	jm.unmanageableDone = true

	var out []javaForeignPeer

	seen := map[*ModuleEmitResult]bool{}

	add := func(peers []javaForeignPeer) {
		for _, p := range peers {
			if !seen[p.res] {
				seen[p.res] = true
				out = append(out, p)
			}
		}
	}

	for e := range ctx.javaManagedPeersClosure(jm) {
		if e.java != nil && !e.java.consumesUnmanageable() {
			add(ctx.javaUnmanageablePeersClosure(e.java))
		}
	}

	add(jm.unmanageable)

	jm.unmanageableDart = out

	return out
}

func (jm *JavaModule) checksClasspathClash() bool {
	if v := jm.data.checkJavaDeps; v != "yes" && v != "strict" {
		return false
	}

	u := jm.unit

	switch {
	case u.kind == juTest, u.sub == KindJavaFull, u.kind == juJar && jm.stmt == tokJavaLibraryNonSplit:
		return true
	case u.kind == juRunnable:
		return !jm.data.uberjar
	case u.sub == KindJavaCompilation && (jm.stmt == tokJavaProgram || jm.stmt == tokJavaAnnotationProcessor):
		return jm.data.uberjar
	}

	return false
}

func (ctx *GenCtx) javaClasspathClashSuite(jm *JavaModule) *TestSuite {
	d := jm.data
	name := strings.Trim(path.Base(path.Dir(jm.dir))+"-"+path.Base(jm.dir)+"-dependencies", "-")
	s := ctx.javaSuiteBase(jm, internStr(name), strClasspathClash, strStyle)

	s.setupPythonpathEnv = true
	s.supportsTestParameters = true

	jars := make([]VFS, 1, 1+ctx.javaManagedLen(jm))

	jars[0] = build(jm.dir, "/", jm.name, ".jar")

	for e := range ctx.javaManagedPeersClosure(jm) {
		if e.java != nil {
			jars = append(jars, e.path)
		}
	}

	paths := make([]ANY, len(jars))
	reg := ctx.javaReg(jm)

	for i, jar := range jars {
		paths[i] = jar.rel().any()

		if info := reg.use(jar); info != nil {
			s.deps = append(s.deps, info.ProducerRef)
		}
	}

	var ignored []ANY

	for _, c := range sortedUnique(d.test.ignoreClasspathClash) {
		ignored = append(ignored, internStr("ignore_class:"+c).any())
	}

	nameArg := testArg(name)

	s.runCmd = func(work string, _ TestChunk) []ANY {
		args := append(make([]ANY, 0, 24+len(paths)+len(ignored)), testToolHostPathArg, strRunCheck.any(), strSourceRoot2.any(), strS.any(), strChecker.any(), strRunClasspathClash.any(), strCheckName.any(), strClasspathClash.any(),
			strTracePath.any(), testArg(work+"/ytest.report.trace"), strOutPath.any(), testArg(work+"/testing_out_stuff"),
			strLogPath.any(), testArg(work+"/testing_out_stuff/run_check.log"), strNoSnippetFromStderr.any(), strBatch.any(), strBatchName.any(), nameArg,
			strB.any(), testCmdFileStartArg)

		args = append(append(append(args, paths...), testCmdFileEndArg), ignored...)

		if ctx.tests.dist || d.checkJavaDeps == "strict" {
			args = append(args, str3.any())
		}

		if ctx.tests.dist {
			args = append(args, strVerbose.any())
		}

		if d.checkJavaDeps == "strict" {
			args = append(args, strStrict.any())
		}

		return args
	}

	return s
}

// base.resolve_jdk (devtools/ya/jbuild/gen/base/__init__.py) as the java.style suite calls
// it (JavaStyleTestSuite.init_from_opts, devtools/ya/test/test_types/java_style.py): the
// flag USE_SYSTEM_JDK wins; the latest version selects the one global resource of the
// module whose name starts with JDK<version>, and several of them are an error; without a
// version the resource is JDK_DEFAULT.
func (ctx *GenCtx) javaStyleJDK(jm *JavaModule) string {
	d := jm.data

	if d.systemJdk != "" {
		return d.systemJdk
	}

	globals := ctx.javaGlobals(jm)

	if d.jdkLatest == "" {
		return globals[internStr("JDK_DEFAULT")].string()
	}

	prefix := "JDK" + d.jdkLatest

	var found []string

	for name := range globals {
		if strings.HasPrefix(name.string(), prefix) {
			found = append(found, name.string()+resourceGlobalSuffix)
		}
	}

	switch len(found) {
	case 1:
		return globals[internStr(strings.TrimSuffix(found[0], resourceGlobalSuffix))].string()
	case 0:
		throwFmt("Failed to resolve %s. Global resources: %v", prefix, slices.Sorted(maps.Keys(globals)))
	}

	slices.Sort(found)

	throwFmt("Found several jdk resources of the same version: %v", found)

	return ""
}
