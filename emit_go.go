package main

import (
	"path"
	"slices"
	"strings"
)

var (
	goKV                  = KV{P: pkGO, PC: pcLightRed, ShowOut: true}
	goToolKV              = KV{P: pkGoTool, PC: pcLightBlue, ShowOut: true}
	goLdKV                = KV{P: pkLD, PC: pcLightRed, ShowOut: true}
	goVcsEnv              = envVarsVCS
	strGoToolsRoot        = internV("$(B)/resources/", "GO_TOOLS")
	strGoAsmTool          = internV("$(B)/resources/", "GO_TOOLS", "/pkg/tool/linux_amd64/asm")
	strGoCgoTool          = internV("$(B)/resources/", "GO_TOOLS", "/pkg/tool/linux_amd64/cgo")
	strGoToolsPkgInclude  = internV("$(B)/resources/", "GO_TOOLS", "/pkg/include")
	strGoToolScript       = internV("$(S)/", "build/scripts/go_tool.py")
	strGoVcsInfoScript    = internV("$(S)/", "build/scripts/vcs_info.py")
	strGoVcsJson          = bldVcsJson.any()
	goToolCmdFlags        = goToolCmdFlagsChunk(false)
	goToolCmdFlagsPic     = goToolCmdFlagsChunk(true)
	goToolCmdPeers        = []STR{internStr("++peers")}
	goToolCmdEnd          = []ANY{strYaEndCommandFile.any()}
	goExeCmdExtld         = []ANY{internStr("++extld").any(), strClang.any(), internStr("++extldflags").any()}
	goToolCmdVet          = goToolCmdVetChunk("source=/-S;build=/-B;tools=/-T")
	goToolCmdVetRelative  = goToolCmdVetChunk("source=;build=;tools=")
	goSymabisHead         = goSymabisHeadChunk("$(S)=>/-S;$(B)=>/-B;$(TOOL_ROOT)=>/-T")
	goSymabisHeadRelative = goSymabisHeadChunk("$(S)=>;$(B)=>;$(TOOL_ROOT)=>")
	strGoArcPrefix        = internStr(goArcPrefix)
)

var goToolScriptInputsChunk = []VFS{
	source("build/scripts/go_tool.py"),
	buildScriptsProcessCommandFilesPy,
	source("build/scripts/process_whole_archive_option.py"),
}

var goToolCmdMid = []ANY{
	internStr("++toolchain-root").any(), strGoToolsRoot.any(),
	internStr("++host-os").any(), strLinux.any(),
	internStr("++host-arch").any(), strAmd64.any(),
	internStr("++targ-os").any(), strLinux.any(),
	internStr("++targ-arch").any(), strAmd64.any(),
	internStr("++output").any(),
}

var goExeCmdLinkFlags = []ANY{
	strLinkFlags.any(),
	strLinkmodeExternal.any(),
	strCgoSrcs.any(),
}

var goExeCmdVcs = []ANY{
	internStr("++ld_plugins").any(),
	internStr("++vcs").any(),
}

var goExtldWholeArchive = []ANY{
	internStr("-Wl,--whole-archive").any(),
	internStr("-Wl,--no-whole-archive").any(),
	internStr("--cgo-peers").any(),
}

var goSymabisDefs = []ANY{
	strI.any(), strGoToolsPkgInclude.any(),
	strD2.any(), internStr("GOOS_linux").any(),
	strD2.any(), internStr("GOARCH_amd64").any(),
	strP2.any(),
}

const (
	goConfRel       = "build/conf/go.conf"
	ldConfRel       = "build/conf/linkers/ld.conf"
	mergeSdcmetaRel = "build/internal/scripts/merge_sdcmeta.py"
	goArcPrefix     = "a.yandex-team.ru/"
	goVendorPrefix  = "vendor"
)

func goToolCmdVetChunk(debugRootMap string) []ANY {
	return []ANY{
		strDebugRootMap.any(), internStr(debugRootMap).any(),
		strToolsRoot.any(), strToolRoot.any(),
		strSrcs.any(),
	}
}

type GoVet struct {
	args    []ANY
	inputs  []VFS
	outputs []VFS
	builds  []VFS
	tools   []NodeRef
	check   bool
}

func (e *EmitContext) goVet() *GoVet {
	if e.goVetted != nil {
		return e.goVetted
	}

	env := Environment{s: &e.frame.ifEnv}
	lint := goNeedLint(e.instance.Path)

	if !lint {
		env.setString(envGoVetLintConfigs, "")
	}

	ev := e.ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.auto = false

		e.ctx.cmdEvals = append(e.ctx.cmdEvals, ev)
	}()

	ev.start(e.ctx, e, e.d.moduleStmt.Name.str())

	ev.auto = true
	ev.render(e.ctx.cmdFragment(strGoVetOutput).script)

	vet := &GoVet{check: lint && ymakeTrue(env.string(envGoVetAddCheck))}

	for _, cmd := range ev.cmds {
		for _, chunk := range cmd.CmdArgs {
			vet.args = append(vet.args, chunk...)
		}
	}

	for _, input := range ev.inputs {
		vet.inputs = append(vet.inputs, input.path)

		if input.path.isBuild() {
			vet.builds = append(vet.builds, input.path)
		}
	}

	for _, output := range ev.outputs {
		vet.outputs = append(vet.outputs, output.path)
	}

	// A ${tool:...} of $GO_VET_OUTPUT, such as a GO_VET_TOOL the configuration sets, is a
	// tool of the command like any other: its binary is an input and its node a dependency.
	for _, tool := range ev.tools {
		vet.tools = append(vet.tools, tool.ref)
		vet.inputs = append(vet.inputs, tool.binary)
	}

	e.goVetted = vet

	return vet
}

func goSymabisHeadChunk(trimpath string) []ANY {
	return []ANY{
		strGoAsmTool.any(),
		strTrimpath.any(),
		internStr(trimpath).any(),
	}
}

func (e *EmitContext) goToolCmdVetFor() []ANY {
	if (Environment{s: &e.frame.ifEnv}).bool(envGoDebugPathRelative) {
		return goToolCmdVetRelative
	}

	return goToolCmdVet
}

func (e *EmitContext) goSymabisHeadFor() []ANY {
	if (Environment{s: &e.frame.ifEnv}).bool(envGoDebugPathRelative) {
		return goSymabisHeadRelative
	}

	return goSymabisHead
}

type GoStd struct {
	Version         string
	Prefix          string
	Runtime         VFS
	AsmIncludeDirs  []VFS
	HeadLib         []ANY
	HeadExe         []ANY
	HeadTest        []ANY
	HeadDll         []ANY
	RuntimeCgo      STR
	CoverageCfile   STR
	RuntimeCoverage STR
	Bytes           STR
	Strconv         STR
	ProtobufImports []STR
}

