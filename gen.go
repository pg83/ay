package main

import (
	"errors"
	"fmt"
	"iter"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

var acknowledgedMacros = map[string]struct{}{
	"ALICE_TYPED_CALLBACK":            {},
	"SOURCE_GROUP":                    {},
	"SET_APPEND_WITH_GLOBAL":          {},
	"RECURSE":                         {},
	"RECURSE_FOR_TESTS":               {},
	"RECURSE_ROOT_RELATIVE":           {},
	"LICENSE":                         {},
	"PROVIDES":                        {},
	"SUPPRESSIONS":                    {},
	"ENV":                             {},
	"OWNER":                           {},
	"OPENSOURCE_PROJECT":              {},
	"IDE_FOLDER":                      {},
	"TAG":                             {},
	"SIZE":                            {},
	"TIMEOUT":                         {},
	"STYLE_PYTHON":                    {},
	"NO_PYTHON2":                      {},
	"NO_YMAKE_PYTHON":                 {},
	"TOOLCHAIN":                       {},
	"USE_LIGHT_PY2CC":                 {},
	"SPLIT_FACTOR":                    {},
	"FORK_TESTS":                      {},
	"FORK_SUBTESTS":                   {},
	"REQUIREMENTS":                    {},
	"DATA":                            {},
	"TEST_SRCS":                       {},
	"TASKLETSUPPORT":                  {},
	"DEFAULT":                         {},
	"USE_CXX":                         {},
	"DEFINE_VARIABLE":                 {},
	"PYTHON3":                         {},
	"RESTRICT_PATH":                   {},
	"JAVA_SRCS":                       {},
	"JAVA_CLASSPATH_IGNORE_CONFLICTZ": {},
	"DISABLE":                         {},
	"BUILD_ONLY_IF":                   {},
	"NO_BUILD_IF":                     {},
	"INCLUDE_TAGS":                    {},
	"ONLY_TAGS":                       {},
	"EXCLUDE_TAGS":                    {},

	"FROM_SANDBOX":      {},
	"JAVA_PROTO_PLUGIN": {},

	"SPLIT_CODEGEN":             {},
	"DECIMAL_MD5_LOWER_32_BITS": {},
	"STYLE_DETEKT":              {},
	"DEFAULT_JDK_VERSION":       {},
}

var acknowledgedTokSet = func() BitSet {
	var b BitSet

	for name := range acknowledgedMacros {
		b.add(uint32(tokByName[name]))
	}

	return b
}()

var dirLoopsReported, makeFilesReported, chkPeersReported bool

const (
	variantDemandShift   = 5
	variantDemandMask    = uint16(0x7) << variantDemandShift
	variantPIC           = uint16(1) << 14
	peerKindImplicit     = 0
	peerKindUserPeer     = 2
	peerKindUnitTestPeer = 3
	KindForeignDescent   = KindJavaTestable + 1
	memoChunkMax         = 32
)

const (
	moduleEntered moduleRedirect = iota
	moduleExcluded
	moduleReentered
)

type ModuleEmitResult struct {
	excluded                        bool
	dynamicLink                     bool
	ToolRequired                    bool
	missingMakefile                 bool
	ToolPath                        ARG
	ForeignTool                     *ForeignTool
	deferredWarnings                *moduleWarnings
	testDependencyModule            TestDependencyModule
	ModuleVariants                  uint16
	IncludedDeps                    *ModuleIncludedDeps
	SearchScope                     *CommandScope
	exportAt                        int32
	GlobalSources                   []VFS
	PchFlagsGlobal                  []ANY
	JavaClosure                     []VFS
	DocsClosure                     []VFS
	ARRef                           NodeRef
	ARPath                          *VFS
	isPROGRAM                       bool
	LDRef                           NodeRef
	LDPath                          *VFS
	ArchiveFile                     VFS
	GlobalRef                       *NodeRef
	GlobalPath                      *VFS
	GlobalObjectRefs                []NodeRef
	GlobalObjectPaths               []VFS
	WholeArchiveRefs                []NodeRef
	WholeArchivePaths               []VFS
	WholeArchiveCmdPaths            []VFS
	AddInclGlobal                   []VFS
	ProtoInclude                    []VFS
	RosInclude                      []VFS
	FbsNamespaces                   []FbsNamespaceVar
	MlaunchDeps                     []string
	SwigInclude                     []VFS
	ScInclude                       []VFS
	ScDirectInclude                 []VFS
	FlatcInclude                    []VFS
	AddInclOneLevel                 []VFS
	AddInclUserGlobal               []VFS
	CFlagsGlobal                    []CompilerFlagValue
	CXXFlagsGlobal                  []CompilerFlagValue
	COnlyFlagsGlobal                []CompilerFlagValue
	LinkExcludeLibraries            []ANY
	ObjAddLibsGlobal                []ANY
	LDFlagsGlobal                   []LinkerFlagValue
	GoLDFlagsGlobal                 []LinkerFlagValue
	RPathFlagsGlobal                []ANY
	PeerArchiveClosureRefs          []NodeRef
	PeerArchiveClosurePaths         []VFS
	isPyLibrary                     bool
	PeerGlobalClosureRefs           []NodeRef
	PeerGlobalClosurePaths          []VFS
	PeerWholeArchiveClosureRefs     []NodeRef
	PeerWholeArchiveClosurePaths    []VFS
	PeerWholeArchiveCmdClosurePaths []VFS
	PeerDynamicClosureRefs          []NodeRef
	PeerDynamicClosurePaths         []VFS
	SbomComponentRef                *NodeRef
	SbomComponentPath               *VFS
	PeerSbomClosureRefs             []NodeRef
	PeerSbomClosurePaths            []VFS
	InducedDeps                     ParsedIncludeSet
	InducedTyped                    []TypedInclude
	peerFromRules                   []peerLocalRule
	noStartTarget                   bool
	peerReach                       *PeerReach
	// MODULE_TAG of the module, which an explicit PEERDIR from a tagged module checks
	// against its PEERDIR_TAGS.
	ModuleTag STR
	// .FINAL_TARGET of the module configuration (TModule::IsFinalTarget): a TOOL or a BUNDLE
	// takes a final target of the directory only (NPeers::GetPeerNode, FindAnyFinalTarget).
	FinalTarget bool
	// The configuration of the module makes it neither a static library nor a proxy one
	// (Conf.modulePeerable), so a module that filters its peers does not take it.
	unpeerable             bool
	cowPartial             bool
	ModuleStmtName         TOK
	persisted              bool
	fixedName              bool
	DescClosure            []DescProtoPeer
	ResourceGlobalClosure  []ResourceDecl
	privateResourceGlobals []ResourceDecl
	java                   *JavaModule
	TestSuites             []*TestSuite
	testProject            VFS
	testPeers              []*ModuleEmitResult
	variantOrder           int
	license                STR
	features               STR
	checkProvides          bool
	transitiveState        uint8
	tools                  []*ModuleEmitResult
	transitive             *transitiveInfo
	provided               *providedSummary
	reachEpoch             uint32
	blacklistRule          STR
	inIsolated             bool
	finishSeq              uint32
	testWalkEpoch          uint32
	discoverEpoch          uint32
}

func protoResultWholeArchiveCmdPaths(res *ProtoSrcsResult) []VFS {
	return slices.Concat(res.WholeArchiveCmdPaths, res.WholeArchivePaths)
}

type GenCtx struct {
	// The CPP_COW_PROTO instance being configured as the sibling of its CPP_PROTO.
	cowSibling          ModuleInstance
	cmdEvals            []*CmdEval
	cmdFragments        map[STR]*CmdTemplate
	cmdKVs              map[KV]*KV
	peerTagSets         map[STR][]STR
	varWordCache        map[STR][]ANY
	varMacroStmtCache   map[varMacroKey][]Stmt
	dirs                DirEvaluations
	dependencyInstances map[STR][]ModuleInstance
	dependencyBuilds    map[STR][]TestBuildDependency
	configuration       ConfigurationDependencies
	fs                  *Tree
	parsers             *IncludeParserManager
	emit                *StreamingEmitter
	onWarn              func(Warn)
	warningSink         *moduleWarnings
	whereModule         VFS
	keepGoing           bool
	na                  *NodeArenas
	inclArgValues       [2]Vec[STR]
	resHashScratch      []string
	resHashBuf          []byte
	resDashBuf          []byte
	resB64Scratch       []byte
	inclArgs            InclArgMemo
	memo                *moduleMemo
	refSlices           *SliceCache[NodeRef]
	vfsSlices           *SliceCache[VFS]
	argSlices           *SliceCache[ANY]
	declSlices          *SliceCache[ResourceDecl]
	results             *BumpAllocator[ModuleEmitResult]
	dirSlices           *SliceCache[IncludeDirective]
	descSlices          *SliceCache[DescProtoPeer]
	tcMemo              map[ToolchainKey]ModuleToolchain
	javaRules           *IntMap[[]*javaDMRules]
	jc                  javaClosureScratch
	javaDMBuf           []ANY
	javaExclBuf         []ANY
	javaRawVars         map[STR]javaRawVar
	javaScratch         []byte
	javaRuleTokens      map[ANY]javaRuleToken
	javaRuleExpansions  map[javaRuleExpansion][]ANY
	dllForStack         []string
	includeStack        []STR
	walking             map[ModuleInstance]bool
	firstPassTags       map[ModuleInstance]submoduleTags
	cyclesTolerated     int
	traceStack          []string
	scannerTarget       *IncludeScanner
	scannerHost         *IncludeScanner
	buckets             *BucketCache
	chkPeersBuckets     map[chkPeersBucketKey]chkPeersBucketOwners
	chkPeersOwners      []VFS
	chkPeersVisit       uint32
	chkPeersWalk        uint32
	chkPeersQueue       []*ModuleEmitResult
	sharedEntries       map[sharedEntryKey]*sharedEntry
	otherSubmodules     []otherSubmodules
	moduleByRef         DenseMap[NodeRef, *ModuleEmitResult]
	tools               DenseMap[ARG, *ModuleEmitResult]
	toolsBuilding       []ARG
	javaPeerStack       []string
	targetTools         DenseMap[ARG, *ModuleEmitResult]
	frames              []*ModuleFrame
	frameDepth          int
	exportLog           PageVec[ExportEntry]
	exportLen           int32
	exportRoots         [][2]int32
	exportOrder         []*ModuleEmitResult
	py3ccHeadChunk      []ANY
	scripts             ScriptDeps
	fetchRefs           *DenseMap[STR, NodeRef]
	host                *Platform
	target              *Platform
	vcsRef              NodeRef
	testMode            bool
	peerTests           bool
	testRoots           []*ModuleEmitResult
	tests               *TestOpts
	sbomEnabled         bool
	autoincludeIdx      *AutoincludeIndex
	parsedFiles         map[STR]*MakeFile
	includeMemos        *IncludeMemos
	goEnvMemo           map[[2]STR]EnvVars
	goImportDirs        map[goImportKey]STR
	testWalkEpoch       uint32
	canonicalResources  map[STR][]string
	javaSetVars         SetVars
	frameSerial         uint32
	scannerTargetPIC    *IncludeScanner
	roots               map[ModuleInstance]bool
	rootPaths           map[VFS]bool
	resourceEnv         resourceEnvScratch
	testEnvTemplates    map[testEnvKey]testEnvTemplate
	testAnys            []ANY
	testInputs          []VFS
	testOutputs         []VFS
	testCmds            []Cmd
	testDeps            []NodeRef
	javaGlobKeys        []javaGlobKey
	targetDirs          map[STR]bool
	rootDemand          ModuleDemand
	loops               *moduleLoops
	plainCycles         int
	peerPolicyErrors    [2][]Warn
	excluded            map[VFS]bool
	addInclDirExists    map[VFS]bool
	generatedModules    int
	noModuleRefs        map[VFS]bool
	licenses            *licenseConf
	startModules        []*ModuleEmitResult
	peerLists           *BumpAllocator[*ModuleEmitResult]
	blacklist           *Blacklist
	isolated            *IsolatedProjects
	firstTool           *ModuleEmitResult
	unreadable          map[string]bool
	lastSrcDir          [2]string
	scopeOnly           []string
	checkDependsInDart  bool
	finishSeq           uint32
	finishOrderBroken   bool
	discoverEpoch       uint32
	spareFrames         []*ModuleFrame
}

type moduleMemoEntry struct {
	result   *ModuleEmitResult
	peer     PeerRequest
	tags     STR
	variant  uint16
	resolved uint16
}

type moduleMemoChunk struct {
	entries []moduleMemoEntry
	older   *moduleMemoChunk
}

type moduleMemo struct {
	newest  Vec[*moduleMemoChunk]
	chunks  *BumpAllocator[moduleMemoChunk]
	entries *BumpAllocator[moduleMemoEntry]
}

func newModuleMemo() *moduleMemo {
	return &moduleMemo{chunks: newBumpAllocator[moduleMemoChunk](), entries: newBumpAllocator[moduleMemoEntry]()}
}

func (m *moduleMemo) newestChunk(path STR) *moduleMemoChunk {
	if row := dirRows.rowOf(path); int(row) < len(m.newest.s) {
		return m.newest.s[row]
	}

	return nil
}

func (m *moduleMemo) each(path STR) iter.Seq[*moduleMemoEntry] {
	return func(yield func(*moduleMemoEntry) bool) {
		for c := m.newestChunk(path); c != nil; c = c.older {
			for i := len(c.entries) - 1; i >= 0; i-- {
				if !yield(&c.entries[i]) {
					return
				}
			}
		}
	}
}

func (m *moduleMemo) add(path STR, entry moduleMemoEntry) {
	row := dirRows.rowFor(path)

	m.newest.ensureLen(int(row) + 1)

	c := m.newest.s[row]

	if c == nil || len(c.entries) == cap(c.entries) {
		size := 2

		if c != nil {
			size = min(2*cap(c.entries), memoChunkMax)
		}

		block := m.entries.alloc(size)[:0:size]

		m.entries.commit(size)

		chunk := m.chunks.one()

		*chunk = moduleMemoChunk{entries: block, older: c}
		c = chunk
		m.newest.s[row] = c
	}

	c.entries = append(c.entries, entry)
}

type genPass struct {
	loops    *moduleLoops
	excluded map[VFS]bool
}

func runGenIntoWithResources(fs *Tree, parsers *IncludeParserManager, targets MakeTargets, hostP, targetP *Platform, emitter *StreamingEmitter, onWarn func(Warn), tests *TestOpts, keepGoing bool, rootDemand ModuleDemand, pass genPass) *GenCtx {
	ctx := newGenCtx(fs, parsers, hostP, targetP, emitter, onWarn, tests, keepGoing)

	ctx.loops, ctx.excluded = pass.loops, pass.excluded
	emitter.stripIdleBuildResults = tests != nil && tests.stripIdle

	discovered := make([]DiscoveredTargets, 0, len(targets.StartDirs))
	all := make([]DiscoveredModule, 0, len(targets.StartDirs))

	// A start directory without a makefile is a directory node of no project
	// (StaticConfigureGraph, devtools/ymake/main.cpp): it configures nothing.
	for _, t := range targets.StartDirs {
		dir := source(cleanDir(t))

		if !fs.isFileID(dir.rel(), strYaMake) {
			continue
		}

		found := discoverRecursedTargets(ctx, dir)

		if found.Root.Declaration != nil {
			all = append(all, found.Root)
		}

		discovered = append(discovered, found)
	}

	for _, targets := range discovered {
		all = append(all, targets.Recursed...)
	}

	ctx.roots = make(map[ModuleInstance]bool, len(all))
	ctx.rootPaths = make(map[VFS]bool, len(all))
	ctx.targetDirs = make(map[STR]bool, len(targets.StartDirs))
	ctx.rootDemand = rootDemand

	for _, t := range targets.StartDirs {
		ctx.targetDirs[internStr(cleanDir(t))] = true
	}

	for _, target := range all {
		ctx.roots[ctx.rootInstanceForDeclarationVFS(target.Path, demandNone, target.Declaration)] = true
		ctx.rootPaths[target.Path] = true
	}

	for _, targets := range discovered {
		ctx.genTarget(targets, rootDemand)
	}

	for _, target := range all {
		if target.Declaration != nil && isJavaModuleType(target.Declaration.Name) {
			ctx.genJavaTests(target.Path, target.Declaration.Name)
		}

		ctx.collectConfiguredSubmoduleTests(target.Path)
	}

	ctx.checkTransitiveRequirements()

	ctx.configureDependencies()

	suites := ctx.prepareDiscoveredModuleTests(discovered)

	ctx.configureOtherSubmodules()
	ctx.flushFbsFlatcRecipes()
	ctx.bindCommandScopes()
	ctx.bindForeignTools()

	if tests != nil && targetP.ifEnv.bool(envCppAnalysisMode) {
		ctx.emit.results = ctx.emit.results[:0]
	}

	ctx.emitDiscoveredModuleTests(suites)
	ctx.scannerTarget.fixer.finish(ctx.emit)
	ctx.initUserTargets(targets.Targets)

	if ctx.buckets.h1Mismatches > 0 {
		onWarn(Warn{
			Kind: WarnBucketHash,
			Message: fmt.Sprintf("%d h1 mismatches, %d buckets in overflow (pair-collision headroom shrinking)",
				ctx.buckets.h1Mismatches, ctx.buckets.overflowed),
		})
	}

	return ctx
}

func cleanDir(dir string) string {
	if clean := filepath.Clean(dir); clean != "." {
		return clean
	}

	return ""
}

func newGenCtx(fs *Tree, parsers *IncludeParserManager, hostP, targetP *Platform, emitter *StreamingEmitter, onWarn func(Warn), tests *TestOpts, keepGoing bool) *GenCtx {
	plainEmit := emitter
	scriptTbl := buildScriptTable(fs)

	if ownershipOn {
		for _, deps := range scriptTbl {
			registerOwnedSlice(deps)
		}
	}

	fetchRefs := emitter.fetchRefs
	targetReg := newCodegenRegistry(plainEmit.nodeArenas())
	hostReg := newCodegenRegistry(plainEmit.nodeArenas())

	ctx := &GenCtx{
		fs:        fs,
		parsers:   parsers,
		emit:      plainEmit,
		onWarn:    onWarn,
		keepGoing: keepGoing,
		na:        plainEmit.nodeArenas(),
		memo:      newModuleMemo(),

		refSlices:   newSliceCache[NodeRef](1 << 12),
		vfsSlices:   newSliceCache[VFS](1 << 12),
		argSlices:   newSliceCache[ANY](1 << 8),
		declSlices:  newSliceCache[ResourceDecl](1 << 3),
		results:     newBumpAllocator[ModuleEmitResult](),
		peerLists:   newBumpAllocator[*ModuleEmitResult](),
		dirSlices:   newSliceCache[IncludeDirective](1 << 6),
		descSlices:  newSliceCache[DescProtoPeer](1 << 3),
		tcMemo:      map[ToolchainKey]ModuleToolchain{},
		javaRules:   newIntMap[[]*javaDMRules](0),
		jc:          newJavaClosureScratch(),
		javaRawVars: map[STR]javaRawVar{},

		javaRuleTokens:     map[ANY]javaRuleToken{},
		javaRuleExpansions: map[javaRuleExpansion][]ANY{},

		walking:   make(map[ModuleInstance]bool),
		host:      hostP,
		target:    targetP,
		fetchRefs: fetchRefs,
		scripts:   scriptTbl,
		testMode:  tests != nil,
		peerTests: tests != nil && targetP.ifEnv.bool(envAddPeerdirsGenTests),
		tests:     tests,

		sbomEnabled: fs.isFile(srcRootRel, sbomConfRel),

		parsedFiles:        map[STR]*MakeFile{},
		includeMemos:       newIncludeMemos(),
		goImportDirs:       map[goImportKey]STR{},
		canonicalResources: map[STR][]string{},
		javaSetVars:        SetVars{vals: map[STR]STR{}, appends: map[STR]setVarChain{}},
		varMacroStmtCache:  map[varMacroKey][]Stmt{},
	}

	ctx.inclArgs = InclArgMemo{m: &ctx.inclArgValues}
	ctx.buckets = newBucketCache()
	ctx.onWarn = func(w Warn) {
		if w.Kind == WarnMissingInclude && w.Error == "" && w.includer != 0 && ctx.whereModule != 0 {
			w.Where, w.Error = makeFileWhere(ctx.whereModule.relString()), unresolvedIncludeError(w)
		}

		if ctx.warningSink != nil {
			ctx.warningSink.own = append(ctx.warningSink.own, w)
		} else {
			onWarn(w)
		}
	}

	fs.onReadError = func(rel string, errno syscall.Errno) {
		text := errno.Error()

		if ctx.unreadable == nil {
			ctx.unreadable = map[string]bool{}
		}

		ctx.unreadable[rel] = true

		onWarn(Warn{Kind: WarnMisconfiguration, Where: "At top level", Error: "Cannot read source file $S/" + rel + ": " + strings.ToUpper(text[:1]) + text[1:] + " (" + strconv.Itoa(int(errno)) + ")"})
	}

	for _, p := range [...]*Platform{targetP, hostP} {
		if policies := p.peerPolicies; policies != nil {
			for _, msg := range policies.errors {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: "At top level", Error: msg})
			}
		}
	}

	for _, p := range [...]*Platform{targetP, hostP} {
		for _, msg := range p.conf.confErrors() {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: "At top level", Error: msg})
		}
	}

	for _, msg := range forcedDMExceptionErrors(targetP.ifEnv) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: "At top level", Error: msg})
	}

	ctx.scopeOnly = strings.Fields(targetP.ifEnv.expand(targetP.ifEnv.string(envModuleScopeOnlyVars)))
	ctx.checkDependsInDart = stringIsTruthy(targetP.ifEnv.string(envCheckDependsInDart))
	ctx.licenses = ctx.loadLicenseConf(targetP.ifEnv)
	ctx.autoincludeIdx = loadAutoincludeIndex(fs, targetP.ifEnv, onWarn)
	ctx.blacklist = ctx.loadBlacklist(targetP.ifEnv)
	ctx.isolated = ctx.loadIsolatedProjects(targetP.ifEnv)

	targetSysincl := newSysinclCtx(loadSysInclSet(parsers, targetP, onWarn))
	targetScanner := newIncludeScannerWith(parsers, targetSysincl, ctx.onWarn, ctx.buckets)

	targetScanner.fixer = newIncludeFixer()
	targetScanner.codegen = targetReg

	targetReg.moduleOutputDeps = ctx.moduleOutputIncludedDeps
	targetScanner.moduleByRef = &ctx.moduleByRef

	hostSysincl := targetSysincl

	if !slices.Equal(hostP.Sysincl, targetP.Sysincl) {
		hostSysincl = newSysinclCtx(loadSysInclSet(parsers, hostP, onWarn))
	}

	hostScanner := newIncludeScannerWith(parsers, hostSysincl, ctx.onWarn, ctx.buckets)

	hostScanner.fixer = targetScanner.fixer
	hostScanner.codegen = hostReg

	hostReg.moduleOutputDeps = ctx.moduleOutputIncludedDeps
	hostScanner.moduleByRef = &ctx.moduleByRef
	ctx.scannerTarget = targetScanner

	if ctx.blacklist != nil || ctx.isolated != nil {
		targetScanner.scanned = ctx.scannedFile
	}

	ctx.scannerHost = hostScanner
	ctx.vcsRef = emitVCSNode(ctx.emit, ctx.host)

	return ctx
}

