package main

import (
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jon-codes/getopt"
)

var (
	fatalOnce      sync.Once
	userBuildTypes = []string{"debug", "release", "profile", "gprof", "valgrind", "valgrind-release", "coverage", "relwithdebinfo", "minsizerel", "debugnoasserts", "fastdebug"}
)

var yaDistbuildFlags = map[string]string{
	"CONSISTENT_DEBUG": "yes",
	"TS_HERMETIC":      "yes",
}

var yaHostToolchainFlags = map[string]string{
	"NO_DEBUGINFO":     "yes",
	"TOOL_BUILD_MODE":  "yes",
	"CLANG_COVERAGE":   "no",
	"TRAVERSE_RECURSE": "no",
	"CONSISTENT_DEBUG": "yes",
	"TIDY":             "no",
}

const (
	cmdFileStartMarker = "--ya-start-command-file"
	cmdFileEndMarker   = "--ya-end-command-file"
)

type MakeFlags struct {
	testRetries     int
	testTraceback   string
	testBuildType   string
	targetBuildType *string

	addModulesToResults      bool
	stripPackagesFromResults bool
	srcRoot                  string
	srcRootGiven             bool
	bldRoot                  string
	outRoot                  string
	installRoot              string
	threads                  int
	keepGoing                bool
	dumpGraph                bool
	stats                    bool
	ninja                    bool
	buildType                string
	hostBuildType            string
	targetPlat               string
	hostPlat                 string
	dflags                   map[string]string
	globalFlags              map[string]string
	tflags                   map[string]string
	hflags                   map[string]string
	platformFlags            map[string]string
	targets                  []string
	verbose                  bool
	testLevel                int
	runTests                 int
	stripIdle                bool
	stripIdleArg             *bool
	testSizes                []string
	testTags                 []string
	testTypes                []string
	sandboxing               bool
	dist                     bool
	cacheTests               bool
	dumpIgnoredMacros        bool
	clear                    bool
	cmdPrefixes              []CmdPrefix
	outputs                  GenerationOutputs
	warningModes             []string
	treeIndex                string
	treeShared               string
	treeCompact              bool
	noTreeIndex              bool
}

func copyStatsFlags(dst, src map[string]string) {
	for k, v := range src {
		dst[k] = v
	}
}

func readOptionalYaConfSection(fs *Tree, rel, wantSection string) map[string]string {
	if fs == nil || !fs.isFile(srcRootRel, rel) {
		return nil
	}

	return readYaConfSection(fs, rel, wantSection)
}

func joinCompilerFlagStrings(parts ...string) string {
	out := make([]string, 0, len(parts))

	for _, part := range parts {
		part = strings.TrimSpace(part)

		if part == "" {
			continue
		}

		out = append(out, part)
	}

	return strings.Join(out, " ")
}

func compilerFlagsFromConfig(primary, internal map[string]string, key, env string) string {
	return joinCompilerFlagStrings(primary[key], internal[key], env)
}

func checkEnvironmentEncoding() {
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")

		for _, text := range [2]string{name, value} {
			for position, offset := 0, 0; offset < len(text); position++ {
				r, size := utf8.DecodeRuneInString(text[offset:])

				if r == utf8.RuneError && size == 1 {
					throwFmt("UnicodeEncodeError: 'utf-8' codec can't encode character '\\udc%02x' in position %d: surrogates not allowed", text[offset], position)
				}

				offset += size
			}
		}
	}
}