func confGoStdVersion(fs *Tree, parsers *IncludeParserManager) string {
	if !fs.isFile(srcRootRel, goConfRel) {
		return ""
	}

	for _, stmt := range parsers.confFile(goConfRel).stmts {
		if stmt.name == envGOSTD_VERSION && stmt.branch == 0 && stmt.op == confSet {
			return stmt.value
		}
	}

	return ""
}

func newGoStd(version string) *GoStd {
	g := &GoStd{Version: version, Prefix: "contrib/go/_std_" + version + "/src"}

	if version == "" {
		g.Prefix = "__unsupported_go_std_library_version_[]__"
	}

	g.Runtime = source(g.Prefix + "/runtime")
	g.RuntimeCgo = internStr(g.Prefix + "/runtime/cgo")
	g.CoverageCfile = internStr(g.Prefix + "/internal/coverage/cfile")
	g.RuntimeCoverage = internStr(g.Prefix + "/runtime/coverage")
	g.Bytes = internStr(g.Prefix + "/bytes")
	g.Strconv = internStr(g.Prefix + "/strconv")

	for _, imp := range goProtobufImports(g) {
		g.ProtobufImports = append(g.ProtobufImports, internStr(imp))
	}

	g.AsmIncludeDirs = []VFS{g.Runtime, goFakeIncludeVFS, contribLibsLinuxHeaders, contribLibsLinuxHeadersNf}
	g.HeadLib = g.toolCmdHead("lib")
	g.HeadExe = g.toolCmdHead("exe")
	g.HeadTest = g.toolCmdHead("test")
	g.HeadDll = g.toolCmdHead("dll")

	if ownershipOn {
		registerOwnedSlice(g.AsmIncludeDirs)
		registerOwnedSlice(g.HeadLib)
		registerOwnedSlice(g.HeadExe)
		registerOwnedSlice(g.HeadTest)
		registerOwnedSlice(g.HeadDll)
	}

	return g
}

func (g *GoStd) toolCmdHead(mode string) []ANY {
	return []ANY{
		wrapccPython3STR.any(),
		strGoToolScript.any(),
		strYaStartCommandFile.any(),
		strMode.any(), internStr(mode).any(),
		strStdLibPrefix.any(), internStr(g.Prefix + "/").any(),
		strArcProjectPrefix.any(), strGoArcPrefix.any(),
		strGoversion.any(), internStr(g.Version).any(),
		strLang2.any(),
		strSourceRoot.any(), strS.any(),
		strBuildRoot.any(), strB.any(),
		strOutputRoot.any(),
	}
}

func goToolCmdFlagsChunk(pic bool) []ANY {
	out := []ANY{strAsmFlags.any()}

	if pic {
		out = append(out, strShared.any())
	}

	out = append(out, strCompileFlags.any())

	if pic {
		out = append(out, strShared.any())
	}

	return out
}

func isGoModuleType(name TOK) bool {
	return name == tokGoLibrary || isGoExeModuleType(name)
}

func goSrcsExtensionSupported(ext string) bool {
	switch ext {
	case ".c", ".cc", ".cpp", ".cxx", ".C", ".S", ".ev", ".fbs", ".go", ".in", ".proto", ".s", ".syso":
		return true
	}

	return false
}

func isGoExeModuleType(name TOK) bool {
	return name == tokGoProgram || name == tokGoTest || name == tokGoDll
}

func (g *GoStd) importPath(dir string) string {
	if rest, ok := strings.CutPrefix(dir, g.Prefix+"/"); ok {
		return rest
	}

	if rest, ok := strings.CutPrefix(dir, goVendorPrefix+"/"); ok {
		return rest
	}

	return goArcPrefix + dir
}

type goImportKey struct {
	std   *GoStd
	imp   STR
	inStd bool
	inCmd bool
}

func goImportDir(ctx *GenCtx, std *GoStd, inStd, inCmd bool, impID STR) STR {
	key := goImportKey{std: std, imp: impID, inStd: inStd, inCmd: inCmd}

	if dir, ok := ctx.goImportDirs[key]; ok {
		return dir
	}

	var dir STR

	if imp := impID.string(); imp != "unsafe" && imp != "C" {
		dir = internStr(goImportPath(std.Prefix, inStd, inCmd, imp))
	}

	ctx.goImportDirs[key] = dir

	return dir
}

func goImportPath(stdPrefix string, inStd, inCmd bool, imp string) string {
	slash := strings.IndexByte(imp, '/')
	dot := strings.IndexByte(imp, '.')

	if slash >= 0 {
		dot = strings.LastIndexByte(imp[:slash], '.')
	}

	switch {
	case dot < 0 && slash >= 0 && strings.HasPrefix(imp, "golang_org/"):
		return stdPrefix + "/vendor/" + imp
	case dot < 0:
		return stdPrefix + "/" + imp
	case strings.HasPrefix(imp, goArcPrefix):
		return imp[len(goArcPrefix):]
	case inCmd:
		return stdPrefix + "/cmd/vendor/" + imp
	case inStd:
		return stdPrefix + "/vendor/" + imp
	}

	return goVendorPrefix + "/" + imp
}

