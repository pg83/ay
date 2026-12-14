package main

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var (
	dontExpandVars      = [...]ENV{envARCADIA_BUILD_ROOT, envARCADIA_ROOT, envBINDIR, envCURDIR, envPythonBin, envTestCaseRoot, envTestOutRoot, envTestSourceRoot, envTestWorkRoot}
	pbRuntimeBaseString = pbRuntimeBaseVFS.string()
	strExpandsToSelf    [tokenExpandRoots + 1]BitSet
	tokenSubstBufs      [2][2][]byte
	listPreSufScratch   []byte
	trackedSubstBufs    [2][2][]byte
	valueWordsMemo      = map[STR][]ANY{}
	rootedPaths         = newIntMap[VFS](1 << 10)
)

var dontExpandVarNames = func() (names [len(dontExpandVars)]string) {
	for i, id := range dontExpandVars {
		names[i] = id.string()
	}

	return names
}()

var cythonSourceMacros = [...]STR{
	internStr("_BUILDWITH_CYTHON_C_DEP"), internStr("_BUILDWITH_CYTHON_C_H"), internStr("_BUILDWITH_CYTHON_C_API_H"),
	internStr("_BUILDWITH_CYTHON_CPP_DEP"), internStr("_BUILDWITH_CYTHON_CPP_H"), internStr("_BUILDWITH_CYTHON_CPP_API_H"),
}

const (
	stmtPrioMember        = 0
	stmtPrioDefault       = 2
	stmtPrioSrcs          = 4
	prioAddIncl           = 0
	prioRuleAddIncl       = 2
	prioOutputAddIncl     = 3
	yaffPluginPath        = "library/cpp/yaff/tools/protoc_plugin"
	declSeqBlock          = 1 << 24
	declSeqModuleEnd      = 1 << 40
	declSeqText           = declSeqModuleEnd - 1
	notRootedPath     VFS = 1<<32 - 1
)

const (
	tokenExpandLazy TokenExpansion = iota
	tokenExpandArguments
	tokenExpandFinal
	tokenExpandAssignment
	tokenExpandPathArguments
	tokenExpandStatement
	tokenExpandRoots
)

type PyResourceUse struct {
	python2, static, external, payload                   bool
	sources, generated, mocks, packs, namespaces, legacy bool
	tests                                                bool
}

func pyArcSource(fs *Tree, modulePath string, d *ModuleData, src string) (string, bool) {
	if rooted, ok := moduleRootedVFS(modulePath, src); ok {
		return rooted.relString(), rooted.isSource()
	}

	if fs.isFile(internStr(modulePath), src) {
		return sourceJoinClean(modulePath, src).relString(), true
	}

	for _, dir := range d.srcDirs {
		if dir.isSource() && fs.isFile(dir.rel(), src) {
			return sourceJoinClean(dir.relString(), src).relString(), true
		}
	}

	if fs.isFile(srcRootRel, src) {
		return sourceClean(src).relString(), true
	}

	return src, false
}

func (u *PyResourceUse) add(fs *Tree, modulePath string, d *ModuleData, env Environment, src string, scope PyScope, explicitModule bool) {
	if !extIsPy(src) {
		u.generated = true

		return
	}

	u.sources = true

	if u.python2 {
		return
	}

	resolved, arc := pyArcSource(fs, modulePath, d, src)
	extended := arc && !env.is(envNoExtendedSourceSearch, strYes) && !strings.HasPrefix(resolved, "contrib/python") && !strings.HasPrefix(resolved, "contrib/tools/python3")

	if extended && !explicitModule {
		u.namespaces = true
	}

	switch {
	case u.external && extended:
		u.mocks = true
	case u.static:
		u.packs = true
	default:
		u.legacy = true
	}

	if strings.HasPrefix(scope.moduleName(modulePath, src), "__tests__.") {
		u.tests = true
	}
}

func (u *PyResourceUse) resources(env Environment) bool {
	if u.generated && u.payload && (u.python2 || !u.static) {
		return true
	}

	if !u.sources {
		return false
	}

	if u.python2 {
		return u.payload
	}

	if u.mocks || u.legacy && u.payload {
		return true
	}

	if u.tests && !u.external && env.string(internEnvSTR(strPybuildNoPyc)) == "" && env.string(envPy3AssertRewrite) != "no" {
		return true
	}

	return u.namespaces && !(u.packs && u.payload)
}

type CppProtoPlugin struct {
	Name           string
	ToolPath       string
	OutputSuffixes []string
	ApplyToEvents  bool
	DeclSeq        int
}

func (p CppProtoPlugin) isYaff() bool {
	return p.ToolPath == yaffPluginPath
}

// The runtime peers of a plugin are not the statement's: CPP_PROTO_PLUGIN0 of
// build/conf/proto.conf adds them to $CPP_PROTOBUF_PEERS as the statement is read, and only
// a LIBRARY (build/ymake.core.conf) peers them, with PEERDIR+=$CPP_PROTOBUF_PEERS when
// HAS_CPP_PROTOBUF_PEERS is on, before its makefile statements
// (TModuleBuilder::InterpretMakefile applies the PEERDIR variable first,
// devtools/ymake/module_builder.cpp).
func addCPPProtoPlugin(d *ModuleData, plugin CppProtoPlugin) {
	plugin.DeclSeq = d.nextDeclSeq()

	d.cppProtoPlugins = append(d.cppProtoPlugins, plugin)
}

// Every plugin macro of a proto library appends its arguments to $CPP_PROTO_OPTS with
// SET_APPEND, a base macro, which TModuleDef::ProcessBodyMacroCalls
// (devtools/ymake/module_loader.h) runs as the makefile statement is read, not from the
// statement map it fills for the other calls. The arguments of the plugins are therefore
// in the order of the makefile, whichever statement ay applies at parse time and which at
// the end of the module.
func orderCPPProtoPlugins(d *ModuleData) {
	slices.SortStableFunc(d.cppProtoPlugins, func(a, b CppProtoPlugin) int {
		return cmp.Compare(a.DeclSeq, b.DeclSeq)
	})
}

type TestMeta struct {
	dockerImages    []string
	commands        string
	testFiles       []ANY
	depends         []STR
	recipes         []string
	binaryArgs      []string
	fuzzDicts       []string
	forkFiles       bool
	explicitData    bool
	size            string
	timeout         int
	tags            []string
	requirements    []string
	env             []string
	data            []string
	cwd             string
	canonizeSubPath string
	forkMode        string
	partition       string
	splitFactor     int
	validateData    bool
}

type ModuleData struct {
	pathID      STR
	recurses    []VFS
	mlaunch     *MlaunchModule
	ros         *RosModule
	multimodule TOK
	selfPeers   []Language
	rosInclude  []VFS

	configurationDepends []STR

	discarded bool

	confMacroDepth int
	stmtFile       STR
	conf           *Conf
	sourceEnv      EnvStore

	styleChecks []StyleCheck

	usrvFiles []UsrvFile

	gpuCodegen []GpuCodegenStmt

	cowProtos []CowProtoStmt
	// The submodule is configured only as the sibling of CPP_PROTO, without its own wrappers.
	cowPartial bool

	yqlPrebuiltTool         bool
	yqlUdfProbe             bool
	yqlUdfShared            bool
	yqlPythonUdf            bool
	yqlCurrent              bool
	alt                     uint8
	confSubmodule           bool // declared only by the configuration (Conf.submoduleShapes)
	dynamicLink             bool
	macroCalls              []UnknownStmt
	yqlPrebuiltResource     string
	yqlPrebuiltAliases      bool
	yqlStaticPrebuilt       bool
	yqlPrebuiltPythonUdf    bool
	yqlPythonRegistrations  []YqlPythonRegistration
	macroPeerdirs           []ANY
	moduleVariants          uint16
	listProtos              []ListProtoStmt
	nots                    *NotsModule
	docs                    *DocsData
	moduleStmt              *ModuleStmt
	moduleEnded             bool
	moduleOpening           bool
	readModuleContentOnly   bool
	readModuleContentDone   bool
	autoincluded            bool
	modver                  string
	hasLicense              bool
	goTestSrcs              []ANY
	goXTestSrcs             []ANY
	goFmtSrcs               []ANY
	goSkipTests             []ANY
	gettextKeepPath         bool
	noLint                  string
	pythonLint              pythonLintState
	test                    TestMeta
	mockgen                 GoMockgenVars
	goCodegens              []GoCodegenStmt
	userverProtos           []UserverProtoBatch
	goEmbeds                []GoEmbed
	goPluginPeers           []ANY
	goProtoOpts             []GoProtoOpt
	cgoSrcs                 []ANY
	cgoLdflags              []ANY
	goLdflags               []ANY
	goLinkFlags             []ANY
	cgoCflags               []ANY
	toolchainName           string
	srcs                    []SrcMeta
	pySrcs                  []ANY
	pySrcGroups             []PySrcGroup
	pyGroupScopes           []PyScope
	pyGroupSrcs             []DeclaredSource
	pyGroupArgs             []ANY
	pyPyiResources          []ResourceEntry
	resKeyBuf               []byte
	pyBuildNoPYC            bool
	pyBuildNoPY             bool
	pyTopLevel              bool
	pyYapycSuffix           string
	noExtendedPySearch      bool
	enumSrcs                []*GenerateEnumSerializationStmt
	peerdirs                []ANY
	explicitPeers           []ANY
	unitTestPeerExplicit    bool
	resourcePeerDeferred    bool
	joinSrcs                []*JoinSrcsStmt
	addIncl                 []VFS
	addInclP                []PrioVFS
	addInclGlobal           []VFS
	addInclOneLevel         []VFS
	addInclUserGlobal       []VFS
	cfAddIncl               []VFS
	cfAddInclGlobal         []VFS
	cythonAddIncl           []VFS
	cythonAddInclGlobal     []VFS
	useNasm                 bool
	clangSAEnable           bool
	clangSAConfig           string
	clangSAPlugins          []ANY
	nasmFlags               []ANY
	yasmFlags               []ANY
	yasmPlatformFlags       []ANY
	asmFormat               STR
	asmPreincludes          []ANY
	asmPending              bool
	asmDefaults             [3]string
	asmRaw                  [asmConfigKeys]ANY
	asmAddIncl              []VFS
	protoAddInclGlobal      []VFS
	protoAddIncl            []VFS
	protoIncludeLocal       []VFS
	dontResolveIncludes     bool
	ifTaken                 []bool
	ifReplay                []bool
	swigAddIncl             []VFS
	swigAddInclGlobal       []VFS
	scAddIncl               []VFS
	scAddInclGlobal         []VFS
	scAddInclExport         []VFS
	llvmBc                  []*LlvmBcStmt
	llvmCompile             []LlvmCompileStmt
	luaCompile              []LuaCompileStmt
	cFlags                  []ANY
	cFlagsGlobal            []ANY
	flagSyntax              string
	unionBuildFiles         []string
	compilerFlagUses        [3]CompilerFlagResourceUses
	cxxFlags                []ANY
	cxxFlagsVar             []ANY
	cxxFlagsGlobal          []ANY
	cOnlyFlags              []ANY
	cOnlyFlagsGlobal        []ANY
	sFlags                  []ANY
	protocFlags             []ANY
	fbsNamespaces           []ANY
	flatcAddIncl            []VFS
	flatcAddInclGlobal      []VFS
	clangWarnings           []ANY
	ldFlags                 []ANY
	localLDFlags            LocalLinkerFlags
	localLDFlagsReady       bool
	rpathFlagsGlobal        []ANY
	objAddLibsGlobal        []ANY
	srcDirs                 []VFS
	flags                   FlagSet
	muslLite                bool
	cudaSrcs                []CudaSrcsStmt
	nvccDeviceSrcs          []ANY
	cuda                    CudaSettings
	implibs                 []ImplibStmt
	linkExcludeLibraries    []ANY
	useArcadiaLibm          bool
	peerRequest             PeerRequest
	unionExplicitOutputs    []ANY
	resourcePeerOverride    STR
	resourcePeerExplicit    bool
	resourcePeerClosed      bool
	resourcePassPeers       bool
	usePython2              bool
	usePython3              bool
	pythonSourceCallback    bool
	pythonSourceEntry       bool
	pythonSourceProgram     bool
	useLightPy2cc           bool
	useCommonGoogleAPIs     bool
	moduleScopeCFlags       []ANY
	pythonSQLite3           bool
	pyNamespace             *ANY
	pyNamespacePython2      bool
	protoNamespace          *ANY
	ymapsSprotoSrcs         []DeclaredToken
	pyProtoMypy             bool
	noOptimize              bool
	optimizePyProtos        bool
	ignoreCppProtoSelfPeers bool
	needGoogleProtoPeerdirs bool
	cppProtoPlugins         []CppProtoPlugin
	pyProtoPlugins          []PyProtoPlugin
	grpcGmock               bool
	excludeTags             map[STR]bool
	onlyTags                bool
	exportsScript           *ANY
	linkerScripts           []ANY
	ldPlugins               []ANY
	arPlugin                *ANY
	hasFbs                  bool
	hasFbs64                bool
	defaultVars             map[STR]STR
	configureFiles          []*ConfigureFileStmt
	createBuildInfoFor      *ANY
	antlr4Grammars          []Antlr4GrammarInfo
	antlrRuns               []AntlrRunInfo
	runPrograms             []*RunProgramStmt
	runJavaPrograms         []NativeJavaProgram
	runJavaJdk              string
	decimalMD5              []*DecimalMD5Lower32BitsStmt
	buildMns                []*BuildMnStmt
	splitCodegens           []*SplitCodegenStmt
	baseCodegens            []*BaseCodegenStmt
	proto2Fbs               []Proto2FbsStmt
	runPython               []*RunPythonStmt
	fromSandboxes           []*FromSandboxStmt
	fromArchives            []FromArchiveEntry
	sdcMetas                []SdcMetaEntry
	sdcInstallOutputs       []VFS
	pireInline              []DeclaredToken
	pchFiles                []PchFileStmt
	checkConfigHeaders      []DeclaredToken
	cythonCpp               []*CythonStmt
	swigC                   []SwigSrc
	bisonGenExt             STR
	grpc                    bool
	archives                []ArchiveEntry
	archiveAsm              []ArchiveAsmEntry
	lj21                    *Lj21Archive
	copyFiles               []CopyFileEntry
	declSeq                 int
	resources               []ResourceEntry
	bundles                 []BundleEntry
	pyMain                  *ANY
	pyMainDeclSeq           int
	noFixElf                bool
	unit                    ModuleUnit
	importMask              pythonImportMask
	noCheckImportsDisabled  bool
	pyRegister              []PyRegistration
	ragel6Flags             []ANY
	ragel6Builds            []Ragel6BuildStmt
	resourceDeclStmts       []*DeclareResourceStmt
	primaryOutput           string
	inducedDeps             ParsedIncludeSet
	inducedTyped            []TypedInclude
	setVars                 SetVars
	confModule              *confModule
	consumerTags            STR
	pending                 []PendingStmt
	interpreting            bool
	varMacrosApplied        []STR
	guards                  []STR
	startPeers              int
	tc                      ModuleToolchain
	scanCtx                 *ScanContext
	cc                      ModuleCompileEnv
	restrictedMacros        []STR
	license                 STR
	features                STR
	provides                []ANY
	transitive              *transitiveInfo
	goTestFor               STR
	versionSet              bool
	lintersTop              bool
	extraPytestBins         int
	declared                *ModuleStmt
	subscribers             []STR
	recurseKinds            []TOK
	discovering             bool

	// A configured macro call in progress, and whether a statement of its body has thrown.
	inConfMacro, macroAborted bool
	// The makefile of the statement whose configured macro is in progress.
	macroFile STR
}

type DeclaredToken struct {
	Value   ANY
	DeclSeq int
}

type PyRegistration struct {
	Name        STR
	RenameInit  bool
	CFlagsStart int
	DeclSeq     int
}

type CompileSpec struct {
	PyRegisterLimit int
	CFlags          []ANY
	FlatOutput      bool
	OutputStem      VFS
	Variant         STR
	ObjSuf          STR
	ForceCxx        bool
	EnvAddIncl      []VFS
	EnvCFlags       []ANY
}

type SrcMeta struct {
	Resolved   ResolvedSource
	Source     ANY
	Prio       int
	Seq        int
	Stmt       int
	Global     bool
	Auto       bool
	Direct     bool
	Conf       *ConfCall
	Compile    CompileSpec
	CompileRef NodeRef
	PyMeta     uint32
}

func (d *ModuleData) nextDeclSeq() int {
	d.declSeq++

	return d.declSeq
}

type BundleEntry struct {
	DeclSeq int
	Target  string
	Name    string
	Suffix  string
	Output  string
}

type ResourceEntry struct {
	Resolved     ResolvedSource
	DeclSeq      int
	Path         string
	Key          string
	SrcPath      string
	EndsBatch    bool
	DontParse    bool
	DontCompress bool
}

func (d *ModuleData) resStr2(a, b string) string {
	start := len(d.resKeyBuf)

	d.resKeyBuf = append(d.resKeyBuf, a...)
	d.resKeyBuf = append(d.resKeyBuf, b...)

	return bytesString(d.resKeyBuf[start:])
}

func (d *ModuleData) resStr4(a, b, c, e string) string {
	start := len(d.resKeyBuf)

	d.resKeyBuf = append(d.resKeyBuf, a...)
	d.resKeyBuf = append(d.resKeyBuf, b...)
	d.resKeyBuf = append(d.resKeyBuf, c...)
	d.resKeyBuf = append(d.resKeyBuf, e...)

	return bytesString(d.resKeyBuf[start:])
}

type PyFbsSource struct {
	Path   string
	Module string
}

type PySrcGroup struct {
	Lint       bool
	SourceRoot bool
	Selective  bool
	// The group this one was generated from, plus one: the PY_SRCS call a SWIG module of
	// another PY_SRCS makes for its generated Python file runs inside that call, before it
	// packs its own sources (onpy_srcs, build/plugins/pybuild.py).
	Parent         int
	DeclSeq        int
	Fbs            []PyFbsSource
	Srcs           []DeclaredSource
	Scopes         []PyScope
	Args           []ANY
	ResourceOffset int
	Prio           int
	PyiStart       int
	PyiEnd         int
	Statement      *UnknownStmt
}

type PyScope struct {
	TopLevel   bool
	Namespace  *ANY
	ModuleName *ANY
}

func (s PyScope) moduleName(modulePath, src string) string {
	if s.ModuleName != nil {
		return s.ModuleName.string()
	}

	return pythonModuleName(modulePath, src, s.TopLevel, s.Namespace)
}

func (s PyScope) moduleNameSTR(modulePath, src string) STR {
	if s.ModuleName != nil {
		if id := s.ModuleName.str(); id != 0 {
			return id
		}

		return internStr(s.ModuleName.string())
	}

	return pythonModuleNameSTR(modulePath, src, s.TopLevel, s.Namespace)
}

type ArchiveEntry struct {
	DeclSeq      int
	Name         string
	DontCompress bool
	Files        []string
	Keys         []string
}

type ArchiveAsmEntry struct {
	Name         string
	DontCompress bool
	Files        []string
	DeclSeq      int
}

type Lj21Archive struct {
	Luas []string
}

type CopyFileEntry struct {
	Resolved       ResolvedSource
	DeclSeq        int
	Src            string
	Dst            string
	Auto           bool
	WithContext    bool
	OutputIncludes []string
}

type Antlr4GrammarInfo struct {
	DeclSeq        int
	IsSplit        bool
	Lexer          string
	Parser         string
	Grammar        string
	Options        []ANY
	Visitor        bool
	Listener       bool
	OutputIncludes []ANY
}

type AntlrRunInfo struct {
	DeclSeq        int
	Python         bool
	Jar            ANY
	Macro          string
	Args           []ANY
	INFiles        []ANY
	OUTFiles       []ANY
	OUTNoAutoFiles []ANY
	CWD            *ANY
	OutputIncludes []ANY
	GrammarFiles   []ANY
	GrammarCwd     *ANY
}

func parseCopyFileEntry(args []string, withContext bool, line int) CopyFileEntry {
	entry := CopyFileEntry{WithContext: withContext}
	positional := 0
	section := ""

	for _, arg := range args {
		switch arg {
		case "AUTO":
			entry.Auto = true
			section = ""

			continue
		case "TEXT":
			section = ""

			continue
		case "OUTPUT_INCLUDES", "INDUCED_DEPS":
			section = arg

			continue
		}

		switch {
		case section != "":
			entry.OutputIncludes = append(entry.OutputIncludes, arg)
		case positional == 0:
			entry.Src = arg
		case positional == 1:
			entry.Dst = arg
		}

		if section == "" {
			positional++
		}
	}

	if positional < 2 {
		entry.Dst = ""
	}

	return entry
}

func sourceInputVFS(fs *Tree, moduleDir VFS, path string) (VFS, bool) {
	modulePath := moduleDir.relString()

	if vfs, ok := moduleRootedVFS(modulePath, path); ok {
		return vfs, true
	}

	clean := path

	if clean == "" || !pathIsClean(clean) {
		clean = filepath.ToSlash(filepath.Clean(clean))
	}

	if clean == "." || clean == "" {
		return moduleDir, true
	}

	if clean == modulePath ||
		(len(clean) > len(modulePath) && clean[len(modulePath)] == '/' && clean[:len(modulePath)] == modulePath) {
		return source(clean), true
	}

	if fs != nil {
		if fs.isFile(moduleDir.rel(), clean) {
			if strings.Contains(clean, "..") {
				return source(filepath.ToSlash(filepath.Clean(modulePath + "/" + clean))), true
			}

			if modulePath == "." || modulePath == "" {
				return source(clean), true
			}

			return source(modulePath, "/", clean), true
		}

		if fs.isFile(srcRootRel, clean) {
			return source(clean), true
		}
	}

	return 0, false
}

func sourceInputID(fs *Tree, moduleDir VFS, rel STR) (VFS, bool) {
	modulePath := moduleDir.relString()
	clean := rel.string()

	if clean == modulePath || (len(clean) > len(modulePath) && clean[len(modulePath)] == '/' && clean[:len(modulePath)] == modulePath) {
		return rel.source(), true
	}

	if present, isDir := fs.existsID(moduleDir.rel(), rel); present && !isDir {
		if modulePath == "." || modulePath == "" {
			return rel.source(), true
		}

		return source(modulePath, "/", clean), true
	}

	if present, isDir := fs.existsID(srcRootRel, rel); present && !isDir {
		return rel.source(), true
	}

	return 0, false
}

func copyFileInputVFSOf(fs *Tree, moduleDir VFS, src ANY) VFS {
	if s := src.str(); s != 0 && s.cleanPath() && !strHasDollar(src) {
		if vfs, ok := sourceInputID(fs, moduleDir, s); ok {
			return vfs
		}

		return sourceJoinClean(moduleDir.relString(), s.string())
	}

	return copyFileInputVFS(fs, moduleDir, src.string())
}

func copyFileInputVFS(fs *Tree, moduleDir VFS, src string) VFS {
	if vfs, ok := sourceInputVFS(fs, moduleDir, src); ok {
		return vfs
	}

	return sourceJoinClean(moduleDir.relString(), src)
}

func moduleInputCandidateVFS(modulePath string, path string) VFS {
	if vfs, ok := moduleRootedVFS(modulePath, path); ok {
		return vfs
	}

	return buildJoinClean(modulePath, path)
}

func moduleRootedANY(module VFS, a ANY) (VFS, bool) {
	if v := a.vfs(); v != 0 {
		if rel := v.rel(); rel.isEmpty() {
			return 0, false
		} else if rel.cleanPath() {
			return v, true
		}

		return internClean(a.string()), true
	}

	if !strHasDollar(a) {
		return 0, false
	}

	return rootedPathSTR(module, a.str())
}

func rootedPathSTR(module VFS, path STR) (VFS, bool) {
	if v := rootedPaths.get(uint64(path)); v != nil {
		return *v, *v != notRootedPath
	}

	text := path.string()

	if strings.HasPrefix(text, "${CURDIR}") || strings.HasPrefix(text, "${BINDIR}") {
		return moduleRootedVFS(module.relString(), text)
	}

	v, ok := moduleRootedVFS("", text)

	if !ok {
		rootedPaths.put(uint64(path), notRootedPath)

		return 0, false
	}

	rootedPaths.put(uint64(path), v)

	return v, true
}

func srcDirTokens(dirs []ANY, env Environment) []ANY {
	if !slices.ContainsFunc(dirs, bareRootShorthand) {
		return expandStmtTokens(dirs, env)
	}

	var out []ANY

	for _, dir := range dirs {
		if bareRootShorthand(dir) {
			out = append(out, dir)
		} else {
			out = append(out, expandStmtTokens([]ANY{dir}, env)...)
		}
	}

	return out
}

func bareRootShorthand(arg ANY) bool {
	text := arg.string()

	return text == "$S" || text == "$B" || strings.HasPrefix(text, "${BINDIR}") || strings.HasPrefix(text, "${CURDIR}")
}

func checkSrcDirs(fs *Tree, modulePath string, dirs []ANY, onWarn func(Warn)) {
	report := func(text string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: text})
	}

	for _, token := range dirs {
		dir := token.string()
		rooted, typed := moduleRootedVFS(modulePath, dir)

		if !typed {
			rooted = dirKey(dir).source()
		}

		if !rooted.isSource() {
			report("Only source directories are allowed in [[alt1]]CHECK_SRCDIR[[rst]]: " + ymakeVFS(rooted))

			continue
		}

		rel := dir

		if typed {
			rel = rooted.relString()
		}

		if rel == "." || strings.HasPrefix(rel, "./") || strings.HasPrefix(rel, "..") {
			report("Relative path [[imp]]" + rel + "[[rst]] is not allowed in [[alt1]]CHECK_SRCDIR[[rst]]")

			continue
		}

		if present, isDir := fs.existsID(srcRootRel, rooted.rel()); !(present && isDir) {
			report("[[alt1]]SRCDIR[[rst]] to non existent directory " + ymakeVFS(rooted))
		}
	}
}

func moduleRootedVFS(modulePath string, path string) (VFS, bool) {
	if vfsHasPrefix(path) {
		return internClean(path), true
	}

	switch {
	case strings.HasPrefix(path, "${ARCADIA_ROOT}"):
		return sourceClean(strings.TrimLeft(strings.TrimPrefix(path, "${ARCADIA_ROOT}"), "/")), true
	case strings.HasPrefix(path, "${CURDIR}"):
		return sourceJoinClean(modulePath, strings.TrimLeft(strings.TrimPrefix(path, "${CURDIR}"), "/")), true
	case strings.HasPrefix(path, "${ARCADIA_BUILD_ROOT}"):
		return buildClean(strings.TrimLeft(strings.TrimPrefix(path, "${ARCADIA_BUILD_ROOT}"), "/")), true
	case strings.HasPrefix(path, "${BINDIR}"):
		return buildJoinClean(modulePath, strings.TrimLeft(strings.TrimPrefix(path, "${BINDIR}"), "/")), true
	default:
		return 0, false
	}
}

func copyFileOutputVFS(modulePath string, dst string) VFS {
	if vfs, ok := moduleRootedVFS(modulePath, dst); ok {
		if rel := vfs.rel(); rel.cleanPath() {
			return rel.build()
		}

		return buildClean(vfs.relString())
	}

	return buildJoinClean(modulePath, dst)
}

func resourceOutputVFS(modulePath string, path string) VFS {
	if vfs, ok := moduleRootedVFS(modulePath, path); ok {
		return vfs
	}

	clean := filepath.ToSlash(filepath.Clean(path))

	if clean == modulePath || strings.HasPrefix(clean, modulePath+"/") {
		return build(clean)
	}

	return buildJoinClean(modulePath, clean)
}

func copyFileIncludeTarget(modulePath string, target string) string {
	if path, ok := moduleRootedVFS(modulePath, target); ok {
		return path.relString()
	}

	return target
}

type PrioVFS struct {
	prio int
	vfs  VFS
}

func (d *ModuleData) addLocalIncl(prio int, v VFS) {
	d.addInclP = append(d.addInclP, PrioVFS{prio: prio, vfs: v})
}

func (d *ModuleData) materializeAddIncl() {
	slices.SortStableFunc(d.addInclP, func(a, b PrioVFS) int {
		return cmp.Compare(a.prio, b.prio)
	})

	for _, p := range d.addInclP {
		d.addIncl = append(d.addIncl, p.vfs)

		if p.prio == prioOutputAddIncl {
			d.addInclGlobal = append(d.addInclGlobal, p.vfs)
			d.addInclUserGlobal = append(d.addInclUserGlobal, p.vfs)
		}
	}

	d.addInclP = d.addInclP[:0]
}

func expandRunPythonStmt(stmt *RunPythonStmt, env Environment) *RunPythonStmt {
	expanded := *stmt

	expanded.ScriptPath = expandStmtTokenAny(stmt.ScriptPath, env)
	expanded.Args = expandCommandTokens(stmt.Args, env)
	expanded.INFiles, expanded.INNoParse = expandInFiles(stmt.INFiles, stmt.INNoParse, env, false)
	expanded.OUTFiles = expandStmtTokens(stmt.OUTFiles, env)
	expanded.OUTNoAutoFiles = expandStmtTokens(stmt.OUTNoAutoFiles, env)
	expanded.OUTGlobalFiles = expandStmtTokens(stmt.OUTGlobalFiles, env)
	expanded.EnvPairs = expandStmtTokens(stmt.EnvPairs, env)
	expanded.ToolPaths = expandStmtTokens(stmt.ToolPaths, env)
	expanded.OutputIncludes = expandStmtTokens(stmt.OutputIncludes, env)
	expanded.InducedDeps = expandStmtTokens(stmt.InducedDeps, env)

	if stmt.Raw != nil {
		// The makefile substitutes the variables of a statement when it reads it (TDirParser),
		// the escaped ones excepted; files a variable declares as text inputs (the late glob
		// of DECLARE_IN_DIRS) move to IN_NOPARSE, as ymake does not parse a glob input.
		expanded.Raw = runProgramSourceInputArguments(stmt.Raw, env)
	}

	if stmt.StdoutFile != nil {
		stdout := expandStmtTokenAny((*stmt.StdoutFile), env)

		expanded.StdoutFile = &stdout
	}

	if stmt.CWD != nil {
		cwd := expandStmtTokenAny(*stmt.CWD, env)

		expanded.CWD = &cwd
	}

	return &expanded
}