func warnHandler(keepGoing, verbose bool, errs *ConfigureErrors, emit func(line string)) func(Warn) {
	seen := map[string]bool{}

	return func(w Warn) {
		if w.Error != "" {
			errs.add(w.Where, ConfigureError{Message: w.Error, Row: w.Row, Column: w.Column})
		}

		fatalable := w.Error != "" || w.Kind == WarnMissingSource || w.Kind == WarnMissingInclude || w.Kind == WarnUnsupportedSource ||
			w.Kind == WarnUnknownMacro || w.Kind == WarnBadMacroArgs ||
			w.Kind == WarnMissingProducer || w.Kind == WarnModuleFailed || w.Kind == WarnToolConf || w.Kind == WarnDupSrc ||
			w.Kind == WarnMisconfiguration || w.Kind == WarnSyntax

		if fatalable && !keepGoing {
			throwFmt("%s: %s", w.Kind, w.text())
		}

		if !(fatalable || w.Kind == WarnUserTarget || w.Kind == WarnMissingAddincl || w.Kind == WarnPlugin || w.Kind == WarnTestDependency || w.Kind == WarnBadSrc || w.Kind == WarnUnknownLocation || verbose) {
			return
		}

		line := fmt.Sprintf("\x1b[33m%s: %s\x1b[0m", w.Kind, w.text())

		if seen[line] {
			return
		}

		seen[line] = true
		emit(line)
	}
}

func cmdMake(g GlobalFlags, args []string) int {
	checkEnvironmentEncoding()

	mf := parseMakeFlags(args)

	mf.verbose = mf.verbose || g.Verbose

	if len(mf.targets) == 0 {
		throwFmt("make: no targets supplied and current working directory is outside the source root")
	}

	fs := newFS(mf.srcRoot)
	base := mf.srcRoot

	if !mf.srcRootGiven {
		base = throw2(os.Getwd())
	}

	targets := resolveMakeTargets(fs, mf.srcRoot, base, mf.targets)

	if mf.noTreeIndex {
		mf.treeIndex = ""
	} else if mf.treeIndex == "" && fs.vcsCheckout() {
		mf.treeIndex = filepath.Join(mf.bldRoot, treeIndexDefault)
	}

	if mf.treeIndex != "" {
		fs.attachStore(mf.treeIndex, mf.treeShared, mf.treeCompact)
	}

	parsers := newIncludeParserManagerFS(fs, newSharedParseCache())
	rootYaConf := yaConfForHandler(readYaConf(fs, "ya.conf"), "make")

	mf.applyYaConf(rootYaConf)

	hostP, targetP := makePlatforms(fs, mf, parsers, rootYaConf)
	tests := newTestOpts(mf, rootYaConf)
	events := newEventQueue()

	defer events.close()

	errs := newConfigureErrors()

	if mf.warningModes == nil {
		mf.warningModes = []string{"dirloops", "ChkPeers"}
	}

	dirLoopsReported, makeFilesReported = slices.Contains(mf.warningModes, "dirloops"), mf.outputs.context != ""
	chkPeersReported = slices.Contains(mf.warningModes, "ChkPeers")

	onWarn := warnHandler(mf.keepGoing, mf.verbose, errs, func(line string) {
		errs.addLog(line)

		events.post(func() {
			fmt.Fprintln(os.Stderr, line)
		})
	})

	if mf.outputs.context != "" {
		g := genDumpGraphWithResources(fs, parsers, targets, hostP, targetP, onWarn, tests, mf.keepGoing, demandSelf, mf.addModulesToResults, mf.stripPackagesFromResults)

		events.sync()
		writeGenerationOutputs(mf.outputs, g, !mf.sandboxing, errs, g.makeFiles)

		return 0
	}

	if mf.threads == 0 {
		if mf.dumpGraph {
			g := genDumpGraphWithResources(fs, parsers, targets, hostP, targetP, onWarn, tests, mf.keepGoing, demandSelf, mf.addModulesToResults, mf.stripPackagesFromResults)

			events.sync()
			writeGraph(g, !mf.sandboxing)
		} else {
			genStream(fs, parsers, targets, hostP, targetP, func(*Node, InputChunks, *DenseMap[STR, NodeRef]) {}, onWarn, tests, mf.keepGoing, mf.addModulesToResults, mf.stripPackagesFromResults)
			events.sync()
		}

		if mf.dumpIgnoredMacros {
			events.sync()
			dumpMacroAudit(os.Stderr)
		}

		return 0
	}

	ex := newExecutor(mf.srcRoot, mf.bldRoot, fs, mf.threads, mf.keepGoing, mf.ninja, mf.sandboxing, mf.clear, mf.cmdPrefixes, events)

	ex.startGarbageCollector()

	results := genStream(fs, parsers, targets, hostP, targetP, ex.onNode, onWarn, tests, mf.keepGoing, mf.addModulesToResults, mf.stripPackagesFromResults)

	ex.run(results)

	if mf.stats {
		ex.printStats()
	}

	failedRoots := ex.failedRoots(results)

	if len(failedRoots) > 0 {
		failedStrs := make([]string, len(failedRoots))

		for i, r := range failedRoots {
			failedStrs[i] = strconv.FormatUint(uint64(r), 10)
		}

		throwFmt("build failed: %s", strings.Join(failedStrs, ", "))
	}

	if failed := ex.failed.Load(); failed > 0 {
		throwFmt("build failed: %d nodes failed", failed)
	}

	for _, r := range results {
		ex.installRoot(r, mf.installRoot)
	}

	return 0
}