func applyGoImplicitPeerdirs(ctx *GenCtx, instance ModuleInstance, d *ModuleData) {
	dir := instance.Path.relString()
	dirID := instance.Path.rel()
	std := instance.Platform.Go
	inStd := strings.HasPrefix(dir, std.Prefix+"/")
	inCmd := strings.HasPrefix(dir, std.Prefix+"/cmd/")

	addPeer := func(p STR) {
		if p == 0 || p == dirID || slices.Contains(d.peerdirs, p.any()) {
			return
		}

		d.peerdirs = append(d.peerdirs, p.any())
	}

	if isGoExeModuleType(d.moduleStmt.Name) {
		user := slices.Clone(d.peerdirs[d.startPeers:])

		d.peerdirs = d.peerdirs[:d.startPeers]

		addPeer(std.RuntimeCgo)

		if d.moduleStmt.Name == tokGoTest {
			addPeer(std.CoverageCfile)
			addPeer(std.RuntimeCoverage)
		}

		for _, p := range user {
			if !slices.Contains(d.peerdirs, p) {
				d.peerdirs = append(d.peerdirs, p)
			}
		}
	}

	if d.hasFbs {
		addPeer(std.Bytes)
		addPeer(std.Strconv)
		addPeer(strVendorGithubComGoogleFlatbuffersGo)
	}

	if goModuleHasProtos(d) {
		for _, p := range std.ProtobufImports {
			addPeer(p)
		}
	}

	for _, p := range d.goPluginPeers {
		addPeer(p.str())
	}

	if len(d.cgoSrcs) > 0 {
		addPeer(strBuildInternalPlatformClangToolchainInfo)
		addPeer(strBuildPlatformLld)
		addPeer(std.RuntimeCgo)
	}

	addImports := func(src ANY) {
		path := src.vfs()

		if path == 0 {
			path = resolveSourceANY(ctx, instance, src, d.srcDirs).Path
		}

		if path.isBuild() {
			return
		}

		for _, imp := range ctx.parsers.sourceParsedBuckets(path, nil)[parsedIncludesGoImports] {
			if id := goImportDir(ctx, std, inStd, inCmd, imp.target.str()); id != 0 && instance.Platform.allowPeer(dirID, id, ctx.onWarn) {
				addPeer(id)
			}
		}
	}

	for _, program := range d.runPrograms {
		for _, input := range program.INFiles[:len(program.INFiles)-program.INNoParse] {
			if srcExtClassOf(input) == srcExtGo {
				addImports(input)
			}
		}
	}

	for _, statement := range d.goCodegens {
		for _, input := range statement.files {
			if srcExtClassOf(input) == srcExtGo {
				addImports(input)
			}
		}
	}

	for _, src := range d.cgoSrcs {
		addImports(src)
	}

	for _, meta := range d.srcs {
		if meta.Global || meta.Compile.Variant != 0 {
			continue
		}

		if srcExtClassOf(meta.Source) == srcExtGo {
			addImports(meta.Source)
		}
	}

	for _, srcs := range [][]ANY{d.goTestSrcs, d.goXTestSrcs} {
		for _, src := range srcs {
			addImports(src)
		}
	}

	goIncl := make([]VFS, 0, 3)

	goIncl = append(goIncl, std.Runtime)

	hasDotS := false

	for _, meta := range d.srcs {
		if meta.Global || meta.Compile.Variant != 0 {
			continue
		}

		src := meta.Source

		if strings.HasSuffix(src.string(), ".s") {
			hasDotS = true

			break
		}
	}

	if hasDotS {
		goIncl = append(goIncl, goFakeIncludeVFS)
	}

	if goModuleUsesCgoC(d) {
		if forDir := d.setVars.get(strGO_TEST_IMPORT_PATH); d.moduleStmt.Name == tokGoTest && forDir != 0 {
			d.addIncl = append(d.addIncl, source(forDir.string()))
		}

		d.addIncl = append(d.addIncl, instance.Path)
	}

	d.addIncl = append(goIncl, d.addIncl...)

	cgoFlags := goCgoCFlags(d)

	for i := range d.srcs {
		meta := &d.srcs[i]

		if meta.Global || meta.Compile.Variant != 0 {
			continue
		}

		ext := path.Ext(meta.Source.string())

		if ext == ".S" || slices.Contains(goCgoExportExts, ext) {
			meta.Compile.CFlags = concat(meta.Compile.CFlags, cgoFlags)
		}
	}
}

type GoSrcsResult struct {
	AutoFiles   []VFS
	AutoSeqs    []int
	GoFiles     []VFS
	AsmFiles    []VFS
	AsmInclSrcs []VFS
	SymabisRef  NodeRef
	SymabisOut  VFS
}

func (e *EmitContext) collectGoAutoSource(out VFS, seq int) {
	if e.goRes == nil {
		e.goRes = &GoSrcsResult{}
	}

	r := e.goRes
	i := len(r.AutoSeqs)

	seq &= declSeqText

	for i > 0 && r.AutoSeqs[i-1] > seq {
		i--
	}

	r.AutoFiles = slices.Insert(r.AutoFiles, i, out)
	r.AutoSeqs = slices.Insert(r.AutoSeqs, i, seq)
}

func (e *EmitContext) collectGoSource(meta SrcMeta, asm bool) {
	if e.goRes == nil {
		e.goRes = &GoSrcsResult{}
	}

	src := e.sourceForEmission(meta)

	if asm {
		e.goRes.AsmFiles = append(e.goRes.AsmFiles, src)
	} else {
		e.goRes.GoFiles = append(e.goRes.GoFiles, src)
	}
}

func (e *EmitContext) goInclSplitArgs() []ANY {
	na := e.ctx.na
	joined := e.goCgoIncludeArgs()
	block := na.anys.alloc(2 * len(joined))
	k := 0
	dashI := strI.any()

	for _, a := range joined {
		block[k] = dashI
		block[k+1] = internStr(strings.TrimPrefix(a.string(), "-I")).any()
		k += 2
	}

	na.anys.commit(k)

	return block[:k:k]
}

func (e *EmitContext) flushGoSrcs() {
	if e.goRes == nil || len(e.goRes.AsmFiles) == 0 {
		return
	}

	ctx, instance := e.ctx, e.instance
	na := ctx.na
	dir := instance.Path.relString()
	out := build(dir, "/gen.symabis")
	asm := e.goAsmFlags()
	tail := na.anys.alloc(4 + len(asm) + len(e.goRes.AsmFiles))
	nt := 0
	push := func(x STR) { tail[nt] = x.any(); nt++ }

	// gobuild.py passes FLAGS -p get_import_path(unit) to _GO_COMPILE_SYMABIS: "main" for a
	// main package, else the import path of the module without a trailing /gotest; the flags of
	// $GO_ASM_FLAGS_VALUE follow.
	push(internStr(e.goImportPath()))

	for _, flag := range asm {
		push(internStr(flag))
	}

	push(strGensymabis)
	push(argDashO.str())

	tail[nt] = out.any()
	nt++

	for _, src := range e.goRes.AsmFiles {
		tail[nt] = src.any()
		nt++
	}

	na.anys.commit(nt)

	e.goRes.AsmInclSrcs = e.goAsmIncludeSrcs()

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(e.goSymabisHeadFor(), e.goInclSplitArgs(), goSymabisDefs, tail[:nt:nt]), Env: goVcsEnv}),
		Env:  goVcsEnv, Inputs: na.rootInputList(na.vfsList(e.goRes.AsmFiles...), e.goRes.AsmInclSrcs), KV: &goToolKV,
		Outputs:   na.vfsList(out),
		Resources: goToolResources(na, e.peers.ResourceGlobals)},
	}

	e.goRes.SymabisRef = e.emitNode(node)
	e.goRes.SymabisOut = out
}

func (e *EmitContext) goAsmIncludeSrcs() []VFS {
	ctx := e.ctx
	na := ctx.na

	var out []VFS

	bound := 0
	cvs := e.cvScratch[:0]

	for _, src := range e.goRes.AsmFiles {
		cv := e.scanner.walkClosure(src, e.d.scanCtx, scanDomainGoAsm)

		cvs = append(cvs, cv)
		bound += cv.len()
	}

	e.cvScratch = retainMaxLen(e.cvScratch, cvs)

	dedupers.with(func(deduper *DeDuper) {
		for _, src := range e.goRes.AsmFiles {
			deduper.add(src.strID())
		}

		block := na.vfs.alloc(bound)
		k := 0

		for _, cv := range cvs {
			cv.each(func(p VFS) {
				if p.isSource() && deduper.add(p.strID()) {
					block[k] = p
					k++
				}
			})
		}

		na.vfs.commit(k)
		out = block[:k:k]
	})

	return out
}