func collectModuleInto(ctx *GenCtx, instance ModuleInstance, stmts []Stmt, env Environment, onWarn func(Warn), d *ModuleData, replay []bool) *ModuleData {
	pm := ctx.parsers
	fs := ctx.fs
	modulePath := instance.Path.relString()
	kind := instance.Kind
	modulePathID := instance.Path.rel()

	env.setStrID(envMODDIR, modulePathID)
	env.setVFS(envCURDIR, modulePathID.source())
	env.setVFS(envBINDIR, modulePathID.build())
	env.setVFS(envCmakeCurrentBinaryDir, modulePathID.build())
	env.setDefaultString(envProtobufIncludePath, pbRuntimeBaseString)
	env.setDefaultString(envPyProtoMypyEnabled, "yes")

	d.reset()

	d.pathID = modulePathID
	d.ifReplay = replay
	d.pythonSQLite3 = true
	d.needGoogleProtoPeerdirs = true
	d.alt = instance.Alt
	initPythonImportMask(env, d)

	entry := ctx.entryOf(d)

	d.discovering = entry != nil && entry.discovering

	collectStmts(ctx, modulePath, kind, instance.Language, stmts, env, d, onWarn, instance.Platform)

	if entry != nil && (entry.discovering || entry.declareOnly || entry.redirect != moduleEntered) {
		return d
	}

	if d.moduleStmt != nil && !d.discarded && !d.moduleEnded {
		makeFile := makeFileWhere(modulePath)

		onWarn(Warn{
			Kind: WarnModuleFailed, Message: modulePath + ": module declaration has no END()", Where: makeFile,
			Error: "Missing [[alt1]]END[[rst]] macro at the end of [[alt1]]" + d.moduleStmt.Name.string() + "[[rst]] in [[imp]]" + makeFile + "[[rst]]",
		})

		endModule(ctx, modulePath, kind, instance.Language, env, d, onWarn, instance.Platform)
	}

	d.finishResourcePeerPolicy()

	if pd := unittestForPeer(d.moduleStmt); pd != 0 {
		if pd == str4 {
			pd = strEmpty
		}

		d.srcDirs = slices.Insert(d.srcDirs, 0, pd.source())
	}

	kindOfResolve, _ := env.s.lookup(envDontResolveIncludes)

	d.dontResolveIncludes = kindOfResolve != envAbsent && !env.is(envDontResolveIncludes, strNo)
	finishYqlModule(instance, env, d)

	if d.unit.Type == tokCrate && !envRustHost(env) && env.is(envSANITIZER_TYPE, strMemory) {
		d.peerdirs = append(d.peerdirs, strContribRestrictedRustMsan.any())
	}

	d.peerdirs = append(d.peerdirs, d.macroPeerdirs...)
	d.pyProtoMypy = env.is(envPyProtoMypyEnabled, strYes) &&
		(isPythonProtoModule(d) || d.unit.Type == tokPy2Library || d.unit.Type == tokPy3Library || d.unit.Type == tokPy23Library)
	d.flags.NoCompilerWarnings = env.bool(envNoCompilerWarnings)
	d.noLint = env.string(envNoLintValue)
	d.useCommonGoogleAPIs = !env.is(envCommonGoogleApis, strNone)
	d.dynamicLink = env.bool(envDynamicLink)

	if env.is(envYqlAbiPeerdirTag, strYqlAbiCurrent) {
		d.yqlCurrent = true
	}

	if value := env.str(envPyNamespaceValue); value != strEmpty && d.pyNamespace == nil {
		d.pyNamespace = ptr(value.any())
	}

	nativeSources := d.srcs[:0]

	for _, meta := range d.srcs {
		sourceClass := srcExtClassOf(meta.Source)

		if sourceClass == srcExtCSource {
			if rel, rooted := strings.CutPrefix(meta.Source.string(), "$S/"); rooted {
				meta.Source = sourceClean(rel).any()
			}

			if meta.Compile.FlatOutput && meta.Compile.OutputStem == 0 {
				meta.Compile.OutputStem = copyFileOutputVFS(modulePath, meta.Source.string())
			}
		}

		if srcExtClassOf(meta.Source) == srcExtPyx {
			native := meta
			seq := meta.Seq

			if meta.Prio != stmtPrioDefault {
				seq |= declSeqModuleEnd
			}

			d.cythonCpp = append(d.cythonCpp, &CythonStmt{Src: meta.Source.string(), Seq: seq, Native: &native, Macro: strSrcPyx, Args: append([]ANY{strPyx.any(), meta.Source}, meta.Compile.CFlags...)})
		} else {
			nativeSources = append(nativeSources, meta)
		}
	}

	d.srcs = nativeSources
	finishPythonImportMask(env, d)

	bindRunProgramCalls(d.runPrograms, env, &d.sourceEnv)

	if len(d.runJavaPrograms) > 0 {
		d.runJavaJdk = env.string(envJdkRealVersion)
	}

	if message := d.test.expandValues(env); message != "" && (isUnitTestModule(d.moduleStmt.Name) || isPythonTestModule(d.moduleStmt.Name)) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(instance.Path.relString()), Error: "Unexpected error while creating dart record ValueError('" + message + "'), field TEST-ENV"})
	}

	if !d.pythonLint.bound {
		d.pythonLint.bind(env)
	}

	last := d.declSeq

	for _, priority := range []int{stmtPrioDefault, stmtPrioSrcs} {
		for i, group := range d.pySrcGroups {
			if group.Prio == priority && group.Statement != nil && group.Statement.Name == tokPySrcs {
				d.declSeq = declSeqModuleEnd | group.DeclSeq

				collectPySrcGroup(fs, modulePath, *group.Statement, d, env, onWarn, i, func(macro STR, args []ANY) {
					d.callCommandMacro(ctx, modulePath, instance.Kind, instance.Language, macro, args, env, onWarn, instance.Platform)
				})

				d.pySrcGroups[i].Statement = nil
			}
		}
	}

	d.declSeq = last

	finishPyRegisterCFlags(d)

	d.test.canonizeSubPath = env.string(envCanonizeSubPath)
	d.test.validateData = resourceValidationEnabled(env)

	d.collectPythonStyleChecks(env)

	if d.nots != nil {
		return d
	}

	if len(d.pySrcs) > 0 || len(d.swigC) > 0 {
		d.pyYapycSuffix = pySrcYapycSuffix(modulePath)
	}

	if d.docs != nil {
		d.docs.finish(fs, modulePath, env)
	}

	sourcePeers, sourceAddIncl := d.sourceCommandDirs(instance.Path.rel(), env, instance.Platform)

	if len(sourceAddIncl) > 0 {
		collectStmts(ctx, modulePath, instance.Kind, instance.Language, []Stmt{splitAddInclPaths(sourceAddIncl)}, env, d, onWarn, instance.Platform)
	}

	d.materializeAddIncl()

	srcDirs := append(d.srcDirs, 0)

	copy(srcDirs[1:], srcDirs[:len(srcDirs)-1])

	srcDirs[0] = instance.Path

	d.srcDirs = srcDirs
	d.addIncl = append(d.addIncl, d.cfAddIncl...)
	d.addInclGlobal = append(d.addInclGlobal, d.cfAddInclGlobal...)
	d.addInclUserGlobal = append(d.addInclUserGlobal, d.cfAddInclGlobal...)
	d.cfAddIncl = d.cfAddIncl[:0]
	d.cfAddInclGlobal = d.cfAddInclGlobal[:0]

	filterInvalidAddIncl(fs, d, modulePath, onWarn)

	if d.unit.Tag == unitTagPy3BinLib {
		d.pyMain = nil
	}

	d.useArcadiaLibm = env.bool(envUSE_ARCADIA_LIBM) && !env.bool(envOS_EMSCRIPTEN)
	d.clangSAEnable = env.bool(envClangSAEnable)
	d.clangSAConfig = env.string(envClangSAConfig)
	d.clangSAPlugins = internAnys(strings.Fields(env.string(envClangSAPlugins)))

	if d.clangSAEnable && d.clangSAConfig != "" {
		d.peerdirs = append(d.peerdirs, clangSAPeer.any())
	}

	// _MLAUNCH_PIPELINE_HELPER (build/internal/plugins/sdc.py) calls STRIP(), ENABLE(STRIP).
	if d.multimodule == tokMlaunchPipeline && d.unit.Type == tokProgram && env.is(envSdcPlatform, strEmpty) {
		d.setConfVar(env, instance.Platform, envSTRIP, strYes)
	}

	d.noFixElf = env.is(envNoFixElf, strYes)
	d.gettextKeepPath = env.is(envGettextKeepPath, strYes)
	d.finishNativeSwigConfig(env)
	d.useNasm = env.bool(envUseNasmAssembler)
	d.collectAssemblerConfig(env)

	if d.muslLite {
		env.setBool(envNoutil, true)
		instance.Platform.conf.set(env, envNoutil, &d.setVars)
	}

	d.flags.NoUtil = env.bool(envNoutil)
	d.flags.NoRuntime = env.bool(envNoruntime)
	d.flags.NoLibc = env.bool(envNolibc)
	d.flags.NoPlatform = env.bool(envNoplatform)
	d.flags.NoWShadow = env.bool(envNoWshadow)
	d.noExtendedPySearch = env.is(envNoExtendedSourceSearch, strYes)
	d.pyBuildNoPY = d.pyBuildNoPY || env.string(internEnvSTR(strPybuildNoPy)) != ""
	d.pyBuildNoPYC = d.pyBuildNoPYC || env.string(internEnvSTR(strPybuildNoPyc)) != ""
	d.noOptimize = env.bool(envNoOptimize)
	d.primaryOutput = env.string(envPrimaryOutputValue)

	if env.hasBindingID(envModver) {
		if version := env.string(envModver); strings.IndexFunc(version, unicode.IsSpace) < 0 {
			d.modver = version
		} else {
			d.modver = strings.Join(strings.Fields(version), ".")
		}
	}

	d.bisonGenExt = env.str(envBisonGenExt)

	if plugin := env.string(envArPlugin); plugin != "" {
		d.arPlugin = ptr(internStr(plugin).any())
	}

	if env.bool(envPY3_PROTO) && instance.Language == LangPy {
		d.usePython3 = true
	}

	applyArchiveAddIncl(modulePath, d)
	applyCythonHeaderAddIncl(modulePath, d)

	d.moduleScopeCFlags = moduleCFlagsTail(env, instance.Platform)

	if len(d.addIncl) > 1 || len(d.addInclGlobal) > 1 {
		dedupers.with(func(deduper *DeDuper) {
			if len(d.addIncl) > 1 {
				d.addIncl = dedupInPlaceWith(deduper, d.addIncl)
			}

			if len(d.addInclGlobal) > 1 {
				d.addInclGlobal = dedupInPlaceWith(deduper, d.addInclGlobal)
			}
		})
	}

	for _, a := range d.addIncl {
		pm.indexAddincl(a)
	}

	for _, a := range d.addInclGlobal {
		pm.indexAddincl(a)
	}

	hasPyGztProto := false

	for i, meta := range d.srcs {
		src := meta.Source

		if isPythonProtoModule(d) && srcExtClassOf(src) == srcExtGztProto {
			src = gztProtoOutput(resolveSourceOrGeneratedVFS(ctx, instance, src.string(), d.srcDirs)).any()
			d.srcs[i].Source = src
			hasPyGztProto = true
		}

		switch srcExtClassOf(src) {
		case srcExtFbs:
			d.hasFbs = true
		case srcExtFbs64:
			d.hasFbs64 = true
		}
	}

	d.peerdirs = append(d.peerdirs, sourcePeers...)
	d.optimizePyProtos = env.is(envOptimizePyProtosFlag, strYes)
	d.ignoreCppProtoSelfPeers = env.is(envIgnoreCppProtoSelfPeers, strYes)

	if hasPyGztProto && d.optimizePyProtos {
		d.peerdirs = append(d.peerdirs, strKernelGazetteerProto.any())
	}

	if d.resourcePeerDeferred || len(d.pyPyiResources) > 0 || d.pyMain != nil || d.importMask.resource != nil {
		ensureResourcePeer(modulePath, d)
	}

	return d
}

func (d *ModuleData) sourceCommandDirs(moduleID STR, env Environment, platform *Platform) (peers []ANY, addincls []ANY) {
	var seen []string

	command := func(name string) *confCommandDirs {
		dirs := platform.conf.commandDirs(name, env)

		for _, peer := range dirs.peerIDs {
			if peer != moduleID.any() {
				peers = append(peers, peer)
			}
		}

		addincls = append(addincls, dirs.addinclANY...)

		return dirs
	}

	// The outputs of the command go back to the module (TModuleBuilder::QueueCommandOutputs,
	// devtools/ymake/module_builder.cpp): an input of the module by its .EXTS stays one
	// (TModuleBuilder::AddSource), any other one is processed by its extension in turn.
	var byExt func(ext string, output bool)

	byExt = func(ext string, output bool) {
		if ext == "" || slices.Contains(seen, ext) {
			return
		}

		if output && d.confModule != nil {
			if input, _ := platform.conf.isModuleInput(d.confModule, "."+ext, false); input {
				return
			}
		}

		seen = append(seen, ext)

		for _, out := range command("_SRC:" + ext).outputExts {
			byExt(out, true)
		}
	}

	apply := func(source ANY) {
		byExt(strings.TrimPrefix(filepath.Ext(source.relOrSelf().string()), "."), false)
	}

	generated := func(outputs []ANY, stdout *ANY, noAuto bool) {
		for _, out := range outputs {
			apply(out)
		}

		if stdout != nil && !noAuto {
			apply(*stdout)
		}
	}

	// The SRCS of a Go module go to _GO_SRCS (.ALIASES of _GO_BASE_UNIT, build/conf/go.conf),
	// not to the _SRC macros of their extensions; those a macro body calls do.
	if isGoModuleType(d.unit.Type) {
		for _, meta := range d.srcs {
			if meta.Direct {
				apply(meta.Source)
			}
		}

		return peers, addincls
	}

	for _, stmt := range d.runPrograms {
		generated(stmt.OUTFiles, stmt.StdoutFile, stmt.StdoutNoAuto)
	}

	for _, stmt := range d.runPython {
		generated(stmt.OUTFiles, stmt.StdoutFile, stmt.StdoutNoAuto)
	}

	for _, stmt := range d.fromArchives {
		generated(stmt.OUTFiles, nil, true)
	}

	commands := d.cythonCpp

	for _, meta := range d.srcs {
		for len(commands) > 0 && commands[0].Native != nil && commands[0].Native.Seq < meta.Seq {
			apply(commands[0].Native.Source)

			commands = commands[1:]
		}

		apply(meta.Source)
	}

	for _, stmt := range commands {
		switch {
		case stmt.Native != nil:
			apply(stmt.Native.Source)
		case !stmt.Applied:
			command(stmt.Macro.string())
		}
	}

	return peers, addincls
}

func applyResourceFiles(fs *Tree, modulePath string, args []string, line int, d *ModuleData) {
	if isGoModuleType(d.unit.Type) {
		applyGoResource(fs, modulePath, expandResourceFiles(d, nil, args), d)

		return
	}

	d.resourcePeerDeferred = true

	before := len(d.resources)

	d.resources = expandResourceFiles(d, d.resources, args)

	seq := d.nextDeclSeq()

	for i := before; i < len(d.resources); i++ {
		d.resources[i].DeclSeq = seq
	}

	if len(d.resources) > before {
		d.resources[len(d.resources)-1].EndsBatch = true
	}
}

func ensureResourcePeer(modulePath string, d *ModuleData) {
	const resourcePeer = "library/cpp/resource"

	if modulePath == resourcePeer {
		return
	}

	for _, p := range d.peerdirs {
		if p == strLibraryCppResource.any() {
			return
		}
	}

	d.peerdirs = append(d.peerdirs, strLibraryCppResource.any())
}

// Each list of TModuleIncDirs (devtools/ymake/addincls.h) is a TDirs, a vector that holds a
// directory once, so a repeated ADDINCL(FOR lang dir) of a module gives one entry; the lists
// of Get() are kept apart, and a directory in two of them is rendered twice.
func uniqueAddIncl(paths []VFS) []VFS {
	if len(paths) < 2 {
		return paths
	}

	out := paths[:0]

	dedupers.with(func(dd *DeDuper) {
		dd.reset()

		for _, p := range paths {
			if !dd.has(p.strID()) {
				dd.add(p.strID())

				out = append(out, p)
			}
		}
	})

	return out
}

func filterInvalidAddIncl(fs *Tree, d *ModuleData, modulePath string, onWarn func(Warn)) {
	d.cythonAddIncl = uniqueAddIncl(d.cythonAddIncl)
	d.addIncl = filterOwnAddIncl(fs, d.addIncl, modulePath, onWarn)
	d.addInclGlobal = filterOwnAddIncl(fs, d.addInclGlobal, modulePath, onWarn)
	d.cythonAddIncl = filterOwnAddIncl(fs, d.cythonAddIncl, modulePath, onWarn)
	d.asmAddIncl = filterOwnAddIncl(fs, d.asmAddIncl, modulePath, onWarn)

	if len(d.cythonAddInclGlobal) == 0 && len(d.addInclUserGlobal) == 0 {
		return
	}

	dedupers.with(func(dd *DeDuper) {
		if len(d.cythonAddInclGlobal) > 0 {
			dd.reset()

			for _, p := range d.cythonAddIncl {
				dd.add(p.strID())
			}

			out := d.cythonAddInclGlobal[:0]

			for _, p := range d.cythonAddInclGlobal {
				if dd.has(p.strID()) {
					out = append(out, p)
				}
			}

			d.cythonAddInclGlobal = out
		}

		if len(d.addInclUserGlobal) > 0 {
			dd.reset()

			for _, p := range d.addInclGlobal {
				dd.add(p.strID())
			}

			for _, p := range d.addInclOneLevel {
				dd.add(p.strID())
			}

			out := d.addInclUserGlobal[:0]

			for _, p := range d.addInclUserGlobal {
				if dd.has(p.strID()) {
					out = append(out, p)
				}
			}

			d.addInclUserGlobal = out
		}
	})
}

func filterOwnAddIncl(fs *Tree, paths []VFS, modulePath string, onWarn func(Warn)) []VFS {
	out := paths
	copied := false

	for i, path := range paths {
		if shouldCheckSourceDir(path) && !fs.isDir(path.rel(), "") {
			onWarn(Warn{
				Kind:    WarnMissingAddincl,
				Message: fmt.Sprintf("%s: ADDINCL to non existent source directory %s", modulePath, path.relString()),
			})

			if !copied {
				out = append([]VFS(nil), paths[:i]...)
				copied = true
			}

			continue
		}

		if copied {
			out = append(out, path)
		}
	}

	return out
}

func shouldCheckSourceDir(path VFS) bool {
	if !path.isSource() {
		return false
	}

	if path.rel().isEmpty() {
		return false
	}

	if strHasDollar(path.rel().any()) {
		return false
	}

	return true
}

func (d *ModuleData) syncPythonVersion(env Environment) {
	switch {
	case env.is(envPYTHON2, strYes):
		d.usePython2, d.usePython3 = true, false
	case env.is(envPYTHON3, strYes):
		d.usePython2, d.usePython3 = false, true
	}
}

func usePython2(env Environment, d *ModuleData, moduleTag STR) {
	d.usePython2 = true

	env.setBool(envPYTHON2, true)
	env.setBool(envPYTHON3, false)
	env.setStringID(envMODULE_TAG, moduleTag)
}

func moduleCFlagsTail(env Environment, p *Platform) []ANY {
	module := env.string(envCflags)
	tail, ok := strings.CutPrefix(module, p.ifEnv.string(envCflags))

	if !ok {
		throwFmt("module CFLAGS %q does not extend the platform value", module)
	}

	if tail == "" {
		return nil
	}

	key := internStr(tail)

	if memo, ok := p.cflagsTails[key]; ok && memo.holds(env) {
		return memo.result
	}

	memo := &confExpansionList{result: expandCompilerConfFlags(env, tail)}
	seen := map[ENV]bool{}

	var visit func(text string)

	visit = func(text string) {
		confValueVars(text, func(name string) {
			k := internEnv(name)

			if seen[k] {
				return
			}

			seen[k] = true

			v := confEnvValue(env, k)

			memo.keys = append(memo.keys, k)
			memo.values = append(memo.values, v)

			if v.kind != envAbsent {
				visit(v.value.string())
			}
		})
	}

	visit(tail)

	if p.cflagsTails == nil {
		p.cflagsTails = map[STR]*confExpansionList{}
	}

	p.cflagsTails[key] = memo

	return memo.result
}

type confExpansionList struct {
	keys   []ENV
	values []ConfValue
	result []ANY
}

func (m *confExpansionList) holds(env Environment) bool {
	for i, k := range m.keys {
		if confEnvValue(env, k) != m.values[i] {
			return false
		}
	}

	return true
}

func applyArchiveAddIncl(modulePath string, d *ModuleData) {
	for _, a := range d.archives {
		include := build(generatedIncludeDir(modulePath, a.Name))

		d.addIncl = append(d.addIncl, include)
		d.addInclGlobal = append(d.addInclGlobal, include)
		d.addInclUserGlobal = append(d.addInclUserGlobal, include)
	}

	if d.lj21 != nil {
		include := build(modulePath)

		d.addIncl = append(d.addIncl, include)
		d.addInclGlobal = append(d.addInclGlobal, include)
		d.addInclUserGlobal = append(d.addInclUserGlobal, include)
	}
}

func applyCythonHeaderAddIncl(modulePath string, d *ModuleData) {
	for _, stmt := range d.cythonCpp {
		if !stmt.Header {
			continue
		}

		dir := build(pathDir(modulePath + "/" + relStem(stmt.Src)))

		d.addIncl = append(d.addIncl, dir)
		d.addInclGlobal = append(d.addInclGlobal, dir)
		d.addInclUserGlobal = append(d.addInclUserGlobal, dir)
	}
}

func pyModuleTypeUsesPython3(name TOK) bool {
	switch name {
	case tokPy3Library, tokPy3Program, tokPy3ProgramBin, tokPy3Test,
		tokPy23Library, tokPy23NativeLibrary:
		return true
	}

	return false
}

func moduleConfTag(conf *Conf, owner STR, kind ModuleKind, language Language, d *ModuleData) string {
	// The native part of the Java submodule (LangJavaNative) is that submodule.
	if language == LangJavaNative {
		kind, language = KindJavaMain, LangJava
	}

	if sub := conf.submoduleSub(owner, kind, language, max(d.alt, altOf(d.yqlCurrent))); sub != 0 {
		return sub.string()
	}

	return d.unit.Tag.string()
}

func collectModuleAutoinclude(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	if d.autoincluded || d.moduleStmt == nil {
		return
	}

	d.autoincluded = true
	d.lintersTop = true
	collectStmts(ctx, modulePath, kind, language, ctx.autoincludeStmts(modulePath, onWarn), env, d, onWarn, platform)
}

func (d *ModuleData) checkLintersStmt(s Stmt, modulePath string, onWarn func(Warn), platform *Platform) {
	switch v := s.(type) {
	case *SetStmt, *DefaultVarStmt, *IfStmt, *IncludeStmt, *MissingIncludeStmt, *ConfigureErrorStmt, *ModuleStmt, *EndStmt:
		return
	case *UnknownStmt:
		switch v.Name {
		case tokEnable, tokDisable, tokSetAppend, tokMessage, tokIncludeOnce, tokNoBuildIf, tokBuildOnlyIf:
			return
		}
	}

	name := stmtMacroNameID(s)

	if d.confModule != nil {
		name = platform.conf.moduleAlias(d.confModule, name)
	}

	if !policyDrops(d, name) && !platform.conf.allowedInLintersMake(name) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: name.string() + " is not allowed in linters.make.inc!"})
	}
}

// The CPP_PROTO submodule of a PROTO_LIBRARY ends with its .EPILOGUE, _CPP_PROTO_EPILOGUE
// (build/conf/proto.conf), which ymake reads as one more statement of the makefile once the
// module body and its autoinclude are read (TMakefileReader, devtools/ymake/makefile_loader.cpp).
// Its SET of PROTOC_TRANSITIVE_HEADERS recalculates the variables whose conditions read it
// (TCondition::RecalcVars, devtools/ymake/lang/config_conditions.cpp): $CPP_PROTO_OUTS starts
// again from what the makefile appended, the outputs of the plugin macros, and the module
// appends the .pb.cc and the .pb.h after them.
func (d *ModuleData) cppProtoEpilogue(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, onWarn func(Warn), platform *Platform) {
	if d.confModule == nil || d.confModule.epilogue != strCppProtoEpilogue {
		return
	}

	collectStmts(ctx, modulePath, kind, language, []Stmt{&UnknownStmt{Name: internTokMaybeSTR(strCppProtoEpilogue), Raw: strCppProtoEpilogue}}, env, d, onWarn, platform)
}

func endModule(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	collectModuleAutoinclude(ctx, modulePath, kind, language, env, d, onWarn, platform)
	d.cppProtoEpilogue(ctx, modulePath, kind, language, env, onWarn, platform)
	yqlEpilogue(ctx, modulePath, kind, language, env, d, onWarn, platform)
	d.aiArtifactsEpilogue(ctx, modulePath, kind, language, env, onWarn, platform)
	d.notsEpilogue(ctx, modulePath, kind, language, env, onWarn, platform)
	interpretPending(ctx, modulePath, kind, language, env, d, onWarn, platform)

	if d.cowProtoModule() {
		d.cowProtoEpilogue(ctx, modulePath, env, onWarn, platform)
	}

	d.pythonLint.bind(env)
	d.finishResourcePeerPolicy()

	d.unit.HashTag = env.str(envMODULE_TAG)
	d.pyNamespacePython2 = env.is(envPYTHON2, strYes)
	d.moduleEnded = true

	if t := d.unit.Type; d.moduleStmt != nil && (isLinkingModuleType(t) || isProgramModuleType(t)) &&
		(len(d.srcs) == 0 && env.bool(envNeedAddFakeSrc) || env.bool(envFakeModule)) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "final target module shouldn't have NEED_ADD_FAKE_SRC enabled, ignored"})
	}

	addGoOutputIncludePeers(modulePath, d, platform.Go)

	if ctx.checkDependsInDart && d.moduleStmt != nil && (isUnitTestModule(d.moduleStmt.Name) || isPythonTestModule(d.moduleStmt.Name)) {
		for _, dir := range strings.Fields(env.string(envTestDependsValue)) {
			if !slices.Contains(d.test.depends, internStr(dir)) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Test dependency to [[imp]]" + dir + "[[rst]] is not listed as [[alt1]]DEPENDS[[rst]]"})
			}
		}
	}

	if !d.versionSet && !env.is(envSKIP_VERSION_REQUIREMENTS, strYes) {
		if prefix := ctx.licenses.explicitPrefix(env, envEXPLICIT_VERSION_PREFIXES, envEXPLICIT_VERSION_EXCEPTIONS, modulePath); prefix != "" {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Explicit VERSION must be specified for modules inside " + prefix + " directory"})
		}
	}

	if platform != ctx.host {
		d.transitive = ctx.captureTransitive(modulePath, env, d, platform)
	}
}

func (d *ModuleData) processModuleEnd(fs *Tree, modulePath string, line int, onWarn func(Warn)) bool {
	if d.moduleStmt != nil && !d.moduleEnded && !(d.readModuleContentOnly && d.readModuleContentDone) {
		if d.readModuleContentOnly {
			d.readModuleContentDone = true

			return false
		}

		return true
	}

	if d.discarded {
		return false
	}

	row, col := fs.statementEnd(joinRel(modulePath, "ya.make"), line, "END")

	onWarn(Warn{
		Kind: WarnMisconfiguration, Message: fmt.Sprintf("%s:%d: unexpected command END outside of a module", modulePath, line),
		Where: makeFileWhere(modulePath), Error: "unexpected command [[alt1]]END[[rst]] outside of a module", Row: row, Column: col,
	})

	return false
}

type PendingStmt struct {
	key   uint64
	seq   int
	name  STR
	file  STR
	macro *ConfMacro
	stmt  Stmt
}

func statementPriority(name STR) uint64 {
	switch name {
	case kwPEERDIR, strGhostPeerdir, kwSRCDIR, strLateGlob:
		return 1
	case kwSRCS, strGoProcessSrcs, strPySrcs:
		return 4
	case strAddPyLinterCheck:
		return 5
	case strAddCompilableByk, strJavaModule, strJavaTest, strSetupExectest, strProcessDocs, strProcessDocslib:
		return 3
	}

	return 2
}

func multiStatement(name STR) bool {
	switch name {
	case strAllocator, kwINDUCED_DEPS, strGeneratePyProtos, strRunJavaProgram, strSplitCodegen, strCheckDependentDirs,
		kwDECLARE_EXTERNAL_HOST_RESOURCES_BUNDLE, strDeclareExternalHostResourcesPack, strLateGlob, strPeerQuery, strPeerExport:
		return true
	}

	return false
}

func (d *ModuleData) deferStmt(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, s Stmt, env Environment, onWarn func(Warn), platform *Platform) bool {
	if v, ok := s.(*UnknownStmt); ok {
		if policyDrops(d, v.macroName()) {
			return false
		}
	} else if dropsMacro(d, modulePath, stmtMacroNameID(s), onWarn) {
		return true
	}

	if v, ok := s.(*SrcsStmt); ok {
		if call := d.aliasedSrcs(platform, v); call != nil {
			s = call
		}
	}

	statement := platform.conf.statementKey(platform.conf.moduleAlias(d.confModule, stmtMacroNameID(s)))

	if statement.parse {
		d.deferGuard(platform, statement.name)

		return false
	}

	key := statement.prio << 32

	if statement.multi {
		key |= uint64(len(d.pending) + 1)
	}

	seq := d.declSeq

	d.declSeq += declSeqBlock

	d.pending = append(d.pending, PendingStmt{key: key, seq: seq, name: statement.name, file: ctx.statementFile(), macro: platform.conf.alias(statement.name), stmt: derefStmt(d.bindBody(ctx, modulePath, kind, language, s, env, onWarn, platform), env)})

	return true
}

// The macros modules name for SRCS in .ALIASES whose statements ay ports by hand (collectStmts):
// the sources of a Python, a Go, a docs and a JNI module and the files of a union.
var portedSrcsAliases = map[STR]bool{
	internStr("PY_SRCS"): true, internStr("_GO_SRCS"): true, internStr("_DOCS_SRCS"): true,
	internStr("_JNI_CPP_SWIG_SRCS"): true, internStr("_JNI_JAVA_SWIG_SRCS"): true, kwFILES: true,
}

// TMakefileReader::Statement (devtools/ymake/makefile_loader.cpp) adds a statement of the makefile
// under the name the module gives it in .ALIASES (MacroAliases), and the module runs that macro:
// a SRCS of a module that names a macro of the configuration for it is a call of that macro, and
// the SRCS of its body is the builtin one, as the aliases name only statements of the makefile.
func (d *ModuleData) aliasedSrcs(platform *Platform, v *SrcsStmt) *UnknownStmt {
	alias := platform.conf.moduleAlias(d.confModule, kwSRCS)

	if alias == kwSRCS || portedSrcsAliases[alias] || platform.conf.alias(alias) == nil {
		return nil
	}

	return &UnknownStmt{Name: internTokMaybeSTR(kwSRCS), Raw: kwSRCS, Args: v.Sources, Line: v.Line}
}

func (d *ModuleData) bindBody(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, s Stmt, env Environment, onWarn func(Warn), platform *Platform) Stmt {
	switch v := s.(type) {
	case *UnknownStmt:
		if !v.Member && policyDrops(d, v.macroName()) {
			return s
		}

		if alias := platform.conf.moduleAlias(d.confModule, v.Raw); alias != v.Raw && strings.HasPrefix(alias.string(), "_FORBID_") && platform.conf.alias(alias) != nil {
			return d.flattenConfMacro(ctx, modulePath, kind, language, v, alias, expandStmtTokens(v.Args, env), env, onWarn, platform)
		}

		if handledMacroTokens[v.Name] {
			d.expandBodyAtParse(ctx, modulePath, kind, language, v.Raw, expandStmtTokens(v.Args, env), v.Line, env, onWarn, platform)
		} else if name := platform.conf.moduleAlias(d.confModule, v.Raw); platform.conf.alias(name) != nil {
			return d.flattenConfMacro(ctx, modulePath, kind, language, v, name, expandStmtTokens(v.Args, env), env, onWarn, platform)
		}
	case *ResourceStmt:
		d.expandBodyAtParse(ctx, modulePath, kind, language, kwRESOURCE, nil, v.Line, env, func(Warn) {}, platform)
	case *GenerateEnumSerializationStmt:
		if !enumSerializationSkipped(d, language, env, v) {
			d.expandBodyAtParse(ctx, modulePath, kind, language, v.Macro, []ANY{canonicalANY(v.Header)}, v.Line, env, func(Warn) {}, platform)
		}
	case *RunAntlrStmt:
		d.expandBodyAtParse(ctx, modulePath, kind, language, internStr(v.Macro), nil, v.Line, env, onWarn, platform)
	case *RunAntlr4CppStmt:
		d.expandBodyAtParse(ctx, modulePath, kind, language, kwRUN_ANTLR4_CPP, []ANY{v.Grammar}, v.Line, env, onWarn, platform)
	case *RunAntlr4CppSplitStmt:
		d.expandBodyAtParse(ctx, modulePath, kind, language, kwRUN_ANTLR4_CPP_SPLIT, []ANY{v.Lexer, v.Parser}, v.Line, env, onWarn, platform)
	case *RunAntlr4PythonStmt:
		d.expandBodyAtParse(ctx, modulePath, kind, language, internStr("RUN_ANTLR4_PYTHON"+v.Version), v.Args, v.Line, env, onWarn, platform)
	}

	return s
}

func (d *ModuleData) flattenConfMacro(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, v *UnknownStmt, name STR, args []ANY, env Environment, onWarn func(Warn), platform *Platform) *UnknownStmt {
	macro := platform.conf.alias(name)
	c := *v

	c.Expanded = true

	platform.conf.macroCalls(macro, UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args, Line: v.Line}, env, &d.confMacroDepth, onWarn, modulePath, func(callee STR, args []ANY) {
		var scratch [1]Stmt

		stmts := appendMacroCallStmts(scratch[:0], callee, args, args, v.Line, func(format string, a ...any) {
			throwFmt("%s: %s: "+format, append([]any{macro.file, callee.string()}, a...)...)
		})

		if baseMacro(callee) || dirStatement(callee) {
			markImplicitPeers(stmts)
			collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)

			return
		}

		if d.ignoresCall(platform, callee, args) {
			return
		}

		markMemberCall(platform, callee, args, stmts)

		// TModuleDef::ProcessBodyMacroCalls (devtools/ymake/module_loader.h) runs the base
		// macros of every macro the body reaches as the statement is read. A macro whose body
		// carries no statement of the module (ENV: two SET_APPENDs) is a statement read at
		// once, as in the makefile itself (deferStmt), not a part of the body to replay when
		// the statements are interpreted.
		if platform.conf.statementKey(platform.conf.moduleAlias(d.confModule, callee)).parse {
			collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)

			return
		}

		d.deferGuard(platform, callee)

		for _, s := range stmts {
			c.Body = append(c.Body, d.bindBody(ctx, modulePath, kind, language, s, env, onWarn, platform))
		}
	})

	return &c
}

func (d *ModuleData) moduleBodyDirs(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, onWarn func(Warn), platform *Platform) {
	if d.confModule == nil {
		return
	}

	for _, call := range d.confModule.dirs {
		if call.name == tokPyProgramPlugin.str() {
			d.deferStmt(ctx, modulePath, kind, language, &UnknownStmt{Name: tokPyProgramPlugin, Raw: call.name}, env, onWarn, platform)

			continue
		}

		text := call.args

		if strHasDollar(text.any()) {
			text = internStr(env.subst(text.string(), nil, nil))
		}

		d.bodyDirCall(ctx, modulePath, kind, language, call.name, call.macro, platform.conf.state.macroArgs(text), env, onWarn, platform)
	}
}

// The SRCS of the body of the module and the macros that reach one (confTables.bodySources)
// are statements of the module before those of the makefile, as TModuleDef::ProcessModuleCall
// (devtools/ymake/module_loader.h) adds them to the map of statements.
func (d *ModuleData) moduleBodySources(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, line int, env Environment, onWarn func(Warn), platform *Platform) {
	if d.confModule == nil {
		return
	}

	for _, call := range d.confModule.sources {
		args := platform.conf.expandArgs(env, call.args)

		var scratch [1]Stmt

		stmts := appendMacroCallStmts(scratch[:0], call.name, args, args, line, func(format string, a ...any) {
			throwFmt("%s: %s: "+format, append([]any{modulePath, call.name.string()}, a...)...)
		})

		collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
	}
}