type DirEvaluation struct {
	recurses     []VFS
	owned        ownerChain
	subscribers  []STR
	recurseKinds []TOK
	path         VFS
	module       *ModuleStmt
	declared     bool
	recorded     bool
}

type DirEvaluations struct {
	platforms []*Platform
	rows      [][]*DirEvaluation
}

func (d *DirEvaluations) slot(platform *Platform) int {
	for i, p := range d.platforms {
		if p == platform {
			return i
		}
	}

	d.platforms = append(d.platforms, platform)
	d.rows = append(d.rows, nil)

	return len(d.platforms) - 1
}

func (d *DirEvaluations) get(dir VFS, platform *Platform) *DirEvaluation {
	if rows, row := d.rows[d.slot(platform)], dirRows.rowOf(dir.rel()); int(row) < len(rows) {
		return rows[row]
	}

	return nil
}

func (d *DirEvaluations) put(evaluation *DirEvaluation, platform *Platform) {
	i, row := d.slot(platform), int(dirRows.rowFor(evaluation.path.rel()))

	if row >= len(d.rows[i]) {
		grown := make([]*DirEvaluation, max(row+1, 2*len(d.rows[i])))

		copy(grown, d.rows[i])
		d.rows[i] = grown
	}

	d.rows[i][row] = evaluation
}

func (d *DirEvaluations) eachPlatform(first *Platform, visit func(*DirEvaluation)) {
	start := d.slot(first)

	for i := range d.rows {
		for _, evaluation := range d.rows[(start+i)%len(d.rows)] {
			if evaluation != nil {
				visit(evaluation)
			}
		}
	}
}

func (ctx *GenCtx) dirEntry(dir VFS, platform *Platform) *DirEvaluation {
	if evaluation := ctx.dirs.get(dir, platform); evaluation != nil {
		return evaluation
	}

	evaluation := &DirEvaluation{path: dir}

	ctx.dirs.put(evaluation, platform)

	return evaluation
}

func (ctx *GenCtx) dirDeclaration(dir VFS, platform *Platform) *ModuleStmt {
	instance := ctx.rootInstanceForDeclarationVFS(dir, demandNone, nil)

	instance.Platform = platform

	return ctx.declaredModule(instance)
}

func dirSourceOf(dir STR) VFS {
	if dir.cleanPath() {
		return dir.source()
	}

	return source(cleanDir(dir.string()))
}

func (ctx *GenCtx) moduleName(dir string) TOK {
	return ctx.moduleNameVFS(source(cleanDir(dir)))
}

func (ctx *GenCtx) moduleNameVFS(dir VFS) TOK {
	if declaration := ctx.dirDeclaration(dir, ctx.target); declaration != nil {
		return declaration.Name
	}

	return 0
}

func (ctx *GenCtx) rootInstance(dir string, demand ModuleDemand) ModuleInstance {
	return ctx.rootInstanceVFS(source(cleanDir(dir)), demand)
}

func (ctx *GenCtx) rootInstanceVFS(dir VFS, demand ModuleDemand) ModuleInstance {
	return ctx.rootInstanceForDeclarationVFS(dir, demand, ctx.dirDeclaration(dir, ctx.target))
}

func (ctx *GenCtx) rootInstanceForDeclaration(dir string, demand ModuleDemand, decl *ModuleStmt) ModuleInstance {
	return ctx.rootInstanceForDeclarationVFS(source(cleanDir(dir)), demand, decl)
}

func (ctx *GenCtx) rootInstanceForDeclarationVFS(dir VFS, demand ModuleDemand, decl *ModuleStmt) ModuleInstance {
	kind := KindLib
	language := LangCPP

	var name TOK

	if decl != nil {
		name = decl.Name

		if decl.Schema {
			language = LangProtoDescriptions
		}
	}

	if name == tokPy3Program || isSandboxPythonTask(name) || name == tokYqlUdf || name == tokYqlUdfContrib || name == tokDynamicLibrary || name == tokDocs || name == 0 {
		kind = KindBin
	}

	platform := ctx.target

	if name == tokGoDll {
		platform = ctx.target.pic()
	}

	return ModuleInstance{
		Path:     dir,
		Kind:     kind,
		Language: language,
		Platform: platform,
		Demand:   demand,
	}
}

func (ctx *GenCtx) genTarget(targets DiscoveredTargets, rootDemand ModuleDemand) {
	target := targets.Root
	targetDir := target.Path
	start := ctx.exportLen

	if target.Declaration != nil && isJavaModuleType(target.Declaration.Name) {
		dirs := ctx.recurseClosure(targetDir)

		ctx.genStartTarget(dirs[0])
		ctx.markExportRoot(start)

		for _, dir := range dirs[1:] {
			ctx.genStartTarget(dir)
		}

		return
	}

	if target.Declaration != nil {
		root := genModule(ctx, ctx.rootInstanceForDeclarationVFS(targetDir, rootDemand, target.Declaration))

		for _, ref := range ctx.moduleResultRefs(ctx.rootInstanceForDeclarationVFS(targetDir, rootDemand, target.Declaration), root) {
			ctx.emit.result(ref)
		}

		variants := ctx.genMultimoduleTargets(target, root.ModuleVariants, rootDemand)

		ctx.startModules = append(append(ctx.startModules, root), variants...)
		ctx.collectConfiguredSubmoduleTests(target.Path, append(variants, root)...)
	}

	ctx.markExportRoot(start)

	for _, target := range targets.Recursed {
		dir := target.Path

		if target.Declaration != nil && isJavaModuleType(target.Declaration.Name) {
			ctx.genJavaTarget(dir, target.Declaration.Name)

			continue
		}

		sub := genModule(ctx, ctx.rootInstanceForDeclarationVFS(dir, rootDemand, target.Declaration))

		for _, ref := range ctx.moduleResultRefs(ctx.rootInstanceForDeclarationVFS(dir, rootDemand, target.Declaration), sub) {
			ctx.emit.result(ref)
		}

		variants := ctx.genMultimoduleTargets(target, sub.ModuleVariants, rootDemand)

		ctx.startModules = append(append(ctx.startModules, sub), variants...)
		ctx.collectConfiguredSubmoduleTests(target.Path, append(variants, sub)...)
	}
}

func (ctx *GenCtx) recurseClosure(root VFS) []VFS {
	seen := map[VFS]bool{}

	var out []VFS

	var walk func(dir VFS)

	walk = func(dir VFS) {
		if seen[dir] || !ctx.fs.isFileID(dir.rel(), strYaMake) {
			return
		}

		seen[dir] = true
		out = append(out, dir)

		for _, child := range ctx.discoverDir(dir).recurses {
			walk(child)
		}
	}

	walk(root)

	return out
}

func (ctx *GenCtx) ownerChain(owner VFS, platform *Platform) *ownerChain {
	return &ctx.dirs.get(owner, platform).owned
}

func (ctx *GenCtx) ownedBy(owner VFS, platform *Platform) ownerChain {
	if evaluation := ctx.dirs.get(owner, platform); evaluation != nil {
		return evaluation.owned
	}

	return ownerChain{}
}

func (ctx *GenCtx) makeFiles() []MakeFileEntry {
	withModule := map[VFS]bool{}

	var below func(dir VFS, seen map[VFS]bool) bool

	below = func(dir VFS, seen map[VFS]bool) bool {
		if has, ok := withModule[dir]; ok {
			return has
		}

		evaluation := ctx.dirs.get(dir, ctx.target)

		if evaluation == nil || seen[dir] {
			return false
		}

		seen[dir] = true

		has := evaluation.module != nil

		for _, child := range evaluation.recurses {
			has = below(child, seen) || has
		}

		withModule[dir] = has

		return has
	}

	var out []MakeFileEntry

	listed := map[VFS]bool{}

	ctx.dirs.eachPlatform(ctx.target, func(evaluation *DirEvaluation) {
		if listed[evaluation.path] {
			return
		}

		if evaluation.module == nil && !below(evaluation.path, map[VFS]bool{}) && !ctx.noModuleRefs[evaluation.path] {
			return
		}

		listed[evaluation.path] = true

		path := "$S"

		if rel := evaluation.path.relString(); rel != "" {
			path += "/" + rel
		}

		owners := make([]string, 0, len(evaluation.subscribers))

		for _, s := range evaluation.subscribers {
			owners = append(owners, s.string())
		}

		slices.Sort(owners)

		out = append(out, MakeFileEntry{Path: path, Owners: strings.Join(slices.Compact(owners), " ")})
	})

	slices.SortFunc(out, func(a, b MakeFileEntry) int { return strings.Compare(a.Path, b.Path) })

	return out
}

func (ctx *GenCtx) genStartTarget(dir VFS) {
	name := ctx.moduleNameVFS(dir)

	switch {
	case name == 0:
	case isJavaModuleType(name):
		ctx.genJavaTarget(dir, name)
	default:
		root := genModule(ctx, ctx.rootInstanceVFS(dir, demandSelf))

		if root.LDPath != nil {
			ctx.emit.result(root.LDRef)
		}

		ctx.emitGlobalResults(root)

		variants := ctx.genMultimoduleTargets(DiscoveredModule{Path: dir, Declaration: &ModuleStmt{Name: name}}, root.ModuleVariants, demandSelf)

		ctx.startModules = append(append(ctx.startModules, root), variants...)
		ctx.collectConfiguredSubmoduleTests(dir, append(variants, root)...)
	}
}

func (ctx *GenCtx) emitGlobalResults(result *ModuleEmitResult) {
	if result.GlobalRef != nil {
		ctx.emit.result(*result.GlobalRef)
	}

	for _, ref := range result.GlobalObjectRefs {
		if ref != 0 {
			ctx.emit.result(ref)
		}
	}
}

// SO_PROGRAM is a DLL whose command links an executable (module SO_PROGRAM: DLL of
// build/ymake.core.conf).
func isDllModuleType(name TOK) bool {
	return name == tokDll || name == tokDllTool || name == tokSoProgram || isPythonDllModule(name)
}

func isLinkingModuleType(name TOK) bool {
	switch name {
	case tokDllTool, tokDll, tokSoProgram, tokDynamicLibrary, tokPy2Module, tokPy3Module, tokPyAnyModule, tokYqlUdf, tokYqlUdfContrib,
		tokYqlPythonUdf, tokYqlPython3Udf, tokPrebuiltYqlPythonUdf, tokPrebuiltYqlPython3Udf:
		return true
	}

	return isProgramModuleType(name)
}

func (e *EmitContext) peerDemand() ModuleDemand {
	if e.instance.Demand == demandLinked || (e.instance.Demand == demandSelf && (isLinkingModuleType(e.d.moduleStmt.Name) || isGoModuleType(e.d.moduleStmt.Name))) {
		return demandLinked
	}

	return demandNone
}