func goToolResources(na *NodeArenas, decls []ResourceDecl) []STR {
	block := na.strs.alloc(len(decls))

	for i, d := range decls {
		block[i] = d.Name
	}

	na.strs.commit(len(decls))

	return block[:len(decls):len(decls)]
}

func goToolPathEnv(tc ModuleToolchain) STR {
	clangBin := strings.TrimSuffix(tc.CC.string(), "/clang")

	return internV(clangBin, ":", "$(B)/resources/", resourcePatternOSSDKRoot, "/usr/bin")
}

func goCmdEnv(ctx *GenCtx, p *Platform, tc ModuleToolchain) EnvVars {
	path := goToolPathEnv(tc)
	key := [2]STR{path, p.MultiarchLibPathSTR}

	if env, ok := ctx.goEnvMemo[key]; ok {
		return env
	}

	env := EnvVars{
		{Name: envARCADIA_ROOT_DISTBUILD, Value: strS.any()},
		{Name: envCC, Value: strClang.any()},
		{Name: envCPATH, Value: strEmpty.any()},
		{Name: envDYLD_LIBRARY_PATH, Value: p.MultiarchLibPathSTR.any()},
		{Name: envGOARCH, Value: strAmd64.any()},
		{Name: envGOOS, Value: strLinux.any()},
		{Name: envLIBRARY_PATH, Value: strEmpty.any()},
		{Name: cudaPathEnv, Value: path.any()},
		{Name: envSDKROOT, Value: strEmpty.any()},
	}

	if ctx.goEnvMemo == nil {
		ctx.goEnvMemo = map[[2]STR]EnvVars{}
	}

	ctx.goEnvMemo[key] = env

	if ownershipOn {
		registerOwnedSlice(env)
	}

	return env
}

func (e *EmitContext) goClassifyClosure(resolved []ResolvedPeer, closurePaths []VFS) (localARs, nonLocalARs, cgoARs []VFS) {
	na := e.ctx.na

	dedupers.with(func(deduper *DeDuper) {
		for _, rp := range resolved {
			if rp.result.ARPath != nil && isGoModuleType(rp.result.ModuleStmtName) {
				deduper.add(rp.result.ARPath.strID())
			}
		}

		classify := func(p VFS) int {
			switch {
			case deduper.has(p.strID()):
				return 0
			case e.isGoArchive(p):
				return 1
			case e.codegen.moduleType(p) == tokGenLibrary:
				return 3
			default:
				return 2
			}
		}

		var counts [4]int

		for _, p := range closurePaths {
			counts[classify(p)]++
		}

		block := na.vfs.alloc(len(closurePaths))
		starts := [4]int{0, counts[0], counts[0] + counts[1], counts[0] + counts[1] + counts[2]}
		fill := starts

		for _, p := range closurePaths {
			c := classify(p)

			block[fill[c]] = p
			fill[c]++
		}

		na.vfs.commit(len(closurePaths))

		localARs = block[:fill[0]:fill[0]]
		nonLocalARs = block[starts[1]:fill[1]:fill[1]]
		cgoARs = block[starts[2]:fill[2]:fill[2]]
	})

	return
}

func goExtldflagsArgs(na *NodeArenas, p *Platform, tc ModuleToolchain, useArcadiaLibm bool, soname string, globals []VFS, localLDFlags, ldFlagsGlobal, objAddLibsGlobal, goLDFlagsGlobal []ANY) []ANY {
	objAddLibs := appendArgGroupStr(nil, objAddLibsGlobal)
	bound := len(objAddLibs) + 2 + len(p.SysrootArgs) + len(goExtldWholeArchive) + len(globals) + len(localLDFlags) + len(ldFlagsGlobal) + len(goLDFlagsGlobal) + len(p.Linker.SystemLibs) + 1
	block := na.anys.alloc(bound)
	k := 0
	push := func(x ANY) { block[k] = x; k++ }

	if soname != "" {
		push(internV("-Wl,-soname,", soname).any())
	}

	for _, x := range p.TargetArgs {
		push(x)
	}

	for _, x := range p.SysrootArgs {
		push(x)
	}

	push(goExtldWholeArchive[0])

	for _, g := range globals {
		if !isGlobalObject(g) {
			push(g.rel().any())
		}
	}

	push(goExtldWholeArchive[1])

	for _, g := range globals {
		if isGlobalObject(g) {
			push(g.rel().any())
		}
	}

	push(goExtldWholeArchive[2])

	for _, x := range localLDFlags {
		push(x)
	}

	for _, x := range ldFlagsGlobal {
		push(x)
	}

	for _, x := range objAddLibs {
		push(x)
	}

	for _, x := range goLDFlagsGlobal {
		push(x)
	}

	for _, x := range p.Linker.SystemLibs {
		push(x)
	}

	if !useArcadiaLibm {
		push(argDashLm.any())
	}

	na.anys.commit(k)

	return block[:k:k]
}

func (e *EmitContext) goToolchainSboms() ([]NodeRef, []VFS) {
	ctx, instance := e.ctx, e.instance

	if !sbomActive(ctx, instance) {
		return nil, nil
	}

	var refs []NodeRef
	var paths []VFS

	add := func(r *NodeRef, p *VFS) {
		if r != nil && p != nil {
			refs = append(refs, *r)
			paths = append(paths, *p)
		}
	}

	add(pythonToolchainSbomComponent(ctx, instance.Platform))

	return refs, paths
}

func (e *EmitContext) goToolCmdFlagsFor() []ANY {
	pic := e.instance.Platform.PIC
	base := goToolCmdFlags

	if pic {
		base = goToolCmdFlagsPic
	}

	asm := e.goAsmFlags()

	if len(asm) == 0 && !pic || pic && len(asm) == 1 && asm[0] == strShared.string() {
		return base
	}

	out := append(make([]ANY, 0, len(asm)+3), strAsmFlags.any())

	for _, flag := range asm {
		out = append(out, internStr(flag).any())
	}

	out = append(out, strCompileFlags.any())

	if pic {
		out = append(out, strShared.any())
	}

	return e.ctx.na.anyList(out...)
}

// $GO_ASM_FLAGS_VALUE (build/conf/go.conf): the -shared a Go module adds when ($PIC == "yes"
// || $PIE == "yes") and the flags of GO_ASM_FLAGS, given to the assembler of the module and
// to its symabis.
func (e *EmitContext) goAsmFlags() []string {
	env := Environment{s: &e.frame.ifEnv}

	return strings.Fields(env.expand(env.string(envGO_ASM_FLAGS_VALUE)))
}