func makePlatforms(fs *Tree, mf *MakeFlags, parsers *IncludeParserManager, rootYaConf map[string]any) (hostP, targetP *Platform) {
	rootHostYaFlags := yaConfStringTable(rootYaConf["host_platform_flags"])
	rootTargetYaFlags := yaConfStringTable(rootYaConf["flags"])
	hostInternalYaFlags := readOptionalYaConfSection(fs, "build/internal/ya.conf", "host_platform_flags")
	targetInternalYaFlags := readOptionalYaConfSection(fs, "build/internal/ya.conf", "flags")
	hostPlatformFlags := map[string]string{}
	targetOptFlags := map[string]string{}

	copyStatsFlags(hostPlatformFlags, hostInternalYaFlags)
	copyStatsFlags(hostPlatformFlags, rootHostYaFlags)
	copyStatsFlags(hostPlatformFlags, mf.hflags)
	copyStatsFlags(targetOptFlags, targetInternalYaFlags)
	copyStatsFlags(targetOptFlags, rootTargetYaFlags)
	copyStatsFlags(targetOptFlags, mf.dflags)

	mf.globalFlags = maps.Clone(targetOptFlags)

	disableFlake8Migrations := rootYaConf["disable_flake8_migrations"] != false

	if value, ok := os.LookupEnv("YA_TEST_DISABLE_FLAKE8_MIGRATIONS"); ok {
		disableFlake8Migrations = envEnabled(value)
	}

	if disableFlake8Migrations {
		targetOptFlags["DISABLE_FLAKE8_MIGRATIONS"] = "yes"
	}

	// resolve_toolchains and execution_host_platform (devtools/ya/build/configuration.py): the
	// host is the one asked for, else Linux x86-64 for a distributed build, else this machine;
	// the target is the one asked for, else this machine for a distributed build and the host
	// for a local one.
	hostSpec := mf.hostPlat

	if hostSpec == "" && mf.dist {
		hostSpec = string(PlatformDefaultLinuxX8664)
	}

	hOS, hISA := resolvePlatform(hostSpec)
	targetSpec := mf.targetPlat

	if targetSpec == "" && mf.dist {
		targetSpec = string(makePlatformID(hostOS(), hostISA()))
	} else if targetSpec == "" {
		targetSpec = string(makePlatformID(hOS, hISA))
	}

	tOS, tISA := resolvePlatform(targetSpec)
	toolchains := readYaConfToolchains(fs)
	hostName := toolchainPlatformName(hOS, hISA)
	hostTC := resolveCxxToolchain(fs, toolchains, hostName, hostName)
	targetTC := resolveCxxToolchain(fs, toolchains, hostName, toolchainPlatformName(tOS, tISA))
	hostTCFlags := map[string]string{}

	copyStatsFlags(hostTCFlags, yaHostToolchainFlags)
	copyStatsFlags(hostTCFlags, hostPlatformFlags)

	targetTCFlags := map[string]string{}

	copyStatsFlags(targetTCFlags, mf.tflags)

	if mf.sandboxing {
		hostTCFlags["SANDBOXING"] = "yes"
		targetTCFlags["SANDBOXING"] = "yes"
	}

	hostFlags := map[string]string{}

	if mf.runTests > 0 {
		hostFlags["TESTS_REQUESTED"] = "yes"
		targetOptFlags["TESTS_REQUESTED"] = "yes"
	}

	copyStatsFlags(hostFlags, hostPlatformFlags)
	hostFlags["IS_CROSS_TOOLS"] = "yes"
	hostFlags["IS_CROSS_SANITIZE"] = "yes"
	yaToolchainFlags(hostFlags, hostTC, hostTCFlags)

	targetFlags := map[string]string{}

	copyStatsFlags(targetFlags, targetOptFlags)
	targetFlags["IS_CROSS_SANITIZE"] = "yes"
	targetFlags["FORCE_NO_PIC"] = "yes"
	yaToolchainFlags(targetFlags, targetTC, targetTCFlags)

	if mf.testLevel > 0 {
		targetFlags["TRAVERSE_RECURSE_FOR_TESTS"] = "yes"
		targetFlags["TRAVERSE_DEPENDS"] = "yes"
	}

	srcRoot := throw2(filepath.Abs(mf.srcRoot))
	localFlags := readLocalYmake(fs)
	hostRun := startYmakeConf(fs, srcRoot, mf.hostBuildType, !mf.dist, localFlags, hostFlags, hostTC)
	targetRun := startYmakeConf(fs, srcRoot, mf.buildType, !mf.dist, localFlags, targetFlags, targetTC)
	picFlags := maps.Clone(targetFlags)

	delete(picFlags, "FORCE_NO_PIC")

	picRun := startYmakeConf(fs, srcRoot, mf.buildType, !mf.dist, localFlags, picFlags, targetTC)
	pc := readPlatformConf(fs, parsers)
	hostVars, hostRoot := hostRun.wait(parsers)

	hostP = newPlatform(
		hOS,
		hISA,
		mf.hostBuildType,
		hostTC,
		hostVars,
		hostRoot,
		pc,
		compilerFlagsFromConfig(rootHostYaFlags, hostInternalYaFlags, "CFLAGS", ""),
		compilerFlagsFromConfig(rootHostYaFlags, hostInternalYaFlags, "CXXFLAGS", ""),
	)

	targetCFlags := compilerFlagsFromConfig(rootTargetYaFlags, targetInternalYaFlags, "CFLAGS", os.Getenv("CFLAGS"))
	targetCXXFlags := compilerFlagsFromConfig(rootTargetYaFlags, targetInternalYaFlags, "CXXFLAGS", os.Getenv("CXXFLAGS"))
	targetVars, targetRoot := targetRun.wait(parsers)

	targetP = newPlatform(tOS, tISA, mf.buildType, targetTC, targetVars, targetRoot, pc, targetCFlags, targetCXXFlags)
	targetP.picMake = func() *Platform {
		picVars, picRoot := picRun.wait(parsers)

		return newPlatform(tOS, tISA, mf.buildType, targetTC, picVars, picRoot, pc, targetCFlags, targetCXXFlags)
	}

	return hostP, targetP
}