func (ctx *GenCtx) collectConfiguredSubmoduleTests(dir VFS, results ...*ModuleEmitResult) {
	if !ctx.testMode {
		return
	}

	instance := ctx.rootInstanceVFS(dir, demandNone)
	module := ctx.moduleNameVFS(dir)

	switch module {
	case tokPy23Library, tokPy3Program:
		if len(results) > 0 {
			return
		}

		if r := ctx.memoGet(instance); r != nil {
			results = append(results, r)
		}

		if module == tokPy23Library {
			instance.Language = LangPy2
		} else {
			instance.Kind = KindLib
		}
	default:
		slices.SortStableFunc(results, func(a, b *ModuleEmitResult) int { return a.variantOrder - b.variantOrder })

		ctx.testRoots = append(ctx.testRoots, results...)

		return
	}

	if r := ctx.memoGet(instance); r != nil {
		results = append([]*ModuleEmitResult{r}, results...)
	}

	ctx.testRoots = append(ctx.testRoots, results...)
}

func (ctx *GenCtx) moduleTestSuites(results ...*ModuleEmitResult) []*TestSuite {
	var suites []*TestSuite

	for _, r := range results {
		for _, s := range r.TestSuites {
			if merged := mergeCheckSuite(suites, s); !merged {
				suites = append(suites, s)
			}
		}
	}

	return suites
}

type SuiteIndex struct {
	suites []*TestSuite
	byKey  *IntMap[[]*TestSuite]
}

func newSuiteIndex() *SuiteIndex {
	return &SuiteIndex{byKey: newIntMap[[]*TestSuite](0)}
}

func (x *SuiteIndex) add(s *TestSuite) {
	same, _ := x.byKey.cell(mix64(splitMix64(uint32(s.testType), uint32(s.projectPath))^uint64(s.name)) | 1)

	if !mergeCheckSuite(*same, s) {
		*same = append(*same, s)
		x.suites = append(x.suites, s)
	}
}

func mergeCheckSuite(suites []*TestSuite, s *TestSuite) bool {
	validation := s.testType == strValidateResource || s.testType == strValidateDataSbr

	if len(s.checkFiles) == 0 && s.styleCheck == nil && !validation {
		return false
	}

	for _, prev := range suites {
		if s.styleCheck != nil && prev.styleCheck != nil && prev.testType == s.testType && prev.projectPath == s.projectPath && prev.name == s.name {
			prev.mergeStyleFiles(s.styleCheck.Files)

			return true
		}

		if validation && prev.testType == s.testType && prev.projectPath == s.projectPath && prev.name == s.name {
			prev.inputNames = sortedUniqueSTR(append(prev.inputNames, s.inputNames...))

			return true
		}

		if prev.testType == s.testType && prev.projectPath == s.projectPath && prev.name == s.name && len(prev.checkFiles) > 0 {
			prev.checkFiles = append(prev.checkFiles, s.checkFiles...)
			prev.deps = append(prev.deps, s.deps...)
			prev.relatedPaths = sortedUniqueByText(append(prev.relatedPaths, s.relatedPaths...))

			slices.SortFunc(prev.checkFiles, vfsCompare)

			prev.checkFiles = slices.Compact(prev.checkFiles)

			return true
		}
	}

	return false
}

type DiscoveredModule struct {
	Path        VFS
	Declaration *ModuleStmt
}

type DiscoveredTargets struct {
	Root      DiscoveredModule
	Recursed  []DiscoveredModule
	TestOrder []VFS
}

func discoverRecursedTargets(ctx *GenCtx, targetDir VFS) DiscoveredTargets {
	seen := map[VFS]bool{targetDir: true}
	queue, parents := []VFS{targetDir}, []VFS{0}

	var recurses map[VFS][]VFS

	if ctx.testMode {
		recurses = map[VFS][]VFS{}
	}

	var targets DiscoveredTargets

	for at := 0; at < len(queue); at++ {
		dir := queue[at]

		if at != 0 && !ctx.fs.isFileID(dir.rel(), strYaMake) {
			ctx.onWarn(ctx.recurseError(parents[at], dir))

			continue
		}

		evaluation := ctx.discoverDir(dir)
		module, children := evaluation.module, evaluation.recurses

		if ctx.testMode {
			recurses[dir] = children
		}

		if ctx.blacklist != nil {
			for i, child := range children {
				if rule := ctx.blacklist.match(child.relString()); rule != "" && ctx.fs.isFileID(child.rel(), strYaMake) {
					ctx.reportBlacklisted(dir.relString(), child, rule, blacklistRecurseMacro(evaluation.recurseKinds[i]))
				}
			}
		}

		if at == 0 {
			targets.Root = DiscoveredModule{Path: dir, Declaration: module}
		} else if module != nil {
			targets.Recursed = append(targets.Recursed, DiscoveredModule{Path: dir, Declaration: module})
		}

		// TDGIterAddable::UseProps (devtools/ymake/add_iter.cpp) queues the TEST_RECURSES of a
		// directory before its RECURSES, each in the order of its makefile.
		for _, tests := range [2]bool{true, false} {
			for i, child := range children {
				if (evaluation.recurseKinds[i] == tokRecurseForTests) == tests && !seen[child] {
					seen[child] = true
					queue, parents = append(queue, child), append(parents, dir)
				}
			}
		}
	}

	if ctx.testMode {
		visited := map[VFS]bool{}

		var visit func(VFS)

		visit = func(dir VFS) {
			if visited[dir] {
				return
			}

			visited[dir] = true

			for _, child := range recurses[dir] {
				visit(child)
			}

			targets.TestOrder = append(targets.TestOrder, dir)
		}

		visit(targetDir)
	}

	return targets
}

func genDumpGraphWithResources(fs *Tree, parsers *IncludeParserManager, targets MakeTargets, hostP, targetP *Platform, onWarn func(Warn), tests *TestOpts, keepGoing bool, rootDemand ModuleDemand, addModulesToResults, stripPackagesFromResults bool) *Graph {
	newEmitter := func() *StreamingEmitter {
		emitter := newStreamingEmitter(nil)

		emitter.addModulesToResults = addModulesToResults
		emitter.stripPackagesFromResults = stripPackagesFromResults
		emitter.keepGoing, emitter.onWarn = keepGoing, onWarn

		return emitter
	}

	emitter := newEmitter()
	ctx := runGenIntoWithResources(fs, parsers, targets, hostP, targetP, emitter, onWarn, tests, keepGoing, rootDemand, genPass{})

	if ctx.plainCycles > 0 {
		loops := &moduleLoops{}

		emitter = newEmitter()
		ctx = runGenIntoWithResources(fs, parsers, targets, hostP, targetP, emitter, onWarn, tests, keepGoing, rootDemand, genPass{loops: loops})

		if bad := loops.badLoops(ctx.plainModuleDir); len(bad) > 0 {
			removed := loops.removed(bad, ctx.plainModuleDir)

			if dirLoopsReported {
				loops.reportBadLoops(bad, removed, onWarn)
			}

			excluded := make(map[VFS]bool, len(removed))

			for _, m := range removed {
				excluded[m] = true
			}

			emitter = newEmitter()
			ctx = runGenIntoWithResources(fs, parsers, targets, hostP, targetP, emitter, onWarn, tests, keepGoing, rootDemand, genPass{excluded: excluded})
		}
	}

	ctx.flushPeerPolicyErrors(onWarn)

	var makeFiles []MakeFileEntry

	if makeFilesReported && ctx.generatedModules > 0 {
		makeFiles = ctx.makeFiles()
	}

	g := finalize(emitter, ctx.platformRank)

	g.makeFiles = makeFiles

	return g
}

func programBinaryName(instance ModuleInstance, moduleStmt *ModuleStmt) string {
	if moduleStmt != nil && moduleStmt.Name == tokUnittestFor {
		return fullPathTestName(instance.Path.relString())
	}

	if moduleStmt != nil && len(moduleStmt.Args) > 0 {
		return moduleStmt.Prefix + moduleStmt.Args[0].string()
	}

	if moduleStmt != nil && (isUnitTestModule(moduleStmt.Name) || isPythonTestModule(moduleStmt.Name)) {
		return moduleStmt.Prefix + fullPathTestName(instance.Path.relString())
	}

	return baseName(instance.Path.relString())
}

func prebuiltProgramName(instance ModuleInstance, moduleStmt *ModuleStmt) string {
	return programBinaryName(instance, moduleStmt) + instance.Platform.programSuffix()
}

func moduleRealPrjName(dir string, stmt *ModuleStmt, unit ModuleUnit) string {
	if arg := moduleRealPrjNameArg(stmt); arg != 0 {
		return arg.string()
	}

	return moduleDerivedPrjName(dir, unit)
}

func moduleRealPrjNameArg(stmt *ModuleStmt) ANY {
	args := stmt.Args

	if stmt.Name == tokUnittestFor && len(args) > 0 {
		args = args[1:]
	}

	for i := 0; i < len(args); i++ {
		if args[i] == kwPREFIX.any() {
			i++

			continue
		}

		return args[i]
	}

	return 0
}

func moduleDerivedPrjName(dir string, unit ModuleUnit) string {
	switch {
	case isUnitTestModule(unit.Type) || isPythonTestModule(unit.Type) || unit.Type == tokExectest:
		return fullPathTestName(dir)
	case isDllModuleType(unit.Type):
		return javaRealPrjName(dir, javaNameTwoDirs)
	case isLinkingModuleType(unit.Type):
		return baseName(dir)
	}

	return realPrjName(dir)
}

func unittestForPeer(moduleStmt *ModuleStmt) STR {
	if moduleStmt == nil || moduleStmt.Name != tokUnittestFor || len(moduleStmt.Args) == 0 {
		return 0
	}

	if a := moduleStmt.Args[0].str(); a.cleanPath() {
		return a
	}

	return internStr(path.Clean(moduleStmt.Args[0].string()))
}

func parsedFileKey(id STR) STR {
	if id.cleanPath() {
		return id
	}

	return internStr(id.cleanRel())
}

func (ctx *GenCtx) parseFileCached(id STR) []Stmt {
	key := parsedFileKey(id)

	if mf, ok := ctx.parsedFiles[key]; ok {
		return mf.Stmts
	}

	mf := throw2(parseFileClean(ctx.fs, key, ctx.includeMemos))

	ctx.parsedFiles[key] = mf

	return mf.Stmts
}

func moduleStmts(ctx *GenCtx, dir string) []Stmt {
	key := parsedFileKey(internJoined(dir, "ya.make"))

	if mf, ok := ctx.parsedFiles[key]; ok {
		return mf.Stmts
	}

	mf, err := parseFileClean(ctx.fs, key, ctx.includeMemos)

	if err != nil {
		var pe *ParseError

		if !errors.As(err, &pe) || !pe.Lexer && pe.IncludeLoop == nil {
			throw(err)
		}

		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Message: err.Error(), Where: makeFileWhere(dir), Error: makefileParseError(ctx.fs, pe)})

		mf = &MakeFile{Path: pe.File}
	}

	if len(ctx.unreadable) != 0 {
		if rel := joinRel(dir, "ya.make"); ctx.unreadable[rel] {
			ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(dir), Error: "File '$S/" + rel + "' is unreadable"})
		}
	}

	ctx.parsedFiles[key] = mf

	return mf.Stmts
}

func (ctx *GenCtx) autoincludeStmts(dir string, onWarn func(Warn)) []Stmt {
	inc, ok := ctx.autoincludeIdx.lintersMakeIncFor(dir)

	if !ok {
		return nil
	}

	if !ctx.fs.isFileVFS(inc) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(dir), Error: lintersMakeIncName + " must be present at [[imp]]$S/" + dir + "[[rst]] when the path is specified in any of " + ctx.autoincludeIdx.paths})

		return nil
	}

	stmts := ctx.parseFileCached(inc.rel())

	if slices.ContainsFunc(stmts, func(s Stmt) bool { _, end := s.(*EndStmt); return end }) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(dir), Error: makefileParseError(ctx.fs, &ParseError{IncludeLoop: []string{dir + "/ya.make", inc.relString(), inc.relString()}})})

		return nil
	}

	return stmts
}

func applyImplicitPeerdirs(ctx *GenCtx, instance ModuleInstance, d *ModuleData, env Environment) {
	needProto := isPythonProtoModule(d)
	hasProto := false

	for _, meta := range d.srcs {
		if needProto && srcExtClassOf(meta.Source) == srcExtProto {
			hasProto = true

			break
		}
	}

	if needProto {
		modulePath := instance.Path.relString()

		for _, src := range d.pySrcs {
			hasProto = hasProto || srcExtClassOf(src) == srcExtProto
		}

		if hasProto && !strings.HasPrefix(modulePath, "contrib/libs/protobuf/builtin_proto") &&
			!strings.HasPrefix(modulePath, "contrib/python/protobuf") {
			d.peerdirs = append(d.peerdirs, strContribPythonProtobuf.any())
		}
	}

	for _, src := range d.pySrcs {
		if srcExtClassOf(src) == srcExtEv {
			d.peerdirs = append(d.peerdirs, strContribLibsProtobuf.any(), strLibraryCppEventlogProto.any())

			break
		}
	}

	if len(d.pyProtoPlugins) > 0 {
		for _, src := range d.pySrcs {
			if srcExtClassOf(src) == srcExtProto {
				hasProto = true

				break
			}
		}

		if hasProto {
			for _, plugin := range d.pyProtoPlugins {
				d.peerdirs = append(d.peerdirs, plugin.Deps...)
			}
		}
	}

	if pyImportCheckRequested(instance, d, env) {
		if peer := strLibraryPythonTestingImportTest; instance.Path.rel() != peer {
			d.peerdirs = append(d.peerdirs, peer.any())
		}
	}

	if ctx.sbomEnabled && !d.flags.NoRuntime && !effectiveNoPlatform(d.flags) && !isGoModuleType(d.moduleStmt.Name) && !strings.HasPrefix(instance.Path.relString(), "contrib/libs/cxxsupp") {
		d.peerdirs = append(d.peerdirs, strContribLibsCxxsupp.any())
	}
}

func appendUserPeerAddIncl(deduper *DeDuper, out []VFS, oneLevelOnly map[VFS]struct{}, pr *ModuleEmitResult) ([]VFS, map[VFS]struct{}) {
	for _, p := range pr.AddInclUserGlobal {
		if deduper.addStable(p.strID()) {
			out = append(out, p)
		}
	}

	for _, p := range pr.AddInclOneLevel {
		if oneLevelOnly == nil {
			oneLevelOnly = map[VFS]struct{}{}
		}

		oneLevelOnly[p] = struct{}{}
	}

	for _, p := range pr.AddInclGlobal {
		if deduper.addStable(p.strID()) {
			out = append(out, p)
		}

		if oneLevelOnly != nil {
			delete(oneLevelOnly, p)
		}
	}

	return out, oneLevelOnly
}

type ResolvedPeer struct {
	path   STR
	result *ModuleEmitResult
	kind   int
}

func newModuleScanContext(ctx *GenCtx, instance ModuleInstance, d *ModuleData, ccOwn, ccPeer, fullPeer, protoInclude []VFS) *ScanContext {
	scanCtx := newScanContext(ctx.na, ctx.parsers, ccOwn, ccPeer, fullPeer, includeScannerBasePaths(instance.Platform))

	scanCtx.dontResolveIncludes = d.dontResolveIncludes
	scanCtx.asmAddIncl = ctx.na.vfsList(d.asmAddIncl...)
	scanCtx.cythonAddIncl = ctx.na.vfsList(d.cythonAddIncl...)
	scanCtx.protoInclude = ctx.na.vfsList(protoInclude...)
	scanCtx.swigInclude = ctx.na.vfsList(d.cc.SwigInclude...)
	scanCtx.goAsmIncl = instance.Platform.Go.AsmIncludeDirs

	if root := protoCPPOutRootID(d); root != 0 {
		scanCtx.protoOutRoot = root.source()
	}

	return scanCtx
}

func genModule(ctx *GenCtx, instance ModuleInstance) (result *ModuleEmitResult) {
	if instance.Peer != 0 {
		return genRequestedPeer(ctx, instance)
	}

	at := ctx.enterExport()

	defer func() { ctx.leaveExport(at, result) }()

	if instance.Demand == demandNone || ctx.emit.deferPublication > 0 {
		parent := ctx.warningSink
		warnings := ctx.na.warnings.one()

		ctx.warningSink = warnings

		defer func() { ctx.warningSink = parent }()

		r := genModuleRecover(ctx, instance)

		if len(warnings.own) != 0 || len(warnings.dependencies) != 0 {
			if r.deferredWarnings != nil {
				warnings.dependencies = append(warnings.dependencies, r.deferredWarnings)
			}

			r.deferredWarnings = warnings
		}

		if parent != nil && r.deferredWarnings != nil {
			parent.dependencies = append(parent.dependencies, r.deferredWarnings)
		}

		return r
	}

	var r *ModuleEmitResult

	if ctx.keepGoing {
		r = genModuleRecover(ctx, instance)
	} else {
		r = genModuleImpl(ctx, instance)
		persistResult(ctx, instance, r)
	}

	ctx.consumeModuleWarnings(r)

	return r
}

func (ctx *GenCtx) consumeModuleWarnings(result *ModuleEmitResult) {
	if ctx.warningSink != nil {
		if result.deferredWarnings != nil {
			ctx.warningSink.dependencies = append(ctx.warningSink.dependencies, result.deferredWarnings)
		}
	} else if ctx.emit.deferPublication == 0 {
		result.deferredWarnings.report(ctx.onWarn)
	}
}