func (e *EmitContext) goIncludedSrcs(goRes *GoSrcsResult) []VFS {
	return e.goCgoClosure(goRes.AsmInclSrcs, goRes.GoFiles)
}

// The headers a Go archive reads: the closures of its cgo sources and, as for every Go
// source, of the C includes in the comments at the head of a Go file, which
// TGoImportProcessor (devtools/ymake/include_processors/go_processor.cpp) resolves as the
// includes of the file.
func (e *EmitContext) goCgoClosure(includedSrcs []VFS, goFiles []VFS) []VFS {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na

	var withIncludes []VFS

	for _, f := range goFiles {
		if f.isSource() && len(e.scanner.parsers.sourceParsedWalkable(f, nil)) > 0 {
			withIncludes = append(withIncludes, f)
		}
	}

	if len(d.cgoSrcs) > 0 || len(withIncludes) > 0 {
		cvs := e.cvScratch[:0]
		extrasCap := len(includedSrcs)

		walk := func(v VFS) {
			cv := e.scanner.walkClosure(v, d.scanCtx, scanDomainCC)

			extrasCap += cv.len()
			cvs = append(cvs, cv)
		}

		for _, f := range withIncludes {
			walk(f)
		}

		for _, f := range d.cgoSrcs {
			walk(resolveSourceANY(ctx, instance, f, d.srcDirs).Path)
		}

		if len(d.cgoSrcs) > 0 {
			walk(build(instance.Path.relString(), "/_cgo_gotypes.go"))
		}

		e.cvScratch = retainMaxLen(e.cvScratch, cvs)

		block := na.vfs.alloc(extrasCap)
		k := copy(block, includedSrcs)

		dedupers.with(func(deduper *DeDuper) {
			for _, p := range includedSrcs {
				deduper.add(p.strID())
			}

			for _, cv := range cvs {
				cv.each(func(p VFS) {
					if p.isSource() && deduper.add(p.strID()) {
						block[k] = p
						k++
					}
				})
			}
		})

		na.vfs.commit(k)

		includedSrcs = block[:k:k]
	}

	return includedSrcs
}

func (e *EmitContext) goSrcList(goRes *GoSrcsResult, objOuts []VFS) (srcArgs, cgoSrcArgs []ANY, ownInputs, ownSources, ownBuilds []VFS) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	dir := instance.Path.relString()
	srcCap := 1 + len(objOuts) + len(goRes.AutoFiles) + len(goRes.GoFiles) + len(goRes.AsmFiles) + len(d.cgoSrcs)

	srcArgs = na.anys.alloc(srcCap)

	srcInputs := na.vfs.alloc(srcCap)

	ownSources = make([]VFS, 0, srcCap)
	ownBuilds = make([]VFS, 0, srcCap)

	nsrc := 0

	addSrc := func(p VFS) {
		srcArgs[nsrc] = p.any()
		srcInputs[nsrc] = p
		nsrc++

		if p.isBuild() {
			ownBuilds = append(ownBuilds, p)
		} else {
			ownSources = append(ownSources, p)
		}
	}

	for _, src := range goRes.AutoFiles {
		addSrc(src)
	}

	if goRes.SymabisRef != 0 {
		addSrc(goRes.SymabisOut)
	}

	if len(d.cgoSrcs) > 0 {
		objSuf := instance.Platform.objectSuffix()

		isCgoObj := func(p VFS) bool {
			rel := p.relString()

			return strings.HasSuffix(rel, ".cgo2.c"+objSuf) || strings.HasSuffix(rel, "/_cgo_export.c"+objSuf)
		}

		isDotSObj := func(p VFS) bool {
			return strings.HasSuffix(p.relString(), ".S.o")
		}

		for _, o := range objOuts {
			if !isCgoObj(o) && !isDotSObj(o) {
				addSrc(o)
			}
		}

		for _, o := range objOuts {
			if isDotSObj(o) {
				addSrc(o)
			}
		}

		importGoRel := dir + "/_cgo_import.go"

		for _, src := range goRes.GoFiles {
			if src.isBuild() && src.relString() != importGoRel {
				addSrc(src)
			}
		}

		for _, o := range objOuts {
			if isCgoObj(o) {
				addSrc(o)
			}
		}

		for _, src := range goRes.GoFiles {
			if src.isBuild() && src.relString() == importGoRel {
				addSrc(src)
			}
		}

		for _, src := range goRes.GoFiles {
			if src.isSource() {
				addSrc(src)
			}
		}
	} else {
		for _, o := range objOuts {
			addSrc(o)
		}

		for _, src := range goRes.GoFiles {
			addSrc(src)
		}
	}

	for _, src := range goRes.AsmFiles {
		addSrc(src)
	}

	for _, f := range d.cgoSrcs {
		cgoSrc := resolveSourceANY(ctx, instance, f, d.srcDirs).Path

		addSrc(cgoSrc)
	}

	na.anys.commit(nsrc)
	na.vfs.commit(nsrc)

	plain := nsrc - len(d.cgoSrcs)

	cgoSrcArgs = srcArgs[plain:nsrc:nsrc]
	srcArgs = srcArgs[:plain:plain]
	ownInputs = srcInputs[:nsrc:nsrc]

	return srcArgs, cgoSrcArgs, ownInputs, ownSources, ownBuilds
}

func (e *EmitContext) resolveGoBuildFromDeps(node *NodeSpec, inputs InputChunks) {
	sources := NodeSpec{Node: Node{Inputs: inputs, DepRefs: node.DepRefs}}

	e.checkDeclaredInputs(&sources)
	e.resolveNodeCodegenRefs(&sources)
	node.DepRefs = sources.DepRefs
}