func (d *ModuleData) bodyDirCall(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, name STR, macro *ConfMacro, args []ANY, env Environment, onWarn func(Warn), platform *Platform) {
	if macro != nil {
		platform.conf.macroCalls(macro, UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args}, env, &d.confMacroDepth, onWarn, modulePath, func(callee STR, args []ANY) {
			if callee == strGhostPeerdir || d.confModule.limits.ignored.has(callee) {
				return
			}

			// The trunk moved the _PY_PROGRAM() of YQL_PYTHON3_UDF and YQL_PYTHON_UDF into
			// _MAKE_YQL_PYTHON3_UDF and _MAKE_YQL_PYTHON_UDF
			// (build/conf/project_specific/yql_udf.conf): the plugin call adds the peers of a
			// Python program (py_program, build/plugins/pybuild.py) wherever the body calls it.
			if callee == tokPyProgramPlugin.str() {
				d.deferStmt(ctx, modulePath, kind, language, &UnknownStmt{Name: tokPyProgramPlugin, Raw: callee}, env, onWarn, platform)

				return
			}

			if dirStatement(callee) {
				d.bodyDirCall(ctx, modulePath, kind, language, callee, nil, args, env, onWarn, platform)
			} else if nested := platform.conf.alias(callee); nested != nil && nested.dirs {
				d.bodyDirCall(ctx, modulePath, kind, language, callee, nested, args, env, onWarn, platform)
			}
		})

		return
	}

	var scratch [1]Stmt

	stmts := appendMacroCallStmts(scratch[:0], name, args, args, 0, func(format string, a ...any) {
		throwFmt("%s: %s: "+format, append([]any{modulePath, name.string()}, a...)...)
	})

	markImplicitPeers(stmts)
	collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
}

func (d *ModuleData) callConfMacro(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, call UnknownStmt, env Environment, onWarn func(Warn), platform *Platform) {
	if macro := platform.conf.alias(platform.conf.moduleAlias(d.confModule, call.Raw)); macro != nil {
		platform.conf.macroCalls(macro, call, env, &d.confMacroDepth, onWarn, modulePath, func(callee STR, args []ANY) {
			if !baseMacro(callee) && !dirStatement(callee) {
				d.callConfMacro(ctx, modulePath, kind, language, UnknownStmt{Name: internTokMaybeSTR(callee), Raw: callee, Args: args, Line: call.Line}, env, onWarn, platform)

				return
			}

			var scratch [1]Stmt

			stmts := appendMacroCallStmts(scratch[:0], callee, args, args, call.Line, func(format string, a ...any) {
				throwFmt("%s: %s: "+format, append([]any{macro.file, callee.string()}, a...)...)
			})

			markImplicitPeers(stmts)
			collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
		})

		platform.conf.setGuard(env, macro, &d.setVars)
	} else if d.runNotsPlugin(ctx, modulePath, kind, language, call, env, onWarn, platform) {
		return
	}

	applyUnknownStmt(ctx.fs, modulePath, call, d, env, onWarn)
}

func (d *ModuleData) expandBodyAtParse(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, macro STR, args []ANY, line int, env Environment, onWarn func(Warn), platform *Platform) {
	name := platform.conf.moduleAlias(d.confModule, macro)
	stmt := UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args, Line: line}

	// TMakefileReader::Statement (devtools/ymake/makefile_loader.cpp) reads a statement the
	// module renames (MacroAliases of .ALIASES) as the macro it names, and
	// TModuleDef::ProcessModuleMacroCalls runs the base macros of that body as the statement
	// is read: a plugin macro ay models keeps its statement, the body variables come from
	// the macro the module names.
	if name != macro && confBodyVariableMacros[internTokMaybeSTR(macro)] {
		if aliased := platform.conf.alias(name); aliased != nil && !aliased.dirs {
			d.deferBodyGuards(platform, aliased, 0)

			if aliased.familyGuards {
				d.deferFamilyGuards(platform, aliased, stmt, env, onWarn, modulePath)
			}

			d.applyBodyVariables(ctx, modulePath, kind, language, stmt, 0, env, onWarn, platform)

			return
		}
	}

	expandConfMacro(ctx, modulePath, kind, language, stmt, true, env, d, onWarn, platform)
}

func enumSerializationSkipped(d *ModuleData, language Language, env Environment, v *GenerateEnumSerializationStmt) bool {
	if d.multimodule == tokFbsLibrary && language == LangPy && (v.Variant == "plain" || v.Variant == "with_header") {
		return true
	}

	return env.bool(envGO_PROTO)
}

func (d *ModuleData) deferGuard(platform *Platform, name STR) {
	d.deferGuardOf(platform, name, platform.conf.alias(name))
}

func (d *ModuleData) deferGuardOf(platform *Platform, name STR, macro *ConfMacro) {
	if macro == nil || !macro.conditions || slices.Contains(d.guards, name) {
		return
	}

	d.guards = append(d.guards, name)

	statement := platform.conf.statementKey(name)
	guard := platform.conf.guardStmts[statement.name]

	if guard == nil {
		if platform.conf.guardStmts == nil {
			platform.conf.guardStmts = map[STR]*MacroGuardStmt{}
		}

		guard = &MacroGuardStmt{Name: statement.name}
		platform.conf.guardStmts[statement.name] = guard
	}

	d.pending = append(d.pending, PendingStmt{key: statement.prio << 32, seq: d.declSeq, name: statement.name, macro: macro, stmt: guard})
	d.declSeq += declSeqBlock
}

func parseTimeStmt(s Stmt) bool {
	if allowedOutsideModule(s) {
		return true
	}

	if v, ok := s.(*UnknownStmt); ok {
		switch v.Name {
		case tokSetAppendWithGlobal, tokDeclareExternalHostResourcesBundleByJson, tokGlob, tokLateGlob, tokDeclareInDirs:
			return true
		}
	}

	return false
}

func (d *ModuleData) deferModuleGuards(platform *Platform, module *confModule, seen []STR) []STR {
	if module == nil {
		return seen
	}

	if parent := platform.conf.tables.module(module.parent, ""); parent != nil {
		seen = d.deferModuleGuards(platform, parent, seen)
	}

	for _, call := range module.body {
		seen = d.deferCallGuards(platform, call.name, seen)
	}

	return seen
}

func (d *ModuleData) deferCallGuards(platform *Platform, name STR, seen []STR) []STR {
	if baseMacro(name) || dirStatement(name) || slices.Contains(seen, name) {
		return seen
	}

	seen = append(seen, name)
	d.deferGuard(platform, name)

	if macro := platform.conf.alias(name); macro != nil {
		for _, call := range macro.calls {
			seen = d.deferCallGuards(platform, call.name, seen)
		}
	}

	return seen
}

func (d *ModuleData) statementCommandDirs(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, s Stmt, env Environment, onWarn func(Warn), platform *Platform) {
	if isGoModuleType(d.unit.Type) {
		return
	}

	name := stmtMacroNameID(s)

	if platform.conf.noCommandDirs.has(uint32(name)) {
		return
	}

	dirs := platform.conf.commandDirs(name.string(), env)

	if len(dirs.peerdirs) == 0 && len(dirs.addincls) == 0 && len(dirs.vars) == 0 {
		platform.conf.noCommandDirs.add(uint32(name))

		return
	}

	if len(dirs.peerdirs) != 0 {
		collectStmts(ctx, modulePath, kind, language, []Stmt{&PeerdirStmt{Paths: slices.Clone(dirs.peerIDs), Implicit: true}}, env, d, onWarn, platform)
	}

	if len(dirs.addincls) != 0 {
		collectStmts(ctx, modulePath, kind, language, []Stmt{splitAddInclPaths(slices.Clone(dirs.addinclSTR))}, env, d, onWarn, platform)
	}
}

func interpretPending(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	var seen [32]STR

	d.deferModuleGuards(platform, d.confModule, seen[:0])

	slices.SortStableFunc(d.pending, func(a, b PendingStmt) int {
		if a.key != b.key {
			return cmp.Compare(a.key, b.key)
		}

		if a.name == b.name {
			return 0
		}

		return strings.Compare(a.name.string(), b.name.string())
	})

	d.interpreting = true

	if dir := env.string(envDllForDir); dir != "" {
		d.srcDirs = append(d.srcDirs, dirKey(dir).source())
		d.addLocalIncl(prioAddIncl, source(dir))
	}

	early := len(d.peerdirs)

	applyVarsAsMacros(ctx, modulePath, kind, language, env, d, onWarn, platform)

	d.startPeers = len(d.peerdirs) - early

	slices.Reverse(d.peerdirs)
	slices.Reverse(d.peerdirs[:d.startPeers])
	slices.Reverse(d.peerdirs[d.startPeers:])

	last := d.declSeq

	for i := 0; i < len(d.pending); i++ {
		d.declSeq, d.stmtFile = d.pending[i].seq, d.pending[i].file

		collectStmts(ctx, modulePath, kind, language, []Stmt{d.pending[i].stmt}, env, d, onWarn, platform)
		d.statementCommandDirs(ctx, modulePath, kind, language, d.pending[i].stmt, env, onWarn, platform)
		platform.conf.setGuard(env, d.pending[i].macro, &d.setVars)
		applyVarsAsMacros(ctx, modulePath, kind, language, env, d, onWarn, platform)
	}

	orderCPPProtoPlugins(d)

	d.declSeq = declSeqModuleEnd | last
	d.pending = d.pending[:0]
	d.stmtFile = 0
	d.interpreting = false
}

func (ctx *GenCtx) varWords(value STR) []ANY {
	if words, ok := ctx.varWordCache[value]; ok {
		return words
	}

	words := slices.Clip(internAnys(strings.Fields(value.string())))

	if ctx.varWordCache == nil {
		ctx.varWordCache = map[STR][]ANY{}
	}

	ctx.varWordCache[value] = words

	return words
}

func applyVarsAsMacros(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	for _, key := range [...]ENV{envPeerdir, envSrcdir, envAddincl} {
		bound, raw := env.s.lookup(key)

		if bound == envAbsent || raw == 0 || slices.Contains(d.varMacrosApplied, raw) {
			continue
		}

		d.varMacrosApplied = append(d.varMacrosApplied, raw)

		value := raw

		if bound == envVFS || strHasDollar(raw.any()) {
			value = env.expandVariableID(key, bound, raw)
		} else {
			env.recordResourceUse(key)
		}

		collectStmts(ctx, modulePath, kind, language, ctx.varMacroStmts(key, value, d.pathID), env, d, onWarn, platform)
	}
}

type varMacroKey struct {
	key   ENV
	value STR
}

func (ctx *GenCtx) varMacroStmts(key ENV, value STR, modulePath STR) []Stmt {
	words := ctx.varWords(value)

	if key == envPeerdir {
		if own := modulePath.any(); slices.Contains(words, own) {
			return []Stmt{&PeerdirStmt{Paths: slices.DeleteFunc(slices.Clone(words), func(w ANY) bool { return w == own }), Implicit: true}}
		}
	}

	k := varMacroKey{key: key, value: value}

	if stmts, ok := ctx.varMacroStmtCache[k]; ok {
		return stmts
	}

	var stmt Stmt

	switch key {
	case envPeerdir:
		stmt = &PeerdirStmt{Paths: words, Implicit: true}
	case envSrcdir:
		stmt = &SrcDirStmt{Dirs: words}
	default:
		stmt = splitAddInclPaths(words)
	}

	stmts := []Stmt{stmt}

	ctx.varMacroStmtCache[k] = stmts

	return stmts
}

// The declaration of a module derived in the configuration from a module type ay knows
// (Conf.derivedModuleType), or nil.
func derivedModuleStmt(v *UnknownStmt, conf *Conf) *ModuleStmt {
	name := v.macroName()

	if typ := conf.derivedModuleType(name); typ != 0 {
		return &ModuleStmt{Name: typ, Args: v.Args, Line: v.Line, Conf: name}
	}

	return nil
}

func allowedOutsideModule(s Stmt) bool {
	switch v := s.(type) {
	case *IncludeStmt, *MissingIncludeStmt, *ConfigureErrorStmt, *IfStmt, *SetStmt, *DefaultVarStmt, *ModuleStmt, *EndStmt:
		return true
	case *UnknownStmt:
		switch v.Name {
		case tokEnable, tokDisable, tokSetAppend, tokMessage, tokIncludeOnce, tokNoBuildIf, tokBuildOnlyIf, tokSubscriber,
			tokVersion, tokOriginalSource, tokNeedReview, tokNeedCheck, tokNoNeedCheck, tokOnlyTags, tokExcludeTags,
			tokIncludeTags, tokSetResourceUriFromJson, tokSetResourceMapFromJson, tokDllFor, tokPyProtosFor, tokGoTestFor,
			tokExtradir, tokSourceGroup, tokRecurse, tokRecurseForTests, tokRecurseRootRelative, tokPartitionedRecurse,
			tokPartitionedRecurseForTests, tokPartitionedRecurseRootRelative:
			return true
		}
	}

	return false
}

func stmtMacroName(s Stmt) string {
	switch v := s.(type) {
	case *UnknownStmt:
		return v.Raw.string()
	case *DeclareResourceStmt:
		return v.Macro.string()
	case *RunAntlrStmt:
		return v.Macro
	case *CFlagsStmt:
		if v.Global {
			return "GLOBAL_CFLAGS"
		}

		return "CFLAGS"
	case *AllResourceFilesStmt:
		if v.FromDirs {
			return "ALL_RESOURCE_FILES_FROM_DIRS"
		}

		return "ALL_RESOURCE_FILES"
	case *GenerateEnumSerializationStmt:
		return v.Macro.string()
	case *MacroGuardStmt:
		return v.Name.string()
	case *RunAntlr4PythonStmt:
		return "RUN_ANTLR4_PYTHON" + v.Version
	case *PeerdirStmt:
		return "PEERDIR"
	case *SrcsStmt:
		return "SRCS"
	case *JoinSrcsStmt:
		return "JOIN_SRCS"
	case *AddInclStmt:
		return "ADDINCL"
	case *CXXFlagsStmt:
		return "CXXFLAGS"
	case *CONLYFlagsStmt:
		return "CONLYFLAGS"
	case *LDFlagsStmt:
		return "LDFLAGS"
	case *SrcDirStmt:
		return "SRCDIR"
	case *GlobalSrcsStmt:
		return "GLOBAL_SRCS"
	case *RunProgramStmt:
		return "RUN_PROGRAM"
	case *RunPythonStmt:
		return "RUN_PYTHON3"
	case *FromSandboxStmt:
		return "FROM_SANDBOX"
	case *SplitCodegenStmt:
		return "SPLIT_CODEGEN"
	case *BaseCodegenStmt:
		if v.Macro != 0 {
			return v.Macro.string()
		}

		return "BASE_CODEGEN"
	case *ConfigureFileStmt:
		return "CONFIGURE_FILE"
	case *CreateBuildInfoStmt:
		return "CREATE_BUILDINFO_FOR"
	case *RunAntlr4CppStmt:
		return "RUN_ANTLR4_CPP"
	case *RunAntlr4CppSplitStmt:
		return "RUN_ANTLR4_CPP_SPLIT"
	case *ResourceStmt:
		return "RESOURCE"
	case *ResourceFilesStmt:
		return "RESOURCE_FILES"
	}

	return fmt.Sprintf("%T", s)
}

func stmtMacroNameID(s Stmt) STR {
	switch v := s.(type) {
	case *UnknownStmt:
		return v.Raw
	case *DeclareResourceStmt:
		return v.Macro.str()
	case *RunAntlrStmt:
		return internStr(v.Macro)
	case *CFlagsStmt:
		if v.Global {
			return strGlobalCflags
		}

		return kwCFLAGS
	case *AllResourceFilesStmt:
		if v.FromDirs {
			return strAllResourceFilesFromDirs
		}

		return strAllResourceFiles
	case *GenerateEnumSerializationStmt:
		return v.Macro
	case *MacroGuardStmt:
		return v.Name
	case *RunAntlr4PythonStmt:
		return internStr("RUN_ANTLR4_PYTHON" + v.Version)
	case *PeerdirStmt:
		return kwPEERDIR
	case *SrcsStmt:
		return kwSRCS
	case *JoinSrcsStmt:
		return kwJOIN_SRCS
	case *AddInclStmt:
		return kwADDINCL
	case *CXXFlagsStmt:
		return kwCXXFLAGS
	case *CONLYFlagsStmt:
		return kwCONLYFLAGS
	case *LDFlagsStmt:
		return kwLDFLAGS
	case *SrcDirStmt:
		return kwSRCDIR
	case *GlobalSrcsStmt:
		return kwGLOBAL_SRCS
	case *RunProgramStmt:
		return kwRUN_PROGRAM
	case *RunPythonStmt:
		return kwRUN_PYTHON3
	case *FromSandboxStmt:
		return strFromSandbox
	case *SplitCodegenStmt:
		return strSplitCodegen
	case *BaseCodegenStmt:
		if v.Macro != 0 {
			return v.Macro
		}

		return strBaseCodegen
	case *ConfigureFileStmt:
		return kwCONFIGURE_FILE
	case *CreateBuildInfoStmt:
		return kwCREATE_BUILDINFO_FOR
	case *RunAntlr4CppStmt:
		return kwRUN_ANTLR4_CPP
	case *RunAntlr4CppSplitStmt:
		return kwRUN_ANTLR4_CPP_SPLIT
	case *ResourceStmt:
		return kwRESOURCE
	case *ResourceFilesStmt:
		return kwRESOURCE_FILES
	}

	return internStr(stmtMacroName(s))
}