func yaToolchainFlags(flags map[string]string, tc *Toolchain, tcFlags map[string]string) {
	if params, ok := tc.Params["params"].(map[string]any); ok {
		if extra, ok := params["extra_flags"].(map[string]any); ok {
			for _, k := range slices.Sorted(maps.Keys(extra)) {
				flags[k] = yaConfFlagValue(extra[k])
			}
		}
	}

	if tcFlags["SANDBOXING"] == "yes" {
		tcFlags["FAKEID"] += "sandboxing"
	}

	copyStatsFlags(flags, tcFlags)
	flags[strings.ToUpper(tc.Name)] = "yes"
	flags["YA"] = "yes"
}

func genStream(fs *Tree, parsers *IncludeParserManager, targets MakeTargets, hostP, targetP *Platform, onNode func(*Node, InputChunks, *DenseMap[STR, NodeRef]), onWarn func(Warn), tests *TestOpts, keepGoing, addModulesToResults, stripPackagesFromResults bool) []NodeRef {
	emitter := newStreamingEmitter(onNode)

	emitter.addModulesToResults = addModulesToResults
	emitter.stripPackagesFromResults = stripPackagesFromResults
	emitter.keepGoing, emitter.onWarn = keepGoing, onWarn

	runGenIntoWithResources(fs, parsers, targets, hostP, targetP, emitter, onWarn, tests, keepGoing, demandSelf, genPass{}).flushPeerPolicyErrors(onWarn)

	return emitter.finish()
}