func genModuleRecover(ctx *GenCtx, instance ModuleInstance) *ModuleEmitResult {
	var r *ModuleEmitResult

	exc := try(func() {
		r = genModuleImpl(ctx, instance)

		persistResult(ctx, instance, r)
	})

	if exc != nil {
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Message: fmt.Sprintf("%s: %s", instance.Path.relString(), exc.Error())})

		if ownershipOn {
			ctx.na.resetWindows()
		}

		r = &ModuleEmitResult{}

		ctx.memoPut(instance, r)
	}

	return r
}

// ya configures the target platform without and with PIC, and MergeGraphs
// (devtools/ya/cpp/graph/graph.cpp) replaces only the node of a dynamic library in the no-PIC
// graph by its PIC one: whatever a consumer takes through such a module besides that node --
// the peers a static library passes, PassPeers of devtools/ymake/module_state.cpp -- comes
// from the no-PIC configuration of the module, the walk ay makes as its foreign descent.
func (ctx *GenCtx) noPICClosure(instance ModuleInstance, pic *ModuleEmitResult) *ModuleEmitResult {
	descent := instance

	descent.Kind, descent.Demand = KindForeignDescent, demandNone

	own := ctx.memoGet(descent)

	if own == nil {
		return pic
	}

	merged := *pic

	merged.PeerArchiveClosureRefs, merged.PeerArchiveClosurePaths = own.PeerArchiveClosureRefs, own.PeerArchiveClosurePaths
	merged.PeerGlobalClosureRefs, merged.PeerGlobalClosurePaths = own.PeerGlobalClosureRefs, own.PeerGlobalClosurePaths
	merged.PeerWholeArchiveClosureRefs, merged.PeerWholeArchiveClosurePaths = own.PeerWholeArchiveClosureRefs, own.PeerWholeArchiveClosurePaths
	merged.PeerWholeArchiveCmdClosurePaths = own.PeerWholeArchiveCmdClosurePaths
	merged.PeerDynamicClosureRefs, merged.PeerDynamicClosurePaths = own.PeerDynamicClosureRefs, own.PeerDynamicClosurePaths
	merged.PeerSbomClosureRefs, merged.PeerSbomClosurePaths = own.PeerSbomClosureRefs, own.PeerSbomClosurePaths

	return &merged
}

func genSiblingModule(ctx *GenCtx, instance ModuleInstance) *ModuleEmitResult {
	parent := ctx.warningSink

	ctx.warningSink = nil

	defer func() { ctx.warningSink = parent }()

	instance.Demand = demandNone

	at := ctx.exportLen
	result := genModule(ctx, instance)

	if at < ctx.exportLen {
		ctx.exportLog.at(uint32(at)).sibling = true
	}

	return result
}