func collectStmts(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, stmts []Stmt, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	fs := ctx.fs
	linters := d.lintersTop

	d.lintersTop = false

	for _, s := range stmts {
		if d.discarded {
			return
		}

		if linters {
			d.checkLintersStmt(s, modulePath, onWarn, platform)
		}

		if d.moduleEnded && len(ctx.scopeOnly) != 0 {
			ctx.scopeOnlyVariables(modulePath, s, onWarn)
		}

		if v, ok := s.(*UnknownStmt); ok && !v.Internal && d.moduleStmt == nil && !d.moduleOpening {
			if module := derivedModuleStmt(v, platform.conf); module != nil {
				s = module
			}
		}

		if d.moduleStmt == nil && !d.moduleOpening && !allowedOutsideModule(s) {
			name := stmtMacroName(s)
			row, col := ctx.statementEnd(modulePath, stmtLine(s), name)

			onWarn(Warn{
				Kind: WarnSyntax, Message: fmt.Sprintf("%s: unexpected command %s outside of a module", modulePath, name),
				Where: makeFileWhere(modulePath), Error: "unexpected command [[alt1]]" + name + "[[rst]] outside of a module", Row: row, Column: col,
			})

			continue
		}

		if d.nots != nil && d.moduleStmt != nil && !d.moduleEnded && !d.interpreting {
			s = d.notsAliased(s, platform)
		}

		if d.moduleStmt != nil && !d.moduleEnded && !d.interpreting && !parseTimeStmt(s) && (d.discovering || d.deferStmt(ctx, modulePath, kind, language, s, env, onWarn, platform)) {
			continue
		}

		switch v := s.(type) {
		case *MacroGuardStmt:
		case *IncludeStmt:
			ctx.withIncludedStmts(v, env, func(included []Stmt) {
				collectStmts(ctx, modulePath, kind, language, included, env, d, onWarn, platform)
			})
		case *MissingIncludeStmt:
			onWarn(Warn{Kind: WarnMisconfiguration, Message: modulePath + ": INCLUDE file " + v.Path + " not found", Where: makeFileWhere(modulePath), Error: missingIncludeError(v)})
		case *ConfigureErrorStmt:
			row, col := ctx.statementEnd(modulePath, v.Line, v.Name)

			onWarn(Warn{Kind: WarnMisconfiguration, Message: modulePath + ": " + v.Error, Where: makeFileWhere(modulePath), Error: v.Error, Row: row, Column: col})
		case *ModuleStmt:
			v = d.moduleContentDeclaration(v)

			if d.moduleStmt != nil {
				name := v.Name.string()
				row, col := ctx.statementEnd(modulePath, v.Line, name)
				message := "module [[alt1]]" + name + "[[rst]] inside module " + d.moduleStmt.Name.string() + ". Maybe you need to place " + name + " after END()?. Skip [[alt1]]" + name + "[[rst]] macro."

				if d.moduleEnded {
					message = "unexpected command [[alt1]]" + name + "[[rst]]. Only one module per ya make list is permitted."
				}

				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: message, Row: row, Column: col})

				continue
			}

			if (v.Name == tokUnittestFor || v.Name == tokJtestFor) && len(v.Args) == 0 {
				name := v.Name.string()
				row, col := ctx.statementEnd(modulePath, v.Line, name)

				for _, msg := range [...]string{"[[alt1]]" + name + "[[rst]] without arguments is invalid.. Skip [[alt1]]" + name + "[[rst]] macro.", "module cannot be constructed from [[alt1]]" + name + "[[rst]] statement"} {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg, Row: row, Column: col})
				}

				continue
			}

			if !ctx.declareModule(d, v) {
				d.discarded = true

				return
			}

			d.declared = v
			d.moduleOpening = true

			expanded := *v

			expanded.Args = expandSourceArguments(v.Args, env)
			v = astOne(astModules, expanded)

			applyCppTestModule(v, d, env)

			if name := v.Args; len(name) > 0 && name[0].vfs() == 0 && !strings.HasSuffix(v.Name.string(), "_FOR") && strings.Contains(name[0].string(), "/") {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Invalid module name '" + name[0].string() + "'. Symbol '/' is not allowed"})
			}

			if isNotsModule(v.Name) || v.Name == tokProtoLibrary && (language == LangTS || language == LangTSPrepare) {
				d.nots = &NotsModule{Kind: v.Name}
			}

			if v.Name == tokProtoLibrary && language == LangTS {
				env.setString(envNoLintValue, "none")
			}

			d.unit = resolveModuleUnit(v.Name, kind, language)

			owner := multimoduleOwner(v)

			d.confModule = platform.conf.module(owner, moduleConfTag(platform.conf, owner, kind, language, d))
			d.conf = platform.conf
			d.confSubmodule = d.alt != 0 && multimoduleSub(owner, kind, language, d.alt) == 0

			for _, tag := range platform.conf.defaultOffTags(owner) {
				if d.excludeTags == nil {
					d.excludeTags = make(map[STR]bool)
				}

				d.excludeTags[tag] = true
			}

			_, prjName := env.s.lookup(envREALPRJNAME)
			// TDirParser::ProcessModuleCall (devtools/ymake/module_loader.h): the arguments
			// parser and the name generator of the module configuration name it.
			confNamed := d.nots != nil || v.Name == tokBareUnit

			if confNamed && platform.conf.argsParser(d.confModule) == "Raw" {
				env.setString(envModuleArgsRaw, strings.Join(anyStrs(v.Args), " "))
			}

			platform.conf.initModule(env, d.confModule, &d.setVars)
			d.syncPythonVersion(env)

			if _, conf := env.s.lookup(envREALPRJNAME); conf == prjName {
				if arg := moduleRealPrjNameArg(v); arg != 0 && (!confNamed || platform.conf.argsParser(d.confModule) != "Raw") {
					env.setANY(envREALPRJNAME, arg)
				} else if confNamed {
					env.setString(envREALPRJNAME, platform.conf.defaultName(d.confModule, modulePath))
				} else {
					env.setString(envREALPRJNAME, moduleDerivedPrjName(modulePath, d.unit))
				}
			}

			if moduleType := confModuleType(v.Name, d); moduleType != 0 {
				env.setStringID(envMODULE_TYPE, moduleType)
			}

			if (v.Name == tokUnittestFor || v.Name == tokJtestFor) && len(v.Args) > 0 {
				env.setString(envUnittestDir, v.Args[0].string())
			}

			d.moduleBodyDirs(ctx, modulePath, kind, language, env, onWarn, platform)
			d.notsModuleBody(ctx, modulePath, kind, language, env, onWarn, platform)
			d.aiArtifactsBody(ctx, v.Name, modulePath, kind, language, env, onWarn, platform)

			if isDllModuleType(d.unit.Type) {
				env.setString(envMODULE_TAG, "DLL")
				bindDllModulePrefix(v, env)
			}

			if platform.conf.argsParser(d.confModule) == "DLL" {
				d.setDllModuleVars(v, env, platform)
			}

			// UNITTEST, GTEST and the python tests call _MARK_MODULE_AS_TEST_LD() in their
			// bodies (build/ymake.core.conf, build/conf/python.conf), ENABLE(_LD_MARK_AS_TEST_NODE)
			// of build/conf/linkers/ld.conf.
			if d.unit.TestLD {
				d.setConfVar(env, platform, envLdMarkAsTestNode, strYes)
			}

			// TModuleDef::InitModule (devtools/ymake/module_loader.cpp) sets MODULE_KIND to the name
			// of the statement, the derived module of the configuration too.
			if v.Conf != 0 {
				env.setStringID(envModuleKind, v.Conf)
			} else {
				env.setStringID(envModuleKind, v.Name.str())
			}
			setupYqlModule(d, v.Name, env)
			setupUdfBaseModule(v, d, env)
			setupPythonDllModule(v, env)

			if v.Schema && d.unit.Tag == unitTagPy3Proto {
				d.unit.HashTag = strPy3ProtoFromSchema
			}

			if v.Schema && d.unit.Tag == strPyProto {
				d.unit.HashTag = strPyProtoFromSchema
			}

			d.moduleStmt = moduleStmtForKind(v, d.unit)

			setupPythonImportMask(env, d)
			setupSandboxPythonTask(v.Name, modulePath, kind, language, env, d)

			// The python programs call STRIP() and set NO_STRIP in their bodies
			// (build/conf/python.conf).
			if isPyProgramType(d.unit.Type) {
				d.setConfVar(env, platform, envSTRIP, strYes)

				if pythonNoStrip(env) {
					d.setConfVar(env, platform, envNO_STRIP, strYes)
				}
			}

			if isUnionModule(v.Name) {
				env.setStringID(envDontResolveIncludes, strYes)
			}

			if v.Name == tokPy23Test {
				subPath := "py3test"

				if language == LangPy2 {
					subPath = "py2test"
				} else {
					d.moduleVariants = 1 << LangPy2
				}

				env.setString(envCanonizeSubPath, subPath)
			}

			if isGoModuleType(d.unit.Type) {
				initGoModuleName(modulePath, env, d, onWarn)
			}

			if d.moduleStmt.Name == tokProtoDescriptions || v.Name == tokProtoRegistry {
				env.setStringID(envMODULE_TAG, d.moduleStmt.Name.str())
				env.setStringID(envMODULE_TYPE, d.moduleStmt.Name.str())
			}

			if v.Name == tokResourcesLibrary {
				env.setString(envMODULE_TAG, "RESOURCE_LIB")
			}

			setupRosModule(v, modulePath, language, env, d)
			setupMlaunchModule(v, modulePath, language, env, d, platform)
			setupPackageModule(v, d)
			setupSdcUnionModule(v, d)
			setupSdcDiagsModule(v, language, env, d)
			setupAiArtifactsModule(v, d)
			setupRustModule(v.Name, language, env, d)

			if isRustModule(v.Name) {
				collectStmts(ctx, modulePath, kind, language, []Stmt{&UnknownStmt{Name: tokNoPlatform, Raw: tokNoPlatform.str()}}, env, d, onWarn, platform)
			}

			if v.Name == tokFbsLibrary {
				d.multimodule = v.Name
				d.moduleVariants = 1<<LangCPP | 1<<LangGo | 1<<LangJava | 1<<LangPy
				env.setStringID(envMODULE_TAG, d.unit.Tag)
				env.setBool(envCppFbs, language == LangCPP)
				env.setBool(envJavaFbs, language == LangJava || language == LangJavaNative)

				if language == LangJavaNative {
					collectStmts(ctx, modulePath, kind, language, []Stmt{&UnknownStmt{Name: tokNoRuntime, Raw: tokNoRuntime.str()}}, env, d, onWarn, platform)
				}

				if language == LangPy {
					env.setBool(envPy3Fbs, true)
					env.setString(envNoLintValue, "none_internal")
				}
			}

			if v.Name == tokProtoLibrary && !v.Schema {
				d.moduleVariants = defaultProtoVariants
			}

			if isPythonDllModule(v.Name) || d.unit.HashTag == unitTagPy2Native || d.unit.HashTag == unitTagPy3Native {
			} else if d.unit.Tag == unitTagPy2 || d.unit.Tag == unitTagPy2Native || d.unit.Tag == strPyProto {
				usePython2(env, d, d.unit.HashTag)
			} else if d.unit.Tag != 0 {
				env.setStringID(envMODULE_TAG, d.unit.HashTag)
			}

			if isDllModuleType(v.Name) || v.Name == tokUdfBase || d.yqlUdfShared {
				if parseDllModuleArgs(v.Args).deprecatedExports {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "EXPORTS keyword in module header is deprecated and will be ignored. Use EXPORTS_SCRIPT macro instead."})
				}

				if exports, ok := env.lookupENV(envExportsFile); ok && exports != "" {
					d.exportsScript = ptr(internStr(exports).any())
				}
			}

			if v.Name == tokDocs || v.Name == tokDocsLibrary {
				d.docs = &DocsData{}
			}

			if v.Name == tokProtoLibrary && language == LangGo {
				env.setString(envMODULE_TAG, "GO_PROTO")
				env.setBool(envGO_PROTO, true)
			}

			if d.moduleStmt.Name == tokProtoLibrary {
				if language == LangPy || language == LangPy2 {
					env.setString(envNoLintValue, "none_internal")
				}

				if language == LangPy {
					env.setBool(envPY3_PROTO, true)
				} else if language == LangPy2 {
					env.setBool(envPyProto, true)
				} else if language == LangTS {
					env.setBool(envTsProto, true)
				} else if language == LangTSPrepare {
					env.setBool(envTsProtoPrepareDeps, true)
				} else if language == LangDescProto {
					env.setString(envMODULE_TAG, "DESC_PROTO")
					env.setBool(envDescProto, true)
				} else if language == LangDocsProto {
					env.setString(envDocsProto, "yes")
				} else if language == LangJavaNative {
					env.setBool(envJavaProto, true)
				} else {
					env.setStringID(envMODULE_TAG, strCPPProto)
					env.setStringID(envCPP_PROTO, strCPPProto)
					env.setBool(envGEN_PROTO, true)
				}
			}

			if v.Name == tokProtoLibrary {
				env.setStringID(envMODULE_TAG, protoModuleTag(platform.conf, language, v.Schema, d.alt))
			}

			moduleLang := sbomComponentLang(d.moduleStmt.Name)

			if d.moduleStmt.Name == tokProtoLibrary && env.bool(envPY3_PROTO) {
				moduleLang = moduleLangTokenPy3
			}

			if d.moduleStmt.Name == tokProtoLibrary && language == LangDescProto {
				moduleLang = strEmpty
			}

			if d.usePython2 {
				moduleLang = moduleLangTokenPy2
			}

			// The native part of the Java submodule has the language of that submodule, which
			// its configuration sets (SET(MODULE_LANG JAVA), build/conf/java.conf).
			if language == LangJavaNative && d.confModule != nil {
				moduleLang = platform.conf.setModuleLang(d.confModule)
			}

			// A prebuilt Python UDF module keeps the C++ language of its parents: the
			// SET(MODULE_LANG PY2/PY3) lives in _MAKE_YQL_PYTHON_UDF and
			// _MAKE_YQL_PYTHON3_UDF (build/conf/project_specific/yql_udf.conf), which only
			// _YQL_PYTHON_UDF_SOURCE_FINALIZE calls, after the autoincludes of the module
			// are read.
			if d.yqlPythonUdf && !d.usePython2 && !d.yqlPrebuiltPythonUdf {
				moduleLang = moduleLangTokenPy3
			}

			if moduleAssignsLang(d.moduleStmt.Name) && (d.confModule == nil || platform.conf.setsModuleLang(d.confModule)) {
				env.setStringID(envMODULE_LANG, moduleLang)
			}

			// FAT_OBJECT (build/ymake.core.conf) compiles one source of its own, so that the
			// archive of the module always has an object no one removes: it disables
			// NEED_ADD_FAKE_SRC and declares SRCS(build/scripts/_fake_src.cpp) in the body.
			if d.moduleStmt.Name == tokYqlInternalizedLibraryFat {
				env.setBool(envNeedAddFakeSrc, false)
				d.setVars.set(strNeedAddFakeSrc, strNo)
			}

			d.moduleBodySources(ctx, modulePath, kind, language, v.Line, env, onWarn, platform)

		case *SrcsStmt:
			if d.moduleStmt != nil && isRustModule(d.moduleStmt.Name) {
				applyRustMacro(UnknownStmt{Name: tokCrateSources, Args: expandStmtTokens(v.Sources, env)}, modulePath, env, d)

				continue
			}

			if d.yqlPrebuiltAliases && d.yqlAliasExpanded(ctx, modulePath, kind, language, kwSRCS, expandStmtTokens(v.Sources, env), v.Line, env, onWarn, platform) {
				continue
			}

			if isPythonProtoModule(d) || d.multimodule == tokFbsLibrary && language == LangPy {
				stmt := UnknownStmt{Name: tokPySrcs, Args: expandRootDeferredTokens(v.Sources, env, tokenExpandPathArguments)}

				d.pySrcGroups = append(d.pySrcGroups, PySrcGroup{DeclSeq: d.nextDeclSeq(), Statement: astOne(astUnknowns, stmt), ResourceOffset: len(d.resources), Prio: stmtPrioSrcs})

				continue
			}

			if d.moduleStmt != nil && (isUnionModule(d.moduleStmt.Name) || d.moduleStmt.Name == tokPackageFinal) {
				d.addFiles(expandStmtTokens(v.Sources, env))

				continue
			}

			if d.docs != nil {
				d.docs.addSources(fs, modulePath, anyStrs(expandStmtTokens(v.Sources, env)))

				continue
			}

			if ctx.unreadableSourceDir(modulePath, v.Sources, onWarn) {
				continue
			}

			routeAllToGlobal := d.moduleStmt != nil && isYqlUdfStaticModule(d.moduleStmt.Name)
			goSrcs := isGoModuleType(d.unit.Type)
			globalNext := false
			srcToks := dropAbsoluteSources(v.Sources, modulePath, onWarn)

			if !d.interpreting {
				srcToks = expandUnescapedTokens(srcToks, env, tokenExpandStatement)
			}

			srcToks, escapedSrcs := expandEscapedTokens(srcToks, env, tokenExpandRoots)
			stmt := d.nextDeclSeq()

			if d.unit.SwigLang == strSwigLangJniCpp {
				srcToks = jniCppSwigSrcs(srcToks)
			}

			for _, srcTok := range srcToks {
				compile := CompileSpec{}

				if goSrcs {
					ext := filepath.Ext(srcTok.string())

					if srcTok != kwCGO_EXPORT.any() && !goSrcsExtensionSupported(ext) {
						continue
					}

					if ext == ".S" || slices.Contains(goCgoExportExts, ext) {
						compile.OutputStem = copyFileOutputVFS(modulePath, srcTok.string()).rel().build()
					}
				}

				if srcTok == kwGLOBAL.any() {
					globalNext = true

					continue
				}

				if strHasDollar(srcTok) && strings.Contains(srcTok.string(), "${") && !escapedSrcs[srcTok] {
					continue
				}

				if src := srcTok.string(); srcTok.vfs() == 0 && filepath.Ext(src) == "" && fs.isDir(srcRootRel, modulePath+"/"+src) {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "try to process by extension in SRCS a directory: $S/" + path.Join(modulePath, src) + ". Won't be processed!"})

					continue
				}

				if d.cowProtoModule() {
					d.collectCowProtoSource(srcTok)

					continue
				}

				global := routeAllToGlobal || globalNext

				d.srcs = append(d.srcs, SrcMeta{Source: srcTok, Prio: stmtPrioSrcs, Seq: d.nextDeclSeq(), Stmt: stmt, Global: global, Compile: compile})
				globalNext = false

				switch srcExtClassOf(srcTok) {
				case srcExtHIn:
					addGeneratedHeaderInclude(modulePath, strings.TrimSuffix(srcTok.string(), ".in"), d)
				case srcExtCppIn, srcExtCIn:
					addGeneratedHeaderIncludeCF(modulePath, strings.TrimSuffix(srcTok.string(), ".in"), d)
				case srcExtY:
					src := srcTok.string()

					addGeneratedOwnHeaderInclude(modulePath, strings.TrimSuffix(src, filepath.Ext(src))+".h", d)
				}
			}

		case *PeerdirStmt:
			if d.yqlPrebuiltAliases && d.yqlAliasExpanded(ctx, modulePath, kind, language, kwPEERDIR, expandStmtTokens(v.Paths, env), v.Line, env, onWarn, platform) {
				continue
			}

			addInclNext := false

			var fromID STR

			if !v.Implicit {
				fromID = d.pathID
			}

			for _, pTok := range expandStmtTokens(v.Paths, env) {
				if pTok == kwADDINCL.any() {
					addInclNext = true

					continue
				}

				if dir := pTok.string(); pTok.vfs() == 0 && len(dir) > 1 && dir[len(dir)-1] == '/' && dir[0] != '/' {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: dir + " has trailing /"})
				}

				pTok = peerdirModulePath(pTok).any()

				if !v.Implicit && !platform.allowPeer(fromID, pTok.str(), onWarn) {
					addInclNext = false

					continue
				}

				if addInclNext {
					d.addLocalIncl(prioAddIncl, parseModulePathVFS(pTok.string()))
					addInclNext = false
				}

				d.peerdirs = append(d.peerdirs, pTok)

				if !v.Implicit {
					d.explicitPeers = append(d.explicitPeers, pTok)
				}

				if !v.Implicit && pTok.str() == unittestForPeer(d.moduleStmt) {
					d.unitTestPeerExplicit = true
				}
			}
		case *SetStmt:
			if v.Private && ctx.refusesPrivateWrite(modulePath, kwSET.string(), v.Name, v.Line, onWarn, platform) {
				continue
			}

			var valueID STR
			var textInputs []SourceTextRange

			switch {
			case v.NameEnv == envImportMaskVariable && v.LexicalValue != "":
				valueID, textInputs = expandSourceScalarInputSTR(v.LexicalValue, env)
			case len(env.s.textInputs) != 0:
				valueID, textInputs = expandSourceScalarInputSTR(v.Value.string(), env)
			case v.Plain:
				valueID = v.Value
			default:
				valueID = expandSourceScalarVarRefID(v.Value, env)
			}

			env.setFromSTR(v.NameEnv, valueID)
			env.setTextInputs(v.NameEnv, textInputs)
			d.captureResourcePeerPolicy(v.NameEnv, env)

			if v.NameEnv == envImportMaskVariable {
				setPythonImportMask(valueID.string(), d)
			}

			if v.NameEnv == envSANITIZER_TYPE {
				setupPythonImportMask(env, d)
			}

			if v.NameEnv == envPYTHON2 || v.NameEnv == envPYTHON3 {
				d.syncPythonVersion(env)
			}

			d.setVars.set(v.NameEnv.str(), valueID)
			platform.conf.set(env, v.NameEnv, &d.setVars)

			if v.NameEnv == envSwigLang {
				d.unit.SwigLang = valueID
			}

			if v.NameEnv == envProtoNamespace {
				d.protoNamespace = nil

				if !valueID.isEmpty() {
					d.protoNamespace = ptr(valueID.any())
				}
			}

			if v.NameEnv == envRagel6Flags {
				d.ragel6Flags = internAnys(strings.Fields(valueID.string()))
			}
		case *EndStmt:
			if !d.processModuleEnd(fs, modulePath, v.Line, onWarn) {
				continue
			}

			if d.discovering {
				d.moduleEnded = true

				continue
			}

			endModule(ctx, modulePath, kind, language, env, d, onWarn, platform)

		case *JoinSrcsStmt:
			expanded := *v

			expanded.OutputName = expandStmtToken(v.OutputName, env)
			expanded.Sources = expandStmtTokens(v.Sources, env)
			expanded.Seq = d.nextDeclSeq()

			d.joinSrcs = append(d.joinSrcs, &expanded)
		case *AddInclStmt:
			checked := v.diag == nil

			if !checked {
				ctx.reportAddInclDiag(v, env, modulePath, onWarn)
			}

			d.addInclGlobal = append(d.addInclGlobal, addInclDirs(v.GlobalPaths, env)...)
			d.addInclOneLevel = append(d.addInclOneLevel, addInclDirs(v.OneLevelPaths, env)...)
			d.addInclUserGlobal = append(d.addInclUserGlobal, addInclDirs(v.UserGlobalPaths, env)...)

			all := expandConfigVFSPaths(v.AllPaths, env)

			for _, p := range all {
				if p != srcRootDirVFS {
					d.addLocalIncl(prioAddIncl, p)
				}
			}

			cython := expandConfigVFSPaths(v.CythonPaths, env)

			if checked {
				ctx.checkAddInclDirs(all, env, modulePath, onWarn)
				ctx.checkAddInclDirs(cython, env, modulePath, onWarn)
			}

			asm := expandConfigVFSPaths(v.AsmPaths, env)
			proto := addInclDirs(v.ProtoAllPaths, env)
			flatc := expandConfigVFSPaths(v.FlatcPaths, env)
			swig := expandConfigVFSPaths(v.SwigPaths, env)
			sc := expandConfigVFSPaths(v.ScPaths, env)

			if checked {
				for _, dirs := range [...][]VFS{asm, proto, flatc, swig, sc} {
					ctx.checkAddInclDirs(dirs, env, modulePath, onWarn)
				}
			}

			d.cythonAddIncl = append(d.cythonAddIncl, cython...)
			d.cythonAddInclGlobal = append(d.cythonAddInclGlobal, expandConfigVFSPaths(v.CythonGlobalPaths, env)...)
			d.asmAddIncl = append(d.asmAddIncl, asm...)
			d.protoAddIncl = append(d.protoAddIncl, addInclDirs(v.ProtoPaths, env)...)
			d.protoAddInclGlobal = append(d.protoAddInclGlobal, addInclDirs(v.ProtoGlobalPaths, env)...)
			d.protoIncludeLocal = append(d.protoIncludeLocal, proto...)
			d.flatcAddIncl = append(d.flatcAddIncl, flatc...)
			d.flatcAddInclGlobal = append(d.flatcAddInclGlobal, expandConfigVFSPaths(v.FlatcGlobalPaths, env)...)
			d.swigAddIncl = append(d.swigAddIncl, swig...)
			d.swigAddInclGlobal = append(d.swigAddInclGlobal, expandConfigVFSPaths(v.SwigGlobalPaths, env)...)
			d.scAddIncl = append(d.scAddIncl, sc...)
			d.scAddInclGlobal = append(d.scAddInclGlobal, expandConfigVFSPaths(v.ScGlobalPaths, env)...)
			d.scAddInclExport = append(d.scAddInclExport, expandConfigVFSPaths(v.ScExportPaths, env)...)
		case *CFlagsStmt:
			// A module may rename CFLAGS (.ALIASES of the module): a Go module
			// (build/conf/go.conf) makes it CGO_CFLAGS, so the flags reach the C compiles of
			// its cgo sources with the other CGO_CFLAGS.
			if alias := platform.conf.moduleAlias(d.confModule, kwCFLAGS); d.confModule != nil && alias != kwCFLAGS && !v.Global {
				collectStmts(ctx, modulePath, kind, language, []Stmt{&UnknownStmt{Name: internTokMaybeSTR(alias), Raw: alias, Args: v.Flags, Line: v.Line}}, env, d, onWarn, platform)

				continue
			}

			d.applyCFlags(ctx, modulePath, v, env, onWarn, platform)
		case *CXXFlagsStmt:
			d.checkFlagSyntax("USER_CXXFLAGS", v.Flags)

			d.cxxFlagsGlobal, d.cxxFlags = appendCompilerFlags(v.Flags, env, "USER_CXXFLAGS", false, d.cxxFlagsGlobal, d.cxxFlags, &d.compilerFlagUses[compilerFlagsCxx],
				d.exportsGlobalOperands(ctx, modulePath, v.File, "USER_CXXFLAGS", v.Line, stmtMacroName(v), onWarn, platform))
		case *CONLYFlagsStmt:
			d.checkFlagSyntax("USER_CONLYFLAGS", v.Flags)

			d.cOnlyFlagsGlobal, d.cOnlyFlags = appendCompilerFlags(v.Flags, env, "USER_CONLYFLAGS", false, d.cOnlyFlagsGlobal, d.cOnlyFlags, &d.compilerFlagUses[compilerFlagsCOnly],
				d.exportsGlobalOperands(ctx, modulePath, v.File, "USER_CONLYFLAGS", v.Line, stmtMacroName(v), onWarn, platform))
		case *LDFlagsStmt:

			value := joinAnys(expandStmtTokens(v.Flags, env), " ")

			d.ldFlags = append(d.ldFlags, internAny(expandSourceScalarVarRef(value, env)))
		case *SrcDirStmt:
			for _, dirTok := range srcDirTokens(v.Dirs, env) {
				dir := dirTok.string()

				if rel := strings.TrimPrefix(dir, "./"); rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Relative path [[imp]]" + dir + "[[rst]] is not allowed in [[alt1]]SRCDIR[[rst]]"})

					continue
				}

				rooted, ok := moduleRootedVFS(modulePath, dir)

				switch id := dirTok.str(); {
				case ok && !strings.HasPrefix(dir, "${CURDIR}") && !strings.HasPrefix(dir, "${BINDIR}"):
				case dir == "$(S)" || dir == "$(B)":
					rooted = cwdVFS(dir)
				case id != 0 && id.cleanPath():
					rooted = id.source()
				default:
					rooted = dirKey(dir).source()
				}

				if present, isDir := fs.existsID(srcRootRel, rooted.rel()); rooted.isSource() && !(present && isDir) {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "[[alt1]]SRCDIR[[rst]] to non existent directory " + ymakeVFS(rooted)})
				}

				if !slices.Contains(d.srcDirs, rooted) {
					d.srcDirs = append(d.srcDirs, rooted)
				}
			}
		case *GlobalSrcsStmt:
			// GLOBAL_SRCS calls SRCS from its body (build/ymake.core.conf), which the .ALIASES of
			// the module do not redirect: TDirParser::Statement (devtools/ymake/makefile_loader.cpp)
			// applies them to the statements of the makefile only.
			for _, src := range expandStmtTokens(v.Sources, env) {
				d.srcs = append(d.srcs, SrcMeta{Source: src, Prio: stmtPrioSrcs, Seq: d.nextDeclSeq(), Global: true, Direct: true})
			}
		case *GenerateEnumSerializationStmt:
			if enumSerializationSkipped(d, language, env, v) {
				continue
			}

			expandedEN := astOne(astEnumSers, *v)

			expandedEN.DeclSeq = d.nextDeclSeq()
			d.enumSrcs = append(d.enumSrcs, expandedEN)
		case *DefaultVarStmt:
			if v.Private && ctx.refusesPrivateWrite(modulePath, kwDEFAULT.string(), v.VarName, v.Line, onWarn, platform) {
				continue
			}

			value := expandSourceScalarVarRef(v.Value, env)
			valueID := v.ValueID

			if value != v.Value {
				valueID = internStr(value)
			}

			bound := env.hasBindingID(v.NameEnv)

			if d.defaultVars == nil {
				d.defaultVars = map[STR]STR{}
			}

			name := v.NameEnv.str()

			if _, exists := d.defaultVars[name]; !exists {
				d.defaultVars[name] = valueID
			}

			env.setDefaultSTR(v.NameEnv, valueID)

			if !bound {
				d.captureResourcePeerPolicy(v.NameEnv, env)

				d.setVars.set(name, valueID)
				platform.conf.set(env, v.NameEnv, &d.setVars)
			}

		case *ConfigureFileStmt:
			if v.BadArgs != nil {
				where := makeFileWhere(modulePath)

				onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "CONFIGURE_FILE(" + strings.Join(v.BadArgs, " ") + ") was not processed properly: MapMacroVars failed\n. Skip CONFIGURE_FILE"})
				onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "macro 'CONFIGURE_FILE': Wrong number of arguments: 2 != " + strconv.Itoa(len(v.BadArgs)) + "\n\tArgs: (" + strings.Join(v.BadArgs, " ") + ")"})

				continue
			}

			expanded := *v

			expanded.Src = expandStmtToken(v.Src, env)
			expanded.Dst = expandStmtToken(v.Dst, env)
			expanded.DeclSeq = d.nextDeclSeq()

			d.configureFiles = append(d.configureFiles, &expanded)

			if strings.HasSuffix(expanded.Src, ".h.in") || strings.HasSuffix(expanded.Dst, ".h") {
				addGeneratedHeaderInclude(modulePath, expanded.Dst, d)
			} else {
				addGeneratedHeaderIncludeCF(modulePath, expanded.Dst, d)
			}
		case *CreateBuildInfoStmt:
			d.createBuildInfoFor = ptr(internStr(v.OutputHeader).any())
		case *RunAntlr4CppStmt:
			d.antlr4Grammars = append(d.antlr4Grammars, Antlr4GrammarInfo{
				DeclSeq:        d.nextDeclSeq(),
				IsSplit:        false,
				Grammar:        expandStmtToken(v.Grammar.string(), env),
				Options:        textANYs(expandStmtTokens(v.Options, env)),
				Visitor:        v.Visitor,
				Listener:       v.Listener,
				OutputIncludes: textANYs(expandStmtTokens(v.OutputIncludes, env)),
			})
		case *RunAntlr4CppSplitStmt:
			d.antlr4Grammars = append(d.antlr4Grammars, Antlr4GrammarInfo{
				DeclSeq:        d.nextDeclSeq(),
				IsSplit:        true,
				Options:        textANYs(expandStmtTokens(v.Options, env)),
				Lexer:          expandStmtToken(v.Lexer.string(), env),
				Parser:         expandStmtToken(v.Parser.string(), env),
				Visitor:        v.Visitor,
				Listener:       v.Listener,
				OutputIncludes: textANYs(expandStmtTokens(v.OutputIncludes, env)),
			})
		case *RunAntlr4PythonStmt:
			collectAntlrPython(ctx.parsers, modulePath, v, env, d)
		case *RunAntlrStmt:
			expanded := AntlrRunInfo{
				DeclSeq:        d.nextDeclSeq(),
				Macro:          v.Macro,
				Args:           expandStmtTokens(v.Args, env),
				INFiles:        expandStmtTokens(v.INFiles, env),
				OUTFiles:       expandStmtTokens(v.OUTFiles, env),
				OUTNoAutoFiles: expandStmtTokens(v.OUTNoAutoFiles, env),
				OutputIncludes: expandStmtTokens(v.OutputIncludes, env),
				GrammarFiles:   expandStmtTokens(v.GrammarFiles, env),
			}

			if v.CWD != nil {
				cwd := expandStmtTokenAny((*v.CWD), env)

				expanded.CWD = &cwd
			}

			if v.GrammarCwd != nil {
				cwd := expandStmtTokenAny((*v.GrammarCwd), env)

				expanded.GrammarCwd = &cwd
			}

			d.antlrRuns = append(d.antlrRuns, expanded)
		case *RunProgramStmt:
			appendRunProgram(v, env, d)
		case *SplitCodegenStmt:
			expanded := *v

			expanded.DeclSeq = d.nextDeclSeq()
			expanded.ToolPath = expandStmtTokenAny(v.ToolPath, env)
			expanded.Prefix = expandStmtTokenAny(v.Prefix, env)
			expanded.Opts = expandStmtTokens(v.Opts, env)
			expanded.OutputIncludes = expandStmtTokens(v.OutputIncludes, env)

			d.splitCodegens = append(d.splitCodegens, &expanded)
		case *BaseCodegenStmt:
			expanded := *v

			expanded.ToolPath = expandStmtTokenAny(v.ToolPath, env)
			expanded.Prefix = expandStmtTokenAny(v.Prefix, env)
			expanded.Opts = expandStmtTokens(v.Opts, env)
			expanded.OutputIncludes = expandStmtTokens(v.OutputIncludes, env)
			expanded.DeclSeq = d.nextDeclSeq()

			d.baseCodegens = append(d.baseCodegens, &expanded)
		case *RunPythonStmt:
			expanded := expandRunPythonStmt(v, env)

			expanded.DeclSeq = d.nextDeclSeq()
			d.runPython = append(d.runPython, expanded)
		case *FromSandboxStmt:
			expanded := *v

			expanded.ResourceId = expandStmtTokenAny(v.ResourceId, env)
			expanded.Prefix = expandStmtToken(v.Prefix, env)
			expanded.OUTFiles = expandStmtTokens(v.OUTFiles, env)
			expanded.OUTNoAutoFiles = expandStmtTokens(v.OUTNoAutoFiles, env)
			expanded.OutputIncludes = expandStmtTokens(v.OutputIncludes, env)
			expanded.InducedDeps = expandStmtTokens(v.InducedDeps, env)
			expanded.Renames = expandStmtTokens(v.Renames, env)
			expanded.DeclSeq = d.nextDeclSeq()

			d.fromSandboxes = append(d.fromSandboxes, &expanded)
		case *ResourceStmt:
			if isGoModuleType(d.unit.Type) {
				words, _, _ := resourceWordsAfterFlags(expandResourceWords(v.Args, env))

				if entries, ok := goResourceEntries(words, func(message string) {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: message})
				}); ok {
					applyGoResource(fs, modulePath, entries, d)
				}

				break
			}

			pairs, dontParse, dontCompress := expandResourcePairs(v.Args, v.Line, env)

			if message := resourceSyntaxError(pairs); message != "" {
				onWarn(Warn{Kind: WarnSyntax, Where: makeFileWhere(modulePath), Error: message})

				break
			}

			for _, pair := range pairs {
				if pair.Path != "-" || dontCompress {
					continue
				}

				if name, value, _ := strings.Cut(pair.Key, "="); (name == "" || value == "") && resourceYasmPacked(env, pair) {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Syntax error: empty KEY or VALUE in RESOURCE(- KEY=VALUE), guard with \"\""})
				}
			}

			ensureResourcePeer(modulePath, d)

			seq := d.nextDeclSeq()

			for i, pair := range pairs {
				d.resources = append(d.resources, ResourceEntry{
					DeclSeq:      seq,
					Path:         pair.Path,
					Key:          pair.Key,
					EndsBatch:    i == len(pairs)-1,
					DontParse:    dontParse,
					DontCompress: dontCompress,
				})
			}
		case *ResourceFilesStmt:
			applyResourceFiles(fs, modulePath, expandResourceFileArgs(v.Args, env), v.Line, d)
		case *AllResourceFilesStmt:
			if slices.ContainsFunc(v.Args, func(arg ANY) bool { return arg.string() == "*" || arg.string() == "?" }) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Wildcards in [[imp]]" + stmtMacroName(v) + "[[rst]] are not allowed"})
			}

			// The macro passes the files it finds to RESOURCE_FILES from its body (_ARF_HELPER,
			// build/ymake.core.conf), and the module adds a call from the body of a statement as a
			// statement of its own (TModuleDef::ProcessModuleMacroCalls ->
			// TModuleDef::AddStatement, devtools/ymake/module_loader.h), which drops the macros
			// the module ignores, such as RESOURCE_FILES of PY3_BIN (build/conf/python.conf).
			if dropsMacro(d, modulePath, kwRESOURCE_FILES, onWarn) {
				break
			}

			if isGoModuleType(d.unit.Type) {
				entries := expandAllResourceFiles(d, nil, fs, modulePath, env, v)

				applyGoResource(fs, modulePath, entries, d)

				break
			}

			d.resourcePeerDeferred = true

			before := len(d.resources)

			d.resources = expandAllResourceFiles(d, d.resources, fs, modulePath, env, v)

			seq := d.nextDeclSeq()

			for i := before; i < len(d.resources); i++ {
				d.resources[i].DeclSeq = seq
			}

			if len(d.resources) > before {
				d.resources[len(d.resources)-1].EndsBatch = true
			}

		case *DeclareResourceStmt:

			expanded := *v

			expanded.Args = expandStmtTokens(v.Args, env)

			if expanded.Macro == tokDeclareExternalResourceByJson && !declareExternalResourceByJSON(fs, modulePath, &expanded, env, onWarn) {
				break
			}

			decls := resourceDeclarations(&expanded, func(message string) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: message})
			})

			if len(decls) == 0 {
				break
			}

			for _, decl := range decls {
				d.resourceDeclStmts = append(d.resourceDeclStmts, decl)
			}

			expanded = *decls[len(decls)-1]

			if d.moduleStmt != nil && (d.moduleStmt.Name == tokResourcesLibrary || d.moduleStmt.Name == tokPrebuiltProgram) {
				for _, decl := range resolveResourceDecls(fs, ctx.host, modulePath, &expanded) {
					env.setResource(decl)
				}
			}
		case *IfStmt:
			taken := v.Then
			cond := false

			if len(d.ifReplay) > 0 {
				cond, d.ifReplay = d.ifReplay[0], d.ifReplay[1:]
			} else {
				cond = evalCond(v.Cond, env)
			}

			d.ifTaken = append(d.ifTaken, cond)

			if !cond {
				taken = v.Else
			}

			d.lintersTop = linters
			collectStmts(ctx, modulePath, kind, language, taken, env, d, onWarn, platform)
		case *UnknownStmt:
			if v.Private && len(v.Args) > 0 && ctx.refusesPrivateWrite(modulePath, v.Raw.string(), v.Args[0].string(), v.Line, onWarn, platform) {
				continue
			}

			if d.interpreting && d.runNotsPlugin(ctx, modulePath, kind, language, *v, env, onWarn, platform) {
				continue
			}

			if v.Name == tokSubscriber {
				for _, arg := range expandStmtTokens(v.Args, env) {
					d.subscribers = append(d.subscribers, arg.str())
				}
			}

			if d.skipModuleContentStmt(v.Name) {
				continue
			}

			if v.Name == tokSuppressions {
				if d.yqlPrebuiltAliases && d.yqlAliasExpanded(ctx, modulePath, kind, language, v.Raw, expandStmtTokens(v.Args, env), v.Line, env, onWarn, platform) {
					continue
				}

				suppressionStmts(ctx, modulePath, kind, language, expandStmtTokens(v.Args, env), env, d, onWarn, platform)

				continue
			}

			if v.Name == tokDataFiles {
				for _, arg := range v.Args {
					if path := strings.TrimPrefix(arg.string(), "${ARCADIA_ROOT}/"); strings.HasPrefix(path, "${ARCADIA_BUILD_ROOT}") {
						onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Build path [[imp]]" + path + "[[rst]] inside [[alt1]]_DATA_FILES[[rst]] is prohibited. Only source paths accepted."})
					}
				}
			}

			if v.Internal {
				row, col := ctx.statementEnd(modulePath, v.Line, v.Raw.string())

				onWarn(Warn{
					Kind: WarnUnknownMacro, Message: fmt.Sprintf("%s: internal command %s is not allowed to appear in ya.make (line %d); skipped", modulePath, v.Raw.string(), v.Line),
					Where: makeFileWhere(modulePath), Error: "internal command [[alt1]]" + v.Raw.string() + "[[rst]] is not allowed to appear in ya.make", Row: row, Column: col,
				})

				continue
			}

			if v.Raw == strPeerPolicy {
				if variable, words := peerPolicyWords(v.Args); words != nil {
					env.appendANYs(variable, words)
					d.setVars.append(variable.str(), words)
				}

				continue
			}

			if v.Raw == strRunJavaProgram {
				raw := v.Args

				if v.LexicalArgs != nil {
					raw = v.LexicalArgs
				}

				expanded := javaRunProgramRawArgs(anyStrs(raw), env, nil)

				if bad := malformedCommandReference(expanded); bad != "" {
					onWarn(Warn{Kind: WarnSyntax, Message: fmt.Sprintf("in %s: RUN_JAVA_PROGRAM(%s) was not processed properly: could not parse command at %q. Skip RUN_JAVA_PROGRAM", modulePath, joinAnys(raw, " "), bad)})

					continue
				}

				ids := appendQuotedWords(nil, expandStmtToken(joinAnys(raw, " "), env), 1)
				program := JavaRunProgram{args: ids, raw: expanded}

				if msg := runJavaProgramClasspathError(modulePath, program); msg != "" {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
				}

				d.runJavaPrograms = append(d.runJavaPrograms, NativeJavaProgram{Call: program, DeclSeq: d.nextDeclSeq()})
				recordHandledMacro(v.Name, ids)

				continue
			}

			if v.Name == tokAliceGenerateFunctionSpecs {
				collectStmts(ctx, modulePath, kind, language, aliceFunctionSpecStmts(expandStmtTokens(v.Args, env), v.Line), env, d, onWarn, platform)

				continue
			}

			if v.Name == tokSetAppendWithGlobal {
				recordHandledMacro(v.Name, v.Args)
				d.applySetAppendWithGlobal(ctx, modulePath, kind, language, v, env, onWarn, platform)

				continue
			}

			if v.Name == tokGpuCodegenEnvironment {
				recordHandledMacro(v.Name, v.Args)
				collectStmts(ctx, modulePath, kind, language, gpuCodegenEnvironmentStmts(modulePath, v, env), env, d, onWarn, platform)

				continue
			}

			if v.Name == tokCuteDslKernelImpl {
				recordHandledMacro(v.Name, v.Args)
				d.applyCuteDslKernel(ctx, modulePath, kind, language, v, env, onWarn, platform)

				continue
			}

			if assignment := jdkVersionMacroAssignment(v, env); assignment != nil {
				recordHandledMacro(v.Name, expandStmtTokens(v.Args, env))
				collectStmts(ctx, modulePath, kind, language, []Stmt{assignment}, env, d, onWarn, platform)
				env.setBool(envHasPerModuleJdkVersion, true)

				continue
			}

			if v.Name != tokPack && v.Name != tokSetCudaNodeRAMRequirement {
			} else if assignment := declarativeMacroAssignment(v, d.multimodule == tokPackage, env); assignment != nil {
				recordHandledMacro(v.Name, expandStmtTokens(v.Args, env))
				collectStmts(ctx, modulePath, kind, language, []Stmt{assignment}, env, d, onWarn, platform)

				continue
			}

			expanded := *v
			textAppend := captureSourceTextAppend(v, env)

			if v.Name == tokDllFor {
				withDllForStmts(ctx, modulePath, v, func(stmts []Stmt) {
					collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
				})
			} else if v.Name == tokGoTestFor {
				if d.withGoTestForStmts(ctx, modulePath, v, func(stmts []Stmt) {
					collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
				}) && d.moduleStmt == nil && !d.discarded {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "No module defined in [[imp]]$S/" + d.goTestFor.string() + "/ya.make[[rst]]"})
				}
			} else {
				if v.Name == tokNoCheckImports {
					expanded.Args = prepareRunProgramArguments(runProgramSourceArguments(v.LexicalArgs, env), runProgramSourceEnv(env, &d.sourceEnv))
				} else if v.Name == tokSetAppend && len(v.Args) > 0 && v.Args[0].str() == importMaskVariableSTR {
					expanded.Args = runProgramSourceArguments(v.LexicalArgs, env)
				} else if v.Name == tokRun {
					expanded.Args = expandSourceArguments(v.Args, env)
				} else if v.Name == tokSetListPreSuf {
					expanded.Args = expandListPreSufArgs(v.Args, env)
				} else if v.Name == tokUseRecipe {
					expanded.Args = []ANY{internStr(collectTestRecipe(v.Args, env)).any()}
				} else if v.Name == tokEnable || v.Name == tokDisable {
					// The setter names its variable literally: TEvalContext::VarStatement hands the
					// arguments to SetStatement before any substitution
					// (devtools/ymake/lang/eval_context.cpp).
					expanded.Args = v.Args
				} else if v.Name != tokEnv && v.Name != tokAddCustomExplicitLinterCheck && !(v.Name == tokSetAppend && len(v.Args) > 0 && v.Args[0].str() == strTestEnvValue) {
					if v.Name == tokPySrcs && d.usePython2 {
						expanded.Args = expandRootDeferredTokens(v.Args, env, tokenExpandLazy)
					} else if v.Name == tokCopyFile || v.Name == tokCopyFileWithContext {
						expanded.Args = expandRootDeferredTokens(v.Args, env, tokenExpandPathArguments)
					} else if v.Name == tokSetAppend && textAppend != nil {
						expanded.Args = keepEscapedReferences(v.Args, func(args []ANY) []ANY { return expandRootDeferredTokens(args, env, tokenExpandLazy) })
					} else if v.Name == tokSetAppend {
						expanded.Args = keepEscapedReferences(v.Args, func(args []ANY) []ANY { args, _ = derefList(args, env); return args })
					} else {
						expanded.Args = expandStmtTokens(v.Args, env)
					}
				}

				d.recordRecurse(ctx, modulePath, expanded, env, onWarn, platform)

				if expanded.Name == tokVersion && d.moduleStmt != nil && !d.moduleEnded {
					d.versionSet = true
				}

				// CGO_CFLAGS(FLAGS...) (build/conf/go.conf) is SET_APPEND(CGO_CFLAGS_VALUE $FLAGS)
				// and CFLAGS($FLAGS): the call in its body is CFLAGS itself, not the alias a Go
				// module gives the statement, so its GLOBAL operands are rejected there as in any
				// CFLAGS of such a module.
				if expanded.Name == tokCgoCflags {
					d.applyCFlags(ctx, modulePath, &CFlagsStmt{Flags: v.Args, Line: v.Line, File: v.File}, env, onWarn, platform)
				}

				if expanded.Name == tokLargeFiles {
					applyLargeFiles(fs, ctx.scannerForPlatform(platform).codegen, modulePath, expanded, d, onWarn)
					recordHandledMacro(expanded.Name, expanded.Args)
				} else {
					if !applyUnknownStmt(fs, modulePath, expanded, d, env, onWarn) {
						if v.Expanded {
							collectStmts(ctx, modulePath, kind, language, v.Body, env, d, onWarn, platform)
						} else {
							expandConfMacro(ctx, modulePath, kind, language, expanded, false, env, d, onWarn, platform)
						}
					} else if d.moduleStmt != nil && !d.moduleEnded && !d.interpreting && !policyDrops(d, expanded.macroName()) {
						d.expandBodyAtParse(ctx, modulePath, kind, language, expanded.Raw, expanded.Args, expanded.Line, env, onWarn, platform)
					}

					for len(d.macroCalls) > 0 {
						call := d.macroCalls[0]

						d.macroCalls = d.macroCalls[1:]
						d.callConfMacro(ctx, modulePath, kind, language, call, env, onWarn, platform)
					}

					if textAppend != nil {
						env.setTextInputs(textAppend.id, textAppend.ranges())
					}
				}

				if expanded.Name == tokEnable || expanded.Name == tokDisable || expanded.Name == tokSetAppend || expanded.Name == tokSetListPreSuf {
					for i, arg := range expanded.Args {
						if i > 0 {
							break
						}

						if st := arg.str(); st != 0 {
							platform.conf.set(env, internEnvSTR(st), &d.setVars)
						}
					}
				}
			}
		}
	}
}

// A variable the configuration body of a macro sets is set in the module, and the
// conditions that read it are calculated again (TEvalContext::VarStatement,
// devtools/ymake/lang/eval_context.cpp), also for a macro ay handles itself.
func (d *ModuleData) setConfVar(env Environment, platform *Platform, name ENV, value STR) {
	env.setFromSTR(name, value)
	d.setVars.set(name.str(), value)
	platform.conf.set(env, name, &d.setVars)
}

type ModuleUnit struct {
	Type             TOK
	Tag              STR
	HashTag          STR
	CCTag            STR
	ObjSuf           STR
	ModulePrefix     string
	ARPrefix         string
	GlobalARTag      STR
	SbomLang         STR
	SwigLang         STR
	ObjectSuffixStem string
	TestLD           bool
	NoStartTarget    bool
}