func parseMakeFlags(args []string) *MakeFlags {
	state := getopt.NewState(append([]string{"ay-make"}, args...))

	config := getopt.Config{
		Opts: getopt.OptStr("GrdktAThbx:D:j:B:o:I:C:"),
		LongOpts: getopt.LongOptStr("musl,help,xbuild:,install:,output:,stat,build-dir:,source-root:,keep-going,dump-graph,release,debug,target-platform:,host-platform:,host-platform-flag:,host-build-type:,verbose,sandboxing,dump-ignored-macros,clear,cmd-prefix:,jobs:,ninja,define:," +
			"target:,build:,target-platform-build-type:,target-platform-flag:,target-platform-tests,test-size:,test-tag:,test-type:,test-traceback:," +
			"dist,ignore-nodes-exit-code,warning-mode:,cache-tests,output-only-tests,cache-namespace:,report-skipped-suites,tests-retries:," +
			"backup-test-results,add-modules-to-results,strip-packages-from-results,do-not-output-stderrs,no-src-links,add-changed-ok-configures,no-yt-store," +
			"ignore-configure-errors:,no-content-uids,no-prefetch,skip-test-console-report,use-links-in-report,compress-ymake-output,no-compress-ymake-output," +
			"profile:,stages:,save-context-to:,save-graph-to:,log-file:,evlog-file:,html-display:,evlog-node-stat,dist-priority:,tree-index:,tree-shared:,tree-compact,no-tree-index," +
			"strip-idle-build-results,no-strip-idle-build-results,build-all,run-tests,run-all-tests"),
		Mode: getopt.ModeInOrder,
		Func: getopt.FuncGetOptLong,
	}

	mf := &MakeFlags{
		buildType:     "debug",
		treeIndex:     os.Getenv("AY_TREE_INDEX"),
		treeShared:    os.Getenv("AY_TREE_SHARED"),
		testTraceback: "short",
		hostBuildType: "release",
		dflags:        map[string]string{},
		threads:       runtime.NumCPU(),
		tflags:        map[string]string{},
		hflags:        map[string]string{},
		platformFlags: map[string]string{},
	}

	for opt, err := range state.All(config) {
		throw(err)

		switch {
		case opt.Char == 'h' || opt.Name == "help":
			printMakeUsage(os.Stdout)
			os.Exit(0)
		case opt.Char == 'k' || opt.Name == "keep-going":
			mf.keepGoing = true
		case opt.Name == "clear":
			mf.clear = true
		case opt.Char == 'G' || opt.Name == "dump-graph":
			mf.dumpGraph = true
		case opt.Name == "stat":
			mf.stats = true
		case opt.Name == "musl":
			parseKV(mf.tflags, "MUSL=yes")
		case opt.Char == 'T' || opt.Name == "ninja":
			mf.ninja = true
		case opt.Char == 't' || opt.Name == "run-tests":
			mf.testLevel++
			mf.runTests++
		case opt.Char == 'A' || opt.Name == "run-all-tests":
			mf.testLevel = max(mf.testLevel, 1)
			mf.runTests = testRunAll
		case opt.Char == 'o' || opt.Name == "output":
			mf.outRoot = opt.OptArg
		case opt.Char == 'I' || opt.Name == "install":
			mf.installRoot = opt.OptArg
		case opt.Char == 'B' || opt.Name == "build-dir":
			mf.bldRoot = opt.OptArg
		case opt.Name == "source-root":
			mf.srcRoot = opt.OptArg
			mf.srcRootGiven = true
		case opt.Name == "cmd-prefix":
			mf.cmdPrefixes = append(mf.cmdPrefixes, parseCmdPrefix(opt.OptArg))
		case opt.Char == 'D' || opt.Name == "define":
			parseKV(mf.dflags, opt.OptArg)
		case opt.Char == 'j' || opt.Name == "jobs":
			n, perr := strconv.Atoi(opt.OptArg)

			throw(perr)
			mf.threads = n
		case opt.Char == 'r' || opt.Name == "release":
			mf.buildType = "release"
		case opt.Char == 'd' || opt.Name == "debug":
			mf.buildType = "debug"
		case opt.Name == "xbuild":
			mf.buildType = opt.OptArg
		case opt.Name == "target-platform":
			mf.targetPlat = opt.OptArg
		case opt.Name == "host-platform":
			mf.hostPlat = opt.OptArg
		case opt.Name == "host-platform-flag":
			parseKV(mf.hflags, opt.OptArg)
		case opt.Name == "host-build-type":
			mf.hostBuildType = opt.OptArg
		case opt.Char == 'C' || opt.Name == "target":
			for _, t := range strings.Split(opt.OptArg, ";") {
				if t != "" {
					mf.targets = append(mf.targets, t)
				}
			}
		case opt.Name == "build":
			if !slices.Contains(userBuildTypes, opt.OptArg) {
				throwFmt("Invalid choice (build_type): %s (choose from '%s')", opt.OptArg, strings.Join(userBuildTypes, "', '"))
			}

			mf.buildType = opt.OptArg
		case opt.Name == "target-platform-build-type":
			mf.targetBuildType = ptr(opt.OptArg)
		case opt.Name == "target-platform-flag":
			parseKV(mf.tflags, opt.OptArg)
			parseKV(mf.platformFlags, opt.OptArg)
		case opt.Name == "target-platform-tests":
			mf.testLevel = max(mf.testLevel, 1)
		case opt.Name == "test-size":
			mf.testSizes = append(mf.testSizes, strings.ToLower(opt.OptArg))
		case opt.Name == "test-tag":
			mf.testTags = append(mf.testTags, opt.OptArg)
		case opt.Name == "test-type":
			mf.testTypes = append(mf.testTypes, opt.OptArg)
		case opt.Name == "dist":
			mf.dist = true
		case opt.Name == "strip-idle-build-results":
			mf.stripIdleArg = ptr(true)
		case opt.Char == 'b' || opt.Name == "build-all" || opt.Name == "no-strip-idle-build-results":
			mf.stripIdleArg = ptr(false)
		case opt.Name == "cache-tests":
			mf.cacheTests = true
		case opt.Name == "tests-retries":
			mf.testRetries = throw2(strconv.Atoi(opt.OptArg))
		case opt.Name == "test-traceback":
			mf.testTraceback = opt.OptArg
		case opt.Name == "warning-mode":
			mf.warningModes = append(mf.warningModes, strings.Split(opt.OptArg, ";")...)
		case opt.Name == "profile":
			mf.outputs.profile = opt.OptArg
		case opt.Name == "stages":
			mf.outputs.stages = opt.OptArg
		case opt.Name == "save-context-to":
			mf.outputs.context = opt.OptArg
		case opt.Name == "save-graph-to":
			mf.outputs.graph = opt.OptArg
		case opt.Name == "log-file":
			mf.outputs.log = opt.OptArg
		case opt.Name == "evlog-file":
			mf.outputs.evlog = opt.OptArg
		case opt.Name == "html-display":
			mf.outputs.html = opt.OptArg
		case opt.Name == "tree-index":
			mf.treeIndex = opt.OptArg
		case opt.Name == "tree-shared":
			mf.treeShared = opt.OptArg
		case opt.Name == "tree-compact":
			mf.treeCompact = true
		case opt.Name == "no-tree-index":
			mf.noTreeIndex = true
		case opt.Char == 'x', opt.Name == "ignore-nodes-exit-code", opt.Name == "ignore-configure-errors",
			opt.Name == "no-content-uids", opt.Name == "no-prefetch", opt.Name == "skip-test-console-report",
			opt.Name == "use-links-in-report", opt.Name == "compress-ymake-output", opt.Name == "no-compress-ymake-output",
			opt.Name == "evlog-node-stat", opt.Name == "dist-priority",
			opt.Name == "output-only-tests",
			opt.Name == "cache-namespace", opt.Name == "report-skipped-suites",
			opt.Name == "backup-test-results", opt.Name == "do-not-output-stderrs",
			opt.Name == "no-src-links", opt.Name == "add-changed-ok-configures", opt.Name == "no-yt-store":
		case opt.Name == "verbose":
			mf.verbose = true
		case opt.Name == "add-modules-to-results":
			mf.addModulesToResults = true
		case opt.Name == "strip-packages-from-results":
			mf.stripPackagesFromResults = true
		case opt.Name == "sandboxing":
			mf.sandboxing = true
		case opt.Name == "dump-ignored-macros":
			mf.dumpIgnoredMacros = true
			enableMacroAudit()
		case opt.Char == 1:

			mf.targets = append(mf.targets, opt.OptArg)
		}
	}

	mf.testBuildType = mf.buildType

	if mf.targetBuildType != nil {
		mf.buildType = *mf.targetBuildType
	}

	if mf.srcRoot == "" {
		mf.srcRoot = findSourceRoot(throw2(os.Getwd()))
	}

	if mf.bldRoot == "" {
		mf.bldRoot = filepath.Join(throw2(os.UserHomeDir()), ".ya", "ay")
	}

	if mf.outRoot == "" {
		mf.outRoot = filepath.Join(mf.bldRoot, "res")
	}

	if mf.installRoot == "" {
		mf.installRoot = mf.srcRoot
	}

	if len(mf.targets) == 0 {
		cwd := throw2(os.Getwd())

		if rel, err := filepath.Rel(mf.srcRoot, cwd); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			mf.targets = []string{cwd}
		}
	}

	if _, present := os.LookupEnv("YA_STRIP_PACKAGES_FROM_RESULTS"); present {
		mf.stripPackagesFromResults = true
	}

	return mf
}