func genModuleImpl(ctx *GenCtx, instance ModuleInstance) (result *ModuleEmitResult) {
	if fake := ctx.emit.fakeOwn; fake {
		ctx.emit.fakeOwn = false

		defer func() { ctx.emit.fakeOwn = fake }()
	}

	if existing := ctx.memoGet(instance); existing != nil && (!existing.cowPartial || ctx.cowSiblingOnly(instance.Path.rel(), instance.Platform)) {
		return existing
	}

	where := ctx.whereModule

	ctx.whereModule = instance.Path

	defer func() { ctx.whereModule = where }()

	if instance.Platform == ctx.target && ctx.excluded[instance.Path] {
		return &ModuleEmitResult{}
	}

	ctx.generatedModules++

	identity := instance

	identity.Demand = demandNone

	if ctx.walking[identity] {
		ctx.cyclesTolerated++

		if instance.Platform == ctx.target && ctx.plainModuleDir(instance.Path) {
			ctx.plainCycles++
		}

		fmt.Fprintf(os.Stderr, "gen: PEERDIR cycle tolerated at %s\n", instance.Path.relString())

		return &ModuleEmitResult{}
	}

	ctx.walking[identity] = true

	defer delete(ctx.walking, identity)

	var declaration *ModuleStmt

	if ctx.loops != nil && instance.Platform == ctx.target {
		defer func() {
			if result != nil {
				ctx.loops.finish(instance.Path, moduleNodeName(instance, result, declaration))
			}
		}()
	}

	if instance.Demand == demandNone {
		ctx.emit.deferPublication++

		defer func() { ctx.emit.deferPublication-- }()
	}

	stmts := moduleStmts(ctx, instance.Path.relString())

	var py3After bool

	defer func() {
		if !py3After || result == nil {
			return
		}

		py3 := instance

		py3.Language = LangCPP

		identity := py3

		identity.Demand = demandNone

		if !ctx.walking[identity] {
			persistResult(ctx, instance, result)
			genSiblingModule(ctx, py3)
		}
	}()

	frame := ctx.pushFrame()
	env := buildIfEnvInto(&frame.ifEnv, instance)
	dir := ctx.dirEntry(instance.Path, instance.Platform)

	frame.entry = moduleEntry{instance: instance, dir: dir}
	frame.owned = &dir.owned

	defer ctx.popFrame()

	var variantOrder int

	defer func() {
		if result != nil && frame.entry.redirect == moduleEntered {
			result.testProject = instance.Path
			result.testPeers = ctx.appendPeerList(result.testPeers, frame.testPeers)
			result.variantOrder = variantOrder
			result.recordTransitive(ctx, &frame.d, frame.tools, instance.Platform, len(frame.testPeers) != 0)
		}
	}()

	if instance.Language == LangJava {
		if declared := ctx.declaredModule(instance); declared != nil {
			ctx.declareModule(&frame.d, declared)
		}

		declaration = frame.entry.declaration

		return genJavaModule(ctx, instance, frame.entry.moduleName(), stmts, env)
	}

	d := collectModuleInto(ctx, instance, stmts, env, ctx.onWarn, &frame.d, nil)

	if frame.entry.redirect == moduleEntered {
		dir.record(d)
	}

	dir.declared = true
	declaration, py3After = frame.entry.declaration, frame.entry.py3After

	switch frame.entry.redirect {
	case moduleExcluded:
		result = &ModuleEmitResult{ModuleVariants: frame.entry.sandboxVariants, excluded: true}

		ctx.memoPut(instance, result)

		return result
	case moduleReentered:
		r := genModule(ctx, frame.entry.target)

		if frame.entry.target.Platform != instance.Platform && !r.unpeerable {
			r = ctx.noPICClosure(instance, r)
		}

		ctx.memoPut(instance, r)

		return r
	}

	moduleName := frame.entry.moduleName()
	sandboxVariants := frame.entry.sandboxVariants
	e := newEmitContextIn(frame, ctx, instance, d, nil)
	moduleTag := internStr(env.string(envMODULE_TAG))

	defer func() {
		if result != nil && result.ModuleTag == 0 {
			result.ModuleTag = moduleTag
		}

		if result != nil && d.confModule != nil {
			result.FinalTarget = d.conf.moduleFinalTarget(d.confModule)
			result.unpeerable = !d.conf.modulePeerable(d.confModule)
		}
	}()

	if d.confModule != nil {
		variantOrder = d.confModule.order
	}

	if d.discarded {
		result := &ModuleEmitResult{}

		ctx.generatedModules--
		ctx.memoPut(instance, result)

		return result
	}

	if isSandboxPythonTask(moduleName) {
		first := sandboxPythonTaskFirstInstance(instance, moduleName)

		if instance.Kind == first.Kind && instance.Language == first.Language {
			sandboxVariants = selectedSandboxPythonTaskVariants(instance, moduleName, d)
		}

		d.moduleVariants = sandboxVariants
	}

	owner := multimoduleOwner(declaration)
	tag := instance.Platform.conf.submoduleSub(owner, instance.Kind, instance.Language, instance.Alt)
	excluded := tag != 0 && (ctx.submoduleTagRules(instance, owner, tag, d, stmts).excludes(tag) || instance.Platform.conf.excludesSubmodule(tag))

	if isSandboxPythonTask(moduleName) {
		excluded = d.moduleVariants&sandboxPythonTaskVariantBit(instance) == 0
	}

	if excluded {
		result := &ModuleEmitResult{ModuleVariants: d.moduleVariants, ModuleStmtName: moduleName, excluded: true}

		ctx.memoPut(instance, result)

		return result
	}

	if moduleName == tokSandboxTask && instance.Kind == KindBin && env.is(envFAIL_PY2, strYes) {
		throwFmt("gen: %s: You are using deprecated Python2-only code (SANDBOX_TASK). Please consider rewriting to 2/3-compatible code.", instance.Path.relString())
	}

	configurationDepends := append(slices.Clone(d.test.depends), d.configurationDepends...)

	ctx.recordConfiguration(instance, d.recurses, configurationDepends)

	defer func() {
		if result != nil {
			result.privateResourceGlobals = result.ResourceGlobalClosure

			if !d.resourcePassPeers {
				result.ResourceGlobalClosure = nil
			}
		}
	}()

	defer func() {
		if result != nil {
			e.publishSearchScope(result)
			e.publishSearchIncludedDeps(result)
			e.publishModuleIncludes(result)
			e.recordTestDependencyModule(result, moduleName, env)
		}

		if result == nil || !ctx.testMode || !d.test.validateData {
			return
		}

		project := instance.Path.rel()

		for _, suite := range []*TestSuite{ctx.dataValidationSuite(project, d.test.data, d.test.env, result.ResourceGlobalClosure, env.string(envSbrUIDExt)), ctx.sandboxValidationSuite(project, d.fromSandboxes, d.test.env, result.ResourceGlobalClosure, env.string(envSbrUIDExt))} {
			if suite != nil {
				result.TestSuites = append(result.TestSuites, suite)
			}
		}
	}()

	if d.moduleStmt == nil {
		throwFmt("gen: %s has no module declaration (PROGRAM/LIBRARY)", instance.Path.relString())
	}

	e.prepareUserverProtos()

	if d.moduleStmt.Name == tokProtoLibrary && instance.Language == LangDescProto {
		result := e.emitDescProtoSubmodule()

		ctx.memoPut(instance, result)

		return result
	}

	if d.moduleStmt.Name == tokProtoLibrary && instance.Language == LangDocsProto {
		result := e.emitDocsProtoSubmodule()

		ctx.memoPut(instance, result)

		return result
	}

	if d.nots != nil {
		if d.moduleStmt.Name == tokProtoLibrary {
			_, included := d.excludeTags[protoModuleTag(instance.Platform.conf, instance.Language, d.moduleStmt.Schema, 0)]

			if !included {
				result := &ModuleEmitResult{ModuleStmtName: d.moduleStmt.Name}

				ctx.memoPut(instance, result)

				return result
			}
		}

		result := e.emitNotsModule()

		ctx.memoPut(instance, result)

		return result
	}

	if d.moduleStmt.Name == tokGenLibrary {
		return e.genGeneratedLibrary()
	}

	if d.moduleStmt.Name == tokExectest {
		return e.genExecTest()
	}

	if d.moduleStmt.Name == tokPackageFinal {
		return e.genPackageFinal()
	}

	if isUnionModule(d.moduleStmt.Name) {
		return e.genUnion()
	}

	if d.moduleStmt.Name == tokCiGroup {
		return e.genCiGroup()
	}

	if d.docs != nil {
		return e.genDocs()
	}

	if d.moduleStmt.Name == tokProtoDescriptions || d.moduleStmt.Name == tokProtoRegistry {
		result := e.emitProtoDescriptions()

		ctx.memoPut(instance, result)

		return result
	}

	if d.moduleStmt.Name == tokResourcesLibrary {
		if e.bindResourceGlobalVars(env) {
			d = collectModuleInto(ctx, instance, stmts, env, ctx.onWarn, &frame.d, slices.Clone(d.ifTaken))
			e = newEmitContextIn(frame, ctx, instance, d, nil)
		}

		return e.genResourcesLibrary()
	}

	if d.moduleStmt.Name == tokNotsBundleRunner {
		return e.genModuleCommand()
	}

	// What ay ports of _BARE_UNIT is the command of the module (.CMD, which TModuleBuilder
	// renders with the variables of the module); the sources a module adds and the peers it
	// builds from are ported for the module types ay knows only.
	if d.moduleStmt.Name == tokBareUnit {
		if len(d.srcs) > 0 || d.conf.moduleUsesPeers(d.confModule) {
			throwFmt("gen: %s: module %s has sources or builds from its peers, which ay does not port for a module of the configuration", instance.Path.relString(), d.moduleStmt.Conf.string())
		}

		return e.genModuleCommand()
	}

	if d.moduleStmt.Name == tokPrebuiltProgram {
		env.setString(envMODULE_SUFFIX, instance.Platform.programSuffix())

		if e.bindResourceGlobalVars(env) {
			d = collectModuleInto(ctx, instance, stmts, env, ctx.onWarn, &frame.d, slices.Clone(d.ifTaken))
			e = newEmitContextIn(frame, ctx, instance, d, nil)
		}

		if d.yqlPrebuiltTool {
			return e.genYqlPrebuiltTool()
		}

		return e.genPrebuiltProgram()
	}

	applyImplicitPeerdirs(ctx, instance, d, env)

	if isGoModuleType(d.moduleStmt.Name) {
		applyGoImplicitPeerdirs(ctx, instance, d)
	}

	if pyModuleTypeUsesPython3(d.moduleStmt.Name) && d.moduleStmt.Name != tokProtoLibrary {
		hasPyProto := false

		for _, g := range d.pySrcGroups {
			for _, s := range g.Srcs {
				hasPyProto = hasPyProto || srcExtClassOf(s.Token) == srcExtProto
			}
		}

		for _, s := range d.pySrcs {
			hasPyProto = hasPyProto || srcExtClassOf(s) == srcExtProto
		}

		if hasPyProto {
			d.peerdirs = append(d.peerdirs, strContribPythonProtobuf.any())
		}
	}

	unitTestPeer := unittestForPeer(d.moduleStmt)
	allPeers := frame.allPeers[:0]
	peerKinds := frame.peerKinds[:0]

	defer func() {
		frame.allPeers = allPeers[:0]
		frame.peerKinds = peerKinds[:0]
	}()

	var preResolved []ResolvedPeer

	confSelf := e.confSelfPeers()

	dedupers.with(func(deduper *DeDuper) {
		peerSeen := func(p STR) bool {
			return !deduper.add(p.any().strID())
		}

		if len(confSelf) > 0 {
			peerSeen(instance.Path.rel())
		}

		if self := instance.Path.rel().any(); slices.Contains(d.peerdirs, self) && !peerSeen(self.str()) {
			allPeers = append(allPeers, self.str())
			peerKinds = append(peerKinds, peerKindUserPeer)
		}

		appendUserPeer := func(p ANY) {
			if !deduper.add(p.strID()) {
				return
			}

			peer := p.str()
			kind := peerKindUserPeer

			if peer == unitTestPeer && !d.unitTestPeerExplicit {
				kind = peerKindUnitTestPeer
			}

			allPeers = append(allPeers, peer)
			peerKinds = append(peerKinds, kind)
		}

		for _, p := range d.peerdirs {
			appendUserPeer(p)
		}
	})

	preResolved = make([]ResolvedPeer, 0, 2)

	for _, language := range d.selfPeers {
		self := instance

		self.Language = language
		preResolved = append(preResolved, ResolvedPeer{path: instance.Path.rel(), result: e.genPeerModule(self), kind: peerKindImplicit})
	}

	preResolved = append(preResolved, confSelf...)

	peerObjAddLibsGlobal := frame.peerObjAddLibsGlobal[:0]
	peerLDFlagsGlobal := frame.peerLDFlagsGlobal[:0]

	var peerGoLDFlagsGlobal []ANY

	peerRPathFlagsGlobal := frame.peerRPathFlagsGlobal[:0]

	defer func() {
		frame.peerObjAddLibsGlobal = peerObjAddLibsGlobal[:0]
		frame.peerLDFlagsGlobal = peerLDFlagsGlobal[:0]
		frame.peerRPathFlagsGlobal = peerRPathFlagsGlobal[:0]
	}()

	peerAddInclGlobal := frame.peerAddInclGlobal[:0]

	defer func() { frame.peerAddInclGlobal = peerAddInclGlobal[:0] }()

	var oneLevelOnlyPaths map[VFS]struct{}

	peerCFlagsGlobal := frame.peerCFlagsGlobal[:0]
	peerCXXFlagsGlobal := frame.peerCXXFlagsGlobal[:0]
	peerCOnlyFlagsGlobal := frame.peerCOnlyFlagsGlobal[:0]

	defer func() {
		frame.peerCFlagsGlobal = peerCFlagsGlobal[:0]
		frame.peerCXXFlagsGlobal = peerCXXFlagsGlobal[:0]
		frame.peerCOnlyFlagsGlobal = peerCOnlyFlagsGlobal[:0]
	}()

	resolved := append(frame.resolved[:0], preResolved...)

	defer func() { frame.resolved = resolved[:0] }()

	peerFromRules := loadPeerLocalRules(env, envPeerFromPolicy)

	if len(peerFromRules) > 0 {
		defer func() {
			if result != nil {
				result.peerFromRules = peerFromRules
			}
		}()
	}

	for _, name := range d.restrictedMacros {
		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(instance.Path.relString()), Error: name.string() + " for " + moduleNodeName(instance, &ModuleEmitResult{}, d.moduleStmt) + " is not allowed for " + d.moduleStmt.Name.string() + " modules!"})
	}

	for i, p := range allPeers {
		if rel := p.string(); peerKinds[i] == peerKindUserPeer && (rel == "." || strings.HasPrefix(rel, "./") || strings.HasPrefix(rel, "..")) {
			ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(instance.Path.relString()), Error: "Relative path [[imp]]" + rel + "[[rst]] is not allowed in [[alt1]]PEERDIR[[rst]]"})

			continue
		}

		if !p.cleanPath() {
			p = internStr(filepath.Clean(p.string()))
		}

		peerVFS := p.source()
		kind := peerKinds[i]

		if instance.Language == LangFbsJavaNative {
			parent := JavaModule{dir: instance.Path.relString(), instance: instance, owned: frame.owned, unit: javaUnitFbs, data: &JavaData{peerdirTags: javaTags(instance.Platform.conf, env, envPeerdirTags), moduleTag: internStr(javaUnitFbs.confTag(instance.Platform.conf, tokFbsLibrary))}}

			if result := ctx.javaPeerResult(&parent, p, slices.Contains(d.explicitPeers, p.any())); result != nil {
				resolved = append(resolved, ResolvedPeer{path: p, result: result, kind: kind})
			}

			continue
		}

		if peerVFS == instance.Path {
			ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(instance.Path.relString()), Error: moduleNodeName(instance, &ModuleEmitResult{}, d.moduleStmt) + " has PEERDIR to its own dir"})

			continue
		}

		peerInstance := e.derivePeerInstanceVFS(peerVFS)

		if kind != peerKindUserPeer {
			peerInstance.Peer |= peerOptional
		} else if slices.Contains(d.explicitPeers, peerVFS.rel().any()) {
			peerInstance.Peer |= peerExplicit
		}

		explicit := kind == peerKindUserPeer && peerInstance.Peer&peerExplicit != 0

		if explicit && !ctx.fs.listdir(p).listable() {
			if present, isDir := ctx.fs.existsID(srcRootRel, p); present && !isDir {
				ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(instance.Path.relString()), Error: "[[alt1]]PEERDIR[[rst]] to non-directory $S/" + p.string()})

				continue
			}
		}

		peerResult := genModule(ctx, peerInstance)

		if explicit && (peerResult == nil || peerResult.ModuleStmtName == 0) && ctx.fs.isFileID(p, strYaMake) && ctx.dirDeclaration(peerVFS, ctx.target) == nil {
			ctx.noModuleRef(peerVFS)
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(instance.Path.relString()), Error: "No modules for [[alt1]]PEERDIR[[rst]] in [[imp]]$S/" + p.string() + "[[rst]]"})

			continue
		}

		if peerResult == nil {
			if explicit {
				ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(instance.Path.relString()), Error: "[[alt1]]PEERDIR[[rst]] from module tagged [[alt1]]" + env.string(envMODULE_TAG) + "[[rst]] to [[imp]]$S/" + p.string() + "[[rst]] is prohibited by incompatible tags and skipped"})
			}

			continue
		}

		if peerResult.missingMakefile {
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(instance.Path.relString()), Error: "[[alt1]]PEERDIR[[rst]] to " + ctx.missingDirectory(p) + "[[imp]]$S/" + p.string() + "[[rst]]"})

			continue
		}

		if explicit && !e.peerTagsAllow(env, peerVFS, peerResult) {
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(instance.Path.relString()), Error: "[[alt1]]PEERDIR[[rst]] from module tagged [[alt1]]" + env.string(envMODULE_TAG) + "[[rst]] to [[imp]]$S/" + p.string() + "[[rst]] is prohibited by incompatible tags and skipped"})

			continue
		}

		if explicit && internalPeerDenied(instance.Path.relString(), p.string(), isGoModuleType(peerResult.ModuleStmtName), env) {
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(instance.Path.relString()), Error: "[[alt1]]PEERDIR[[rst]] from [[imp]]$S/" + instance.Path.relString() + "[[rst]] to [[imp]]$S/" + p.string() + "[[rst]] is prohibited and skipped since latter is `internal` and former is not its sibling.\nSee https://docs.yandex-team.ru/ya-make/manual/common/peerdir_rules#internal for details"})

			continue
		}

		if ctx.loops != nil && instance.Platform == ctx.target && peerInstance.Platform == ctx.target {
			ctx.loops.edge(instance.Path, peerVFS)
		}

		if isGoModuleType(peerResult.ModuleStmtName) && !isGoModuleType(d.unit.Type) {
			if explicit && peerResult.ModuleStmtName != tokGoDll {
				ctx.onWarn(incompatiblePeerWarn(instance, p))
			}

			continue
		}

		if peerResult.isPROGRAM && !(isRustModule(d.moduleStmt.Name) && peerResult.ModuleStmtName == tokCrateProcMacro) {
			if kind == peerKindUserPeer {
				ctx.onWarn(incompatiblePeerWarn(instance, p))
			}

			continue
		}

		// TModule::ImportPeerdirPolicy (devtools/ymake/module_state.cpp) restricts the peers of
		// the module, and add_iter.cpp skips a peer the restriction rejects with "module types
		// are incompatible".
		if kind == peerKindUserPeer && peerResult.unpeerable && d.confModule != nil && d.conf.moduleFiltersPeers(d.confModule) {
			ctx.onWarn(incompatiblePeerWarn(instance, p))

			continue
		}

		e.recordPeerModule(peerResult)
		resolved = append(resolved, ResolvedPeer{path: p, result: peerResult, kind: kind})
	}

	ctx.checkModuleBlacklist(instance, d, resolved)
	e.checkDirectPeerPolicies(resolved, loadPeerLocalRules(env, envPeerToPolicyOverride))

	ownResourceGlobals := e.resourceDeclarations()

	for _, decl := range ownResourceGlobals {
		emitResourceFetch(ctx, decl)
	}

	var rosInclude []VFS

	for _, peer := range resolved {
		rosInclude = append(rosInclude, peer.result.RosInclude...)
	}

	rosInclude = ctx.na.vfsList(concat(dedup(d.rosInclude), dedup(rosInclude))...)

	rosGlobalInclude := ctx.na.vfsList(dedup(rosInclude)...)

	var globalSources []VFS
	var pchFlagsGlobal []ANY

	resGlobalsSum := len(ownResourceGlobals)
	linkExcludeCap := len(d.linkExcludeLibraries)
	archiveCap := 0
	sbomCap := 0
	globalCap := 0
	waCap := 0
	waCmdCap := 0
	dynCap := 0
	protoCap := 0
	flatcCap := 0
	swigCap := 0
	cflagsCap := 0
	cxxflagsCap := 0
	conlyflagsCap := 0
	objAddLibsCap := 0
	ldflagsCap := 0
	goLdflagsCap := 0
	rpathflagsCap := 0
	fbsCap := 0

	for _, rp := range resolved {
		pr := rp.result

		linkExcludeCap += len(pr.LinkExcludeLibraries)
		resGlobalsSum += len(pr.ResourceGlobalClosure)
		globalSources = append(globalSources, pr.GlobalSources...)
		pchFlagsGlobal = append(pchFlagsGlobal, pr.PchFlagsGlobal...)
		archiveCap += len(pr.PeerArchiveClosurePaths)
		globalCap += len(pr.PeerGlobalClosurePaths)
		waCap += len(pr.PeerWholeArchiveClosurePaths) + len(pr.WholeArchivePaths)
		waCmdCap += len(pr.PeerWholeArchiveCmdClosurePaths) + len(pr.WholeArchiveCmdPaths)
		dynCap += len(pr.PeerDynamicClosurePaths)
		protoCap += len(pr.ProtoInclude)
		flatcCap += len(pr.FlatcInclude)
		swigCap += len(pr.SwigInclude)
		cflagsCap += len(pr.CFlagsGlobal)
		cxxflagsCap += len(pr.CXXFlagsGlobal)
		conlyflagsCap += len(pr.COnlyFlagsGlobal)
		objAddLibsCap += len(pr.ObjAddLibsGlobal)
		ldflagsCap += len(pr.LDFlagsGlobal)
		goLdflagsCap += len(pr.GoLDFlagsGlobal)
		rpathflagsCap += len(pr.RPathFlagsGlobal)
		fbsCap += len(pr.FbsNamespaces)

		if pr.ARPath != nil {
			archiveCap++
		}

		if pr.GlobalRef != nil && pr.GlobalPath != nil {
			globalCap++
		}

		globalCap += len(pr.GlobalObjectPaths)

		if pr.dynamicLink && pr.LDPath != nil {
			dynCap++
		}

		if ctx.sbomEnabled {
			sbomCap += len(pr.PeerSbomClosurePaths)

			if pr.SbomComponentRef != nil {
				sbomCap++
			}
		}
	}

	peerLinkCmdPaths := frame.peerLinkCmdPaths[:0]

	defer func() { frame.peerLinkCmdPaths = peerLinkCmdPaths[:0] }()

	var (
		resourceGlobalsClosure []ResourceDecl

		peerArchiveRefs, peerGlobalRefs, peerWholeArchiveRefs, peerDynamicRefs, peerSbomRefs []NodeRef

		peerArchivePaths, peerGlobalPaths, peerWholeArchivePaths, peerWholeArchiveCmdPaths, peerDynamicPaths, peerSbomPaths, effectiveAddInclGlobal, effectiveProtoInclude, peerProtoInclude, effectiveSwigInclude, moduleSwigInclude, effectiveFlatcInclude, moduleFlatcInclude, effectiveScInclude, effectiveScDirectInclude, moduleScInclude []VFS

		effectiveCFlagsGlobal, effectiveCXXFlagsGlobal, effectiveCOnlyFlagsGlobal []CompilerFlagValue
		effectiveLDFlagsGlobal                                                    []LinkerFlagValue
		effectiveGoLDFlagsGlobal                                                  []LinkerFlagValue
		effectiveRPathFlagsGlobal                                                 []ANY

		ownSbomInsertIdx = -1
	)

	dedupers.with(func(deduper *DeDuper) {
		k := 0

		if resGlobalsSum != 0 {
			declBlock := ctx.declSlices.alloc(resGlobalsSum)

			for _, decl := range ownResourceGlobals {
				if deduper.addStable(decl.GlobalVar.strID()) {
					declBlock[k] = decl
					k++
				}
			}

			for _, rp := range resolved {
				for _, decl := range rp.result.ResourceGlobalClosure {
					if deduper.addStable(decl.GlobalVar.strID()) {
						declBlock[k] = decl
						k++
					}
				}
			}

			resourceGlobalsClosure = ctx.declSlices.intern(declBlock[:k])
		}

		d.tc = resolveModuleToolchain(ctx, resourceGlobalsClosure, instance.Platform)

		e.bindCompilerFlagResources(resourceGlobalsClosure)

		deduper.reset()

		if archiveCap != 0 {
			archiveBlockR := ctx.refSlices.alloc(archiveCap)
			archiveBlockP := ctx.vfsSlices.alloc(archiveCap)

			k = 0

			for _, rp := range resolved {
				pr := rp.result

				for i, p := range pr.PeerArchiveClosurePaths {
					if deduper.addStable(p.strID()) {
						archiveBlockR[k] = pr.PeerArchiveClosureRefs[i]
						archiveBlockP[k] = p
						k++
					}
				}

				if pr.ARPath != nil && deduper.addStable(pr.ARPath.strID()) {
					archiveBlockR[k] = pr.ARRef
					archiveBlockP[k] = *pr.ARPath
					k++
				}
			}

			peerArchiveRefs = ctx.refSlices.intern(archiveBlockR[:k])
			peerArchivePaths = ctx.vfsSlices.intern(archiveBlockP[:k])
		}

		deduper.reset()

		if globalCap != 0 {
			globalBlockR := ctx.refSlices.alloc(globalCap)
			globalBlockP := ctx.vfsSlices.alloc(globalCap)

			k = 0

			for _, rp := range resolved {
				pr := rp.result

				for i, p := range pr.PeerGlobalClosurePaths {
					if deduper.addStable(p.strID()) {
						globalBlockR[k] = pr.PeerGlobalClosureRefs[i]
						globalBlockP[k] = p
						k++
					}
				}

				if pr.GlobalRef != nil && pr.GlobalPath != nil && deduper.addStable(pr.GlobalPath.strID()) {
					globalBlockR[k] = *pr.GlobalRef
					globalBlockP[k] = *pr.GlobalPath
					k++
				}

				for i, p := range pr.GlobalObjectPaths {
					if deduper.addStable(p.strID()) {
						globalBlockR[k] = pr.GlobalObjectRefs[i]
						globalBlockP[k] = p
						k++
					}
				}
			}

			peerGlobalRefs = ctx.refSlices.intern(globalBlockR[:k])
			peerGlobalPaths = ctx.vfsSlices.intern(globalBlockP[:k])
		}

		if ctx.sbomEnabled {
			linkTarget := isLinkingModuleType(d.moduleStmt.Name)
			sbomBlockR := ctx.refSlices.alloc(sbomCap)
			sbomBlockP := ctx.vfsSlices.alloc(sbomCap)
			peerSbomRefsRaw, peerSbomPathsRaw, sbomInsertIdx := aggregateSbomComponents(deduper, e, d.moduleStmt.Name, linkTarget, resolved, sbomBlockR[:0], sbomBlockP[:0])

			ownSbomInsertIdx = sbomInsertIdx
			peerSbomRefs = ctx.refSlices.intern(peerSbomRefsRaw)
			peerSbomPaths = ctx.vfsSlices.intern(peerSbomPathsRaw)
		}

		deduper.reset()

		if waCap != 0 {
			waBlockR := ctx.refSlices.alloc(waCap)
			waBlockP := ctx.vfsSlices.alloc(waCap)

			k = 0

			for _, rp := range resolved {
				pr := rp.result

				for i, p := range pr.PeerWholeArchiveClosurePaths {
					if deduper.addStable(p.strID()) {
						waBlockR[k] = pr.PeerWholeArchiveClosureRefs[i]
						waBlockP[k] = p
						k++
					}
				}

				for i, p := range pr.WholeArchivePaths {
					if deduper.addStable(p.strID()) {
						waBlockR[k] = pr.WholeArchiveRefs[i]
						waBlockP[k] = p
						k++
					}
				}
			}

			peerWholeArchiveRefs = ctx.refSlices.intern(waBlockR[:k])
			peerWholeArchivePaths = ctx.vfsSlices.intern(waBlockP[:k])
		}

		deduper.reset()

		if waCmdCap != 0 {
			waCmdBlock := ctx.vfsSlices.alloc(waCmdCap)

			k = 0

			for _, rp := range resolved {
				pr := rp.result

				for _, p := range pr.PeerWholeArchiveCmdClosurePaths {
					if deduper.addStable(p.strID()) {
						waCmdBlock[k] = p
						k++
					}
				}

				for _, p := range pr.WholeArchiveCmdPaths {
					if deduper.addStable(p.strID()) {
						waCmdBlock[k] = p
						k++
					}
				}
			}

			peerWholeArchiveCmdPaths = ctx.vfsSlices.intern(waCmdBlock[:k])
		}

		deduper.reset()

		if dynCap != 0 {
			dynBlockR := ctx.refSlices.alloc(dynCap)
			dynBlockP := ctx.vfsSlices.alloc(dynCap)

			k = 0

			for _, rp := range resolved {
				pr := rp.result

				for i, p := range pr.PeerDynamicClosurePaths {
					if deduper.addStable(p.strID()) {
						dynBlockR[k] = pr.PeerDynamicClosureRefs[i]
						dynBlockP[k] = p
						k++
					}
				}

				if pr.dynamicLink && pr.LDPath != nil && deduper.addStable(pr.LDPath.strID()) {
					dynBlockR[k] = pr.LDRef
					dynBlockP[k] = *pr.LDPath
					k++
				}
			}

			peerDynamicRefs = ctx.refSlices.intern(dynBlockR[:k])
			peerDynamicPaths = ctx.vfsSlices.intern(dynBlockP[:k])
		}

		deduper.reset()

		if archiveCap+dynCap != 0 {
			for _, rp := range resolved {
				pr := rp.result

				for _, p := range pr.PeerArchiveClosurePaths {
					if deduper.addStable(p.strID()) {
						peerLinkCmdPaths = append(peerLinkCmdPaths, p)
					}
				}

				for _, p := range pr.PeerDynamicClosurePaths {
					if deduper.addStable(p.strID()) {
						peerLinkCmdPaths = append(peerLinkCmdPaths, p)
					}
				}

				if pr.dynamicLink && pr.LDPath != nil && deduper.addStable(pr.LDPath.strID()) {
					peerLinkCmdPaths = append(peerLinkCmdPaths, *pr.LDPath)
				}

				if pr.ARPath != nil && deduper.addStable(pr.ARPath.strID()) {
					peerLinkCmdPaths = append(peerLinkCmdPaths, *pr.ARPath)
				}
			}
		}

		deduper.reset()

		for _, rp := range resolved {
			switch rp.kind {
			case peerKindUnitTestPeer:
				for _, p := range rp.result.AddInclGlobal {
					if deduper.addStable(p.strID()) {
						peerAddInclGlobal = append(peerAddInclGlobal, p)
					}
				}
			case peerKindUserPeer, peerKindImplicit:
				peerAddInclGlobal, oneLevelOnlyPaths = appendUserPeerAddIncl(deduper, peerAddInclGlobal, oneLevelOnlyPaths, rp.result)
			}
		}

		cflagsAggOrder := resolved

		effectiveCFlagsGlobal, peerCFlagsGlobal = e.compilerFlagExports(deduper, cflagsAggOrder, compilerFlagsCommon, cflagsCap, d.cFlagsGlobal, peerCFlagsGlobal)
		effectiveCXXFlagsGlobal, peerCXXFlagsGlobal = e.compilerFlagExports(deduper, cflagsAggOrder, compilerFlagsCxx, cxxflagsCap, d.cxxFlagsGlobal, peerCXXFlagsGlobal)
		effectiveCOnlyFlagsGlobal, peerCOnlyFlagsGlobal = e.compilerFlagExports(deduper, cflagsAggOrder, compilerFlagsCOnly, conlyflagsCap, d.cOnlyFlagsGlobal, peerCOnlyFlagsGlobal)

		deduper.reset()

		if objAddLibsCap != 0 {
			for _, rp := range cflagsAggOrder {
				for _, a := range rp.result.ObjAddLibsGlobal {
					if deduper.addStable(a.strID()) {
						peerObjAddLibsGlobal = append(peerObjAddLibsGlobal, a)
					}
				}
			}
		}

		effectiveLDFlagsGlobal, peerLDFlagsGlobal = e.linkerFlagExports(deduper, resolved, ldflagsCap, d.ldFlags, peerLDFlagsGlobal, false)
		effectiveGoLDFlagsGlobal, peerGoLDFlagsGlobal = e.linkerFlagExports(deduper, resolved, goLdflagsCap, d.goLdflags, peerGoLDFlagsGlobal, true)

		deduper.reset()

		if rpathflagsCap != 0 {
			for _, rp := range cflagsAggOrder {
				for _, a := range rp.result.RPathFlagsGlobal {
					if deduper.addStable(a.strID()) {
						peerRPathFlagsGlobal = append(peerRPathFlagsGlobal, a)
					}
				}
			}
		}

		peerAddInclForProp := peerAddInclGlobal

		if len(oneLevelOnlyPaths) > 0 {
			peerAddInclForProp = make([]VFS, 0, len(peerAddInclGlobal))

			for _, p := range peerAddInclGlobal {
				if _, isOneLevel := oneLevelOnlyPaths[p]; !isOneLevel {
					peerAddInclForProp = append(peerAddInclForProp, p)
				}
			}
		}

		effectiveAddInclGlobal = dedupSharedWith(deduper, ctx.vfsSlices, d.addInclGlobal, peerAddInclForProp)

		ownProtoInclude := frame.ownProtoInclude[:0]

		defer func() { frame.ownProtoInclude = ownProtoInclude[:0] }()

		ownProtoInclude = append(ownProtoInclude, d.protoAddInclGlobal...)
		peerProtoInclude = frame.peerProtoInclude[:0]

		defer func() { frame.peerProtoInclude = peerProtoInclude[:0] }()

		deduper.reset()

		if protoCap != 0 {
			for _, rp := range resolved {
				for _, p := range rp.result.ProtoInclude {
					if deduper.addStable(p.strID()) {
						peerProtoInclude = append(peerProtoInclude, p)
					}
				}
			}
		}

		effectiveProtoInclude = dedupSharedWith(deduper, ctx.vfsSlices, ownProtoInclude, peerProtoInclude)

		if flatcCap != 0 || len(d.flatcAddIncl) != 0 {
			var peerFlatcInclude []VFS

			if flatcCap != 0 {
				deduper.reset()

				for _, rp := range resolved {
					for _, p := range rp.result.FlatcInclude {
						if deduper.addStable(p.strID()) {
							peerFlatcInclude = append(peerFlatcInclude, p)
						}
					}
				}
			}

			effectiveFlatcInclude = dedupSharedWith(deduper, ctx.vfsSlices, d.flatcAddInclGlobal, peerFlatcInclude)
			moduleFlatcInclude = dedupSharedWith(deduper, ctx.vfsSlices, d.flatcAddIncl, peerFlatcInclude)
		}

		if swigCap != 0 || len(d.swigAddIncl) != 0 {
			var peerSwigInclude []VFS

			deduper.reset()

			for _, rp := range resolved {
				for _, p := range rp.result.SwigInclude {
					if deduper.addStable(p.strID()) {
						peerSwigInclude = append(peerSwigInclude, p)
					}
				}
			}

			effectiveSwigInclude = dedupSharedWith(deduper, ctx.vfsSlices, d.swigAddInclGlobal, peerSwigInclude)
			moduleSwigInclude = dedupSharedWith(deduper, ctx.vfsSlices, d.swigAddIncl, peerSwigInclude)
		}

		effectiveRPathFlagsGlobal = concatShared(ctx.argSlices, peerRPathFlagsGlobal, d.rpathFlagsGlobal)

		var peerScInclude, peerScGlobalInclude []VFS

		for _, rp := range resolved {
			peerScGlobalInclude = append(peerScGlobalInclude, rp.result.ScInclude...)
			peerScInclude = append(peerScInclude, rp.result.ScDirectInclude...)
		}

		effectiveScInclude = dedupSharedWith(deduper, ctx.vfsSlices, d.scAddInclGlobal, peerScGlobalInclude)
		effectiveScDirectInclude = dedupSharedWith(deduper, ctx.vfsSlices, d.scAddInclExport, peerScGlobalInclude)
		moduleScInclude = dedupSharedWith(deduper, ctx.vfsSlices, d.scAddIncl, peerScInclude)
	})

	var linkExcludeLibraries []ANY

	if linkExcludeCap > 0 {
		dedupers.with(func(deduper *DeDuper) {
			for _, rp := range resolved {
				for _, lib := range rp.result.LinkExcludeLibraries {
					if deduper.addStable(lib.strID()) {
						linkExcludeLibraries = append(linkExcludeLibraries, lib)
					}
				}
			}

			for _, lib := range d.linkExcludeLibraries {
				if deduper.addStable(lib.strID()) {
					linkExcludeLibraries = append(linkExcludeLibraries, lib)
				}
			}
		})
	}

	linkExcludeLibraries = ctx.argSlices.internCopy(linkExcludeLibraries)

	var effectiveFbsNamespaces []FbsNamespaceVar

	if fbsCap != 0 || len(d.fbsNamespaces) != 0 {
		effectiveFbsNamespaces = collectFbsNamespaceVars(ctx, d.fbsNamespaces, resolved)
	}

	effectiveMlaunchDeps := mlaunchDeps(d, resolved)
	ownLDFlags := ownCompilerFlagArgs(effectiveLDFlagsGlobal, d.ldFlags)

	var ownIncludedDeps *ModuleIncludedDeps

	newResult := func() *ModuleEmitResult {
		r := ctx.results.one()

		*r = ModuleEmitResult{
			// TModuleState (devtools/ymake/module_state.cpp): IsStartTarget is
			// $START_TARGET != "no".
			noStartTarget:                   env.string(envStartTarget) == "no",
			peerReach:                       e.peerReach(resolved),
			TestSuites:                      e.styleSuites(resourceGlobalsClosure),
			ModuleVariants:                  d.moduleVariants,
			IncludedDeps:                    ownIncludedDeps,
			GlobalSources:                   e.globalSources,
			PchFlagsGlobal:                  d.cc.PchFlagsGlobal,
			MlaunchDeps:                     effectiveMlaunchDeps,
			FbsNamespaces:                   effectiveFbsNamespaces,
			isPyLibrary:                     isPyLibraryType(d.moduleStmt.Name),
			AddInclGlobal:                   effectiveAddInclGlobal,
			ProtoInclude:                    effectiveProtoInclude,
			RosInclude:                      rosGlobalInclude,
			SwigInclude:                     effectiveSwigInclude,
			ScInclude:                       effectiveScInclude,
			ScDirectInclude:                 effectiveScDirectInclude,
			FlatcInclude:                    effectiveFlatcInclude,
			AddInclOneLevel:                 d.addInclOneLevel,
			AddInclUserGlobal:               d.addInclUserGlobal,
			CXXFlagsGlobal:                  effectiveCXXFlagsGlobal,
			COnlyFlagsGlobal:                effectiveCOnlyFlagsGlobal,
			LinkExcludeLibraries:            linkExcludeLibraries,
			ObjAddLibsGlobal:                concatShared(ctx.argSlices, peerObjAddLibsGlobal, d.objAddLibsGlobal),
			LDFlagsGlobal:                   effectiveLDFlagsGlobal,
			GoLDFlagsGlobal:                 effectiveGoLDFlagsGlobal,
			RPathFlagsGlobal:                effectiveRPathFlagsGlobal,
			PeerArchiveClosureRefs:          peerArchiveRefs,
			PeerArchiveClosurePaths:         peerArchivePaths,
			PeerGlobalClosureRefs:           peerGlobalRefs,
			PeerGlobalClosurePaths:          peerGlobalPaths,
			PeerWholeArchiveClosureRefs:     peerWholeArchiveRefs,
			PeerWholeArchiveClosurePaths:    peerWholeArchivePaths,
			PeerWholeArchiveCmdClosurePaths: peerWholeArchiveCmdPaths,
			PeerDynamicClosureRefs:          peerDynamicRefs,
			PeerDynamicClosurePaths:         peerDynamicPaths,
			PeerSbomClosureRefs:             peerSbomRefs,
			PeerSbomClosurePaths:            peerSbomPaths,
			InducedDeps:                     d.inducedDeps,
			InducedTyped:                    d.inducedTyped,
			ModuleStmtName:                  d.moduleStmt.Name,
			CFlagsGlobal:                    effectiveCFlagsGlobal,
			dynamicLink:                     d.dynamicLink,
		}

		if d.dynamicLink {
			r.PeerArchiveClosureRefs, r.PeerArchiveClosurePaths = nil, nil
			r.PeerGlobalClosureRefs, r.PeerGlobalClosurePaths = nil, nil
			r.PeerWholeArchiveClosureRefs, r.PeerWholeArchiveClosurePaths, r.PeerWholeArchiveCmdClosurePaths = nil, nil, nil
		}

		return r
	}

	if isRustModule(d.moduleStmt.Name) {
		result := e.emitRustModule(newResult(), resolved, resourceGlobalsClosure)

		ctx.memoPut(instance, result)

		return result
	}

	if !effectiveNoPlatform(d.flags) && !instance.Platform.MSVC && runtimeAncestorCxxConsumers[instance.Path.rel()] {
		hasNostdinc := false

		for _, a := range peerCXXFlagsGlobal {
			if a == baseUnitCxxNostdinc.any() {
				hasNostdinc = true

				break
			}
		}

		if !hasNostdinc {
			peerCXXFlagsGlobal = append(peerCXXFlagsGlobal, baseUnitCxxNostdinc.any())
		}
	}

	ownCFlags := d.cFlags
	ownCFlagsGlobalSelf := ownCompilerFlagArgs(effectiveCFlagsGlobal, d.cFlagsGlobal)
	ownCXXFlagsGlobalSelf := ownCompilerFlagArgs(effectiveCXXFlagsGlobal, d.cxxFlagsGlobal)
	ownCOnlyFlagsGlobalSelf := ownCompilerFlagArgs(effectiveCOnlyFlagsGlobal, d.cOnlyFlagsGlobal)
	addInclScratch := vfsScratches.get()
	dedupedAddIncl := dedupInto(addInclScratch, d.addIncl, d.addInclGlobal)

	if d.multimodule == tokRosLibrary && instance.Language == LangRosBindings {
		dedupedAddIncl = dedupInto(addInclScratch[:0], d.addInclGlobal, d.addIncl)
	}

	perModuleCCTag := d.unit.CCTag

	var arNameFn func(string) string
	var globalArNameFn func(string) string

	archiveName := ""

	if len(d.moduleStmt.Args) > 0 {
		archiveName = d.moduleStmt.Args[0].string()
	}

	arNameFn = func(dir string) string { return e.arName(dir, d.unit.ARPrefix, archiveName) }

	// The files of a submodule only the configuration declares are named from its
	// configuration: the archive as TModuleDef::InitFromConf (devtools/ymake/module_loader.cpp)
	// names a module, by MODULE_SUFFIX, and the objects by the OBJ_SUF the compile commands
	// put before .o (${output;suf=${OBJ_SUF}.o:SRC}, build/ymake.core.conf). A makefile that
	// sets OBJ_SUF names the objects of its module so, an empty value included.
	if set := d.setVars.has(envOBJ_SUF.str()); d.confSubmodule || set {
		env := Environment{s: &e.frame.ifEnv}

		if suffix := strings.TrimPrefix(env.expand(env.string(envOBJ_SUF)), "."); suffix != "" {
			d.unit.ObjSuf = internStr(suffix)
		} else if set {
			d.unit.ObjSuf = 0
		}
	}

	if d.cowProtoModule() || d.confSubmodule {
		arNameFn = func(dir string) string { return e.cowArchiveName(e.arName(dir, d.unit.ARPrefix, archiveName)) }
	}
	globalArNameFn = func(dir string) string { return e.globalArName(dir, d.unit.ARPrefix, archiveName) }

	dedupedAddIncl = ctx.na.vfsList(dedupedAddIncl...)
	vfsScratches.put(addInclScratch)

	// The include directories of a module are its own ones and the ones its peers
	// propagate, each list unique in itself and kept apart: TModuleIncDirs::Get
	// (devtools/ymake/addincls.cpp) appends LocalUserGlobal and UserGlobalPropagated, so a
	// directory that is both the module's own and exported by a peer is passed twice.
	peerAddInclList := ctx.na.vfsList(peerAddInclGlobal...)

	// GEN_PCH_FILE puts the flag of the header it generates in $_PCH_FLAGS with
	// SET_APPEND_WITH_GLOBAL (build/internal/conf/project_specific/sdc/sdc.conf) and
	// $_C_CPP_WRAPPER passes $_PCH_FLAGS_GLOBAL to the compiler wrapper
	// (build/conf/compilers/gnu_compiler.conf), so the flags of the module come from that
	// variable, rendered as the wrapper renders it, and a module that clears the variable
	// compiles without them.
	if value := (Environment{s: &frame.ifEnv}).str(envPchFlagsGlobal); value != 0 && value != strEmpty {
		pchFlagsGlobal = append(pchFlagsGlobal, e.renderFragment(envPchFlagsGlobal.str(), value).args...)
	}

	pchFlagsGlobal = ctx.argSlices.internCopy(dedup(pchFlagsGlobal))

	d.cc = ModuleCompileEnv{
		CompilerEnv: Environment{s: &frame.ifEnv},
		CFlagValues: effectiveCFlagsGlobal, CXXFlagValues: effectiveCXXFlagsGlobal, COnlyFlagValues: effectiveCOnlyFlagsGlobal,
		FlagResourceUses:     [3][]STR{d.compilerFlagUses[compilerFlagsCommon].Private, d.compilerFlagUses[compilerFlagsCxx].Private, d.compilerFlagUses[compilerFlagsCOnly].Private},
		StaticAnalyzer:       e.cppStaticAnalyzer(resourceGlobalsClosure),
		PchFlagsGlobal:       pchFlagsGlobal,
		InclArgs:             ctx.inclArgs,
		Flags:                d.flags,
		AddIncl:              dedupedAddIncl,
		PeerAddInclGlobal:    peerAddInclList,
		ProtoInclude:         effectiveProtoInclude,
		ProtoIncludePeers:    peerProtoInclude,
		SwigInclude:          moduleSwigInclude,
		CFlags:               ownCFlags,
		CXXFlags:             d.cxxFlags,
		CXXFlagsVar:          d.cxxFlagsVar,
		COnlyFlags:           d.cOnlyFlags,
		ClangWarnings:        userWarnings(env, d.clangWarnings),
		OwnCFlagsGlobal:      ownCFlagsGlobalSelf,
		OwnCXXFlagsGlobal:    ownCXXFlagsGlobalSelf,
		OwnCOnlyFlagsGlobal:  ownCOnlyFlagsGlobalSelf,
		PeerCFlagsGlobal:     peerCFlagsGlobal,
		PeerCXXFlagsGlobal:   peerCXXFlagsGlobal,
		PeerCOnlyFlagsGlobal: peerCOnlyFlagsGlobal,
		ModuleScopeCFlags:    d.moduleScopeCFlags,
		NoBaseUnit:           instance.Language == LangFbsJavaNative,
		SFlags:               d.sFlags,
		SrcDirs:              d.srcDirs,
		FS:                   ctx.fs,
		ObjSuf:               d.unit.ObjSuf,
		ObjectSuffixStem: func() *string {
			if d.unit.ObjectSuffixStem != "" {
				return &d.unit.ObjectSuffixStem
			}

			if isYqlUdfStaticModule(d.moduleStmt.Name) {
				return ptr("udfs")
			}

			return nil
		}(),
		ModuleTag:   perModuleCCTag,
		Ragel6Flags: d.ragel6Flags,
		BisonGenExt: d.bisonGenExt.string(),
		NoOptimize:  d.noOptimize,
		TC:          d.tc,

		ForceConsistentDebug: isGoModuleType(d.moduleStmt.Name),
	}

	d.cc.CCBlocks = composeCCModuleArgBlocks(ctx.na, instance.Platform, &d.cc)

	var modulePeers []VFS

	for _, peer := range resolved {
		modulePeers = e.appendModulePeer(modulePeers, peer.result, len(resolved))
	}

	if modulePeers != nil {
		ctx.na.vfs.commit(len(modulePeers))
	}

	frame.peerCtx = PeerContext{
		Modules:           modulePeers,
		GlobalSources:     globalSources,
		PeerAddInclGlobal: peerAddInclList,
		ResourceGlobals:   resourceGlobalsClosure,
		ProtoInclude:      peerProtoInclude,
	}

	frame.peerCtx.FlatcIncludeArgs = flatcIncludeArgs(ctx.na, moduleFlatcInclude)
	frame.peerCtx.CythonInclude = e.moduleCythonIncludes(modulePeers)

	if d.hasFbs && isGoModuleType(d.moduleStmt.Name) {
		frame.peerCtx.FbsNamespaces = fbsNamespaceArgs(ctx.na, effectiveFbsNamespaces)
	}

	if isGoModuleType(d.moduleStmt.Name) {
		value := resourceGlobalArgumentValue(concatShared(ctx.argSlices, peerLDFlagsGlobal, ownLDFlags), resourceGlobalsClosure, &ctx.resourceEnv)

		frame.peerCtx.LDFlagsGlobal, frame.peerCtx.LDResources = value.Args, value.Resources

		goValue := resourceGlobalArgumentValue(concatShared(ctx.argSlices, peerGoLDFlagsGlobal, ownCompilerFlagArgs(effectiveGoLDFlagsGlobal, d.goLdflags)), resourceGlobalsClosure, &ctx.resourceEnv)

		frame.peerCtx.GoLDFlagsGlobal = goValue.Args
		frame.peerCtx.LDResources = resourceKeyUnion(frame.peerCtx.LDResources, goValue.Resources)
	}

	e = newEmitContextIn(frame, ctx, instance, d, &frame.peerCtx)

	// The outputs of the direct peers: the module builds from them and reaches the other
	// modules of its closure through them.
	for _, peer := range resolved {
		if out := moduleOutputPath(peer.result); out != 0 {
			e.directPeerOutputs = append(e.directPeerOutputs, out)
		}
	}

	scanAddIncl := d.cc.AddIncl

	e.sprotoAdjustProtoEnv()

	if len(d.protoAddIncl) > 0 {
		d.cc.ProtoInclude = dedup(d.protoAddInclGlobal, d.protoAddIncl, effectiveProtoInclude)
	}

	d.scanCtx = newModuleScanContext(ctx, instance, d, scanAddIncl, peerAddInclList, peerAddInclList, d.cc.ProtoInclude)

	if isPythonProtoModule(d) || isPythonModuleType(d.unit.Type) {
		d.scanCtx.protoInclude = ctx.na.vfsList(e.pyProtoIncludePlan()...)
		d.scanCtx.protoOutRoot = 0
		d.scanCtx.configs[scanDomainProto] = ctx.parsers.resolveScanConfig(d.scanCtx.protoInclude, nil, d.scanCtx.base)
	}

	d.scanCtx.rosInclude = rosInclude
	d.scanCtx.flatcInclude = moduleFlatcInclude
	d.scanCtx.scInclude = moduleScInclude
	d.scanCtx.cythonPeerIncl = frame.peerCtx.CythonInclude
	if d.fakeModuleSet() {
		ctx.emit.fakeOwn = true

		defer func() { ctx.emit.fakeOwn = false }()
	}

	e.emitMlaunch(resolved, peerArchivePaths, effectiveMlaunchDeps)
	e.emit()
	e.checkMissingPeerdirs(resolved)
	ownIncludedDeps = e.publishOwnModuleIncludedDeps()
	e.emitLDPlugins()
	e.collectPeerModuleGlobals()

	if instance.Language == LangCPP && d.multimodule == tokFbsLibrary && d.moduleVariants&(1<<LangJava) != 0 {
		native := instance

		native.Language = LangFbsJavaNative
		native.Kind = KindLib
		native.Demand = demandSelf
		genModule(ctx, native)
	}

	if instance.Kind == KindForeignDescent && instance.Demand == demandNone || instance.Language == LangFbsJavaNative {
		result := newResult()

		if len(d.cythonAddInclGlobal) > 0 || len(frame.peerCtx.CythonInclude) > 0 {
			result.ArchiveFile = buildJoined(instance.Path.relString(), arNameFn(instance.Path.relString()))
		}

		result.ResourceGlobalClosure = resourceGlobalsClosure

		ctx.memoPut(instance, result)

		return result
	}

	local, global := e.partitionCollected()

	for _, out := range local.outs {
		e.codegen.use(out)
	}

	for _, out := range global.outs {
		e.codegen.use(out)
	}

	globalRefs := global.refs
	globalOutputs := global.outs

	if sbomActive(ctx, instance) && env.bool(envCLANG) && len(local.refs) > 0 {
		if r, p := clangToolchainSbomComponent(ctx, instance.Platform); r != nil && !slices.Contains(peerSbomPaths, *p) {
			peerSbomRefs = append(peerSbomRefs, *r)
			peerSbomPaths = append(peerSbomPaths, *p)
		}
	}

	if isGoExeModuleType(d.moduleStmt.Name) {
		var ownSbomRef *NodeRef
		var ownSbomPath *VFS

		ldSbomRefs, ldSbomPaths := peerSbomRefs, peerSbomPaths

		if sbomActive(ctx, instance) && sbomQualifies(d) {
			ownSbomRef, ownSbomPath = e.emitSbomComponent(programBinaryName(instance, d.moduleStmt))
			ldSbomRefs, ldSbomPaths = insertOwnSbomComponent(peerSbomRefs, peerSbomPaths, *ownSbomRef, *ownSbomPath, ownSbomInsertIdx)
		}

		goGlobalRefs, goGlobalPaths := peerGlobalRefs, peerGlobalPaths

		if len(globalOutputs) > 0 {
			goGlobalPaths = concat(globalOutputs, peerGlobalPaths)
			goGlobalRefs = concat(slices.DeleteFunc(slices.Clone(globalRefs), func(ref NodeRef) bool { return ref == 0 }), peerGlobalRefs)
		}

		goRef, goPath := e.emitGoExe(resolved, local.refs, local.outs, peerObjAddLibsGlobal, peerArchiveRefs, peerArchivePaths, goGlobalRefs, goGlobalPaths, ldSbomRefs, ldSbomPaths, resourceGlobalsClosure)
		result := newResult()

		if d.moduleStmt.Name == tokGoDll {
			result.PeerArchiveClosureRefs, result.PeerArchiveClosurePaths = nil, nil
			result.PeerGlobalClosureRefs, result.PeerGlobalClosurePaths = nil, nil
			result.PeerWholeArchiveClosureRefs, result.PeerWholeArchiveClosurePaths, result.PeerWholeArchiveCmdClosurePaths = nil, nil, nil
			result.PeerDynamicClosureRefs, result.PeerDynamicClosurePaths = nil, nil
			result.PeerSbomClosureRefs, result.PeerSbomClosurePaths = nil, nil
		} else {
			result.isPROGRAM = true
		}

		result.LDRef = goRef
		result.LDPath = ptr(goPath)
		result.ARRef = goRef
		result.ARPath = ptr(goPath)
		result.SbomComponentRef = ownSbomRef
		result.SbomComponentPath = ownSbomPath
		result.ResourceGlobalClosure = resourceGlobalsClosure
		result.TestSuites = append(result.TestSuites, e.goTestSuites(goRef, build(goPath.relString(), ".vet.txt"), resourceGlobalsClosure)...)

		ctx.memoPut(instance, result)

		return result
	}

	if d.yqlPrebuiltResource != "" && (d.moduleStmt.Name == tokYqlInternalizedLibrary || d.yqlStaticPrebuilt) {
		result := newResult()

		result.ResourceGlobalClosure = resourceGlobalsClosure
		e.genYqlInternalizedArchive(archiveName, result)

		// The prebuilt branch keeps the GLOBAL_SRCS of the module (the udf_cached_registrator.cpp
		// _YQL_STATIC_PREBUILT_SELECT adds, build/conf/project_specific/yql_udf.conf): they reach
		// the link in the global archive of the module, as with an archive built from sources.
		if len(globalRefs) > 0 && !d.useGlobalCmd(instance.Platform) {
			result.GlobalObjectRefs, result.GlobalObjectPaths = globalRefs, globalOutputs
		} else if len(globalRefs) > 0 {
			globalBaseName := globalArNameFn(instance.Path.relString())
			globalRef := e.emitARGlobalNamedTagged(instance, globalBaseName, globalRefs, globalOutputs, d.tc, ctx.emit)

			result.GlobalRef = &globalRef
			result.GlobalPath = ptr(buildJoined(instance.Path.relString(), globalBaseName))
		}

		return result
	}

	if d.moduleStmt.Name == tokYqlInternalizedLibraryFat {
		return e.genYqlInternalizedFat(archiveName, local, peerArchiveRefs, peerArchivePaths, peerGlobalRefs, peerGlobalPaths, globalRefs, globalOutputs, resourceGlobalsClosure, newResult())
	}

	if d.yqlPrebuiltResource != "" {
		out := yqlPrebuiltOutput(instance, d)

		return e.genYqlPrebuiltCopy(build(out.relString(), ".prebuilt"), out, resourceGlobalsClosure, false)
	}

	if isProgramModuleType(d.moduleStmt.Name) || isDllModuleType(d.moduleStmt.Name) {
		binaryName := programBinaryName(instance, d.moduleStmt) + instance.Platform.programSuffix()

		var exportsScript VFS

		if d.exportsScript != nil {
			exportsScript = e.resolveModuleSourceVFS(*d.exportsScript, d.srcDirs)
		}

		linkerScripts := make([]VFS, len(d.linkerScripts))

		for i, script := range d.linkerScripts {
			linkerScripts[i] = e.moduleSourceVFS(script)
		}

		var dyn *DynLibLink

		if isDllModuleType(d.moduleStmt.Name) {
			binaryName = dllOutputName(instance, d.moduleStmt)
			dyn = &DynLibLink{soname: binaryName}

			if version := dllModuleVersion(d.moduleStmt); version != "" {
				dyn.soname += version
				dyn.alias = build(instance.Path.relString(), "/", dyn.soname)
			}

			if instance.Platform.OS == OSLinux && instance.Platform.ISA == ISAX8664 && !d.noFixElf &&
				(!isPythonDllModule(d.moduleStmt.Name) || dllModuleVersion(d.moduleStmt) == "") {
				dyn.fixElfRef, dyn.fixElf = ctx.toolRef(instance.Platform, argToolsFixElf)
			}

			if d.yqlUdfProbe {
				dyn.probeRef, dyn.probe = ctx.toolRef(instance.Platform, argYqlUdfProbe)
			}
		}

		ldPeerArchiveRefs := peerArchiveRefs
		ldPeerArchivePaths := peerArchivePaths
		ldPeerLinkCmdPaths := peerLinkCmdPaths
		ldInstance := instance
		ldCCRefs := local.refs
		ldCCOutputs := local.outs
		ldObjcopyRefs, ldObjcopyPaths := globalRefs, globalOutputs

		var programModuleTag STR

		if d.moduleStmt.Name == tokPy3Program {
			programModuleTag = tagPy3Bin
		}

		var ownSbomRef *NodeRef
		var ownSbomPath *VFS

		if sbomActive(ctx, instance) && sbomQualifies(d) {
			sbomName := binaryName

			if dyn != nil {
				sbomName = moduleRealPrjName(instance.Path.relString(), d.moduleStmt, d.unit)
			}

			ownSbomRef, ownSbomPath = e.emitSbomComponent(sbomName)
		}

		ldSbomRefs := peerSbomRefs
		ldSbomPaths := peerSbomPaths

		if ownSbomRef != nil {
			ldSbomRefs, ldSbomPaths = insertOwnSbomComponent(peerSbomRefs, peerSbomPaths, *ownSbomRef, *ownSbomPath, ownSbomInsertIdx)
		}

		if !instance.Platform.BuildRelease {
			e.moduleGlobalInputs = append(e.moduleGlobalInputs, ldSbomPaths...)
			ldSbomRefs = nil
			ldSbomPaths = nil
		}

		ldRef := e.emitLD(
			ldInstance,
			binaryName,
			ldCCRefs, ldCCOutputs,
			ldPeerArchiveRefs, ldPeerArchivePaths,
			ldPeerLinkCmdPaths,
			peerGlobalRefs, peerGlobalPaths,
			peerWholeArchiveRefs, peerWholeArchivePaths,
			peerWholeArchiveCmdPaths,
			peerDynamicRefs, peerDynamicPaths,
			ldObjcopyRefs, ldObjcopyPaths,
			ldSbomRefs, ldSbomPaths,
			peerCFlagsGlobal,
			resourceGlobalArgumentValue(peerLDFlagsGlobal, resourceGlobalsClosure, &ctx.resourceEnv),
			resourceGlobalArgumentValue(ownLDFlags, resourceGlobalsClosure, &ctx.resourceEnv),
			peerRPathFlagsGlobal,
			peerObjAddLibsGlobal,
			linkExcludeLibraries,
			exportsScript,
			linkerScripts,
			programModuleTag,
			ctx.emit,
			ctx.vcsRef,
			dyn,
		)

		ldPath := lDOutputPath(instance, binaryName)
		result := newResult()

		if dyn == nil {
			result.ARRef = ldRef
			result.ARPath = &ldPath
			result.isPROGRAM = true
		}

		result.LDRef = ldRef
		result.LDPath = &ldPath
		result.SbomComponentRef = ownSbomRef
		result.SbomComponentPath = ownSbomPath
		result.ResourceGlobalClosure = resourceGlobalsClosure
		result.TestSuites = append(result.TestSuites, e.testRunSuites(ldPath, ldRef, resourceGlobalsClosure)...)
		result.TestSuites = append(result.TestSuites, e.importTestSuites(ldPath, resourceGlobalsClosure)...)

		ctx.memoPut(instance, result)

		return result
	}

	var arRef NodeRef

	arBaseName, arInstance := arNameFn(instance.Path.relString()), instance

	var arPath *VFS

	var ownSbomRef *NodeRef
	var ownSbomPath *VFS

	if isGoModuleType(d.moduleStmt.Name) {
		if sbomActive(ctx, instance) && sbomQualifies(d) {
			rel := instance.Path.relString()

			ownSbomRef, ownSbomPath = e.emitSbomComponent(rel[strings.LastIndexByte(rel, '/')+1:])
		}

		// TActionGraphEncoder::AttachModuleInput (devtools/ymake/model/action_graph.cpp) builds a GLOBAL
		// input in the module unless its .GLOBAL has SRCS: it is an input of the module node,
		// which $_GO_SRCS_VALUE of the command (build/conf/go.conf) does not name.
		var inputRefs []NodeRef
		var inputOuts []VFS

		if !e.exportsSrcs() {
			inputRefs, inputOuts = globalRefs, globalOutputs
		}

		goRef, goPath := e.emitGoPackage(resolved, local.refs, local.outs, inputRefs, inputOuts, peerArchiveRefs, peerArchivePaths, peerGlobalRefs, peerGlobalPaths, peerSbomRefs, peerSbomPaths, ownSbomRef, ownSbomPath, resourceGlobalsClosure)

		arRef = goRef
		arPath = ptr(goPath)
	} else if (len(local.refs) > 0 || d.fakeSourceDisabled()) && !d.fakeModuleSet() || d.moduleStmt.Name == tokCudaDeviceLinkLibrary {
		if d.moduleStmt.Name == tokCudaDeviceLinkLibrary {
			arRef = e.emitCudaDeviceLink(arBaseName, local)
		} else {
			arRef = e.emitARNamed(arInstance, arBaseName, local.refs, local.outs, d.tc, ctx.emit)
		}

		p := ctx.emit.nodeArenas().vfs.one()

		*p = buildJoined(instance.Path.relString(), arBaseName)
		arPath = p
	}

	if sbomActive(ctx, instance) && sbomQualifies(d) && d.unit.Tag != unitTagPy3BinLib && !isGoModuleType(d.moduleStmt.Name) {
		_, arSuffix := instance.Platform.archiveNaming("")
		realPrjName := strings.TrimSuffix(e.arName(instance.Path.relString(), "", archiveName), arSuffix)

		ownSbomRef, ownSbomPath = e.emitSbomComponent(realPrjName)
	}

	result = newResult()
	result.ARRef = arRef
	result.ARPath = arPath
	result.ArchiveFile = buildJoined(instance.Path.relString(), arBaseName)
	result.LDRef = arRef
	result.LDPath = arPath
	result.SbomComponentRef = ownSbomRef
	result.SbomComponentPath = ownSbomPath
	result.ResourceGlobalClosure = resourceGlobalsClosure

	result.cowPartial = d.cowPartial

	if isGoModuleType(d.moduleStmt.Name) {
		result.TestSuites = append(result.TestSuites, e.goTestSuites(arRef, build(arPath.relString(), ".vet.txt"), resourceGlobalsClosure)...)
	}

	if len(globalRefs) > 0 && !d.useGlobalCmd(instance.Platform) {
		result.GlobalObjectRefs, result.GlobalObjectPaths = globalRefs, globalOutputs
	} else if len(globalRefs) > 0 {
		globalBaseName := globalArNameFn(instance.Path.relString())
		globalRef := e.emitARGlobalNamedTagged(arInstance, globalBaseName, globalRefs, globalOutputs, d.tc, ctx.emit)

		result.GlobalRef = &globalRef
		result.GlobalPath = ptr(buildJoined(instance.Path.relString(), globalBaseName))
	}

	if protoResult := e.protoRes; protoResult != nil {
		result.WholeArchiveRefs = protoResult.WholeArchiveRefs
		result.WholeArchivePaths = protoResult.WholeArchivePaths
		result.WholeArchiveCmdPaths = protoResultWholeArchiveCmdPaths(protoResult)

		if protoResult.GlobalRef != nil && protoResult.GlobalPath != nil {
			result.GlobalRef = protoResult.GlobalRef
			result.GlobalPath = protoResult.GlobalPath
		}
	} else if isPythonProtoModule(d) {
		result.WholeArchiveCmdPaths = []VFS{buildJoined(instance.Path.relString(), e.arName(instance.Path.relString(), "lib", archiveName))}
	}

	ctx.memoPut(instance, result)

	if d.cppProtoModule() && instance.Alt == 0 {
		ctx.genCowProtoSibling(instance)
	}

	return result
}