func jniCppSwigSrcs(srcs []ANY) []ANY {
	out := make([]ANY, 0, len(srcs))

	for _, ext := range []string{".cpp", ".swg"} {
		for _, src := range srcs {
			if strings.HasSuffix(src.string(), ext) {
				out = append(out, src)
			}
		}
	}

	return out
}

func resolveModuleUnit(name TOK, kind ModuleKind, language Language) ModuleUnit {
	u := resolveModuleUnitBare(name, kind, language)

	if u.HashTag == 0 {
		u.HashTag = u.Tag
	}

	return u
}

func resolveModuleUnitBare(name TOK, kind ModuleKind, language Language) ModuleUnit {
	if isRustModule(name) {
		return rustModuleUnit(name, language)
	}

	if language == LangPy2 {
		switch name {
		case tokPy23Library:
			return ModuleUnit{Type: tokPy2Library, Tag: unitTagPy2, CCTag: tagPy2, ObjSuf: tagPy2, ARPrefix: "libpy", GlobalARTag: tagPy2Global, SbomLang: unitSbomCpp}
		case tokPy23NativeLibrary:
			return ModuleUnit{Type: tokLibrary, Tag: unitTagPy2, HashTag: unitTagPy2Native, CCTag: tagPy2Native, ObjSuf: tagPy2, ARPrefix: "lib", GlobalARTag: tagPy2NativeGlobal, SbomLang: unitSbomCpp}
		}
	}

	if name == tokYqlUdfTest || name == tokYqlUdfMinitest || name == tokPy3TestBin {
		return ModuleUnit{Type: tokPy3Test, Tag: unitTagPy3, ARPrefix: "libpy3", GlobalARTag: tagGlobal, SbomLang: unitSbomPy3}
	}

	if name == tokPy23Test {
		if language == LangPy2 {
			return ModuleUnit{Type: tokPytestBin, Tag: unitTagPy2, ObjSuf: tagPy2, ModulePrefix: "py2_", ARPrefix: "libpy", GlobalARTag: tagGlobal, SbomLang: unitSbomPy2}
		}

		return ModuleUnit{Type: tokPy3Test, Tag: unitTagPy3TestProgram, ObjSuf: tagPy3, ARPrefix: "libpy3", GlobalARTag: tagGlobal, SbomLang: unitSbomPy3}
	}

	if name == tokPy3Program && kind == KindLib {
		name = tokPy3Library

		return ModuleUnit{Type: name, Tag: unitTagPy3BinLib, ARPrefix: "libpy3", GlobalARTag: tagPy3BinLibGlobal, SbomLang: unitSbomPy3}
	}

	switch name {
	case tokSandboxTask, tokSandboxPy3Task, tokSandboxPy23Task, tokSandboxPy233Task:
		return sandboxPythonTaskUnit(name, kind, language)
	case tokPackage:
		return packageModuleUnit(language)
	case tokRosLibrary:
		return rosModuleUnit(language)
	case tokMlaunchLibrary, tokMlaunchComponent, tokMlaunchPipeline, tokGolaunchProgram, tokGolaunchComposite:
		return mlaunchModuleUnit(name, language)
	case tokSdcDiagsLibrary:
		return sdcDiagsModuleUnit(language)
	case tokAiPresets, tokAiArtifacts, tokAiSkill:
		return aiArtifactsModuleUnit(name, language)
	case tokUdfBase:
		return ModuleUnit{Type: tokDll, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokDocs:
		if kind == KindLib || kind == KindDocsInternal {
			return ModuleUnit{Type: tokDocsLibrary, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
		}
	case tokDynamicLibrary:
		if kind == KindLib {
			return ModuleUnit{Type: tokLibrary, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
		}

		return ModuleUnit{Type: tokDll, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokDllJava:
		return ModuleUnit{Type: tokDll, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp, SwigLang: strSwigLangJniCpp}
	case tokGoLibrary, tokGoProgram, tokGoTest, tokGoDll:
		return ModuleUnit{Type: name, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokPy3Program:
		return ModuleUnit{Type: name, Tag: unitTagPy3Bin, ARPrefix: "libpy3", GlobalARTag: tagGlobal, SbomLang: unitSbomPy3}
	case tokPy2Program, tokPy2Test:
		return ModuleUnit{Type: name, Tag: unitTagPy2, ARPrefix: "libpy", GlobalARTag: tagGlobal, SbomLang: unitSbomPy2}
	case tokPy2Module:
		return ModuleUnit{Type: name, Tag: unitTagPy2Native, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokPy3Module:
		return ModuleUnit{Type: name, Tag: unitTagPy3Native, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokPy3ProgramBin:
		return ModuleUnit{Type: name, Tag: unitTagPy3, ARPrefix: "libpy3", GlobalARTag: tagGlobal, SbomLang: unitSbomPy3}
	case tokPy3Test:
		return ModuleUnit{Type: name, Tag: unitTagPy3TestProgram, ARPrefix: "libpy3", GlobalARTag: tagGlobal, SbomLang: unitSbomPy3, TestLD: true}
	case tokUnittest, tokUnittestFor, tokGtest:
		return ModuleUnit{Type: name, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp, TestLD: true}
	case tokPy3Library:
		return ModuleUnit{Type: name, Tag: unitTagPy3, ARPrefix: "libpy3", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokPy2Library:
		return ModuleUnit{Type: name, Tag: unitTagPy2, ARPrefix: "libpy", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokPy23Library:
		return ModuleUnit{Type: name, Tag: unitTagPy3, CCTag: tagPy3, ObjSuf: tagPy3, ARPrefix: "libpy3", GlobalARTag: tagPy3Global, SbomLang: unitSbomCpp}
	case tokPy23NativeLibrary:
		return ModuleUnit{Type: name, Tag: unitTagPy3, HashTag: unitTagPy3Native, CCTag: tagPy3Native, ObjSuf: tagPy3, ARPrefix: "libpy3c", GlobalARTag: tagPy3NativeGlobal, SbomLang: unitSbomCpp}
	case tokYqlPrebuiltTool:
		return ModuleUnit{Type: tokPrebuiltProgram, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokYqlInternalizedLibraryFat:
		// FAT_OBJECT (build/ymake.core.conf) has no MODULE_PREFIX and the suffix of an
		// archive; the module is a final target of its own.
		return ModuleUnit{Type: name, ARPrefix: "", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokYqlPythonUdf, tokPrebuiltYqlPythonUdf:
		return ModuleUnit{Type: tokDll, Tag: unitTagPy2, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomPy2}
	case tokYqlPython3Udf, tokPrebuiltYqlPython3Udf:
		return ModuleUnit{Type: tokDll, Tag: unitTagPy3, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomPy3}
	case tokYqlUdf, tokYqlUdfContrib:
		if kind != KindLib {
			return ModuleUnit{Type: tokDll, Tag: strYqlUdfShared, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
		}

		fallthrough
	case tokYqlUdfYdb:
		return ModuleUnit{Type: name, Tag: strYqlUdfStatic, CCTag: tagYqlUdfStatic, HashTag: strYqlUdfStatic, ARPrefix: "lib", GlobalARTag: tagYqlUdfStaticGlobal, SbomLang: unitSbomCpp}
	case tokFbsLibrary:
		if language == LangJavaNative {
			return ModuleUnit{Type: tokJarLibrary, Tag: strJavaFbs, CCTag: strJavaFbs2, NoStartTarget: true}
		}

		if language == LangPy {
			return ModuleUnit{Type: tokPy3Library, Tag: strPy3Fbs, ObjSuf: tagPy3, ARPrefix: "libpy3", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
		}

		if language == LangGo {
			return ModuleUnit{Type: tokGoLibrary, Tag: strGoFbs, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
		}

		return ModuleUnit{Type: name, Tag: strCppFbs, CCTag: tagCppFbs, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
	case tokProtoLibrary:
		if language == LangProtoDescriptions {
			return resolveModuleUnitBare(tokProtoDescriptions, kind, language)
		}

		if language == LangJavaNative {
			return ModuleUnit{Type: tokExternalJavaLibrary, Tag: strJavaProto, HashTag: strJavaProto, NoStartTarget: true}
		}

		if language == LangGo {
			return ModuleUnit{Type: tokGoLibrary, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
		}

		if language == LangPy {
			return ModuleUnit{Type: name, Tag: unitTagPy3Proto, ObjSuf: tagPy3, ARPrefix: "libpy3", GlobalARTag: tagPy3ProtoGlobal, SbomLang: unitSbomCpp}
		}

		if language == LangPy2 {
			return ModuleUnit{Type: name, Tag: strPyProto, ObjSuf: tagPy2, ARPrefix: "libpy", GlobalARTag: strPyProtoGlobal, SbomLang: unitSbomCpp, NoStartTarget: true}
		}

		return ModuleUnit{Type: name, Tag: strCPPProto, CCTag: tagCppProto, ARPrefix: "lib", GlobalARTag: tagCppProtoGlobal, SbomLang: unitSbomCpp}
	}

	return ModuleUnit{Type: name, ARPrefix: "lib", GlobalARTag: tagGlobal, SbomLang: unitSbomCpp}
}

func (u ModuleUnit) objectSuffix(p *Platform) string {
	if u.ObjSuf == 0 {
		return p.objectSuffix()
	}

	return "." + u.ObjSuf.string() + p.objectSuffix()
}

func expandSourceArguments(args []ANY, env Environment) []ANY {
	var out []ANY

	for _, arg := range args {
		if !strings.ContainsRune(arg.string(), '$') {
			out = append(out, arg)

			continue
		}

		for _, word := range strings.Split(expandSourceScalarVarRef(arg.string(), env), " ") {
			if word != "" {
				out = append(out, internAny(word))
			}
		}
	}

	return out
}

func moduleStmtForKind(stmt *ModuleStmt, unit ModuleUnit) *ModuleStmt {
	if stmt.Name == unit.Type && unit.ModulePrefix == "" {
		return stmt
	}

	out := *stmt

	out.Name = unit.Type
	out.Prefix = unit.ModulePrefix

	return &out
}

func generatedIncludeDir(modulePath, dst string) string {
	outVFS := copyFileOutputVFS(modulePath, dst)
	dir := filepath.ToSlash(filepath.Clean(filepath.Dir(outVFS.relString())))

	if dir != "." && dir != "" {
		return filepath.ToSlash(filepath.Clean(dir))
	}

	return modulePath
}

func addGeneratedHeaderInclude(modulePath, dst string, d *ModuleData) {
	include := build(generatedIncludeDir(modulePath, dst))

	d.addLocalIncl(prioAddIncl, include)
	d.addInclGlobal = append(d.addInclGlobal, include)
	d.addInclUserGlobal = append(d.addInclUserGlobal, include)
}

func addGeneratedHeaderIncludeCF(modulePath, dst string, d *ModuleData) {
	include := build(generatedIncludeDir(modulePath, dst))

	d.cfAddIncl = append(d.cfAddIncl, include)
	d.cfAddInclGlobal = append(d.cfAddInclGlobal, include)
}

func addGeneratedOwnHeaderInclude(modulePath, dst string, d *ModuleData) {
	include := build(generatedIncludeDir(modulePath, dst))

	d.addLocalIncl(prioOutputAddIncl, include)
}

func appendRunProgram(v *RunProgramStmt, env Environment, d *ModuleData) {
	captured := captureRunProgram(v, env)

	captured.DeclSeq = d.nextDeclSeq()
	d.runPrograms = append(d.runPrograms, captured)
}

func captureRunProgram(v *RunProgramStmt, env Environment) *RunProgramStmt {
	if v.CallArgs == nil {
		return bindRunProgramFiles(v, env)
	}

	args := runProgramSourceInputArguments(v.CallArgs, env)

	if len(args) == 0 {
		throwFmt("RUN_PROGRAM expects at least 1 argument (tool path)")
	}

	captured := *v

	captured.CallArgs = args

	return &captured
}

func bindRunProgramFiles(v *RunProgramStmt, env Environment) *RunProgramStmt {
	expanded := *v

	expanded.ToolPath = expandStmtTokenAny(v.ToolPath, env)
	expanded.INFiles, expanded.INNoParse = expandInFiles(v.INFiles, v.INNoParse, env, true)
	expanded.OUTFiles = expandTokens(v.OUTFiles, env, false, tokenExpandArguments)
	expanded.OUTNoAutoFiles = expandTokens(v.OUTNoAutoFiles, env, false, tokenExpandArguments)
	expanded.OutputIncludes = expandTokens(v.OutputIncludes, env, false, tokenExpandArguments)
	expanded.InducedDeps = expandTokens(v.InducedDeps, env, false, tokenExpandArguments)
	expanded.ToolPaths = expandTokens(v.ToolPaths, env, false, tokenExpandArguments)

	if v.StdoutFile != nil {
		stdout := expandStmtTokenAny((*v.StdoutFile), env)

		expanded.StdoutFile = &stdout
	}

	bindir, curdir := env.unbind(envBINDIR), env.unbind(envCURDIR)

	if v.CallArgs == nil {
		expanded.Args = expandTokens(v.Args, env, true, tokenExpandArguments)
		expanded.EnvPairs = expandTokens(v.EnvPairs, env, false, tokenExpandArguments)
	}

	if v.CWD != nil {
		cwd := expandStmtTokenAny(*v.CWD, env)

		expanded.CWD = &cwd
	}

	env.rebind(envBINDIR, bindir)
	env.rebind(envCURDIR, curdir)

	return &expanded
}

func warnUnmodelledMacro(onWarn func(Warn), modulePath string, name TOK) {
	onWarn(Warn{Kind: WarnUnknownMacro, Message: fmt.Sprintf("%s: macro %q not modelled — implement its upstream semantics (see yatool/build/conf, yatool/build/ymake.core.conf); skipped", modulePath, name.string())})
}

// CLANG_WARNINGS(Args...) (build/ymake.core.conf) is SET_APPEND(_CLANG_USER_WARNINGS_VALUE
// ${Args}). The compile commands (_SRC_CPP_CMD and _SRC_C_CMD, build/conf/compilers) pass
// $_USER_WARNINGS_VALUE, which the configuration sets to $_CLANG_USER_WARNINGS_VALUE when
// CLANG is yes and to nothing otherwise.
func userWarnings(env Environment, clang []ANY) []ANY {
	if len(clang) == 0 {
		return nil
	}

	var out []ANY

	for _, word := range strings.Fields(env.string(envUserWarningsValue)) {
		if word == "$_CLANG_USER_WARNINGS_VALUE" || word == "${_CLANG_USER_WARNINGS_VALUE}" {
			out = append(out, clang...)
		} else {
			out = append(out, shellWordANYs(env.expandVariable(word))...)
		}
	}

	return out
}

// CFLAGS(Flags...) (build/ymake.core.conf) is SET_APPEND_WITH_GLOBAL(USER_CFLAGS $Flags).
func (d *ModuleData) applyCFlags(ctx *GenCtx, modulePath string, v *CFlagsStmt, env Environment, onWarn func(Warn), platform *Platform) {
	d.checkFlagSyntax("USER_CFLAGS", v.Flags)

	d.cFlagsGlobal, d.cFlags = appendCompilerFlags(v.Flags, env, "USER_CFLAGS", v.Global, d.cFlagsGlobal, d.cFlags, &d.compilerFlagUses[compilerFlagsCommon],
		d.exportsGlobalOperands(ctx, modulePath, v.File, "USER_CFLAGS", v.Line, stmtMacroName(v), onWarn, platform))
}

func applyUnknownStmt(fs *Tree, modulePath string, v UnknownStmt, d *ModuleData, env Environment, onWarn func(Warn)) bool {
	if applyRustMacro(v, modulePath, env, d) {
		return true
	}

	switch v.macroName() {
	case strMacrosWithError:
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "MACROS_WITH_ERROR(" + strings.Join(anyStrs(v.Args), " ") + ") was not processed properly: Expected fail in MACROS_WITH_ERROR. Skip MACROS_WITH_ERROR"})

		return true
	case strCheckSrcdir:
		checkSrcDirs(fs, modulePath, srcDirTokens(v.Args, env), onWarn)

		return true
	case strAssertNoYamake:
		assertNoYaMake(modulePath, anyStrs(v.Args), onWarn)

		return true
	}

	if v.macroName() == strSetupPytestBin && d.pyMain != nil {
		d.extraPytestBins++

		var unknown []string

		for i := 0; i < len(v.Args); i++ {
			if v.Args[i].string() == "RUNNER_BIN" {
				i++

				continue
			}

			unknown = append(unknown, "'"+v.Args[i].string()+"'")
		}

		if len(unknown) != 0 {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Unknown arguments found while processing add_pytest_bin macro: [" + strings.Join(unknown, ", ") + "]"})
		}

		return true
	}

	if !v.Member && dropsMacro(d, modulePath, v.macroName(), onWarn) {
		return true
	}

	if v.Name == tokData {
		dataStatementErrors(fs, modulePath, v, onWarn)
	}

	if applyTestMacro(v, d, env) {
		return true
	}

	if d.docs != nil && d.docs.apply(v, modulePath, d) {
		recordHandledMacro(v.Name, v.Args)

		return true
	}

	if v.Name == tokInvalid {
		if v.Raw == strAssert {
			assertMacro(modulePath, v.Args, env, onWarn)

			return true
		}

		if v.Raw == strTestData {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "TEST_DATA is removed in favour of DATA"})

			return true
		}

		if v.Raw == strAiReference {
			// unit.ondata_files of the plugin: a DATA_FILES call with the witnesses.
			if data := aiReferenceData(fs, pluginArgLiterals(v.Args), func(msg string) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
			}); len(data) > 0 {
				d.macroCalls = append(d.macroCalls, UnknownStmt{Name: tokDataFiles, Raw: kwDATA_FILES, Args: internAnys(data), Line: v.Line})
			}

			return true
		}

		if v.Raw == strYaToolsConfPlugin {
			// YA_TOOLS_CONF of build/ymake.core.conf calls the plugin with the directory and
			// the selected tools; an exception of the plugin skips it with the message of
			// ymake's macro wrapper.
			args := anyStrs(expandStmtTokens(v.Args, env))
			report := func(msg string) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
			}

			if len(args) > 0 {
				calls, failure := yaToolsConfResourceFiles(fs, args[0], args[1:], report)

				if failure != "" {
					report("_YA_TOOLS_CONF(" + strings.Join(args, " ") + ") was not processed properly: " + failure + ". Skip _YA_TOOLS_CONF")
				}

				for _, call := range calls {
					applyResourceFiles(fs, modulePath, call, v.Line, d)
				}
			}

			return true
		}

		report := func(msg string) {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
		}

		var msg string

		switch v.Raw {
		case strTsLargeFiles:
			if len(v.Args) > 0 && v.Args[0].string() == "~~required~~" {
				msg = "Macro TS_LARGE_FILES() requires to use DESTINATION parameter.\n   TS_LARGE_FILES(\n       DESTINATION some_dir\n       large/file1\n       large/file2\n   )\nDocs: https://docs.yandex-team.ru/frontend-in-arcadia/references/TS_PACKAGE#ts-large-files."
			}
		case strTsConfError:
			msg = tsConfErrorMessage(pluginArgLiterals(v.Args))
		case strMarketOfferConverters:
			msg = offerConvertersError(pluginArgLiterals(v.Args))
		case strRiskGenDataModel:
			if msg = protoModelParseError(pluginArgLiterals(v.Args), d.protoNamespaceString(), protoModelKeywords); msg != "" {
				msg = "Error at macro 'RISK_GEN_DATA_MODEL': " + msg
			}
		case strC35GrpcLinterTestsData:
			msg = grpcLinterDataError(pluginArgLiterals(v.Args))
		case strCmakeExportedTargetNameFromPath:
			msg = cmakeTargetNameFromPathError(modulePath, pluginArgLiterals(v.Args))
		case strIosAssets:
			for _, err := range iosAssetsErrors(pluginArgLiterals(v.Args)) {
				report(err)
			}
		case strCheckContribCredits:
			if contribCreditsMissing(modulePath, pluginArgLiterals(v.Args), env) {
				msg = "License texts not found. See https://st.yandex-team.ru/DTCC-324"
			}
		}

		if msg != "" {
			report(msg)
		}

		if v.Raw == strCompoundNodeBuilder {
			compoundNodeBuilderValid(anyStrs(v.Args), env, func(msg string) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
			})
		}

		return false
	}

	handled := true

	defer func() {
		if handled {
			recordHandledMacro(v.Name, v.Args)
		}
	}()

	switch v.Name {
	case tokMessage:
		args := v.Args

		if len(args) > 0 && args[0] == kwSTATUS.any() {
			args = args[1:]
		}

		if len(args) > 0 && args[0] == kwFATAL_ERROR.any() {
			text := joinAnys(args[1:], " ")

			onWarn(Warn{Kind: WarnModuleFailed, Message: modulePath + ": " + text, Where: makeFileWhere(modulePath), Error: text})

			break
		}

		onWarn(Warn{Kind: WarnPlugin, Message: modulePath + ": " + joinAnys(args, " ")})
	case tokPireInline, tokPireInlineCmd:
		if v.Name == tokPireInlineCmd && len(v.Args) != 1 {
			throwFmt("PIRE_INLINE_CMD expects one source file")
		}

		for _, arg := range v.Args {
			d.pireInline = append(d.pireInline, DeclaredToken{Value: arg, DeclSeq: d.nextDeclSeq()})
		}
	case tokGenerateYtRecord:
		applyYtRecord(modulePath, v, d, env)
	case tokGolaunchSrcs, tokGolaunchSrcdir, tokRuntimePeerdir, tokResourcePeerdir, tokGolaunchFunction, tokGolaunchOverride, tokNoGolaunchSrcs, tokGenerateGolaunchCallbacks, tokGolaunchCompositeComps:
		applyMlaunchStmt(modulePath, v, env, d)
	case tokGlob, tokLateGlob:
		applyGlobStmt(fs, modulePath, v.Name, v.Args, env, onWarn)
	case tokAddCustomExplicitLinterCheck:
		d.collectCustomStyle(modulePath, v.Args, env)
	case tokSdcDiagsSplitGeneratorV3:
		applySdcDiagsSplitGeneratorV3(fs, modulePath, v, env, d, onWarn)
	case tokSdcDiagsSplitGeneratorV4:
		applySdcDiagsSplitGenerator(fs, modulePath, v, env, d, onWarn)
	case tokNodeBuilder:
		report := func(msg string) {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
		}

		switch {
		case !nodeBuilderValid(anyStrs(v.Args), env, report):
		case d.multimodule != tokMlaunchComponent:
			report("NODE_BUILDER is only supported in MLAUNCH_COMPONENT")
		case !isGoModuleType(d.unit.Type):
			handled = false

			warnUnmodelledMacro(onWarn, modulePath, v.Name)
		}
	case tokRosDir, tokRosPartial, tokRosSrcs, tokRosMsgCmd, tokRosZeroCopyMsgCmd:
		applyRosStmt(modulePath, v, env, d, onWarn)
	case tokTaskletReg, tokTaskletRegExt:
		applyTaskletRegistration(v, d, env)
	case tokSdcInstall:
		applySdcInstall(modulePath, v.Args, d, env, onWarn)
	case tokGenPchFile:
		if len(v.Args) != 2 {
			throwFmt("GEN_PCH_FILE expects an input header and output file")
		}

		d.pchFiles = append(d.pchFiles, PchFileStmt{Header: v.Args[0], Output: v.Args[1], DeclSeq: d.nextDeclSeq()})

	case tokSdcResourceInfo, tokSdcSbResourceInfo, tokSdcRosnodeInfo, tokSdcSolibInfo:
		d.sdcMetas = append(d.sdcMetas, parseSdcMeta(v.Name, anyStrs(v.Args)))
	case tokFromArchive:
		if len(v.Args) == 0 {
			throwFmt("FROM_ARCHIVE expects a source archive")
		}

		options := parseFromSandbox(v.Args, v.Line)

		d.fromArchives = append(d.fromArchives, FromArchiveEntry{DeclSeq: d.nextDeclSeq(), Source: options.ResourceId, ArchiveExtraction: options.ArchiveExtraction})
	case tokDebVersion:
		if len(v.Args) != 1 {
			throwFmt("DEB_VERSION expects one changelog file")
		}

		d.runPython = append(d.runPython, &RunPythonStmt{
			ScriptPath: buildScriptsMkverPy.any(), Args: v.Args, INFiles: v.Args,
			StdoutFile: ptr(strDebianversionH.any()), KV: &debVersionKV, DeclSeq: d.nextDeclSeq(),
		})
	case tokFiles:
		d.addFiles(v.Args)
	case tokDeclareInDirs:
		applyDeclareInDirs(fs, modulePath, v, env, onWarn)
	case tokRestrictPath:
		restrictPath(modulePath, expandStmtTokens(v.Args, env), onWarn)
	case tokSetResourceUriFromJson:
		name := "SET_RESOURCE_URI_FROM_JSON"

		if len(v.Args) != 2 {
			onWarn(statementSyntaxError(fs, modulePath, v.Line, name, "macro "+name+": "+strconv.Itoa(len(v.Args))+" args, must be 2"))

			break
		}

		rel := moduleSourceRel(modulePath, v.Args[1].string())

		if msg := resourceJSONError(fs, rel); msg != "" {
			onWarn(resourceCommandError(fs, modulePath, v.Line, name, "", msg))

			break
		}

		if uri, ok := resolveResourceURIFromBundle(readResourceBundleJSON(fs, rel), env); ok {
			env.setString(internEnvSTR(v.Args[0].textSTR()), uri)
		}
	case tokUseCxx, tokUseUtil:
		if !isGoModuleType(d.unit.Type) {
			throwFmt("%s is not allowed for %s modules", v.Name.string(), d.unit.Type.string())
		}

		if len(v.Args) != 0 {
			throwFmt("%s expects no arguments", v.Name.string())
		}

		handled = false

		return false
	case tokBpf, tokBpfStatic:
		args := expandStmtTokens(v.Args, env)

		if len(args) < 2 {
			throwFmt("%s requires input and output", v.Name.string())
		}

		d.llvmCompile = append(d.llvmCompile, LlvmCompileStmt{Kind: v.Name, Source: args[0].string(), Output: args[1].string(), Options: args[2:], DeclSeq: d.nextDeclSeq()})
		d.peerdirs = append(d.peerdirs, strBuildPlatformClang.any())

		if v.Name == tokBpfStatic {
			d.peerdirs = append(d.peerdirs, argBuildPlatformLld.any())
		}
	case tokLlvmCompileCxx:
		if len(v.Args) < 2 || env.is(envCLANG_BC_ROOT, strEmpty) {
			throwFmt("LLVM_COMPILE_CXX requires input, output and USE_LLVM_BC16/18/20")
		}

		d.llvmCompile = append(d.llvmCompile, LlvmCompileStmt{
			DeclSeq: d.nextDeclSeq(), Source: v.Args[0].string(), Output: v.Args[1].string(),
			ClangRoot: env.string(envCLANG_BC_ROOT), Options: v.Args[2:],
		})

		d.peerdirs = append(d.peerdirs, strBuildPlatformClang.any())
	case tokCompileLua, tokCompileLua21, tokCompileLuaOpenresty:
		if len(v.Args) != 1 && (len(v.Args) != 3 || v.Args[1] != kwNAME.any()) {
			throwFmt("%s expects a source and optional NAME", v.Name.string())
		}

		runtime := "contrib/libs/luajit"

		if v.Name == tokCompileLua21 {
			runtime += "_21"
		} else if v.Name == tokCompileLuaOpenresty {
			runtime += "_openresty"
		}

		stmt := LuaCompileStmt{Source: v.Args[0].string(), Runtime: runtime}

		if len(v.Args) == 3 {
			stmt.Name = v.Args[2].string()
		}

		stmt.DeclSeq = d.nextDeclSeq()
		d.luaCompile = append(d.luaCompile, stmt)
	case tokSplitDwarf, tokNoSplitDwarf:
		// Their bodies set SPLIT_DWARF_VALUE (confBodyVariableMacros), which the link command
		// of the module reads.
	case tokStylePython, tokStyleRuff:
		d.collectExplicitPythonStyle(v, env)
	case tokLlvmBc:
		stmt := &LlvmBcStmt{ClangBCRoot: env.string(envCLANG_BC_ROOT), LLCTool: env.string(envLLVM_LLC_TOOL), DeclSeq: d.nextDeclSeq()}
		i := 0

		for i < len(v.Args) {
			switch v.Args[i] {
			case kwNAME.any():
				if i+1 >= len(v.Args) {
					throwFmt("LLVM_BC NAME expects a value")
				}

				stmt.Name = v.Args[i+1].string()
				i += 2
			case kwSUFFIX.any():
				if i+1 >= len(v.Args) {
					throwFmt("LLVM_BC SUFFIX expects a value")
				}

				stmt.Suffix = v.Args[i+1].string()
				i += 2
			case kwSYMBOLS.any():
				i++

				for i < len(v.Args) && !isLlvmBcKeyword(v.Args[i].string()) {
					stmt.Symbols = append(stmt.Symbols, v.Args[i].string())
					markUserArg(v.Args[i])
					i++
				}
			case kwGENERATE_MACHINE_CODE.any():
				stmt.GenerateMachineCode = true
				i++
			case kwNO_COMPILE.any():
				stmt.NoCompile = true
				i++
			default:
				stmt.Sources = append(stmt.Sources, v.Args[i].string())
				i++
			}
		}

		d.llvmBc = append(d.llvmBc, stmt)

		if !stmt.GenerateMachineCode {
			ensureResourcePeer(modulePath, d)
		}

	case tokBundleOutput, tokBundle:
		for _, entry := range parseBundleEntries(v) {
			entry.DeclSeq = d.nextDeclSeq()
			d.bundles = append(d.bundles, entry)
		}

	case tokGoTestSrcs:
		if d.moduleStmt != nil && d.moduleStmt.Name == tokGoTest {
			d.goTestSrcs = append(d.goTestSrcs, v.Args...)
		}
	case tokGoXtestSrcs:
		if d.moduleStmt != nil && d.moduleStmt.Name == tokGoTest {
			d.goXTestSrcs = append(d.goXTestSrcs, v.Args...)
		}
	case tokGoSkipTests:
		d.goSkipTests = append(d.goSkipTests, v.Args...)
	case tokGoEmbedPattern, tokGoTestEmbedPattern, tokGoXTestEmbedPattern:
		if v.Name == tokGoEmbedPattern || d.moduleStmt != nil && d.moduleStmt.Name == tokGoTest {
			importPath := modulePath

			if imp := env.expand(env.string(env_GO_IMPORT_PATH)); imp != "" {
				importPath = imp
			}

			d.goEmbeds = append(d.goEmbeds, newGoEmbed(fs, v.Name == tokGoXTestEmbedPattern, importPath, v.Args[0]))
		}
	case tokGoEmbedBindir, tokGoTestEmbedBindir, tokGoXtestEmbedBindir:
		if v.Name == tokGoEmbedBindir || d.moduleStmt != nil && d.moduleStmt.Name == tokGoTest {
			importPath := env.expand(env.string(env_GO_IMPORT_PATH))

			d.goEmbeds = append(d.goEmbeds, newGoEmbedBindir(v.Name == tokGoXtestEmbedBindir, importPath, v.Args))
		}
	case tokGoEmbedDir, tokGoEmbedTestDir, tokGoEmbedXtestDir:
		if v.Name == tokGoEmbedDir || d.moduleStmt != nil && d.moduleStmt.Name == tokGoTest {
			args := anyStrs(v.Args)
			all := len(args) > 0 && args[0] == "ALL"

			if all {
				args = args[1:]
			}

			if len(args) != 1 {
				throwFmt("%s expects a directory", v.Name)
			}

			importPath := modulePath

			if imp := env.expand(env.string(env_GO_IMPORT_PATH)); imp != "" {
				importPath = imp
			}

			d.goEmbeds = append(d.goEmbeds, newGoEmbedDir(fs, v.Name == tokGoEmbedXtestDir, importPath, args[0], all))
		}
	case tokAllGoTestSrcs:
		dir := modulePath

		if imp := env.expand(env.string(env_GO_IMPORT_PATH)); imp != "" {
			dir = imp
		}

		for _, name := range goDirFiles(fs, dir, true) {
			src := source(dir + "/" + name).any()

			d.goFmtSrcs = append(d.goFmtSrcs, src)

			if d.moduleStmt != nil && d.moduleStmt.Name == tokGoTest {
				d.goTestSrcs = append(d.goTestSrcs, src)
			}
		}
	case tokAllGoSrcs:
		dir := modulePath

		if imp := env.expand(env.string(env_GO_IMPORT_PATH)); imp != "" {
			dir = imp
		}

		for _, name := range goDirSources(fs, dir) {
			d.srcs = append(d.srcs, SrcMeta{Source: source(dir + "/" + name).any(), Prio: stmtPrioDefault, Seq: d.nextDeclSeq()})
		}
	case tokStyleCpp:
		// _ADD_CPP_LINTER_CHECK (build/plugins/ytest.py) returns before it creates the dart
		// record in CPP_ANALYSIS_MODE and when the module does NO_LINT() (none or
		// none_internal), so the record of a bad CONFIG_TYPE fails only for a module that lints.
		linted := !env.is(envCppAnalysisMode, strYes)

		if noLint := env.string(envNoLintValue); noLint == "none" || noLint == "none_internal" {
			linted = false
		}

		// The stock STYLE_CPP(CONFIG_TYPE="") has no parameter for a positional argument, which
		// then reaches the plugin as the CONFIG_TYPE tuple; a configuration whose STYLE_CPP
		// takes positional arguments passes them on as it says.
		absorbed := false

		if d.conf != nil {
			if macro := d.conf.alias(tokStyleCpp.str()); macro != nil && (macro.sig.vararg != 0 || len(macro.sig.positional) > 0) {
				absorbed = true
			}
		}

		if len(v.Args) != 0 && v.Args[0] != kwCONFIG_TYPE.any() && !absorbed {
			if linted {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Unexpected error while creating dart record TypeError('sequence item 0: expected str instance, tuple found'), field LINT-CONFIGS"})
			}
		} else {
			d.collectCPPStyle(v, env)
		}

		env.setBool(envUseAllSrcs, true)
		d.headers(fs, modulePath, []ANY{str4.any()}, onWarn)

		if noLint := env.string(envNoLintValue); noLint != "none" && noLint != "none_internal" {
			d.peerdirs = append(d.peerdirs, strBuildPlatformClangFormat.any())
		}
	case tokHeaders:
		d.headers(fs, modulePath, v.Args, onWarn)
	case tokStyleCppUserSessions, tokStyleCppYt, tokStyleCppMaps:
		d.collectCPPStyle(v, env)
		env.setBool(envUseAllSrcs, true)
		d.headers(fs, modulePath, []ANY{str4.any()}, onWarn)
	case tokSetCustomClangTidy:
		if len(v.Args) != 2 {
			throwFmt("SET_CUSTOM_CLANG_TIDY expects a resource module and variable name")
		}

		env.setBool(envCustomClangTidy, true)

		root := "${" + v.Args[1].string() + "_RESOURCE_GLOBAL}/bin/"

		env.setString(envClangTidyBin, root+"clang-tidy")
		env.setString(envYaml2jsonBin, root+"yaml2json")
	case tokGoProtoPlugin:

		if !isGoModuleType(d.unit.Type) {
			break
		}

		positional, _ := goMacroLists(v.Args, "DEPS")

		d.goProtoOpts = append(d.goProtoOpts, GoProtoOpt{plugin: positional[0].string(), ext: positional[1].string(), tool: positional[2].string()})
	case tokYtOrmProtoYson:
		applyYtOrmProtoYson(modulePath, v.Args, d, env)
	case tokUsrvGenProtoStructs, tokUsrvGenGrpcServiceV2, tokUsrvGenGrpcClientV2,
		tokUsrvGenGrpcServiceV2Structs, tokUsrvGenGrpcClientV2Structs:
		applyUserverProto(modulePath, v, d, onWarn)
	case tokGoGrpcGatewayV2OpenapiSrcs, tokGoGrpcGatewayV2Srcs, tokGoGrpcGatewaySrcs, tokGoGrpcGatewaySwagger:
		applyGoGrpcGatewayStmt(v, d, env)
	case tokGoMockgenFrom, tokGoMockgenContribFrom, tokGoMockgenTypes, tokGoMockgenExcludeIfaces, tokGoMockgenPackage,
		tokGoMockgenReflect, tokGoMockgenMocks, tokGoMockgenSource, tokGoOapiCodegen, tokGoOapiCodegenV2, tokGoOapiCodegenTaxi, tokGoOapiCodegenTaxi1134:
		applyGoCodegenStmt(modulePath, v, d, env)
	case tokCgoSrcs:

		d.cgoSrcs = append(d.cgoSrcs, expandStmtTokens(v.Args, env)...)
	case tokCgoLdflags:
		expanded := expandStmtTokens(v.Args, env)

		d.cgoLdflags = append(d.cgoLdflags, expanded...)
		d.goLdflags = append(d.goLdflags, expanded...)
	case tokGoLdflags:
		d.goLdflags = append(d.goLdflags, expandStmtTokens(v.Args, env)...)
	case tokGoLinkFlags:
		d.goLinkFlags = append(d.goLinkFlags, expandStmtTokens(v.Args, env)...)
	case tokCgoCflags:
		d.cgoCflags = append(d.cgoCflags, expandStmtTokens(v.Args, env)...)
	case tokLicense:

		d.hasLicense = true
		d.license = licenseExpression(expandStmtTokens(v.Args, env))
	case tokProvides:
		d.provides = append(d.provides, expandStmtTokens(v.Args, env)...)
	case tokToolchain:

		if len(v.Args) == 1 {
			d.toolchainName = v.Args[0].string()
		}
	case tokCheckConfigH:
		if len(v.Args) != 1 {
			throwFmt("CHECK_CONFIG_H expects exactly 1 argument, got %d", len(v.Args))
		}

		d.checkConfigHeaders = append(d.checkConfigHeaders, DeclaredToken{Value: v.Args[0], DeclSeq: d.nextDeclSeq()})
	case tokDecimalMd5Lower32Bits:

		if len(v.Args) == 0 {
			throwFmt("gen: %s: DECIMAL_MD5_LOWER_32_BITS expects at least 1 argument (File)", modulePath)
		}

		stmt := &DecimalMD5Lower32BitsStmt{File: v.Args[0].string()}
		rest := v.Args[1:]

		if len(rest) >= 1 && rest[0] == kwFUNCNAME.any() {
			if len(rest) < 2 {
				throwFmt("gen: %s: DECIMAL_MD5_LOWER_32_BITS FUNCNAME requires a value", modulePath)
			}

			stmt.FuncName = rest[1].string()
			rest = rest[2:]
		}

		stmt.Opts = append([]ANY(nil), rest...)
		stmt.DeclSeq = d.nextDeclSeq()

		d.decimalMD5 = append(d.decimalMD5, stmt)
	case tokBuildwithCythonCpp:
		if len(v.Args) == 0 {
			throwFmt("BUILDWITH_CYTHON_CPP expects at least 1 argument")
		}

		d.cythonCpp = append(d.cythonCpp, &CythonStmt{
			Src:   v.Args[0].string(),
			Macro: tokBuildwithCythonCpp.str(),
			Args:  v.Args,
			Seq:   d.nextDeclSeq(),
		})
	case tokBuildwithCythonC:
		if len(v.Args) == 0 {
			throwFmt("BUILDWITH_CYTHON_C expects at least 1 argument")
		}

		d.cythonCpp = append(d.cythonCpp, &CythonStmt{
			Src:   v.Args[0].string(),
			Macro: tokBuildwithCythonC.str(),
			Args:  v.Args,
			CMode: true,
			Seq:   d.nextDeclSeq(),
		})
	case tokBuildwithRagel6:
		args := expandStmtTokens(v.Args, env)

		if len(args) == 0 {
			throwFmt("BUILDWITH_RAGEL6 expects a source")
		}

		d.ragel6Builds = append(d.ragel6Builds, Ragel6BuildStmt{Src: args[0].string(), Options: args[1:], DeclSeq: d.nextDeclSeq()})
	case tokGrpc, tokGrpcWithGmock:
		d.grpc = true

		// GRPC_WITH_GMOCK (build/conf/proto.conf) sets _GRPC_GMOCK_OUTFLAG to EXTRA_OUT_FLAG
		// generate_mock_code=true for the grpc_cpp plugin of GRPC() and adds the output
		// _mock$_GRPC_SUF_H after it.
		if v.Name == tokGrpcWithGmock {
			d.grpcGmock = true
		}

		// The GO_PROTO module renames GRPC to _GO_GRPC (.ALIASES of build/conf/go.conf),
		// which sets GO_PROTO_GEN_PLUGINS for the generator options of the proto command.
		if env.bool(envGO_PROTO) {
			env.setString(envGoProtoGenPlugins, "plugins=grpc")
		}

		if isPythonProtoModule(d) || isPythonModuleType(d.unit.Type) {
			d.pyProtoPlugins = append(d.pyProtoPlugins, PyProtoPlugin{
				Name: "grpc_py", ToolPath: argContribToolsProtocPluginsGrpcPython.string(),
				OutputSuffixes: []string{"_pb2_grpc.py"},
				Deps:           []ANY{strContribPythonGrpcio.any()},
			})
		}
	case tokProtoToNamespace:
		collectProtoToNamespace(fs, modulePath, v, d, env, onWarn)
	case tokRegisterYqlPythonUdf:
		registerYqlPythonUdf(fs, modulePath, v, d, env, onWarn)
	case tokClangWarnings:
		args := expandStmtTokens(v.Args, env)

		for _, msg := range clangWarningsErrors(args) {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
		}

		d.clangWarnings = append(d.clangWarnings, args...)
	case tokFbsNamespace:
		if len(v.Args) == 0 {
			throwFmt("FBS_NAMESPACE expects a namespace and optional path")
		}

		namespacePath := modulePath

		if len(v.Args) >= 2 {
			namespacePath = v.Args[1].string()
		}

		d.fbsNamespaces = append(d.fbsNamespaces, internV(v.Args[0].string(), "=", namespacePath).any())
	case tokProto2Fbs:
		if len(v.Args) != 1 {
			throwFmt("PROTO2FBS expects one proto input")
		}

		d.proto2Fbs = append(d.proto2Fbs, Proto2FbsStmt{Source: expandStmtTokenAny(v.Args[0], env), Seq: d.nextDeclSeq()})
		d.hasFbs = true
	case tokCopyFile, tokCopyFileWithContext:
		entry := parseCopyFileEntry(anyStrs(v.Args), v.Name == tokCopyFileWithContext, v.Line)

		if entry.Dst == "" {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "macro 0 resulted in no outputs, can't add to graph"})

			break
		}

		entry.DeclSeq = d.nextDeclSeq()
		d.copyFiles = append(d.copyFiles, entry)

		if entry.Auto {
			dstVFS := copyFileOutputVFS(modulePath, entry.Dst)

			if isSourceEligibleForCopyAuto(dstVFS.relString()) {
				d.srcs = append(d.srcs, SrcMeta{Source: dstVFS.any(), Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), Auto: true})
			}
		}
	case tokCopy:
		entries, result := parseCopyEntries(anyStrs(v.Args), v.Line)

		for _, entry := range entries {
			entry.DeclSeq = d.nextDeclSeq()
			d.copyFiles = append(d.copyFiles, entry)

			if entry.Auto {
				dstVFS := copyFileOutputVFS(modulePath, entry.Dst)

				if isSourceEligibleForCopyAuto(dstVFS.relString()) {
					d.srcs = append(d.srcs, SrcMeta{Source: dstVFS.any(), Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), Auto: true})
				}
			}
		}

		if result != "" {
			targets := make([]string, len(entries))

			for i, entry := range entries {
				targets[i] = entry.Dst
			}

			value := strings.Join(targets, " ")

			env.setFromString(internEnv(result), value)

			d.setVars.set(internStr(result), internStr(value))
		}
	case tokProtoNamespace:
		if len(v.Args) == 0 {
			throwFmt("gen: PROTO_NAMESPACE expects at least 1 argument")
		}

		d.protoNamespace = ptr(v.Args[len(v.Args)-1])

		// The body of PROTO_NAMESPACE in build/conf/proto.conf starts with
		// SET(PROTO_NAMESPACE $Namespace), which the commands of the configuration read.
		env.setString(envProtoNamespace, v.Args[len(v.Args)-1].string())
	case tokUseSdcMeta:

		d.setVars.set(strUSE_SDC_META, strYes)
	case tokGoPackageName:

		d.setVars.set(str_GO_PACKAGE_VALUE, v.Args[0].str())
		env.setStringID(envGoPackageOverride, v.Args[0].str())
	case tokExportYmapsProto:
		d.protoNamespace = ptr(mapsDocProtoNS.any())
		d.protoAddInclGlobal = append(d.protoAddInclGlobal, mapsDocProto)
	case tokYmapsSproto:
		if env.bool(envGO_PROTO) {
			break
		}

		for _, argTok := range v.Args {
			if srcExtClassOf(argTok) != srcExtProto {
				continue
			}

			d.ymapsSprotoSrcs = append(d.ymapsSprotoSrcs, DeclaredToken{Value: argTok, DeclSeq: d.nextDeclSeq()})
		}

		if len(d.ymapsSprotoSrcs) > 0 {
			d.peerdirs = append(d.peerdirs, strMapsLibsSproto.any())
		}
	case tokListProto:
		stmt := ListProtoStmt{Output: strFilesProto.any()}

		for i := 0; i < len(v.Args); i++ {
			if v.Args[i] == kwTO.any() && i+1 < len(v.Args) {
				i++
				stmt.Output = v.Args[i]
			} else {
				stmt.Files = append(stmt.Files, v.Args[i])
			}
		}

		stmt.DeclSeq = d.nextDeclSeq()
		d.listProtos = append(d.listProtos, stmt)
	case tokOnlyTags, tokIncludeTags, tokExcludeTags:
		if !d.multimoduleTagsAllowed(env) {
			row, col := fsStatementEnd(fs, modulePath, v.Line, v.Name.string())

			onWarn(Warn{Kind: WarnMisconfiguration, Message: modulePath + ": " + v.Name.string() + " allowed only in multimodule", Where: makeFileWhere(modulePath), Error: "Macro: " + v.Name.string() + " allowed only in multimodule", Row: row, Column: col})
		}

		if d.multimodule != 0 {
			applyMultimoduleVariantTags(v, d)
		}

		if d.moduleStmt != nil && (d.moduleStmt.Name == tokProtoLibrary || env.bool(envGO_PROTO)) {
			applyMultimoduleVariantTags(v, d)
		}

		if d.excludeTags == nil {
			d.excludeTags = make(map[STR]bool)
		}

		if v.Name == tokOnlyTags {
			clear(d.excludeTags)
			d.onlyTags = true
		}

		for _, argTok := range v.Args {
			d.excludeTags[argTok.str()] = v.Name == tokExcludeTags
		}
	case tokArchive:

		applyArchiveStmt(v, d)
	case tokArchiveByKeys:
		applyArchiveByKeysStmt(v, d)
	case tokArchiveAsm:
		applyArchiveAsmStmt(v, d)
	case tokLj21Archive:
		applyLj21ArchiveStmt(v, d)
	case tokEnable:
		// ENABLE and DISABLE write their first argument only (TEvalContext::SetStatement,
		// devtools/ymake/lang/eval_context.cpp).
		for _, aTok := range v.Args[:min(len(v.Args), 1)] {
			a := aTok.textSTR()
			name := internEnvSTR(a)

			env.setBool(name, true)
			d.captureResourcePeerPolicy(name, env)

			d.setVars.set(a, strYes)

			switch a {
			case strSanitizerType:
				setupPythonImportMask(env, d)
			case strMuslLite:
				d.muslLite = true
			case strPybuildNoPyc:
				d.pyBuildNoPYC = true
			case strPybuildNoPy:
				d.pyBuildNoPY = true
			case strPythonSqlite3:
				d.pythonSQLite3 = true
			case strUseLightPy2cc:
				d.useLightPy2cc = true
			}
		}
	case tokDisable:
		for _, aTok := range v.Args[:min(len(v.Args), 1)] {
			a := aTok.textSTR()
			name := internEnvSTR(a)

			env.setBool(name, false)
			d.captureResourcePeerPolicy(name, env)

			if a == strSanitizerType {
				setupPythonImportMask(env, d)
			}

			d.setVars.set(a, strNo)

			if a == strPythonSqlite3 {
				d.pythonSQLite3 = false
			}

			if a == strUseLightPy2cc {
				d.useLightPy2cc = false
			}

			if a == strNeedGoogleProtoPeerdirs {
				d.needGoogleProtoPeerdirs = false
			}
		}
	case tokExplicitOutputs:
		d.unionExplicitOutputs = append(d.unionExplicitOutputs, expandSourceArguments(v.Args, env)...)
	case tokSrc:

		if len(v.Args) == 0 {
			throwFmt("gen: SRC() requires at least 1 argument (filename); got 0 at line %d", v.Line)
		}

		filename := v.Args[0]

		var extras []ANY

		if len(v.Args) > 1 {
			extras = v.Args[1:]

			for _, flag := range extras {
				markUserArg(flag)
			}
		}

		d.srcs = append(d.srcs, SrcMeta{Source: filename, Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), Compile: CompileSpec{
			CFlags:          extras,
			FlatOutput:      true,
			PyRegisterLimit: len(d.pyRegister) + 1,
		}})
	case tokSrcCNoLto:

		if len(v.Args) != 1 {
			throwFmt("gen: SRC_C_NO_LTO expects exactly 1 argument (filename); got %d at line %d", len(v.Args), v.Line)
		}

		filename := v.Args[0]

		d.srcs = append(d.srcs, SrcMeta{Source: filename, Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), Compile: CompileSpec{FlatOutput: true, PyRegisterLimit: len(d.pyRegister) + 1}})
	case tokSrcCAvx, tokSrcCAvx2, tokSrcCAvx512, tokSrcCAmx, tokSrcCSse2, tokSrcCSse3, tokSrcCSsse3,
		tokSrcCSse4, tokSrcCSse41, tokSrcCXop:

		variant, _ := simdVariantFor(v.Name)

		if len(v.Args) == 0 {
			throwFmt("gen: %s() requires at least 1 argument (filename); got 0 at line %d", v.Name, v.Line)
		}

		filename := v.Args[0]
		flags := concat(variant.CFlags, v.Args[1:])

		d.srcs = append(d.srcs, SrcMeta{Source: filename, Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), Compile: CompileSpec{
			CFlags:          flags,
			FlatOutput:      true,
			Variant:         variant.Suffix,
			PyRegisterLimit: len(d.pyRegister) + 1,
		}})
	case tokBuildMn:

		if len(v.Args) != 2 {
			handled = false

			onWarn(Warn{Kind: WarnBadMacroArgs, Message: fmt.Sprintf("%s: BUILD_MN with options is not modelled, expected (MnInfo MnName), got %d args; skipped", modulePath, len(v.Args))})

			return true
		}

		d.buildMns = append(d.buildMns, &BuildMnStmt{Info: v.Args[0], Name: v.Args[1].string(), Seq: d.nextDeclSeq()})
	case tokLdPlugin:

		d.ldPlugins = append(d.ldPlugins, v.Args...)
	case tokExportsScript:
		if len(v.Args) != 1 {
			throwFmt("gen: EXPORTS_SCRIPT expects exactly 1 argument, got %d", len(v.Args))
		}

		d.exportsScript = ptr(v.Args[0])
	case tokLinkerScript:
		args := expandStmtTokens(v.Args, env)

		if i := slices.IndexFunc(args, func(arg ANY) bool {
			return !strings.HasSuffix(arg.string(), ".ld") && !strings.HasSuffix(arg.string(), ".ld.in")
		}); i >= 0 {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Invalid linker script extension: " + args[i].string()})

			break
		}

		for _, arg := range args {
			if !strings.HasSuffix(arg.string(), ".ld") {
				throwFmt("%s: LINKER_SCRIPT %s: only .ld scripts are modelled", modulePath, arg.string())
			}

			if isProgramModuleType(d.moduleStmt.Name) {
				d.linkerScripts = append(d.linkerScripts, arg)
			} else {
				d.srcs = append(d.srcs, SrcMeta{Source: arg, Prio: stmtPrioSrcs, Seq: d.nextDeclSeq(), Global: true})
			}
		}
	case tokExtralibs:
		libs := ""

		if len(d.objAddLibsGlobal) > 0 {
			libs = d.objAddLibsGlobal[0].string()
		}

		changed := false

		for _, argTok := range v.Args {
			lib := argTok.string()

			if !strings.HasPrefix(lib, "-") {
				lib = "-l" + lib
			}

			if !strings.Contains(libs, lib) {
				libs += " " + lib
				changed = true
			}
		}

		if changed {
			d.objAddLibsGlobal = append(d.objAddLibsGlobal[:0], internArg(libs).any())
		}
	case tokUseSAPlugins:
		applySAPlugins(v.Args, d, env)
	case tokNoBuildIf, tokBuildOnlyIf:
		strict, fatal, args := true, false, v.Args

		if len(args) > 0 {
			switch args[0] {
			case kwWARNING.any():
				strict = false
				args = args[1:]
			case kwFATAL_ERROR.any():
				fatal = true
				args = args[1:]
			case kwSTRICT.any():
				args = args[1:]
			}
		}

		enabled := false
		reason := ""

		for _, arg := range args {
			if arg.str() != 0 && env.bool(internEnvSTR(arg.str())) {
				enabled, reason = true, "[[alt1]]"+arg.string()+"[[rst]]"

				break
			}
		}

		if v.Name == tokBuildOnlyIf {
			reason = "it is built only if one of [[alt1]](" + joinAnys(args, ", ") + ")[[rst]]"
		}

		if enabled != (v.Name == tokBuildOnlyIf) && fatal {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: v.Name.string() + ": [[imp]]$S/" + modulePath + "[[rst]] [[warn]]WILL NOT[[rst]] be built with its RECURSEs, because " + reason + " is true"})
		}

		if strict && enabled == (v.Name == tokNoBuildIf) {
			d.discarded = true
		}
	case tokUsrvStyleJSON, tokUsrvStyleYAML:
		v.Args = nil

		if v.Name == tokUsrvStyleJSON {
			v.Name = tokStyleJSON
		} else {
			v.Name = tokStyleYAML
		}

		d.collectStyleCheck(fs, modulePath, v, env)
	case tokStyleJSON, tokStyleYAML, tokStyleYQL:
		d.collectStyleCheck(fs, modulePath, v, env)
	case tokStyleDetekt:
		noLint, _ := env.lookupENV(envNoLintValue)
		tidy, _ := env.lookupENV(envTidy)

		if noLint != "none" && noLint != "none_internal" && tidy != "yes" {
			d.peerdirs = append(d.peerdirs, internStr(javaDetekt.resourcePeer).any())
		}
	case tokStyleYAMLConf:
		d.collectYAMLStyleWithConfig(modulePath, v, env)
	case tokCollectYAML:
		files := collectStyleFiles(fs, modulePath, v)
		texts := make([]string, len(files))

		for i, file := range files {
			texts[i] = file.string()
		}

		env.setString(envYamlLintSrcs, strings.Join(texts, " "))
	case tokUsrvBuild:
		d.collectUsrvFiles(fs, modulePath, v.Args)
	case tokUsrvAllSrcs:
		for _, f := range usrvAllSources(fs, modulePath, anyStrs(v.Args)) {
			d.srcs = append(d.srcs, SrcMeta{Source: internStr(f).any(), Prio: stmtPrioSrcs, Seq: d.nextDeclSeq()})
		}
	case tokTestSrcs:
		args := v.Args
		moduleRelative := len(args) > 0 && args[0] == strMr.any()

		if moduleRelative {
			args = args[1:]
		}

		for _, a := range args {
			if st := a.str(); st == kwNAMESPACE || st == kwTOP_LEVEL || st == strMainPy {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "in TEST_SRCS: you cannot use " + a.string() + " here - it would broke testing machinery"})

				break
			}
		}

		if moduleRelative {
			relative := make([]ANY, len(args))

			for i, arg := range args {
				if file, rooted := moduleRootedVFS(modulePath, arg.string()); rooted {
					arg = internStr(trimModulePrefix(file.relString(), modulePath)).any()
				}

				relative[i] = arg
			}

			args = relative
		}

		d.test.testFiles = append(d.test.testFiles, args...)

		testBin := envPy3testBin

		if d.usePython2 {
			testBin = envPytestBin
		}

		if env.string(testBin) == "no" {
			break
		}

		before := len(d.pySrcGroups)

		var lexical []ANY

		if !moduleRelative && len(v.LexicalArgs) == len(args) {
			lexical = append([]ANY{kwNAMESPACE.any(), strTests.any()}, v.LexicalArgs...)
		}

		applyInlinePySrcs(fs, modulePath, append([]ANY{kwNAMESPACE.any(), strTests.any()}, args...), lexical, d, env, onWarn)

		if moduleRelative {
			for i := before; i < len(d.pySrcGroups); i++ {
				d.pySrcGroups[i].SourceRoot = true
			}
		}
	case tokPySrcs:

		env.setDefaultString(envMODULE_TAG, "PY3")

		stmt := v

		d.pySrcGroups = append(d.pySrcGroups, PySrcGroup{DeclSeq: d.nextDeclSeq(), Statement: astOne(astUnknowns, stmt), ResourceOffset: len(d.resources), Prio: stmtPrioSrcs})
	case tokAllPytestSrcs:

		applyUnknownStmt(fs, modulePath, UnknownStmt{Name: tokTestSrcs, Args: allPytestSrcArgs(fs, modulePath, v)}, d, env, onWarn)
	case tokAllPySrcs:

		applyUnknownStmt(fs, modulePath, UnknownStmt{Name: tokPySrcs, Args: allPySrcArgs(fs, modulePath, v)}, d, env, onWarn)
	case tokPyMain:
		reportPythonVersion(modulePath, "PY_MAIN", env, onWarn)

		if len(v.Args) != 1 {
			throwFmt("gen: PY_MAIN expects exactly 1 argument, got %d", len(v.Args))
		}

		arg := strings.ReplaceAll(v.Args[0].string(), "/", ".")

		if !strings.Contains(arg, ":") {
			arg += ":main"
		}

		if !collectPythonSourceEntry(d, env, &d.macroPeerdirs) {
			reportPythonPluginTypeError(modulePath, "PY_MAIN", v.Args, onWarn)

			return true
		}

		d.pyMain = ptr(internStr(arg).any())
		d.pyMainDeclSeq = d.nextDeclSeq()
	case tokPyProgramPlugin:
		if !pyProgram(d, env) {
			reportPythonPluginTypeError(modulePath, "_PY_PROGRAM", v.Args, onWarn)
		}
	case tokRegisterSandboxImport:

		for _, arg := range v.Args {
			if !sandboxImportExists(fs, modulePath, arg) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "REGISTER_SANDBOX_IMPORT: File or directory " + path.Clean(pluginArgLiteral(arg)) + " does not exist"})
			}

			registerSandboxImport(modulePath, arg.string(), d)
		}
	case tokPyConstructor:

		ensureResourcePeer(modulePath, d)

		if len(v.Args) != 1 {
			throwFmt("gen: PY_CONSTRUCTOR expects exactly 1 argument, got %d", len(v.Args))
		}

		arg := v.Args[0].string()

		if strings.Contains(arg, ":") {
			arg = strings.Replace(arg, ":", "=", 1)
		} else {
			arg += "=init"
		}

		d.resources = append(d.resources, ResourceEntry{Path: "-", Key: "py/constructors/" + arg, DontCompress: true, DeclSeq: d.nextDeclSeq()})
	case tokNoCheckImports:

		valueID := joinAnysSTR(v.Args, " ")

		env.setANY(envImportMaskVariable, valueID.any())
		setPythonImportMask(valueID.string(), d)
		d.setVars.set(importMaskVariableSTR, valueID)
	case tokCppProtoPlugin0, tokCppProtoPlugin, tokCppProtoPlugin2, tokCppEvProtoPlugin:
		addCPPProtoPlugin(d, parseCPPProtoPlugin(v))
	case tokTasklet:
		if len(v.Args) != 0 {
			throwFmt("TASKLET expects no arguments, got %d", len(v.Args))
		}

		applyUnknownStmt(fs, modulePath, UnknownStmt{Name: tokCppProtoPlugin, Args: internAnys([]string{
			"tasklet_cpp", "tasklet/v1/gen/cpp", ".tasklet.h",
		})}, d, env, onWarn)

		applyUnknownStmt(fs, modulePath, UnknownStmt{Name: tokPyProtoPlugin2, Args: internAnys([]string{
			"tasklet_py", "_tasklet.py", "_sbtask.py", "tasklet/v1/gen/python", "DEPS",
			"tasklet/v1/domain/sandbox", "tasklet/v1/runtime", "sandbox/sdk2",
		})}, d, env, onWarn)
	case tokPyProtoPlugin, tokPyProtoPlugin2:
		if isPythonProtoModule(d) || isPythonModuleType(d.unit.Type) {
			d.pyProtoPlugins = append(d.pyProtoPlugins, parsePyProtoPlugin(v))
		}
	case tokWithKotlinGrpc:
	case tokAliceGenerateProtoIncludes, tokAliceGenerateFunctionProtoIncludes:
		applyAliceProtoIncludes(fs, modulePath, v, d)
	case tokCompileNlg:
		applyCompileNlg(modulePath, v, d)
	case tokApphost:
		for i := 0; i < len(v.Args); i++ {
			switch v.Args[i] {
			case kwITEM_DISPATCHER.any(), kwITEM_DISPATCHER_HEADER.any():
				i++
			default:
				throwFmt("gen: %s: APPHOST: unexpected argument %q", modulePath, v.Args[i].string())
			}
		}

		addCPPProtoPlugin(d, CppProtoPlugin{
			Name:           "cpp_plugin",
			ToolPath:       "apphost/tools/stub_generator/cpp_plugin",
			OutputSuffixes: []string{".apphost.h"},
		})
	case tokCppEvlog, tokAliceCapability, tokGenerateTopology:
		if plugin, ok := confProtoPlugin1(d, v, env, onWarn, modulePath); ok {
			addCPPProtoPlugin(d, plugin)
		}
	case tokYaff, tokYaffSchema:
		plugin, cpp := confProtoPlugin1(d, v, env, onWarn, modulePath)

		if !cpp {
			break
		}

		plugin.DeclSeq = d.nextDeclSeq()
		d.cppProtoPlugins = append(d.cppProtoPlugins, plugin)
	case tokPyRegister:
		reportPythonVersion(modulePath, "PY_REGISTER", env, onWarn)

		for _, nameTok := range v.Args {
			appendPyRegisterID(d, nameTok.textSTR(), true)
		}
	case tokSetListPreSuf:
		if len(v.Args) < 3 {
			throwFmt("gen: SET_LIST_PRE_SUF expects an output, prefix and suffix (line %d)", v.Line)
		}

		prefix, suffix := v.Args[1].string(), v.Args[2].string()
		joined := listPreSufScratch[:0]

		for i, value := range v.Args[3:] {
			if i > 0 {
				joined = append(joined, ' ')
			}

			joined = append(append(append(joined, prefix...), value.string()...), suffix...)
		}

		valueID := internBytes(joined)
		name := v.Args[0].str()

		listPreSufScratch = joined[:0]

		env.setFromSTR(internEnvSTR(name), valueID)

		d.setVars.set(name, valueID)
	case tokSetAppend:
		if len(v.Args) >= 1 {
			nameID := v.Args[0].str()

			switch nameID {
			case strGoProtoOpts:
				for _, a := range v.Args[1:] {
					d.goProtoOpts = append(d.goProtoOpts, GoProtoOpt{arg: a})
				}
			case strSflags:
				d.sFlags = append(d.sFlags, v.Args[1:]...)
			case strUserCflags:

				d.cFlags = append(d.cFlags, v.Args[1:]...)
			case strUserCxxflags:
				d.cxxFlags = append(d.cxxFlags, v.Args[1:]...)
			case strProtocFlags:
				d.protocFlags = append(d.protocFlags, v.Args[1:]...)
			case strRpathGlobal:
				for _, argTok := range v.Args[1:] {
					arg := argTok.string()

					arg = strings.ReplaceAll(arg, `${"$"}`, "$")
					d.rpathFlagsGlobal = append(d.rpathFlagsGlobal, internArg(arg).any())
				}
			}

			nameEnv := internEnvSTR(nameID)
			args := v.Args[1:]

			if nameID == strTestEnvValue {
				args = []ANY{expandSourceScalarVarRefSTR(joinAnysSTR(args, " ").string(), env).any()}
			}

			if nameID == importMaskVariableSTR {
				env.setFromString(nameEnv, appendPythonImportMask(joinAnysSTR(args, " ").string(), env, d))
			} else {
				env.appendANYs(nameEnv, args)
			}

			if nameID == strPassPeers {
				d.captureResourcePeerPolicy(envPassPeers, env)
			}

			if nameID == strSanitizerType {
				setupPythonImportMask(env, d)
			}

			d.setVars.append(nameID, args)
		}
	case tokInducedDeps:
		// TModuleBuilder::RememberStatement (devtools/ymake/module_builder.cpp) keeps the files
		// under their type, and an output of a command that runs this tool applies the types
		// its include processor uses (TIndDepsRule, devtools/ymake/include_processors): a
		// header the ones of TCHeaderIncludeProcessor, a C-like source the ones of
		// TCLikeIncludeProcessor, which the buckets hold; the other processors read the
		// typed list.
		if len(v.Args) >= 2 {
			kind := v.Args[0].string()
			typ := internStr(kind)
			toHeader := cHeaderInducedType(kind)
			toCpp := cSourceInducedType(kind)

			for _, pTok := range v.Args[1:] {
				if pTok.vfs() == 0 {
					onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Ambigous resolution for INDUCED_DEPS argument: " + pTok.string()})

					continue
				}

				dir := IncludeDirective{kind: includeQuoted, target: includeTarget(pTok)}

				d.inducedTyped = append(d.inducedTyped, TypedInclude{Type: typ, Include: dir})

				if toHeader {
					d.inducedDeps = appendParsedDirectives(d.inducedDeps, parsedIncludesHeader, dir)
				}

				if toCpp {
					d.inducedDeps = appendParsedDirectives(d.inducedDeps, parsedIncludesCpp, dir)
				}
			}
		}
	case tokGenerateImplib:
		implib := parseImplib(v.Args)

		implib.DeclSeq = d.nextDeclSeq()

		d.implibs = append(d.implibs, implib)
		d.linkExcludeLibraries = append(d.linkExcludeLibraries, v.Args[0])
	case tokLinkExcludeLibraries:
		d.linkExcludeLibraries = append(d.linkExcludeLibraries, v.Args...)
	case tokCudaSrcs:
		arches := env.string(envCUDA_ARCHITECTURES)

		if arches == "" {
			arches = "sm_50"
		}

		d.cudaSrcs = append(d.cudaSrcs, CudaSrcsStmt{DeclSeq: d.nextDeclSeq(), Sources: v.Args, Architectures: arches, EmbedPTX: !env.bool(envCUDA_NO_EMBED_PTX)})
	case tokNvccDeviceLink:
		d.nvccDeviceSrcs = append(d.nvccDeviceSrcs, v.Args...)
	default:

		handled = false

		if !acknowledgedTokSet.has(uint32(v.Name)) {
			return false
		}

		recordIgnoredMacro(v.Name)
	}

	return true
}