func (e *EmitContext) emitGoPackage(resolved []ResolvedPeer, objRefs []NodeRef, objOuts []VFS, inputRefs []NodeRef, inputOuts []VFS, peerArchiveRefs []NodeRef, peerArchivePaths []VFS, peerGlobalRefs []NodeRef, peerGlobalPaths []VFS, peerSbomRefs []NodeRef, peerSbomPaths []VFS, ownSbomRef *NodeRef, ownSbomPath *VFS, resourceGlobals []ResourceDecl) (NodeRef, VFS) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	dir := instance.Path.relString()
	outName := programBinaryName(instance, d.moduleStmt)
	outPath := build(dir, "/", outName, ".a")
	goRes := e.goRes

	if goRes == nil {
		goRes = &GoSrcsResult{}
	}

	srcArgs, cgoSrcArgs, ownInputs, ownSources, ownBuilds := e.goSrcList(goRes, objOuts)
	localARs, _, _ := e.goClassifyClosure(resolved, peerArchivePaths)
	embedArgs, embedInputs := goEmbedArgs(na, d.goEmbeds)

	e.checkGoEmbedProducers()

	tail := na.anys.alloc(4 + len(d.goLinkFlags) + len(cgoSrcArgs) + len(embedArgs) + len(localARs))
	nt := 0
	pushTail := func(x STR) { tail[nt] = x.any(); nt++ }

	pushTail(strLinkFlags)
	pushTail(strLinkmodeExternal)
	nt += copy(tail[nt:], d.goLinkFlags)
	pushTail(strCgoSrcs)

	nt += copy(tail[nt:], cgoSrcArgs)
	nt += copy(tail[nt:], embedArgs)

	pushTail(goToolCmdPeers[0])

	for _, p := range localARs {
		pushTail(p.rel())
	}

	na.anys.commit(nt)

	includedSrcs := e.goIncludedSrcs(goRes)
	ownSourceInputs := na.vfsList(ownSources...)
	ownBuildInputs := na.vfsList(ownBuilds...)
	sbomRefs, sbomPaths := e.goToolchainSboms()

	var mergedSbomRefs []NodeRef
	var merged int
	var extraSources, extraBuilds []VFS

	dedupers.with(func(deduper *DeDuper) {
		mergedSbomRefs = na.noderefs.alloc(len(peerSbomRefs) + len(sbomRefs) + 1)

		mergedSbomPaths := na.vfs.alloc(len(peerSbomPaths) + len(sbomPaths) + 1)

		addSbom := func(ref NodeRef, p VFS) {
			if deduper.add(p.strID()) {
				mergedSbomRefs[merged] = ref
				mergedSbomPaths[merged] = p
				merged++
			}
		}

		for i, p := range peerSbomPaths {
			addSbom(peerSbomRefs[i], p)
		}

		for i, p := range sbomPaths {
			addSbom(sbomRefs[i], p)
		}

		if ownSbomPath != nil && ownSbomRef != nil {
			addSbom(*ownSbomRef, *ownSbomPath)
		}

		na.noderefs.commit(merged)
		na.vfs.commit(merged)

		deduper.reset()

		for _, p := range ownInputs {
			deduper.add(p.strID())
		}

		for _, p := range goToolScriptInputsChunk {
			deduper.add(p.strID())
		}

		for _, p := range peerArchivePaths {
			deduper.add(p.strID())
		}

		extraSourceBlock := na.vfs.alloc(len(includedSrcs) + 1)[:0]

		for _, p := range includedSrcs {
			if deduper.add(p.strID()) {
				extraSourceBlock = append(extraSourceBlock, p)
			}
		}

		na.vfs.commit(len(extraSourceBlock))
		extraSources = extraSourceBlock[:len(extraSourceBlock):len(extraSourceBlock)]

		extraBuildBlock := na.vfs.alloc(1 + merged + len(ownBuilds))[:0]

		if len(d.cgoSrcs) > 0 {
			extraBuildBlock = append(extraBuildBlock, build(dir, "/_cgo_main.c", instance.Platform.objectSuffix()))
		}

		for _, b := range ownBuilds {
			if info := e.codegen.lookup(b); info != nil && info.ProducerMainOut != 0 && deduper.add(info.ProducerMainOut.strID()) {
				extraBuildBlock = append(extraBuildBlock, info.ProducerMainOut)
			}
		}

		for _, p := range mergedSbomPaths[:merged] {
			extraBuildBlock = append(extraBuildBlock, p)
		}

		na.vfs.commit(len(extraBuildBlock))
		extraBuilds = extraBuildBlock[:len(extraBuildBlock):len(extraBuildBlock)]
	})

	vet := e.goVet()
	peerIncluded, peerIncludedRefs := e.peerIncludedDeps(peerArchivePaths)
	inputs := na.inputList(ownSourceInputs, ownBuildInputs, inputOuts, goToolScriptInputsChunk, vet.inputs, embedInputs, peerArchivePaths, peerGlobalPaths, extraSources, extraBuilds, peerIncluded)
	objBuildRefs := na.objectBuildRefs(objRefs, objOuts)
	inputBuildRefs := na.objectBuildRefs(inputRefs, inputOuts)
	depBlock := na.noderefs.alloc(1 + len(objBuildRefs) + len(inputBuildRefs) + len(peerArchiveRefs) + len(peerGlobalRefs) + merged + len(peerIncludedRefs) + len(vet.tools))
	ndep := 0

	if goRes.SymabisRef != 0 {
		depBlock[ndep] = goRes.SymabisRef
		ndep++
	}

	ndep += copy(depBlock[ndep:], objBuildRefs)
	ndep += copy(depBlock[ndep:], inputBuildRefs)
	ndep += copy(depBlock[ndep:], peerArchiveRefs)
	ndep += copy(depBlock[ndep:], peerGlobalRefs)
	ndep += copy(depBlock[ndep:], mergedSbomRefs[:merged])
	ndep += copy(depBlock[ndep:], peerIncludedRefs)
	ndep += copy(depBlock[ndep:], vet.tools)

	na.noderefs.commit(ndep)

	env := goCmdEnv(ctx, instance.Platform, d.tc)

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(
			instance.Platform.Go.HeadLib,
			na.anyList(instance.Path.rel().build().any()),
			goToolCmdMid,
			na.anyList(outPath.any()),
			vet.args,
			e.goToolCmdVetFor(),
			srcArgs,
			e.goToolCmdFlagsFor(),
			tail[:nt:nt],
			goToolCmdEnd,
		), Env: env}),
		Env: env, Inputs: inputs, KV: &goKV,
		Outputs:   na.vfsList(append([]VFS{outPath}, vet.outputs...)...),
		DepRefs:   depBlock[:ndep],
		Resources: goToolResources(na, resourceGlobals)}, input: InputSpec{root: outPath, link: true},
	}

	e.checkDeclaredInputs(&NodeSpec{Node: Node{Inputs: na.inputList(ownSourceInputs)}})
	e.resolveGoBuildFromDeps(&node, na.inputList(ownBuildInputs, embedInputs, vet.builds))

	ref := e.emitModuleNode(node, false)

	e.register(GeneratedFileSpec{OutputPath: outPath, InputsOnly: true, ModuleType: d.moduleStmt.Name})

	return ref, outPath
}