func filterBuildRootSelfPaths(instancePath STR, peer, own []VFS) []VFS {
	if len(peer) == 0 {
		return peer
	}

	ownPrefix := instancePath.build()
	out := peer

	dedupers.with(func(deduper *DeDuper) {
		matched := false

		for _, p := range own {
			if p.isBuild() && (p == ownPrefix || strings.HasPrefix(p.relString(), ownPrefix.relString()+"/")) {
				deduper.add(p.strID())
				matched = true
			}
		}

		if !matched {
			return
		}

		out = make([]VFS, 0, len(peer))

		for _, p := range peer {
			if deduper.has(p.strID()) {
				continue
			}

			out = append(out, p)
		}
	})

	return out
}

func (ctx *GenCtx) reportToolDir(modulePath ARG) string {
	dirError := ctx.toolDirError(modulePath.str())

	if dirError != "" {
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(ctx.whereModule.relString()), Error: dirError})
	}

	return dirError
}

func (ctx *GenCtx) reportToolResult(modulePath ARG, dirError string, res *ModuleEmitResult, libraries bool) {
	where := makeFileWhere(ctx.whereModule.relString())

	switch {
	case dirError == "" && res.ModuleStmtName == 0:
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: ctx.toolWithoutModules(modulePath.str())})
	case res.LDRef == NodeRef(0) && res.ARPath != nil || libraries && !res.FinalTarget:
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "No suitable [[alt1]]TOOL[[rst]] module found in $S/" + modulePath.string()})
	}
}