type LlvmBcStmt struct {
	DeclSeq             int
	Sources             []string
	Name                string
	Suffix              string
	Symbols             []string
	GenerateMachineCode bool
	ClangBCRoot         string
	LLCTool             string
	NoCompile           bool
}

func isLlvmBcKeyword(s string) bool {
	switch s {
	case "NAME", "SUFFIX", "SYMBOLS", "GENERATE_MACHINE_CODE", "NO_COMPILE":
		return true
	}

	return false
}

type pyxDeclaration struct {
	stmt   *CythonStmt
	module string
}

func cythonVariantBucket(s *CythonStmt) int {
	switch {
	case s.CMode && !s.Header:
		return 0
	case s.CMode && s.Header && !s.ApiHeader:
		return 1
	case s.CMode && s.Header && s.ApiHeader:
		return 2
	case !s.CMode && !s.Header:
		return 3
	case s.ApiHeader:
		return 5
	default:
		return 4
	}
}

func appendPyRegister(d *ModuleData, name string, renameInit bool) {
	appendPyRegisterID(d, internStr(name), renameInit)
}

func appendPyRegisterID(d *ModuleData, name STR, renameInit bool) {
	d.pyRegister = append(d.pyRegister, PyRegistration{Name: name, RenameInit: renameInit, DeclSeq: d.nextDeclSeq()})
}