func (mf *MakeFlags) applyYaConf(conf map[string]any) {
	if !mf.dist {
		mf.dist = pythonTruthy(conf["use_distbuild"])
	}

	if mf.dist {
		for name, value := range yaDistbuildFlags {
			mf.dflags[name] = value
		}
	}

	mf.stripIdle = true

	if value, ok := conf["strip_idle_build_results"]; ok {
		mf.stripIdle = pythonTruthy(value)
	}

	if value, ok := os.LookupEnv("YA_STRIP_IDLE_BUILD_RESULTS"); ok {
		mf.stripIdle = envEnabled(value)
	}

	if mf.stripIdleArg != nil {
		mf.stripIdle = *mf.stripIdleArg
	}

	if mf.runTests == 1 {
		if value, ok := conf["run_tests_size"]; ok {
			mf.runTests = max(1, min(testRunAll, pythonInt(value)))
		}
	}
}

func findSourceRoot(start string) string {
	for dir := start; ; {
		if info, err := os.Stat(filepath.Join(dir, "ya.conf")); err == nil && !info.IsDir() {
			return dir
		}

		parent := filepath.Dir(dir)

		if parent == dir {
			return start
		}

		dir = parent
	}
}

func parseKV(into map[string]string, kv string) {
	idx := strings.IndexByte(kv, '=')

	if idx < 0 {
		into[kv] = "yes"

		return
	}

	into[kv[:idx]] = kv[idx+1:]
}