func (ctx *GenCtx) toolResult(modulePath ARG) *ModuleEmitResult {
	if res, ok := ctx.tools.get(modulePath); ok {
		ctx.consumeModuleWarnings(res)
		ctx.recordTool(res)

		return res
	}

	if slices.Contains(ctx.toolsBuilding, modulePath) {
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(ctx.whereModule.relString()), Error: "[[alt1]]TOOL[[rst]] $S/" + modulePath.string() + " is required to build itself"})

		return &ModuleEmitResult{}
	}

	ctx.toolsBuilding = append(ctx.toolsBuilding, modulePath)

	defer func() { ctx.toolsBuilding = ctx.toolsBuilding[:len(ctx.toolsBuilding)-1] }()

	var res *ModuleEmitResult

	dirError := ctx.reportToolDir(modulePath)

	if dir := modulePath.string(); isJavaModuleType(ctx.moduleNameVFS(dirSourceOf(modulePath.str()))) {
		res = ctx.javaToolResult(dir)
	} else {
		res = genModule(ctx, newToolInstance(ctx.host, dir))

		ctx.reportToolResult(modulePath, dirError, res, false)
	}

	ctx.consumeModuleWarnings(res)
	ctx.recordTool(res)

	if res.LDRef != NodeRef(0) {
		res.ToolPath = modulePath
		ctx.tools.put(modulePath, res)
		ctx.moduleByRef.put(res.LDRef, res)
	}

	return res
}