func finishPyRegisterCFlags(d *ModuleData) {
	if len(d.pyRegister) == 0 {
		return
	}

	for i := range d.pyRegister {
		registration := &d.pyRegister[i]

		registration.CFlagsStart = len(d.cFlags)

		name := registration.Name.string()
		dot := strings.LastIndexByte(name, '.')

		if !registration.RenameInit || dot < 0 {
			continue
		}

		shortname := name[dot+1:]
		mangled := pythonInitSuffix(name)
		initDefine := "-DPyInit_" + shortname + "=PyInit_" + mangled

		if d.usePython2 {
			initDefine = "-Dinit" + shortname + "=init" + mangled
		}

		d.cFlags = append(d.cFlags,
			internArg(initDefine).any(),
			internArg("-Dinit_module_"+shortname+"=init_module_"+mangled).any(),
		)
	}

	for i := range d.srcs {
		compile := &d.srcs[i].Compile
		limit := compile.PyRegisterLimit - 1

		if limit < 0 || limit >= len(d.pyRegister) {
			continue
		}

		end := d.pyRegister[limit].CFlagsStart

		if end == len(d.cFlags) {
			continue
		}

		compile.EnvCFlags = d.cFlags[:end:end]
	}
}

func parseCPPProtoPlugin(v UnknownStmt) CppProtoPlugin {
	requiredArgs := 0
	outputSuffixes := 0

	switch v.Name {
	case tokCppProtoPlugin0:
		requiredArgs = 2
	case tokCppProtoPlugin, tokCppEvProtoPlugin:
		requiredArgs = 3
		outputSuffixes = 1
	case tokCppProtoPlugin2:
		requiredArgs = 4
		outputSuffixes = 2
	}

	if len(v.Args) < requiredArgs {
		throwFmt("gen: %s expects at least %d arguments, got %d", v.Name, requiredArgs, len(v.Args))
	}

	plugin := CppProtoPlugin{
		Name:          v.Args[0].string(),
		ToolPath:      v.Args[1].string(),
		ApplyToEvents: v.Name == tokCppEvProtoPlugin,
	}

	tail := 2

	if outputSuffixes > 0 {
		plugin.OutputSuffixes = append(plugin.OutputSuffixes, anyStrs(v.Args[tail:tail+outputSuffixes])...)
		tail += outputSuffixes
	}

	extraOutFlag := false

	for tail < len(v.Args) {
		switch v.Args[tail] {
		case kwDEPS.any():
			tail++

			for tail < len(v.Args) && v.Args[tail] != kwEXTRA_OUT_FLAG.any() {
				tail++
			}
		case kwEXTRA_OUT_FLAG.any():
			tail++

			if tail >= len(v.Args) {
				throwFmt("gen: %s EXTRA_OUT_FLAG expects exactly 1 argument", v.Name)
			}

			if extraOutFlag {
				throwFmt("gen: %s repeated EXTRA_OUT_FLAG", v.Name)
			}

			extraOutFlag = true
			tail++
		default:
			throwFmt("gen: %s got unexpected tail token %q; supported suffixes are DEPS and EXTRA_OUT_FLAG", v.Name, v.Args[tail].string())
		}
	}

	return plugin
}

func moduleAssignsLang(name TOK) bool {
	switch name {
	case tokCiGroup, tokGenLibrary, tokExectest, tokResourcesLibrary, tokPackageFinal:
		return false
	}

	return !isUnionModule(name)
}

func pythonSourceModuleType(name TOK) STR {
	// SO_PROGRAM sets MODULE_TYPE to PROGRAM (build/ymake.core.conf).
	if name == tokSoProgram {
		return kwPROGRAM
	}

	if name == tokGoDll || isDllModuleType(name) {
		return kwDLL
	}

	if isProgramModuleType(name) {
		return kwPROGRAM
	}

	return 0
}

func confModuleType(name TOK, d *ModuleData) STR {
	if name == tokGoLibrary || d.nots != nil {
		return kwLIBRARY
	}

	return pythonSourceModuleType(d.unit.Type)
}

func pyProgram(d *ModuleData, env Environment) bool {
	if !env.is(envUSE_ARCADIA_PYTHON, strYes) {
		return true
	}

	sqlite := !env.is(envPYTHON_SQLITE3, strNo)

	if env.is(envPYTHON2, strYes) {
		d.peerdirs = append(d.peerdirs, strLibraryPythonRuntimeMain.any())

		if sqlite {
			d.peerdirs = append(d.peerdirs, strContribToolsPythonSrcModulesSqlite.any())
		}

		return true
	}

	toolPeer, bound := env.lookupENV(envPYTHON3_TOOL_PEERDIR)

	if sqlite && !bound {
		return false
	}

	d.peerdirs = append(d.peerdirs, strLibraryPythonRuntimePy3Main.any())

	if sqlite {
		d.peerdirs = append(d.peerdirs, internV(toolPeer, "/Modules/_sqlite").any())
	}

	return true
}

func (d *ModuleData) checkFlagSyntax(name string, flags []ANY) {
	if d.flagSyntax == "" && slices.ContainsFunc(flags, func(flag ANY) bool { return strings.Contains(flag.string(), "${") }) {
		d.flagSyntax = cmdSyntaxError("$" + name + " " + joinAnys(flags, " "))
	}
}

func resourceSyntaxError(pairs []ResourcePair) string {
	for _, pair := range pairs {
		for _, text := range [2]string{pair.Path, pair.Key} {
			if !strings.Contains(text, "${") {
				continue
			}

			if message := cmdSyntaxError(text); message != "" {
				args := make([]string, 0, 2*len(pairs))

				for _, pair := range pairs {
					args = append(args, pair.Path, pair.Key)
				}

				return "RESOURCE(" + strings.Join(args, " ") + ") was not processed properly: " + message + ". Skip RESOURCE"
			}
		}
	}

	return ""
}

func reportFlagSyntax(d *ModuleData, modulePath string, onWarn func(Warn)) {
	first := slices.IndexFunc(d.srcs, func(meta SrcMeta) bool { return isNativeSourceExt(meta.Source.string()) })

	if first < 0 {
		return
	}

	var args []ANY

	for _, meta := range d.srcs {
		if meta.Stmt == d.srcs[first].Stmt {
			args = append(args, meta.Source)
		}
	}

	onWarn(Warn{Kind: WarnSyntax, Where: makeFileWhere(modulePath), Error: "SRCS(" + joinAnys(args, " ") + ") was not processed properly: " + d.flagSyntax + ". Skip SRCS"})
}

func reportPythonPluginTypeError(modulePath, macro string, args []ANY, onWarn func(Warn)) {
	onWarn(Warn{Kind: WarnSyntax, Where: makeFileWhere(modulePath), Error: macro + "(" + joinAnys(args, " ") + ") was not processed properly: unsupported operand type(s) for +: 'NoneType' and 'str'. Skip " + macro})
}

func collectPythonSourceEntry(d *ModuleData, env Environment, peers *[]ANY) bool {
	d.pythonSourceCallback = true

	moduleType := env.string(envMODULE_TYPE)

	if isPyProgramType(d.moduleStmt.Name) || moduleType != "PROGRAM" && moduleType != "DLL" {
		return true
	}

	d.pythonSourceEntry = true
	d.pythonSourceProgram = moduleType == "PROGRAM"

	if env.is(envUSE_ARCADIA_PYTHON, strYes) {
		mainPeer := "library/python/runtime_py3/main"
		sqlitePeer := "contrib/tools/python3"

		if d.usePython2 {
			mainPeer = "library/python/runtime/main"
			sqlitePeer = "contrib/tools/python/src"
		} else if value, ok := env.lookupENV(envPYTHON3_TOOL_PEERDIR); ok {
			sqlitePeer = value
		} else if d.pythonSQLite3 {
			return false
		}

		*peers = append(*peers, internStr(mainPeer).any())

		if d.pythonSQLite3 {
			*peers = append(*peers, internV(sqlitePeer, "/Modules/_sqlite").any())
		}
	}

	return true
}

func (d *ModuleData) rootRelArcSrc(fs *Tree, modulePath, src string) string {
	if rooted, ok := moduleRootedVFS(modulePath, src); ok {
		return rooted.relString()
	}

	if fs.isFile(internStr(modulePath), src) {
		return sourceJoinClean(modulePath, src).relString()
	}

	for _, dir := range d.srcDirs {
		if dir.isSource() && fs.isFile(dir.rel(), src) {
			return sourceJoinClean(dir.relString(), src).relString()
		}
	}

	if fs.isFile(srcRootRel, src) {
		return sourceClean(src).relString()
	}

	return src
}

func (d *ModuleData) callCommandMacro(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, name STR, args []ANY, env Environment, onWarn func(Warn), platform *Platform) {
	if macro := platform.conf.alias(name); macro != nil {
		platform.conf.macroCalls(macro, UnknownStmt{Raw: name, Args: args}, env, &d.confMacroDepth, onWarn, modulePath, func(callee STR, args []ANY) {
			if !baseMacro(callee) && !dirStatement(callee) {
				d.callConfMacro(ctx, modulePath, kind, language, UnknownStmt{Name: internTokMaybeSTR(callee), Raw: callee, Args: args}, env, onWarn, platform)

				return
			}

			var scratch [1]Stmt

			stmts := appendMacroCallStmts(scratch[:0], callee, args, args, 0, func(format string, a ...any) {
				throwFmt("%s: %s: "+format, append([]any{macro.file, callee.string()}, a...)...)
			})

			markImplicitPeers(stmts)
			collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
		})
	}

	dirs := platform.conf.commandDirs(name.string(), env)

	if len(dirs.peerIDs) > 0 {
		collectStmts(ctx, modulePath, kind, language, []Stmt{&PeerdirStmt{Paths: dirs.peerIDs, Implicit: true}}, env, d, onWarn, platform)
	}

	if len(dirs.addinclANY) > 0 {
		collectStmts(ctx, modulePath, kind, language, []Stmt{splitAddInclPaths(dirs.addinclANY)}, env, d, onWarn, platform)
	}
}

func collectPySrcGroup(fs *Tree, modulePath string, v UnknownStmt, d *ModuleData, env Environment, onWarn func(Warn), group int, call func(macro STR, args []ANY)) {
	if isGoModuleType(d.unit.Type) && env.bool(envGO_PROTO) {
		return
	}

	if !collectPythonSourceEntry(d, env, &d.peerdirs) {
		reportPythonPluginTypeError(modulePath, "PY_SRCS", v.Args, onWarn)

		return
	}

	reportPythonVersion(modulePath, "PY_SRCS", env, onWarn)

	written := v.LexicalArgs

	v.Args = expandRootDeferredTokens(v.Args, env, tokenExpandPathArguments)

	if len(written) != len(v.Args) {
		written = v.Args
	}

	report := func(message string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: message})
	}

	var pyModules []STR
	var pyiModules []string

	packed := PyResourceUse{python2: d.usePython2, static: env.is(envPy3ResfsStatic, strYes), external: env.string(envExternalPyFiles) != "" || env.string(envYaIdeVenv) != "",
		payload: env.string(internEnvSTR(strPybuildNoPy)) == "" || env.string(internEnvSTR(strPybuildNoPyc)) == ""}

	topLevel := false
	mainNext := false
	cythonizePy := false
	cythonCMode := false
	cythonHeader := false
	cythonApiHeader := false
	swigCMode := false

	var namespace *ANY

	if value := env.str(envPyNamespaceValue); value != strEmpty {
		namespace = ptr(value.any())
	}

	if namespace != nil && namespace.string() == "." {
		topLevel = true
		namespace = nil
	}

	srcStart, scopeStart, argStart := len(d.pyGroupSrcs), len(d.pyGroupScopes), len(d.pyGroupArgs)
	lintPy := false
	cythonStmtStart := len(d.cythonCpp)
	pyiBefore := len(d.pyPyiResources)

	var cythonDirectives []string

	var pyxs []pyxDeclaration

	var swigs []SwigSrc

	for i := 0; i < len(v.Args); i++ {
		a := v.Args[i]

		switch a {
		case kwGLOBAL.any():
			continue
		case kwTOP_LEVEL.any():
			topLevel = true
			namespace = nil
			d.pyTopLevel = true

			continue
		case kwNAMESPACE.any():
			i++

			if i >= len(v.Args) {
				throwFmt("PY_SRCS NAMESPACE expects a value")
			}

			namespace = ptr(v.Args[i])
			topLevel = false
			d.pyNamespace = namespace

			continue
		case kwCYTHONIZE_PY.any():
			cythonizePy = true

			continue
		case kwSELECTIVE_INPUTS.any():
			d.pySrcGroups[group].Selective = true

			continue
		case kwCYTHON_CPP.any():
			cythonCMode = false
			cythonHeader = false
			cythonApiHeader = false

			continue
		case kwCYTHON_C.any():
			cythonCMode = true
			cythonHeader = false
			cythonApiHeader = false

			continue
		case strCythonCppH.any():

			cythonCMode = false
			cythonHeader = true
			cythonApiHeader = false

			continue
		case strCythonCH.any():

			cythonCMode = true
			cythonHeader = true
			cythonApiHeader = false

			continue
		case strCythonCApiH.any(), strCythonCppApiH.any():

			cythonCMode = a == strCythonCApiH.any()
			cythonHeader = true
			cythonApiHeader = true

			continue
		case kwCYTHON_DIRECTIVE.any():
			i++

			if i >= len(v.Args) {
				throwFmt("PY_SRCS CYTHON_DIRECTIVE expects a value")
			}

			cythonDirectives = append(cythonDirectives, "-X", v.Args[i].string())

			continue
		case kwSWIG_C.any():
			swigCMode = true

			continue
		case kwSWIG_CPP.any():
			swigCMode = false

			continue
		case kwMAIN.any():
			mainNext = true

			continue
		}

		literal := a.string()

		if !d.usePython2 && strings.ContainsRune(literal, '$') {
			a = internStr(expandToken(literal, env, tokenExpandArguments)).any()
		}

		src, modNameOverride, explicitModule := strings.Cut(a.string(), "=")

		if !explicitModule && strings.HasPrefix(literal, "../") {
			report(`PY_SRCS item starts with "../": ` + pyRepr(literal))
		}

		if !explicitModule && strings.HasPrefix(literal, "/") {
			report(`PY_SRCS item starts with "/": ` + pyRepr(literal))

			continue
		}

		var srcID STR

		if !explicitModule && a.vfs() == 0 && !vfsHasPrefix(src) {
			srcID = a.str()
		}

		if extIsGztproto(src) {
			if d.moduleStmt.Name != tokProtoLibrary {
				continue
			}

			if !explicitModule {
				src = strings.TrimSuffix(src, ".gztproto") + ".proto"
				srcID = 0

				if env.is(envOptimizePyProtosFlag, strYes) {
					d.peerdirs = append(d.peerdirs, strKernelGazetteerProto.any())
				}
			}
		}

		scope := PyScope{TopLevel: topLevel, Namespace: namespace}

		if explicitModule {
			scope.ModuleName = ptr(internStr(modNameOverride).any())
		}

		if mainNext {
			modName := scope.moduleName(modulePath, src)

			d.pyMain = ptr(internV(modName, ":main").any())
			d.pyMainDeclSeq = d.nextDeclSeq()

			mainNext = false
		} else if !explicitModule && d.pyMain == nil && d.moduleStmt != nil &&
			(d.moduleStmt.Name == tokPy3Program || d.moduleStmt.Name == tokPy3ProgramBin || d.pythonSourceEntry && !d.usePython2) &&
			(src == "__main__.py" || strings.HasSuffix(src, "/__main__.py")) {
			d.pyMain = ptr(pythonModuleNameSTR(modulePath, src, topLevel, namespace).any())
			d.pyMainDeclSeq = d.nextDeclSeq()
		}

		if d.unit.Tag == unitTagPy3Bin {
			continue
		}

		lintPy = lintPy || extIsPy(src)

		if strings.HasSuffix(src, ".fbs") {
			path, modName, _ := strings.Cut(literal, "=")

			if modName == "" {
				modName = pythonModuleName(modulePath, strings.TrimSuffix(path, ".fbs"), topLevel, namespace)
			}

			d.pySrcGroups[group].Fbs = append(d.pySrcGroups[group].Fbs, PyFbsSource{Path: path, Module: modName})
			d.peerdirs = append(d.peerdirs, strContribPythonFlatbuffers.any())

			continue
		}

		if extIsPyx(src) {
			modName := modNameOverride

			if modName == "" {
				modName = pythonModuleName(modulePath, src, topLevel, namespace)
			}

			pyxs = append(pyxs, pyxDeclaration{module: modName, stmt: &CythonStmt{
				Src:       src,
				CMode:     cythonCMode,
				Header:    cythonHeader,
				ApiHeader: cythonApiHeader,
			}})

			mainNext = false

			continue
		}

		if cythonizePy && extIsPy(src) {
			modName := modNameOverride

			if modName == "" {
				modName = pythonModuleName(modulePath, src, topLevel, namespace)
			}

			pyxs = append(pyxs, pyxDeclaration{module: modName, stmt: &CythonStmt{
				Src:       src,
				CMode:     cythonCMode,
				Header:    cythonHeader,
				ApiHeader: cythonApiHeader,
			}})

			mainNext = false

			continue
		}

		if extIsSwg(src) {
			modName := modNameOverride

			if modName == "" {
				modName = pythonModuleName(modulePath, strings.TrimSuffix(src, ".swg"), topLevel, namespace)
			}

			swigs = append(swigs, SwigSrc{Src: src, Module: modName, CMode: swigCMode})
			d.peerdirs = append(d.peerdirs, strContribToolsSwigLibPython.any())
			mainNext = false

			continue
		}

		if extIsPyi(src) {
			modName := modNameOverride

			if modName == "" {
				modName = pythonModuleName(modulePath, strings.TrimSuffix(src, ".pyi"), topLevel, namespace)
			}

			dest := "py/" + strings.ReplaceAll(modName, ".", "/") + ".pyi"

			pyiModules = append(pyiModules, modName)
			d.pyPyiResources = expandResourceFiles(d, d.pyPyiResources, []string{"DONT_COMPRESS", "DEST", dest, src})
			mainNext = false

			continue
		}

		if !extIsPy(src) && !extIsProto(src) && !extIsEv(src) {
			report("in PY_SRCS: unrecognized arg " + pyRepr(src))

			continue
		}

		if !d.usePython2 && scope.isMain(src) {
			report("TOP_LEVEL __main__.py is not allowed in PY3_PROGRAM")
		}

		if extIsPy(src) {
			pyModules = append(pyModules, scope.moduleNameSTR(modulePath, src))
		}

		packed.add(fs, modulePath, d, env, src, scope, explicitModule)

		if srcID == 0 {
			d.pySrcs = append(d.pySrcs, internStr(src).any())
			d.pyGroupSrcs = append(d.pyGroupSrcs, DeclaredSource{Token: internAny(src)})
		} else {
			d.pySrcs = append(d.pySrcs, srcID.any())
			d.pyGroupSrcs = append(d.pyGroupSrcs, DeclaredSource{Token: srcID.any()})
		}

		d.pyGroupScopes = append(d.pyGroupScopes, scope)

		if raw := written[i].string(); srcID != 0 && a.string() == raw {
			d.pyGroupArgs = append(d.pyGroupArgs, srcID.any())
		} else {
			raw, _, _ = strings.Cut(raw, "=")
			d.pyGroupArgs = append(d.pyGroupArgs, internStr(raw).any())
		}
	}

	if dups := duplicateSTRs(pyModules); len(dups) > 0 {
		report("Duplicate(s) is found in the PY_SRCS macro: " + pySetRepr(dups))
	}

	if packed.resources(env) {
		d.resourcePeerDeferred = true
	}

	if dups := duplicates(pyiModules); len(dups) > 0 {
		report("Duplicate(s) is found in the PY_SRCS macro: " + strings.Join(dups, ", "))
	}

	slices.SortStableFunc(pyxs, func(a, b pyxDeclaration) int { return cythonVariantBucket(a.stmt) - cythonVariantBucket(b.stmt) })

	for _, pyx := range pyxs {
		stmt := pyx.stmt
		dep := stmt.Src

		if extIsPy(stmt.Src) {
			if pxd := strings.ReplaceAll(pyx.module, ".", "/") + ".pxd"; fs.isFile(internStr(modulePath), pxd) {
				dep = pxd
			}
		}

		stmt.Seq = d.nextDeclSeq()
		stmt.Macro = cythonSourceMacros[cythonVariantBucket(stmt)]
		stmt.Applied = true

		stmt.Args = append(internAnys([]string{
			stmt.Src, dep,
			"--module-name", pyx.module,
			"--init-suffix", pythonInitSuffix(pyx.module),
			"--source-root", "${ARCADIA_ROOT}",
			"-X", "set_initial_path=" + d.rootRelArcSrc(fs, modulePath, stmt.Src),
		}), internAnys(cythonDirectives)...)

		d.cythonCpp = append(d.cythonCpp, stmt)
		call(stmt.Macro, stmt.Args)
		appendPyRegister(d, pyx.module, false)
	}

	for _, cMode := range [...]bool{true, false} {
		for _, swig := range swigs {
			if swig.CMode == cMode {
				swig.DeclSeq = d.nextDeclSeq()
				d.swigC = append(d.swigC, swig)
				appendPyRegister(d, swig.Module+"_swg", true)
			}
		}
	}

	d.pySrcGroups[group].Srcs = d.pyGroupSrcs[srcStart:len(d.pyGroupSrcs):len(d.pyGroupSrcs)]
	d.pySrcGroups[group].Scopes = d.pyGroupScopes[scopeStart:len(d.pyGroupScopes):len(d.pyGroupScopes)]
	d.pySrcGroups[group].Args = d.pyGroupArgs[argStart:len(d.pyGroupArgs):len(d.pyGroupArgs)]
	d.pySrcGroups[group].PyiStart = pyiBefore
	d.pySrcGroups[group].PyiEnd = len(d.pyPyiResources)

	if (lintPy || cythonizePy && len(d.cythonCpp) > cythonStmtStart) && d.unit.Tag != unitTagPy3Bin {
		d.collectPythonLintFiles(modulePath, group, report)

		for _, stmt := range d.cythonCpp[cythonStmtStart:] {
			stmt.Lint = d.pySrcGroups[group].Lint
		}
	}

	// onpy_srcs (build/plugins/pybuild.py) generates a SWIG module with on_swig_python and
	// then calls PY_SRCS(${ARCADIA_BUILD_ROOT}/<module dir>/<prefix>.py=<module>): the
	// generated Python file is the source of a PY_SRCS call of its own, packed apart from
	// the sources of this one.
	for _, cMode := range [...]bool{true, false} {
		for _, swig := range swigs {
			if swig.CMode != cMode {
				continue
			}

			nested := len(d.pySrcGroups)
			arg := internV("${ARCADIA_BUILD_ROOT}/", modulePath, "/", swigOutputPrefix(swig.Src, swig.Module), ".py=", swig.Module).any()

			d.pySrcGroups = append(d.pySrcGroups, PySrcGroup{
				Parent: group + 1, DeclSeq: d.pySrcGroups[group].DeclSeq,
				ResourceOffset: len(d.resources), Prio: stmtPrioSrcs,
			})
			collectPySrcGroup(fs, modulePath, UnknownStmt{Name: tokPySrcs, Raw: tokPySrcs.str(), Args: []ANY{arg}, Line: v.Line}, d, env, onWarn, nested, call)
		}
	}
}

func (s PyScope) isMain(src string) bool {
	if s.ModuleName != nil {
		return s.ModuleName.string() == "__main__"
	}

	return s.TopLevel && strings.TrimSuffix(strings.TrimSuffix(src, ".py"), ".pyx") == "__main__"
}

func pythonModuleName(modulePath, src string, topLevel bool, namespace *ANY) string {
	return pythonModuleNameSTR(modulePath, src, topLevel, namespace).string()
}

func pythonModuleNameSTR(modulePath, src string, topLevel bool, namespace *ANY) STR {
	prefix := modulePath

	if namespace != nil {
		prefix = strings.TrimSuffix(namespace.string(), ".")
	}

	if topLevel {
		prefix = ""
	}

	src = strings.TrimSuffix(strings.TrimSuffix(src, ".py"), ".pyx")

	n := len(prefix) + len(src)

	if !topLevel {
		n++
	}

	block := internTable.bytes.alloc(n)
	k := copy(block, prefix)

	if namespace == nil {
		for i := 0; i < k; i++ {
			if block[i] == '/' {
				block[i] = '.'
			}
		}
	}

	if !topLevel {
		block[k] = '.'
		k++
	}

	copy(block[k:], src)

	for i := k; i < n; i++ {
		if block[i] == '/' {
			block[i] = '.'
		}
	}

	return internBlock(block, n)
}

func pythonInitSuffix(name string) string {
	if !strings.Contains(name, ".") {
		return name
	}

	var buf [128]byte

	mangled := buf[:0]

	for rest := name; ; {
		var seg string
		var more bool

		seg, rest, more = strings.Cut(rest, ".")

		mangled = strconv.AppendInt(mangled, int64(len(seg)), 10)
		mangled = append(mangled, seg...)

		if !more {
			break
		}
	}

	return string(mangled)
}

func (d *ModuleData) addProtoInclude(paths []VFS, global bool) {
	d.protoIncludeLocal = append(d.protoIncludeLocal, paths...)

	if global {
		d.protoAddInclGlobal = append(d.protoAddInclGlobal, paths...)
	} else {
		d.protoAddIncl = append(d.protoAddIncl, paths...)
	}
}

func protoIncludeDir(rel string) VFS {
	rel = filepath.ToSlash(filepath.Clean(rel))

	if rel == "." {
		rel = ""
	}

	return source(rel)
}

func protoAddInclPaths(args []ANY) ([]VFS, VFS, bool) {
	global, withGen := false, false

	var rel string

	for _, a := range args {
		switch a {
		case kwGLOBAL.any():
			global = true
		case kwWITH_GEN.any():
			withGen = true
		default:
			rel = filepath.ToSlash(filepath.Clean(a.string()))
		}
	}

	src := protoIncludeDir(rel)
	bld := src.rel().build()

	var includes []VFS

	if withGen {
		includes = append(includes, bld)
	}

	if !src.rel().isEmpty() {
		includes = append(includes, src)
	}

	return includes, bld, global
}

func applyArchiveStmt(v UnknownStmt, d *ModuleData) {
	var (
		entry      ArchiveEntry
		inNameSlot bool
	)

	for _, aTok := range v.Args {
		a := aTok.string()

		switch {
		case inNameSlot:
			entry.Name = a
			inNameSlot = false
		case a == "NAME":
			inNameSlot = true
		case a == "DONTCOMPRESS":
			entry.DontCompress = true
		default:
			entry.Files = append(entry.Files, a)
		}
	}

	if inNameSlot {
		throwFmt("gen: ARCHIVE(NAME ...) missing value after NAME (line %d)", v.Line)
	}

	entry.DeclSeq = d.nextDeclSeq()
	d.archives = append(d.archives, entry)
}

func applyArchiveByKeysStmt(v UnknownStmt, d *ModuleData) {
	var (
		entry      ArchiveEntry
		inNameSlot bool
		inKeysSlot bool
	)

	entry.Keys = []string{}

	for _, aTok := range v.Args {
		a := aTok.string()

		switch {
		case inNameSlot:
			entry.Name = a
			inNameSlot = false
		case inKeysSlot:
			entry.Keys = []string{a}
			inKeysSlot = false
		case a == "NAME":
			inNameSlot = true
		case a == "KEYS":
			inKeysSlot = true
		case a == "DONTCOMPRESS":
			entry.DontCompress = true
		default:
			entry.Files = append(entry.Files, a)
		}
	}

	if inNameSlot {
		throwFmt("gen: ARCHIVE_BY_KEYS(NAME ...) missing value after NAME (line %d)", v.Line)
	}

	entry.DeclSeq = d.nextDeclSeq()
	d.archives = append(d.archives, entry)
}

func applyArchiveAsmStmt(v UnknownStmt, d *ModuleData) {
	var (
		entry    ArchiveAsmEntry
		seenName bool
	)

	for i := 0; i < len(v.Args); i++ {
		a := v.Args[i].string()

		switch a {
		case "NAME":
			if seenName {
				throwFmt("gen: ARCHIVE_ASM at line %d: Keyword 'NAME' appears more than once and is not an array.", v.Line)
			}

			if i+1 >= len(v.Args) || v.Args[i+1] == kwNAME.any() || v.Args[i+1] == kwDONTCOMPRESS.any() {
				throwFmt("gen: ARCHIVE_ASM(NAME ...) missing value after NAME (line %d)", v.Line)
			}

			i++
			entry.Name = v.Args[i].string()
			seenName = true
		case "DONTCOMPRESS":
			entry.DontCompress = true
		default:
			entry.Files = append(entry.Files, a)
		}
	}

	entry.DeclSeq = d.nextDeclSeq()
	d.archiveAsm = append(d.archiveAsm, entry)
}

func applyLj21ArchiveStmt(v UnknownStmt, d *ModuleData) {
	var luas []string

	for _, aTok := range v.Args {
		a := aTok.string()

		if extIsLua(a) {
			luas = append(luas, a)
		}
	}

	if len(luas) > 0 {
		d.lj21 = &Lj21Archive{Luas: luas}
	}

	raws := make([]string, len(luas))

	for i, lua := range luas {
		raws[i] = strings.TrimSuffix(lua, ".lua") + ".raw"
	}

	d.archives = append(d.archives,
		ArchiveEntry{Name: "LuaScripts.inc", DontCompress: true, Files: raws, Keys: []string{strings.Join(luas, ":")}, DeclSeq: d.nextDeclSeq()},
		ArchiveEntry{DeclSeq: d.nextDeclSeq(), Name: "LuaSources.inc", DontCompress: true, Files: append([]string(nil), luas...), Keys: []string{strings.Join(luas, ":")}},
	)
}

func isProgramModuleType(name TOK) bool {
	switch name {
	case tokProgram, tokYqlPrebuiltProgram, tokPy2Program, tokPy3Program, tokPy3ProgramBin, tokSandboxTask, tokSandboxPy3Task, tokSandboxPy23Task, tokSandboxPy233Task, tokPy3Test, tokPy2Test, tokPytestBin, tokUnittestFor, tokUnittest, tokUnittestWithCustomEntryPoint, tokYtUnittest, tokGtest, tokGBenchmark, tokYBenchmark, tokFuzz, tokBoosttest, tokBoosttestWithMain, tokGoProgram, tokGoTest, tokGoDll:
		return true
	}

	return false
}

func isPyProgramType(name TOK) bool {
	switch name {
	case tokPy2Program, tokPy2Test, tokPytestBin, tokPy3Program, tokPy3ProgramBin, tokPy3Test:
		return true
	}

	return false
}

func isYqlUdfStaticModule(name TOK) bool {
	switch name {
	case tokYqlUdf, tokYqlUdfYdb, tokYqlUdfContrib:
		return true
	}

	return false
}

func yqlUdfImplicitPeers() []string {
	return []string{
		"yql/essentials/public/udf",
		"yql/essentials/public/udf/support",
	}
}

func isPyLibraryType(name TOK) bool {
	switch name {
	case tokPy23NativeLibrary, tokPy3Library, tokPy23Library, tokPy2Library,
		tokPy2Program, tokPy3Program, tokPy2Test, tokPytestBin, tokPy3Test:
		return true
	}

	return false
}

func isPythonModuleType(name TOK) bool {
	return isPyLibraryType(name) || name == tokPy3ProgramBin || isPythonTestModule(name)
}

func isSpecializedLibraryType(name TOK) bool {
	switch name {
	case tokProtoLibrary,
		tokDll, tokSoProgram, tokDynamicLibrary:
		return true
	}

	return false
}

func buildIfEnvInto(store *EnvStore, instance ModuleInstance) Environment {
	env := instance.Platform.ifEnv.cloneInto(store)

	if instance.Path != 0 {
		env.setVFS(envCURDIR, instance.Path)
		env.setVFS(envBINDIR, instance.Path.rel().build())
		env.setVFS(envCmakeCurrentBinaryDir, instance.Path.rel().build())
		env.setStringID(envMODDIR, instance.Path.rel())
	}

	return env
}

func expandConfigVFSPaths(paths []ANY, env Environment) []VFS {
	expanded := expandStmtTokens(paths, env)
	out := make([]VFS, 0, len(expanded))

	for _, path := range expanded {
		switch path {
		case strB.any():
			out = append(out, bldRootDirVFS)

			continue
		case strS.any():
			out = append(out, srcRootDirVFS)

			continue
		}

		if v := path.vfs(); v != 0 {
			out = append(out, cleanVFS(v))

			continue
		}

		out = append(out, cleanVFS(path.str().source()))
	}

	return out
}