func (e *EmitContext) emitGoExe(resolved []ResolvedPeer, objRefs []NodeRef, objOuts []VFS, peerObjAddLibsGlobal []ANY, peerArchiveRefs []NodeRef, peerArchivePaths []VFS, peerGlobalRefs []NodeRef, peerGlobalPaths []VFS, peerSbomRefs []NodeRef, peerSbomPaths []VFS, resourceGlobals []ResourceDecl) (NodeRef, VFS) {
	ctx, instance, d := e.ctx, e.instance, e.d
	vet := e.goVet()
	na := ctx.na
	dir := instance.Path.relString()
	outName := programBinaryName(instance, d.moduleStmt)
	isDll := d.moduleStmt.Name == tokGoDll
	soname := ""

	if isDll {
		outName = dllOutputName(instance, d.moduleStmt)
		soname = outName
	}

	outPath := build(dir, "/", outName)
	goRes := e.goRes

	if goRes == nil {
		goRes = &GoSrcsResult{}
	}

	vcsCPath := build(dir, "/__vcs_version__.c")
	vcsOPath := build(dir, "/__vcs_version__.c", instance.Platform.objectSuffix())
	vcsGoPath := build(dir, "/__vcs_version__.go")
	cmd0 := Cmd{CmdArgs: na.chunkList(composeLDCmdVcsInfo(na, d.tc, vcsCPath)), Env: goVcsEnv}

	var vcsResources []STR

	commandEnv := Environment{s: &e.frame.ifEnv, resourceUses: &vcsResources}
	cmd1 := Cmd{CmdArgs: na.chunkList(composeLDCmdVcsCompileForced(na, instance.Platform, d.tc, vcsCPath, vcsOPath, compilerCommandFlags(d.cFlags, commandEnv).Args, d.cc.PeerCFlagsGlobal, d.moduleScopeCFlags, compilerCommandFlags(concat(d.cc.COnlyFlags, d.cc.PeerCOnlyFlagsGlobal, d.cc.OwnCOnlyFlagsGlobal), commandEnv).Args, commandEnv, d.flags.NoCompilerWarnings, d.flags.NoWShadow, d.noOptimize, true)), Env: instance.Platform.ToolEnvVars, Resources: resourceKeyUnion(vcsResources, peerCompilerResourceKeys(d.cc.CFlagValues, len(d.cFlagsGlobal) > 0), peerCompilerResourceKeys(d.cc.COnlyFlagValues, len(d.cOnlyFlagsGlobal) > 0))}

	cmd2 := Cmd{CmdArgs: na.chunkList(na.anyList(
		wrapccPython3STR.any(),
		strGoVcsInfoScript.any(),
		strOutputGo.any(),
		strGoVcsJson,
		vcsGoPath.any(),
		strGoArcPrefix.any(),
	)), Env: goVcsEnv}

	srcArgs, cgoSrcArgs, ownInputs, ownSources, ownBuilds := e.goSrcList(goRes, objOuts)
	localARs, nonLocalARs, cgoARs := e.goClassifyClosure(resolved, peerArchivePaths)
	tail := na.anys.alloc(4 + len(localARs) + len(nonLocalARs) + len(cgoARs))
	nt := 0
	pushTail := func(x STR) { tail[nt] = x.any(); nt++ }

	pushTail(goToolCmdPeers[0])

	for _, p := range localARs {
		pushTail(p.rel())
	}

	pushTail(strNonLocalPeers)

	for _, p := range nonLocalARs {
		pushTail(p.rel())
	}

	pushTail(strCgoPeers)
	pushTail(vcsOPath.rel())

	for _, p := range cgoARs {
		pushTail(p.rel())
	}

	na.anys.commit(nt)

	isTest := d.moduleStmt.Name == tokGoTest
	head, kv := instance.Platform.Go.HeadExe, &goLdKV

	if isDll {
		head = instance.Platform.Go.HeadDll
	}

	var testArgs, testTail []ANY
	var testInputs []VFS
	var minerRef NodeRef

	if isTest {
		var minerPath VFS

		head, kv = instance.Platform.Go.HeadTest, &goKV
		minerRef, minerPath = e.tool(argToolsGoTestMiner)
		testArgs = []ANY{strTestMiner.any(), minerPath.any(), strTestImportPath.any()}

		if imp := d.setVars.get(strGO_TEST_IMPORT_PATH); imp != 0 {
			testArgs = append(testArgs, imp.any())
		}

		testTail = append(testTail, strTestSrcs.any())

		for _, src := range d.goTestSrcs {
			p := resolveSourceANY(ctx, instance, src, d.srcDirs).Path

			testTail = append(testTail, p.any())
			testInputs = append(testInputs, p)
		}

		testTail = append(testTail, strXTestSrcs.any())

		for _, src := range d.goXTestSrcs {
			p := resolveSourceANY(ctx, instance, src, d.srcDirs).Path

			testTail = append(testTail, p.any())
			testInputs = append(testInputs, p)
		}

		testTail = append(testTail, strSkipTests.any())
		testTail = append(testTail, d.goSkipTests...)

		testInputs = append(testInputs, minerPath)
	}

	hasSbom := sbomActive(ctx, instance) && len(peerSbomPaths) > 0
	sbomEmbed := !isTest && instance.Platform.BuildRelease && hasSbom
	extraSources := na.vfsList(ldSvnInterfaceVFS, ldSvnversionHVFS)

	var extraBuilds, extraTailSources []VFS

	if hasSbom {
		extraBuilds = na.vfsList(peerSbomPaths...)
	}

	if sbomEmbed {
		extraTailSources = na.vfsList(linkSbomScriptVFS)
	}

	var dllInputs []VFS

	if isDll {
		dllInputs = ctx.scripts[copyFsToolsVFS.rel()]
	}

	embedArgs, embedInputs := goEmbedArgs(na, d.goEmbeds)

	e.checkGoEmbedProducers()

	var cgoBuilds []VFS

	if len(d.cgoSrcs) > 0 {
		cgoBuilds = na.vfsList(build(dir, "/_cgo_main.c", instance.Platform.objectSuffix()))
	}

	pluginArgs := na.anys.alloc(len(e.moduleGlobals))[:0]

	for _, input := range e.moduleGlobals {
		if strings.HasSuffix(input.relString(), ".pyplugin") {
			pluginArgs = append(pluginArgs, input.any())
		}
	}

	na.anys.commit(len(pluginArgs))
	pluginArgs = pluginArgs[:len(pluginArgs):len(pluginArgs)]

	inputs := na.rootInputList(
		ownInputs,
		e.goIncludedSrcs(goRes),
		cgoBuilds,
		embedInputs,
		goToolScriptInputsChunk,
		vet.inputs,
		dllInputs,
		peerGlobalPaths,
		ctx.scripts[ldVcsInfoVFS.rel()],
		peerArchivePaths,
		extraSources,
		extraBuilds,
		extraTailSources,
	)

	inputs = appendInputChunks(na, inputs, na.rootInputList(testInputs))

	objBuildRefs := na.objectBuildRefs(objRefs, objOuts)
	deps := na.noderefs.alloc(len(objBuildRefs) + len(peerArchiveRefs) + len(peerGlobalRefs) + len(peerSbomRefs) + len(vet.tools) + 3)
	k := 0

	if goRes.SymabisRef != 0 {
		deps[k] = goRes.SymabisRef
		k++
	}

	k += copy(deps[k:], objBuildRefs)

	k += copy(deps[k:], peerArchiveRefs)

	k += copy(deps[k:], peerGlobalRefs)

	if hasSbom {
		k += copy(deps[k:], peerSbomRefs)
	}

	deps[k] = ctx.vcsRef
	k++

	if minerRef != 0 {
		deps[k] = minerRef
		k++
	}

	k += copy(deps[k:], vet.tools)

	na.noderefs.commit(k)

	env := goCmdEnv(ctx, instance.Platform, d.tc)
	localLD := e.localLinkerFlagValue(nil)

	if len(localLD.Inputs) > 0 {
		inputs = appendInputChunks(na, inputs, na.rootInputList(localLD.Inputs))
	}

	goCmd := Cmd{CmdArgs: na.chunkList(
		head,
		na.anyList(instance.Path.rel().build().any()),
		goToolCmdMid,
		na.anyList(outPath.any()),
		vet.args,
		e.goToolCmdVetFor(),
		srcArgs,
		e.goToolCmdFlagsFor(),
		na.anyConcat(goExeCmdLinkFlags[:2], d.goLinkFlags, goExeCmdLinkFlags[2:]),
		cgoSrcArgs,
		embedArgs,
		goExeCmdVcs[:1],
		pluginArgs,
		goExeCmdVcs[1:],
		na.anyList(vcsGoPath.any()),
		goExeCmdExtld,
		goExtldflagsArgs(na, instance.Platform, d.tc, d.useArcadiaLibm, soname, peerGlobalPaths, localLD.Args, e.peers.LDFlagsGlobal, peerObjAddLibsGlobal, e.peers.GoLDFlagsGlobal),
		testArgs,
		tail[:nt:nt],
		testTail,
		goToolCmdEnd,
	), Env: env, Resources: resourceKeyUnion(e.peers.LDResources, localLD.Resources)}

	sbomJSON := build(dir, "/__sbomdata.json")

	var linkSbomCmd, sbomObjcopyCmd Cmd

	if sbomEmbed {
		linkSbomCmd = Cmd{CmdArgs: na.chunkList(composeLDCmdLinkSbom(na, d.tc, strGo, instance.Path.rel(), sbomJSON, peerSbomPaths)), Cwd: bldRootDirVFS.cwd(), Env: goVcsEnv}
		sbomObjcopyCmd = Cmd{CmdArgs: na.chunkList(composeLDCmdSbomObjcopy(na, d.tc, sbomJSON, outPath)), Env: goVcsEnv}
	}

	outputs := na.vfsList(append([]VFS{outPath}, vet.outputs...)...)

	var copyHeaderCmd Cmd

	if isDll {
		header := build(dir, "/", strings.TrimSuffix(outName, ".so"), ".h")

		copyHeaderCmd = Cmd{CmdArgs: na.chunkList(na.anyList(d.tc.Python3, copyFsToolsVFS.any(), strFsToolsCopy.any(), build(dir, "/_cgo_export.h").any(), header.any())), Env: goVcsEnv}
		outputs = na.vfsList(append(append([]VFS{outPath}, vet.outputs...), header)...)
	}

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Env: env, Inputs: inputs, KV: kv,
		Outputs:   outputs,
		DepRefs:   deps[:k:k],
		Resources: goToolResources(na, resourceGlobals)}, input: InputSpec{root: outPath, link: true},
	}

	if !isTest {
		e.appendSdcMeta(&node, programBinaryName(instance, d.moduleStmt))
	}

	cmds := na.cmds.alloc(8)
	kc := 0
	pushCmd := func(c Cmd) { cmds[kc] = c; kc++ }

	pushCmd(cmd0)
	pushCmd(cmd1)
	pushCmd(cmd2)

	if sbomEmbed {
		pushCmd(linkSbomCmd)
	}

	pushCmd(goCmd)
	kc += copy(cmds[kc:], node.Cmds)

	if sbomEmbed {
		pushCmd(sbomObjcopyCmd)
	}

	if isDll {
		pushCmd(copyHeaderCmd)
	}

	na.cmds.commit(kc)
	node.Cmds = cmds[:kc:kc]

	e.checkDeclaredInputs(&NodeSpec{Node: Node{Inputs: na.inputList(ownSources)}})
	e.resolveGoBuildFromDeps(&node, na.inputList(ownBuilds, embedInputs, vet.builds))

	return e.emitModuleNode(node, true), outPath
}