func (ctx *GenCtx) scannerFor(instance ModuleInstance) *IncludeScanner {
	return ctx.scannerForPlatform(instance.Platform)
}

func (ctx *GenCtx) instanceVariant(in ModuleInstance) uint16 {
	pbit := uint16(0)

	switch in.Platform {
	case ctx.host:
		pbit = 1
	case ctx.target:
	default:
		pbit = variantPIC
	}

	pbit |= uint16(in.Alt&maxSubmoduleAlt) << 12

	return uint16(in.Path&1)<<15 | uint16(in.Kind)<<8 | uint16(in.Demand)<<variantDemandShift | uint16(in.Language)<<1 | pbit
}

func (ctx *GenCtx) memoGet(in ModuleInstance) *ModuleEmitResult {
	entry, _ := ctx.memoEntry(in)

	return entry.result
}

func (ctx *GenCtx) memoEntry(in ModuleInstance) (moduleMemoEntry, bool) {
	mask := ^uint16(0)

	if in.Peer == 0 {
		mask &^= variantDemandMask
	}

	other := ctx.instanceVariant(in) & mask

	for c := ctx.memo.newestChunk(in.Path.rel()); c != nil; c = c.older {
		for i := len(c.entries) - 1; i >= 0; i-- {
			if entry := &c.entries[i]; entry.variant&mask == other && entry.peer == in.Peer && entry.tags == in.PeerTags {
				return *entry, true
			}
		}
	}

	return moduleMemoEntry{}, false
}

func (ctx *GenCtx) memoPut(in ModuleInstance, result *ModuleEmitResult) {
	ctx.memoPutResolved(in, result, 0)
}

func (ctx *GenCtx) memoPutResolved(in ModuleInstance, result *ModuleEmitResult, resolved uint16) {
	ctx.memo.add(in.Path.rel(), moduleMemoEntry{result: result, variant: ctx.instanceVariant(in), peer: in.Peer, tags: in.PeerTags, resolved: resolved})
}

// The order ya merges the graphs of a target platform in: no-PIC, PIC, then the host tools
// (devtools/ya/cpp/graph/graph.cpp MergeGraphs).
func (ctx *GenCtx) platformRank(p *Platform) int {
	switch {
	case p != nil && (p == ctx.host || p == ctx.host.picVariant):
		return 2
	case p != nil && p.PIC:
		return 1
	}

	return 0
}

func (ctx *GenCtx) scannerForPlatform(p *Platform) *IncludeScanner {
	switch p {
	case ctx.host:
		return ctx.scannerHost
	case ctx.target:
		return ctx.scannerTarget
	}

	return ctx.targetPICScanner()
}

func (ctx *GenCtx) targetPICScanner() *IncludeScanner {
	if ctx.scannerTargetPIC == nil {
		s := newIncludeScannerWith(ctx.parsers, nil, ctx.onWarn, ctx.buckets)

		s.sysincl = ctx.scannerTarget.sysincl
		s.fixer = ctx.scannerTarget.fixer
		s.codegen = newCodegenRegistry(ctx.na)
		s.codegen.moduleOutputDeps = ctx.moduleOutputIncludedDeps
		s.moduleByRef = &ctx.moduleByRef
		s.scanned = ctx.scannerTarget.scanned

		ctx.scannerTargetPIC = s
	}

	return ctx.scannerTargetPIC
}

func (ctx *GenCtx) py3ccHead(py3ccBinary, py3ccSlowBin VFS) []ANY {
	if ctx.py3ccHeadChunk == nil {
		ctx.py3ccHeadChunk = []ANY{py3ccBinary.any(), argSlowPy3cc.any(), py3ccSlowBin.any()}

		if ownershipOn {
			registerOwnedSlice(ctx.py3ccHeadChunk)
		}
	}

	return ctx.py3ccHeadChunk
}

type ModuleFrame struct {
	testPeers            []*ModuleEmitResult
	owned                *ownerChain
	pending              int
	serial               uint32
	d                    ModuleData
	emitCtx              EmitContext
	peerCtx              PeerContext
	ifEnv                EnvStore
	allPeers             []STR
	peerKinds            []int
	resolved             []ResolvedPeer
	peerAddInclGlobal    []VFS
	ownProtoInclude      []VFS
	peerProtoInclude     []VFS
	peerObjAddLibsGlobal []ANY
	peerLDFlagsGlobal    []ANY
	peerRPathFlagsGlobal []ANY
	peerCFlagsGlobal     []ANY
	peerCXXFlagsGlobal   []ANY
	peerCOnlyFlagsGlobal []ANY
	peerLinkCmdPaths     []VFS
	tools                []*ModuleEmitResult
	parked               bool
	entry                moduleEntry
}

type moduleRedirect uint8

type moduleEntry struct {
	instance        ModuleInstance
	target          ModuleInstance
	dir             *DirEvaluation
	declaration     *ModuleStmt
	sandboxVariants uint16
	redirect        moduleRedirect
	declared        bool
	py3After        bool
	declareOnly     bool
	discovering     bool
	// A discovering read of the first submodule of a multimodule for its tag statements: the
	// instance is read as it is.
	firstPass bool
}

func (ctx *GenCtx) entryOf(d *ModuleData) *moduleEntry {
	if ctx.frameDepth == 0 {
		return nil
	}

	frame := ctx.frames[ctx.frameDepth-1]

	if &frame.d != d || frame.entry.dir == nil {
		return nil
	}

	return &frame.entry
}

func (e *moduleEntry) moduleName() TOK {
	if e.declaration != nil {
		return e.declaration.Name
	}

	return 0
}

func (ctx *GenCtx) declareModule(d *ModuleData, declaration *ModuleStmt) bool {
	entry := ctx.entryOf(d)

	if entry == nil || entry.declared {
		return true
	}

	entry.declared = true
	entry.declaration = declaration
	entry.dir.module, entry.dir.declared = declaration, true

	if entry.declareOnly {
		return false
	}

	instance := entry.instance

	if entry.discovering && entry.firstPass {
		return true
	}

	if entry.discovering {
		target := ctx.rootInstanceForDeclarationVFS(instance.Path, demandNone, declaration)

		target.Platform = instance.Platform

		if target.Kind == instance.Kind && target.Language == instance.Language {
			return true
		}

		entry.redirect, entry.target = moduleReentered, target

		return false
	}

	moduleName := declaration.Name

	if isSandboxPythonTask(moduleName) {
		first := sandboxPythonTaskFirstInstance(instance, moduleName)

		if instance.Kind != first.Kind || instance.Language != first.Language {
			entry.sandboxVariants = ctx.sandboxPythonTaskVariants(instance, moduleName)

			if entry.sandboxVariants&sandboxPythonTaskVariantBit(instance) == 0 {
				entry.redirect = moduleExcluded

				return false
			}
		}
	}

	if moduleName == tokPy23Library || moduleName == tokPy23NativeLibrary {
		if instance.Language == LangPy2 {
			entry.py3After = true
		} else {
			py2 := instance

			py2.Language = LangPy2
			genSiblingModule(ctx, py2)
		}
	}

	if moduleName == tokProtoLibrary && (instance.Language == LangGo || instance.Language == LangJava) {
		cpp := instance

		cpp.Language = LangCPP
		cpp.Kind = KindLib
		genSiblingModule(ctx, cpp)
	}

	if moduleName == tokYqlUdf && instance.Kind == KindBin && !instance.Platform.PIC {
		library := instance

		library.Kind = KindLib

		for _, current := range []bool{false, true} {
			library.Alt = altOf(current)
			genModule(ctx, library)
		}
	}

	target := declaredInstance(instance, declaration)

	if target == instance {
		return true
	}

	if target.Platform != instance.Platform {
		descent := instance

		descent.Kind = KindForeignDescent
		descent.Demand = demandNone

		genModule(ctx, descent)

		// The consumers of a library that passes its peers take them from the no-PIC
		// configuration (noPICClosure), so nothing of the PIC one is published but what they
		// reach: the merged graph of ya keeps only the nodes its results reach (Graph::strip,
		// devtools/ya/build/graph.py).
		if instance.Platform.conf.modulePeerable(declaredConfModule(instance, declaration)) {
			target.Demand = demandNone
		}
	}

	entry.redirect, entry.target = moduleReentered, target

	return false
}

func (ctx *GenCtx) declaredModule(instance ModuleInstance) *ModuleStmt {
	dir := ctx.dirEntry(instance.Path, instance.Platform)

	if !dir.declared {
		ctx.enterToDeclaration(instance, dir)
	}

	return dir.module
}

func (ctx *GenCtx) enterToDeclaration(instance ModuleInstance, dir *DirEvaluation) {
	stmts := moduleStmts(ctx, instance.Path.relString())
	where := ctx.whereModule

	ctx.whereModule = instance.Path

	defer func() { ctx.whereModule = where }()

	frame := ctx.pushFrame()

	defer ctx.popFrame()

	env := buildIfEnvInto(&frame.ifEnv, instance)

	frame.entry = moduleEntry{instance: instance, dir: dir, declareOnly: true}
	macroAudit.muted.Add(1)

	defer macroAudit.muted.Add(-1)

	collectModuleInto(ctx, instance, stmts, env, ctx.onWarn, &frame.d, nil)

	dir.declared = true
}

func (dir *DirEvaluation) record(d *ModuleData) {
	dir.declared = true

	if dir.recorded {
		return
	}

	dir.recorded = true
	dir.subscribers = append(dir.subscribers[:0], d.subscribers...)

	if !d.discarded {
		dir.recurses = append(dir.recurses[:0], d.recurses...)
		dir.recurseKinds = append(dir.recurseKinds[:0], d.recurseKinds...)
	}
}

func (ctx *GenCtx) discoverDir(dir VFS) *DirEvaluation {
	evaluation := ctx.dirEntry(dir, ctx.target)

	if !evaluation.recorded {
		stmts := moduleStmts(ctx, dir.relString())
		instance := ctx.rootInstanceForDeclarationVFS(dir, demandNone, nil)

		instance.Platform = ctx.target

		for {
			next := instance

			if exc := try(func() { next = ctx.enterDirectory(instance, evaluation, stmts) }); exc != nil && (!ctx.keepGoing || evaluation.module == nil) {
				exc.throw()
			}

			if next == instance {
				break
			}

			instance = next
		}

		ctx.recordConfiguration(instance, evaluation.recurses, nil)
	}

	return evaluation
}

func (ctx *GenCtx) enterDirectory(instance ModuleInstance, dir *DirEvaluation, stmts []Stmt) ModuleInstance {
	where := ctx.whereModule

	ctx.whereModule = instance.Path

	defer func() { ctx.whereModule = where }()

	frame := ctx.pushFrame()

	defer ctx.popFrame()

	env := buildIfEnvInto(&frame.ifEnv, instance)

	frame.entry = moduleEntry{instance: instance, dir: dir, discovering: true}
	macroAudit.muted.Add(1)

	defer macroAudit.muted.Add(-1)

	defer func() {
		if frame.entry.redirect != moduleReentered {
			dir.record(&frame.d)
		}
	}()

	collectModuleInto(ctx, instance, stmts, env, ctx.onWarn, &frame.d, nil)

	if frame.entry.redirect == moduleReentered {
		return frame.entry.target
	}

	return instance
}

func declaredInstance(instance ModuleInstance, declaration *ModuleStmt) ModuleInstance {
	name := declaration.Name

	if !instance.Platform.PIC && instance.Language == LangCPP && instance.Kind != KindForeignDescent && instance.Platform.conf.moduleTakenAsPIC(declaredConfModule(instance, declaration)) {
		instance.Platform = instance.Platform.pic()
	}

	if instance.Language == LangPy && name != tokProtoLibrary && name != tokRosLibrary && name != tokFbsLibrary {
		instance.Language = LangCPP
	}

	return instance
}

// The configuration of the module the declaration makes for the instance.
func declaredConfModule(instance ModuleInstance, declaration *ModuleStmt) *confModule {
	owner := multimoduleOwner(declaration)
	tag := instance.Platform.conf.submoduleSub(owner, instance.Kind, instance.Language, instance.Alt)

	if tag == 0 {
		tag = resolveModuleUnit(declaration.Name, instance.Kind, instance.Language).Tag
	}

	return instance.Platform.conf.module(owner, tag.string())
}

func (ctx *GenCtx) spareFrame() *ModuleFrame {
	if n := len(ctx.spareFrames); n != 0 {
		f := ctx.spareFrames[n-1]

		ctx.spareFrames = ctx.spareFrames[:n-1]

		return f
	}

	return &ModuleFrame{}
}

func (ctx *GenCtx) pushFrame() *ModuleFrame {
	if ctx.frameDepth == len(ctx.frames) {
		ctx.frames = append(ctx.frames, ctx.spareFrame())
	}

	f := ctx.frames[ctx.frameDepth]

	if f.pending != 0 {
		f.parked = true
		f = ctx.spareFrame()

		ctx.frames[ctx.frameDepth] = f
	}

	ctx.frameDepth++
	ctx.frameSerial++
	f.serial = ctx.frameSerial
	f.testPeers = f.testPeers[:0]
	f.tools = f.tools[:0]
	f.d.license, f.d.features, f.d.transitive = 0, 0, nil
	f.entry = moduleEntry{}

	return f
}

func (ctx *GenCtx) popFrame() {
	ctx.frameDepth--
}

func (ctx *GenCtx) noModuleRef(dir VFS) {
	if ctx.noModuleRefs == nil {
		ctx.noModuleRefs = map[VFS]bool{}
	}

	ctx.noModuleRefs[dir] = true
}