func addInclDirs(paths []ANY, env Environment) []VFS {
	dirs := expandConfigVFSPaths(paths, env)

	if slices.Contains(dirs, srcRootDirVFS) {
		dirs = slices.DeleteFunc(dirs, func(v VFS) bool { return v == srcRootDirVFS })
	}

	return dirs
}

func cleanVFS(v VFS) VFS {
	rel := v.sharedRel()

	if rel == "" || pathIsClean(rel) {
		return v
	}

	if v.isBuild() {
		return build(cleanRel(rel))
	}

	return source(cleanRel(rel))
}

func parseModulePathVFS(path string) VFS {
	if vfsHasPrefix(path) {
		return intern(path)
	}

	return source(path)
}

func peerdirModulePath(path ANY) STR {
	if peer := path.vfs(); peer != 0 && peer.isSource() {
		path = peer.rel().any()
	}

	if st := path.str(); st.cleanPath() {
		return st
	}

	return internStr(cleanRel(strings.Trim(path.string(), "/")))
}

func expandStmtToken(s string, env Environment) string {
	return expandToken(s, env, tokenExpandLazy)
}

type TokenExpansion uint8

func dontExpandVar(name string) bool {
	return slices.Contains(dontExpandVarNames[:], name)
}

func keepDeferredVar(name string) bool {
	switch name {
	case "BINDIR", "CURDIR", "S", "B", "MANAGED_PEERS", "MANAGED_PEERS_CLOSURE", "APPLIED_EXCLUDES", "_FMT_INDUCED_DEPS":
		return true
	}

	return strings.HasSuffix(name, resourceGlobalSuffix) || strings.HasPrefix(name, "_") && strings.HasSuffix(name, "__INCLUDE")
}

func expandToken(s string, env Environment, phase TokenExpansion) string {
	return expandTokenTracked(s, env, phase, nil)
}

func (phase TokenExpansion) policies(track *SourceTextTracker) (deref, render substPolicy) {
	deref = substPolicy{makefile: true, track: track}
	render = substPolicy{track: track}

	switch phase {
	case tokenExpandLazy:
		return deref, render
	case tokenExpandArguments:
		deref.reserved, render.reserved = keepDeferredVar, keepDeferredVar
	case tokenExpandAssignment:
		deref.reserved, render.reserved = dontExpandVar, dontExpandVar
	case tokenExpandPathArguments:
		deref.reserved, render.reserved = pathArgumentsReservedVar, pathArgumentsReservedVar
	case tokenExpandStatement:
		deref.literal = pathArgumentsReservedVar
	case tokenExpandRoots:
		deref.literal = notRootVar

		return deref, render
	}

	deref.emptyUnknown, render.emptyUnknown = true, true

	return deref, render
}

func expandTokenTracked(s string, env Environment, phase TokenExpansion, track *SourceTextTracker) string {
	return expandTokenWith(s, env, phase, track, nil)
}

func expandTokenView(s string, env Environment, phase TokenExpansion, constant *bool) string {
	return expandTokenInto(s, env, phase, nil, constant, &tokenSubstBufs)
}

func expandTokenTrackedView(s string, env Environment, phase TokenExpansion, track *SourceTextTracker) string {
	return expandTokenInto(s, env, phase, track, nil, &trackedSubstBufs)
}

func expandTokenInto(s string, env Environment, phase TokenExpansion, track *SourceTextTracker, constant *bool, bufs *[2][2][]byte) string {
	if s == "$S" {
		return "$(S)"
	}

	if s == "$B" {
		return "$(B)"
	}

	deref, render := phase.policies(track)
	derefed := substMacroDeeplyInto(s, nil, env, constant, &deref, &bufs[0])

	if phase == tokenExpandStatement || phase == tokenExpandRoots {
		return derefed
	}

	return substMacroDeeplyInto(derefed, nil, env, constant, &render, &bufs[1])
}

func expandTokenWith(s string, env Environment, phase TokenExpansion, track *SourceTextTracker, constant *bool) string {
	if s == "$S" {
		return "$(S)"
	}

	if s == "$B" {
		return "$(B)"
	}

	deref, render := phase.policies(track)
	derefed := substMacroDeeply(s, nil, env, constant, &deref)

	if phase == tokenExpandStatement || phase == tokenExpandRoots {
		return derefed
	}

	return substMacroDeeply(derefed, nil, env, constant, &render)
}

func keepDeferredOrDontExpandVar(name string) bool {
	return keepDeferredVar(name) || dontExpandVar(name)
}

func notRootVar(name string) bool {
	return !rootVar(name)
}

func pathArgumentsReservedVar(name string) bool {
	return dontExpandVar(name) || strings.HasSuffix(name, resourceGlobalSuffix)
}

func expandInFiles(files []ANY, noParse int, env Environment, evaluated bool) ([]ANY, int) {
	split := len(files) - noParse
	phase := tokenExpandLazy

	if evaluated {
		phase = tokenExpandArguments
	}

	parsed, lateText := expandSourceInputTokens(files[:split:split], env, phase)
	text := append(lateText, expandTokens(files[split:], env, false, phase)...)

	return append(parsed[:len(parsed):len(parsed)], text...), len(text)
}

func expandStmtTokens(items []ANY, env Environment) []ANY {
	return expandTokens(items, env, false, tokenExpandLazy)
}

func expandCommandTokens(items []ANY, env Environment) []ANY {
	return expandTokens(items, env, true, tokenExpandLazy)
}

func expandListPreSufArgs(items []ANY, env Environment) []ANY {
	if len(items) < 3 {
		return expandStmtTokens(items, env)
	}

	out := make([]ANY, 3, len(items))

	for i := range out {
		if st := items[i].str(); st != 0 && !strHasDollar(items[i]) && strings.IndexByte(st.string(), '\\') < 0 {
			out[i] = st.any()
		} else {
			out[i] = internStr(expandToken(items[i].string(), env, tokenExpandArguments)).any()
		}
	}

	return append(out, expandTokens(items[3:], env, false, tokenExpandArguments)...)
}

func valueWords(v STR) []ANY {
	if words, ok := valueWordsMemo[v]; ok {
		return words
	}

	words := slices.Clip(internAnys(strings.Fields(v.string())))

	valueWordsMemo[v] = words

	return words
}

func expandSingleRef(text string, env Environment, phase TokenExpansion) ([]ANY, bool) {
	if len(text) < 4 || text[0] != '$' || text[1] != '{' || text[len(text)-1] != '}' {
		return nil, false
	}

	name := text[2 : len(text)-1]

	if strings.ContainsAny(name, "${}") {
		return nil, false
	}

	switch phase {
	case tokenExpandStatement:
		if pathArgumentsReservedVar(name) {
			return nil, false
		}
	case tokenExpandRoots:
		if notRootVar(name) {
			return nil, false
		}
	}

	id := internedEnv(name)

	if id == 0 {
		return nil, false
	}

	k, v := env.s.lookup(id)

	if expansionMemo.tracing {
		expansionMemo.note(env, id)
	}

	if k != envStr && k != envInt || v != 0 && strHasDollar(v.any()) {
		return nil, false
	}

	env.recordResourceUse(id)

	if v == 0 {
		return nil, true
	}

	return valueWords(v), true
}

func expandEscapedTokens(items []ANY, env Environment, phase TokenExpansion) ([]ANY, map[ANY]bool) {
	escaped := func(item ANY) bool { return strings.Contains(item.string(), `\$`) }

	if !slices.ContainsFunc(items, escaped) {
		return expandTokens(items, env, false, phase), nil
	}

	var out []ANY

	literal := map[ANY]bool{}

	for _, item := range items {
		expanded := expandTokens([]ANY{item}, env, false, phase)

		if escaped(item) {
			for _, word := range expanded {
				literal[word] = true
			}
		}

		out = append(out, expanded...)
	}

	return out, literal
}

func expandUnescapedTokens(items []ANY, env Environment, phase TokenExpansion) []ANY {
	escaped := func(item ANY) bool { return strings.Contains(item.string(), `\$`) }

	if !slices.ContainsFunc(items, escaped) {
		return expandTokens(items, env, false, phase)
	}

	var out []ANY

	for _, item := range items {
		if escaped(item) {
			out = append(out, item)
		} else {
			out = append(out, expandTokens([]ANY{item}, env, false, phase)...)
		}
	}

	return out
}

func expandTokens(items []ANY, env Environment, command bool, phase TokenExpansion) []ANY {
	var out []ANY

	for i, item := range items {
		if !strHasDollar(item.str().any()) || !command && strExpandsToSelf[phase].has(uint32(item.str())) {
			if out != nil {
				out = append(out, item)
			}

			continue
		}

		tag := expansionTokens | uint32(phase)<<4

		if command {
			tag |= 1 << 12
		}

		key := expansionKey(uint32(item.str()), tag)

		if words, ok := expansionMemo.find(key, env); ok {
			if out == nil {
				out = append(make([]ANY, 0, len(items)+len(words)), items[:i]...)
			}

			out = append(out, words...)

			continue
		}

		text := item.string()

		if !command {
			if words, ok := expandSingleRef(text, env, phase); ok {
				if out == nil {
					out = append(make([]ANY, 0, len(items)+len(words)), items[:i]...)
				}

				out = append(out, words...)

				expansionMemo.end(key, words...)

				continue
			}
		}

		constant := true
		expanded := expandTokenView(text, env, phase, &constant)

		if !command && constant && expanded == text && !vfsHasPrefix(text) && strings.IndexFunc(text, unicode.IsSpace) < 0 {
			expansionMemo.cancel()
			strExpandsToSelf[phase].add(uint32(item.str()))

			if out != nil {
				out = append(out, item)
			}

			continue
		}

		if out == nil {
			out = append(make([]ANY, 0, len(items)+4), items[:i]...)
		}

		start := len(out)

		switch {
		case command:
			out = appendQuotedWords(out, expanded, 0)
		case expanded == text && text != "" && (item.vfs() != 0 || !vfsHasPrefix(text)) && strings.IndexFunc(text, unicode.IsSpace) < 0:
			out = append(out, item)
		default:
			for f := range strings.FieldsSeq(expanded) {
				out = append(out, internAny(f))
			}
		}

		expansionMemo.end(key, out[start:]...)
	}

	if out == nil {
		return items
	}

	return out
}

func expandStmtTokenAny(item ANY, env Environment) ANY {
	if !strHasDollar(item.str().any()) {
		return item
	}

	return internAny(expandStmtToken(item.string(), env))
}

func applyDeclareInDirs(fs *Tree, modulePath string, v UnknownStmt, env Environment, onWarn func(Warn)) {
	if len(v.Args) < 2 {
		throwFmt("gen: %s: DECLARE_IN_DIRS expects a var prefix and a pattern", modulePath)
	}

	prefix := v.Args[0].string()
	pattern := v.Args[1].string()

	var dirs, excludes []string

	srcdir := ""
	recursive := false
	section := ""

	for _, a := range v.Args[2:] {
		t := a.string()

		switch t {
		case "DIRS", "EXCLUDES", "SRCDIR":
			section = t
		case "RECURSIVE":
			recursive = true
		default:
			switch section {
			case "DIRS":
				dirs = append(dirs, t)
			case "EXCLUDES":
				excludes = append(excludes, t)
			case "SRCDIR":
				srcdir = t
			default:
				throwFmt("gen: %s: DECLARE_IN_DIRS: unexpected argument %q", modulePath, t)
			}
		}
	}

	if !validateInDirs(modulePath, pattern, srcdir, dirs, onWarn) {
		env.setString(internEnv(prefix+"_FILES"), "")

		return
	}

	sourceRoot := srcdir == srcRootDirVFS.string() || strings.HasPrefix(srcdir, srcRootDirVFS.string()+"/")

	// The tree does not change while ay runs, and the modules of a project include the same
	// fragments with the same calls: the matches are taken once for the arguments, and for
	// the directory of the module too when the directories are relative to it.
	key := strings.Join(anyStrs(v.Args[1:]), "\x00")

	if !sourceRoot {
		key += "\x00\x00" + modulePath
	}

	declared, ok := fs.declaredInDirs[key]

	if !ok {
		declared = declareInDirsFiles(fs, modulePath, pattern, srcdir, dirs, excludes, recursive, sourceRoot)

		if fs.declaredInDirs == nil {
			fs.declaredInDirs = map[string]declaredInDirs{}
		}

		fs.declaredInDirs[key] = declared
	}

	id := internEnv(prefix + "_FILES")

	env.setFromString(id, declared.value)
	env.setTextInputs(id, declared.ranges)

	env.setFromString(internEnv(prefix+"_SRCDIR"), srcdir)
}

// The files of a DECLARE_IN_DIRS joined into the value of its variable, and the range each
// takes in it.
type declaredInDirs struct {
	value  string
	ranges []SourceTextRange
}

func declareInDirsFiles(fs *Tree, modulePath, pattern, srcdir string, dirs, excludes []string, recursive, sourceRoot bool) declaredInDirs {
	matcher := newGlobMatcher("^(?:" + globSegmentRegex(pattern, true) + ")$")

	rootRel := func(dir string) string {
		switch {
		case sourceRoot:
			return path.Join(strings.TrimPrefix(strings.TrimPrefix(srcdir, srcRootDirVFS.string()), "/"), dir)
		case srcdir == "":
			return path.Clean(modulePath + "/" + dir)
		default:
			return path.Clean(modulePath + "/" + srcdir + "/" + dir)
		}
	}

	// _DECL_IN_DIR_GLOB (build/ymake.core.conf) excludes ya.make and a.yaml and puts
	// ${ARCADIA_ROOT}/**/ before every exclude of a call with SRCDIR; _LATE_GLOB takes
	// them as TExcludeMatcher::AddExcludePattern (devtools/ymake/symbols/globs.cpp) does:
	// below the source root or the module directory, ** spanning directories.
	exclBase := ""

	if srcdir != "" {
		exclBase = "${ARCADIA_ROOT}/**/"
	}

	matchers := make([]*globMatcher, 0, len(excludes)+2)

	for _, ex := range append([]string{"**/ya.make", "**/a.yaml"}, excludes...) {
		matchers = append(matchers, globExcludeMatcher(styleSourcePath(modulePath, exclBase+ex)))
	}

	var files []string

	for _, dir := range dirs {
		base := rootRel(dir)
		root := cleanRel(base)
		start := len(files)

		fs.walk(root, func(rel string, isDir bool) bool {
			if rel == root {
				return isDir
			}

			if root != base {
				rel = joinRel(base, strings.TrimPrefix(rel, root+"/"))
			}

			// TGlobPattern::ApplyRecursivePart does not enter an excluded directory.
			if isDir {
				return recursive && !globExcluded(matchers, rel, true)
			}

			dirRel, name := splitDirName(rel)

			// The matches are files of the graph (ELT_Text links), named from the source root.
			if matcher.match(name) && !globExcluded(matchers, rel, false) {
				files = append(files, srcRootDirVFS.string()+"/"+dirRel+"/"+name)
			}

			return false
		})

		// Each directory is a glob node of its own, and TYMake::SortAllEdges
		// (devtools/ymake/ymake.cpp) orders the files of a glob node by their names
		// (TNodeEdgesComparator), which the variable takes.
		slices.Sort(files[start:])
	}

	// Each match is a file of its own (TModuleBuilder::LateGlobStatement,
	// devtools/ymake/module_builder.cpp), whatever its name holds.
	ranges := make([]SourceTextRange, 0, len(files))
	offset := 0

	for _, file := range files {
		ranges = append(ranges, SourceTextRange{offset, offset + len(file)})
		offset += len(file) + 1
	}

	return declaredInDirs{value: strings.Join(files, " "), ranges: ranges}
}

func isExpandVarName(s string) bool {
	if s == "" {
		return false
	}

	for i := 0; i < len(s); i++ {
		b := s[i]

		if (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-' {
			continue
		}

		return false
	}

	return true
}

func expandScalarVarRef(s string, env Environment) string {
	return expandStmtToken(s, env)
}

func expandAssignedScalarVarRef(s string, env Environment) string {
	return expandToken(s, env, tokenExpandAssignment)
}

func expandSourceScalarVarRefSTR(s string, env Environment) STR {
	return internStr(expandSourceScalarVarRefView(s, env))
}

func expandSourceScalarVarRefID(text STR, env Environment) STR {
	key := expansionKey(uint32(text), expansionScalar)

	if words, ok := expansionMemo.find(key, env); ok {
		return words[0].str()
	}

	raw := text.string()
	view := expandSourceScalarVarRefView(raw, env)
	value := text

	if view != raw {
		value = internStr(view)
	}

	expansionMemo.end(key, value.any())

	return value
}

func expandSourceScalarVarRefView(s string, env Environment) string {
	return substMacroDeeplyInto(s, nil, env, nil, scalarVarRefPolicy, &strSubstBufs)
}

func expandSourceScalarVarRef(s string, env Environment) string {
	return expandMakeExpression(s, env, pathArgumentsReservedVar)
}

func allPySrcArgs(fs *Tree, modulePath string, v UnknownStmt) []ANY {
	dirs := []string{"."}
	noTestFiles := false
	recursive := false
	topLevel := false

	var namespace ANY

	for i := 0; i < len(v.Args); i++ {
		a := v.Args[i]

		switch a {
		case kwTOP_LEVEL.any():
			topLevel = true
		case kwNAMESPACE.any():
			i++

			if i >= len(v.Args) {
				throwFmt("ALL_PY_SRCS NAMESPACE expects a value")
			}

			namespace = v.Args[i]
		case kwRECURSIVE.any():
			recursive = true
		case kwNO_TEST_FILES.any():
			noTestFiles = true
		default:
			dirs = append(dirs, a.string())
		}
	}

	if len(dirs) > 1 {
		dirs = dirs[1:]
	}

	var files []string

	seen := make(map[string]bool)
	moduleRootRel := modulePath

	appendPyFile := func(rel string) {
		name := baseName(rel)

		if filepath.Ext(name) != ".py" && (!recursive || name != "ya.make" || rel == moduleRootRel+"/ya.make") {
			return
		}

		if noTestFiles && (strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "_test.py")) {
			return
		}

		file := strings.TrimPrefix(rel, moduleRootRel+"/")

		if !seen[file] {
			seen[file] = true
			files = append(files, file)
		}
	}

	for _, dir := range dirs {
		walkRoot := cleanRel(filepath.ToSlash(filepath.Join(moduleRootRel, dir)))
		walkRootID := internStr(walkRoot)

		if recursive {
			fs.walkDirID(walkRootID, func(rel string, id STR, isDir bool) bool {
				if id == walkRootID || isDir {
					return true
				}

				if pathDir(rel) != walkRoot {
					appendPyFile(strings.Clone(rel))
				}

				return false
			})
		}

		for _, packed := range fs.listdir(walkRootID).names {
			if packed&1 == 0 {
				appendPyFile(joinRel(walkRoot, STR(packed>>1).string()))
			}
		}
	}

	var args []ANY

	if namespace != 0 && namespace != strEmpty.any() {
		args = append(args, kwNAMESPACE.any(), namespace)
	}

	if topLevel {
		args = append(args, kwTOP_LEVEL.any())
	}

	return append(args, internAnys(files)...)
}

func peerEntryLanguage(parent ModuleInstance, d *ModuleData) Language {
	parentModuleName := d.moduleStmt.Name

	if d.usePython2 {
		return LangPy2
	}

	if isPythonModuleType(parentModuleName) && parentModuleName != tokPy23NativeLibrary || d.yqlPythonUdf {
		return LangPy
	}

	if parentModuleName == tokProtoLibrary && parent.Language == LangPy {
		return LangPy
	}

	return LangCPP
}

func (e *EmitContext) derivePeerInstance(peerPath string) ModuleInstance {
	return e.derivePeerInstanceVFS(source(peerPath))
}

func (e *EmitContext) derivePeerInstanceVFS(peerVFS VFS) ModuleInstance {
	if e.d.peerRequest == 0 {
		e.d.peerRequest = makePeerRequest(e.d)
		e.d.consumerTags = consumerPeerTags(e.d, Environment{s: &e.frame.ifEnv})
	}

	return ModuleInstance{
		Path:     peerVFS,
		Kind:     KindLib,
		Language: peerEntryLanguage(e.instance, e.d),
		Platform: e.instance.Platform,
		Demand:   e.peerDemand(),
		Peer:     e.d.peerRequest,
		PeerTags: e.d.consumerTags,
		PeerFrom: e.instance.Path,
	}
}

func hasPy2Variant(name TOK) bool {
	switch name {
	case tokPy23Library, tokPy23NativeLibrary, tokSandboxTask, tokSandboxPy23Task, tokSandboxPy233Task, tokProtoLibrary:
		return true
	}

	return false
}

func moduleExcludesTag(d *ModuleData, tag STR) bool {
	excluded, specified := d.excludeTags[tag]

	return excluded || d.onlyTags && !specified
}

func applyCompileNlg(modulePath string, v UnknownStmt, d *ModuleData) {
	opts := map[string]string{}

	var files []string

	for i := 0; i < len(v.Args); i++ {
		switch a := v.Args[i].string(); a {
		case "NLG_CONFIG", "TRANSLATIONS_JSON", "PROTO_REGISTRY", "JAVA_PACKAGE_NAME":
			i++
			opts[a] = v.Args[i].string()
		default:
			files = append(files, a)
		}
	}

	str := func(s string) ANY { return internStr(s).any() }
	args := []ANY{str("compile-cpp")}

	if d.setVars.get(strCOMPILE_NLG_EMPTY_CPP) == strYes {
		args = append(args, str("--empty-cpp"))
	}

	args = append(args, str("--import-dir"), strS.any(), str("--out-dir"), strB.any(), str("--include-prefix"), str(modulePath))

	var ins []ANY

	for _, o := range [...][2]string{{"NLG_CONFIG", "--nlg-config-json"}, {"TRANSLATIONS_JSON", "--translations-json"}, {"PROTO_REGISTRY", "--proto-registry"}} {
		if f := opts[o[0]]; f != "" {
			args = append(args, str(o[1]), str(f))
			ins = append(ins, str(f))
		}
	}

	noAuto := []ANY{str("localizable_phrases.pb.txt"), str("tmacros.pb.txt"), str("nlg_renderer_factory.cpp"), str("nlg_renderer_factory.h"),
		str("register.cpp"), str("translations.cpp"), str("translations.h")}

	for _, suf := range []string{".cpp", ".h", ".pb.txt"} {
		for _, f := range files {
			noAuto = append(noAuto, str(f+suf))
		}
	}

	for _, f := range files {
		args = append(args, str(f))
		ins = append(ins, str(f))
	}

	d.runPrograms = append(d.runPrograms, &RunProgramStmt{
		ToolPath:       str("alice/nlg/tools/codegen"),
		Args:           args,
		INFiles:        ins,
		OUTFiles:       []ANY{str("dummy.h"), str("dummy.cpp")},
		OUTNoAutoFiles: noAuto,
		Line:           v.Line,
		DeclSeq:        d.nextDeclSeq(),
	})

	d.peerdirs = append(d.peerdirs, str("alice/nlg/library/nlg_project_runtime"))

	for _, f := range append([]string{"nlg_renderer_factory.cpp", "translations.cpp"}, files...) {
		if strings.HasSuffix(f, ".nlg") {
			f += ".cpp"
		}

		d.srcs = append(d.srcs, SrcMeta{Source: str(f), Prio: stmtPrioSrcs, Seq: d.nextDeclSeq()})
	}

	d.srcs = append(d.srcs, SrcMeta{Source: str("register.cpp"), Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), Global: true})
}

func appendCompilerFlags(args []ANY, env Environment, name string, allGlobal bool, global, own []ANY, uses *CompilerFlagResourceUses, export func([]ANY) bool) ([]ANY, []ANY) {
	if slices.IndexFunc(args, func(arg ANY) bool { return !literalCompilerFlag(arg) }) < 0 {
		return appendLiteralCompilerFlags(args, env, name, allGlobal, global, own, export)
	}

	var values []string
	var ids []ANY

	for _, arg := range args {
		value := arg.string()

		if strings.ContainsRune(value, '$') {
			words := strings.Split(expandMakeExpression(value, env, func(key string) bool {
				return keepDeferredVar(key) || key == "ARCADIA_ROOT" || key == "ARCADIA_BUILD_ROOT"
			}), " ")

			for _, word := range words {
				if word != "" {
					values = append(values, word)
					ids = append(ids, internAny(word))
				}
			}
		} else {
			values = append(values, value)
			ids = append(ids, arg)
		}
	}

	for i, value := range values {
		if value == "&&" || value == ";" {
			values[i] = `${quo:"` + value + `"}`
			ids[i] = internAny(values[i])
		}
	}

	bound := make([]string, len(values))

	for i, value := range values {
		bound[i] = value

		if allGlobal {
			bound[i] = "GLOBAL " + bound[i]
		}
	}

	body, origins := compilerFlagForwardingWithoutRoots(name+" "+strings.Join(bound, " "), env, map[string][]ANY{"Flags": ids})
	words := sourceWordSpans(body, func(r rune) bool { return r == ' ' })

	var globalValues, ownValues []string

	nextGlobal := false

	for _, span := range words[1:] {
		word := body[span.Start:span.End]

		if word == "GLOBAL" {
			nextGlobal = true

			continue
		}

		arg := internStr(compilerFlagRootValue(word, env)).any()

		if nextGlobal {
			global = append(global, arg)
			globalValues = append(globalValues, word)
			uses.Global = resourceKeyUnion(uses.Global, compilerFlagWordResources(origins, span))
		} else {
			own = append(own, arg)
			ownValues = append(ownValues, word)
			uses.Private = resourceKeyUnion(uses.Private, compilerFlagWordResources(origins, span))
		}

		nextGlobal = false
	}

	if len(ownValues) > 0 {
		appendMacroEnv(env, name, strings.Join(ownValues, " "))
	}

	if len(globalValues) == 0 {
		return global, own
	}

	if !export(global[len(global)-len(globalValues):]) {
		return global[:len(global)-len(globalValues)], own
	}

	appendMacroEnv(env, name+"_GLOBAL", strings.Join(globalValues, " "))

	return global, own
}

func compilerFlagRootValue(value string, env Environment) string {
	var roots [4]confMacroBinding

	for i, root := range [...]ENV{envARCADIA_ROOT, envARCADIA_BUILD_ROOT, envCURDIR, envBINDIR} {
		roots[i] = confMacroBinding{name: root.str(), values: []ANY{env.lookupANY(root)}, bound: true}
	}

	return substMacroDeeply(value, roots[:], Environment{}, nil, &substPolicy{})
}

type SetVars struct {
	vals    map[STR]STR
	appends map[STR]setVarChain
	parts   []setVarPart
}

type setVarChain struct {
	head, tail int32
}

type setVarPart struct {
	part ANY
	next int32
}

func (v *SetVars) len() int {
	return len(v.vals)
}

func (v *SetVars) has(k STR) bool {
	_, ok := v.vals[k]

	return ok
}

func (v *SetVars) get(k STR) STR {
	if v == nil {
		return 0
	}

	if chain, ok := v.appends[k]; ok {
		var buf [256]byte

		b := append(buf[:0], v.vals[k].string()...)

		for i := chain.head; i >= 0; i = v.parts[i].next {
			b = appendANYText(append(b, ' '), v.parts[i].part)
		}

		v.vals[k] = internBytes(b)

		delete(v.appends, k)
	}

	return v.vals[k]
}

func (v *SetVars) set(k, val STR) {
	if v.vals == nil {
		v.vals = map[STR]STR{}
	}

	if len(v.appends) != 0 {
		delete(v.appends, k)
	}

	v.vals[k] = val
}

func (v *SetVars) append(k STR, args []ANY) {
	if len(args) == 0 {
		args = emptyAppendArgs
	}

	if v.vals[k] == 0 {
		v.set(k, joinAnysSTR(args, " "))

		return
	}

	if v.appends == nil {
		v.appends = map[STR]setVarChain{}
	}

	chain, ok := v.appends[k]

	for _, a := range args {
		i := int32(len(v.parts))

		v.parts = append(v.parts, setVarPart{part: a, next: -1})

		if ok {
			v.parts[chain.tail].next = i
			chain.tail = i
		} else {
			chain, ok = setVarChain{head: i, tail: i}, true
		}
	}

	v.appends[k] = chain
}

func (d *ModuleData) protoNamespaceString() string {
	if d.protoNamespace == nil {
		return ""
	}

	return d.protoNamespace.string()
}

func (d *ModuleData) multimoduleTagsAllowed(env Environment) bool {
	switch {
	case d.multimodule != 0, d.confModule != nil && d.confModule.owner != 0:
		return true
	case d.moduleStmt == nil:
		return false
	}

	return d.moduleStmt.Name == tokProtoLibrary || env.bool(envGO_PROTO) || multimoduleShapes[multimoduleOwner(d.moduleStmt)] != nil
}

func (ctx *GenCtx) unreadableSourceDir(modulePath string, sources []ANY, onWarn func(Warn)) bool {
	osfs := ctx.fs

	for _, src := range sources {
		if src.vfs() != 0 {
			continue
		}

		text := src.string()
		slash := strings.LastIndexByte(text, '/')

		if slash <= 0 || text[:slash] == ctx.lastSrcDir[1] && modulePath == ctx.lastSrcDir[0] || !pathIsClean(text) {
			continue
		}

		ctx.lastSrcDir = [2]string{modulePath, text[:slash]}

		dirID := internJoined(modulePath, text[:slash])

		if ctx.fs.listdir(dirID); len(osfs.unreadableDirs) == 0 {
			continue
		}

		dir := dirID.string()
		errno := osfs.unreadableDirs[dir]

		if errno == 0 {
			continue
		}

		reason := errno.Error()

		reason = strings.ToUpper(reason[:1]) + reason[1:]

		where := makeFileWhere(modulePath)

		onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "Cannot read source directory $S/" + dir + ": Can't read directory content: (Error " + strconv.Itoa(int(errno)) + ": " + reason + ") devtools/ymake/symbols/readdir.cpp:61: Can't open directory '" + ctx.fs.root() + "/" + dir + "' by opendir() (" + strconv.Itoa(int(errno)) + ")"})
		onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "SRCS(" + strings.Join(anyStrs(sources), " ") + ") was not processed properly: Readdir errors make graph unreliable. Skip SRCS"})

		return true
	}

	return false
}

func assertNoYaMake(modulePath string, args []string, onWarn func(Warn)) {
	files, msg := args, "prohibited from recursive glob match"

	if i := slices.Index(args, "MSG"); i >= 0 {
		files, msg = args[:i], strings.Join(args[i+1:], " ")
	}

	for _, file := range files {
		if strings.HasSuffix(file, "ya.make") {
			if rel, ok := strings.CutPrefix(file, "$(S)/"); ok {
				file = "${ARCADIA_ROOT}/" + rel
			} else if rel, ok := strings.CutPrefix(file, "$(B)/"); ok {
				file = "${ARCADIA_BUILD_ROOT}/" + rel
			}

			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "unexpected ya.make: '[[imp]]" + file + "[[rst]]' - " + msg})

			return
		}
	}
}

func (ctx *GenCtx) scopeOnlyVariables(modulePath string, s Stmt, onWarn func(Warn)) {
	var args []ANY

	switch v := s.(type) {
	case *UnknownStmt:
		args = v.Args
	case *SetStmt:
		args = []ANY{v.Value.any()}
	default:
		return
	}

	for _, arg := range args {
		text := arg.string()

		if strings.IndexByte(text, '$') < 0 {
			continue
		}

		for _, name := range ctx.scopeOnly {
			if strings.Contains(text, "${"+name+"}") || strings.Contains(text, "$"+name) {
				onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "Cannot use variable " + name + " outside of a module"})
			}
		}
	}
}

// SUPPRESSIONS (build/plugins/suppressions.py): under a sanitizer whose runtime reads
// suppressions the listed files become GLOBAL sources of the module, and a name other than
// the four the sanitizers know is a configuration error.
func suppressionStmts(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, args []ANY, env Environment, d *ModuleData, onWarn func(Warn), platform *Platform) {
	switch env.string(envSANITIZER_TYPE) {
	case "leak", "address", "thread", "undefined":
	default:
		return
	}

	for _, arg := range args {
		switch path.Base(arg.string()) {
		case "asan.supp", "tsan.supp", "lsan.supp", "ubsan.supp":
		default:
			onWarn(Warn{
				Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath),
				Error: "Invalid suppression filename: " + arg.string() + " (any of the following is expected: ('asan.supp', 'tsan.supp', 'lsan.supp', 'ubsan.supp'))",
			})

			return
		}
	}

	collectStmts(ctx, modulePath, kind, language, []Stmt{&GlobalSrcsStmt{Sources: args}}, env, d, onWarn, platform)
}

// SET_APPEND evaluates its value with EvalExpr (TEvalContext::SetStatement,
// devtools/ymake/lang/eval_context.cpp), and Expand (devtools/ymake/lang/expansion.rl6)
// emits the character after a backslash as it is: an escaped reference such as the
// \$_SDC_PCH_MODULE_INPUT that GEN_PCH_FILE of build/internal/conf/project_specific/sdc/sdc.conf
// appends to _LD_LINK_LIB_EXTRA_INPUT stays the reference $_SDC_PCH_MODULE_INPUT, which the
// command that reads the variable expands. The other words are expanded as before.
func keepEscapedReferences(args []ANY, expand func([]ANY) []ANY) []ANY {
	escaped := func(arg ANY) bool { return strings.HasPrefix(arg.string(), `\$`) }

	if !slices.ContainsFunc(args, escaped) {
		return expand(args)
	}

	var out, run []ANY

	flush := func() {
		if len(run) > 0 {
			out = append(out, expand(run)...)
			run = nil
		}
	}

	for _, arg := range args {
		if escaped(arg) {
			flush()
			out = append(out, internStr(arg.string()[1:]).any())
		} else {
			run = append(run, arg)
		}
	}

	flush()

	return out
}