func (e *EmitContext) isGoArchive(p VFS) bool {
	return isGoModuleType(e.codegen.moduleType(p))
}

func addGoOutputIncludePeers(modulePath string, d *ModuleData, std *GoStd) {
	for _, program := range d.runPrograms {
		if len(program.OutputIncludes) == 0 {
			continue
		}

		outs := append(slices.Clone(program.OUTFiles), program.OUTNoAutoFiles...)

		if program.StdoutFile != nil {
			outs = append(outs, *program.StdoutFile)
		}

		for _, out := range outs {
			if srcExtClassOf(out) != srcExtGo {
				continue
			}

			rel := copyFileOutputVFS(modulePath, out.string()).relString()

			for _, include := range program.OutputIncludes {
				dir := goOutputImportDir(std, include.string(), strings.HasPrefix(rel, std.Prefix+"/"), strings.HasPrefix(rel, std.Prefix+"/cmd/"))

				if dir == "" || dir == modulePath || slices.Contains(d.peerdirs, internStr(dir).any()) {
					continue
				}

				d.peerdirs = append(d.peerdirs, internStr(dir).any())
			}
		}
	}
}

func goOutputImportDir(std *GoStd, imp string, inStd, inStdCmd bool) string {
	slash := strings.IndexByte(imp, '/')
	dot := -1

	switch {
	case slash >= 0:
		dot = strings.LastIndexByte(imp[:slash], '.')
	case imp == "unsafe" || imp == "C":
		return ""
	default:
		dot = strings.IndexByte(imp, '.')
	}

	switch {
	case dot < 0 && slash >= 0 && strings.HasPrefix(imp, "golang_org/"):
		return std.Prefix + "/vendor/" + imp
	case dot < 0:
		return std.Prefix + "/" + imp
	case strings.HasPrefix(imp, goArcPrefix):
		return imp[len(goArcPrefix):]
	case inStdCmd:
		return std.Prefix + "/cmd/vendor/" + imp
	case inStd:
		return std.Prefix + "/vendor/" + imp
	}

	return goVendorPrefix + "/" + imp
}