func printMakeUsage(w io.Writer) {
	const usage = `usage: ay make [flags] [targets...]
  Build the targets in dependency order, executing per-node cmds.
  Without targets, builds the current directory relative to the source root.

layout flags:
  --source-root <path>          Source tree root.
  -B, --build-dir <path>        Build directory (default: ~/.ya/ay).
  -o, --output <path>           Output staging dir (default: <build-dir>/res).
  -I, --install <path>          Install outputs into this directory (default: source-root).

execution flags:
  -h, --help                    Show this help.
  -j, --jobs <N>                Parallel exec slots (default: NumCPU); 0 = generate the graph only, no execution.
  -k, --keep-going              Continue past per-node failures.
  --clear                       Move cas/tmp/uid into grb at start (fresh build cache).
  --cmd-prefix <suffix>=<pfx>   Prepend <pfx> tokens before any command arg whose path
                                ends with <suffix> (repeatable). E.g. run fetched glibc
                                binaries through a loader: bin/java=/bin/ld.linux-so.2
  -T, --ninja                   Ninja-style per-line output (default: in-place repaint).
  -t, -tt, -ttt                 Generate test nodes (small / +medium / +large).
  -A, --run-all-tests           Generate test nodes of all sizes.
  --stat                        Print the 10 longest tasks and per-kind totals after the build.
  -G, --dump-graph              With -j 0, write the generated graph as JSON to stdout.
  --strip-packages-from-results  Remove package results and their unreachable dependencies from the dump.
  --dump-ignored-macros         With -j 0, print service-keyword macro args no handler models.
  --verbose                     Emit Gen-time diagnostics (unsupported sysincl records, …) to stderr.
  --sandboxing                  Set SANDBOXING=yes and run every node in an isolated
                                source/build sandbox; with -G, keep $(S) inputs in the dump.
  --tree-index <dir>            Keep facts about source files in <dir>, keyed by VCS object
                                ids, and take them from there instead of reading the files.
                                In an arc or git checkout (.arc or .git in the source root)
                                this is on by default, in <build dir>/tree.
  --no-tree-index               Read the source files; do not use or fill the index.
  --tree-shared <path>          Also look facts up in <path>: one index file or a directory
                                of them. It is only read, never changed.
  --tree-compact                Leave in the index directory only the facts this run used.

configuration flags:
  -r, --release                 Build type release.
  -d, --debug                   Build type debug (default).
  --xbuild <value>              Build type <value> (overrides -r/-d).
  --musl                        MUSL=yes.
  --build <value>               Build type <value>, as --xbuild.
  --target-platform <id>        Target platform id (default: <host>).
  --target-platform-build-type T  Target build type; overrides --build.
  --target-platform-flag KEY=V  Target-axis -D flag (repeatable).
  --target-platform-tests       Generate test nodes, as -t.
  --host-platform <id>          Host platform id (default: <host>).
  --host-build-type <value>     Host build type (default: release).
  -D, --define KEY=VALUE        Target-axis -D flag (repeatable).
  --host-platform-flag KEY=V    Host-axis -D flag (repeatable).

target flags:
  -C, --target <dirs>           Targets separated by ';', as positional ones
                                (repeatable). Several targets make one graph.

ya compatibility flags:
  -x                            Accepted from ya command lines, not modeled.
  --test-size <size>            Emit only test suites of these sizes
                                (repeatable).
  --test-tag <tags>             Select test tags; prefix exclusions with -
  --test-type <types>          Select test suite types; prefix exclusions with -
                                (repeatable).
  --dist                        Configure for distbuild: ymake_conf.py runs
                                without -l.
  --ignore-nodes-exit-code      Accepted, not modeled.
  --warning-mode <modes>        Accepted, not modeled.
  --cache-tests                 Test outputs are tarred (no dir outputs).
  --output-only-tests           Accepted, not modeled.
  --cache-namespace <name>      Accepted, not modeled.
  --report-skipped-suites       Accepted, not modeled.
  --tests-retries <n>           Schedule n test runs and merge their results.
  --backup-test-results         Accepted, not modeled.
  --add-modules-to-results      Accepted, not modeled.
  --do-not-output-stderrs       Accepted, not modeled.
  --no-src-links                Accepted, not modeled.
  --add-changed-ok-configures   Accepted, not modeled.
  --no-yt-store                 Accepted, not modeled.
`

	fmt.Fprint(w, colorizeMakeUsage(usage))
}

func colorizeMakeUsage(s string) string {
	lines := strings.Split(s, "\n")

	for i, line := range lines {
		switch {
		case strings.HasSuffix(line, "flags:"):
			lines[i] = clHeader(line)
		case strings.HasPrefix(line, "usage:"):
			lines[i] = clHeader("usage:") + line[len("usage:"):]
		default:
			lines[i] = colorizeFlagLine(line)
		}
	}

	return strings.Join(lines, "\n")
}

func colorizeFlagLine(line string) string {
	trimmed := strings.TrimLeft(line, " ")

	if !strings.HasPrefix(trimmed, "-") {
		return line
	}

	indent := line[:len(line)-len(trimmed)]
	gap := strings.Index(trimmed, "  ")

	return indent + clFlag(trimmed[:gap]) + trimmed[gap:]
}
