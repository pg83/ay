package main

import (
	"encoding/base64"
	"path"
	"slices"
	"strings"
)

var (
	vcsJSONBase64   = base64.StdEncoding.EncodeToString([]byte(vcsJSONContent))
	ldKV2           = KV{P: pkCP, PC: pcYellow, ShowOut: true}
	vcsRequirements = Requirements{CPU: 1, Network: nwRestricted, RAM: 16}
)

var ldScriptInputs = []VFS{
	ldVcsInfoVFS,
	ldSvnInterfaceVFS,
	ldLinkExeVFS,
	copyFsToolsVFS,
}

const vcsJSONContent = `{
    "ARCADIA_SOURCE_HG_HASH": "0000000000000000000000000000000000000000",
    "ARCADIA_SOURCE_LAST_AUTHOR": "<UNKNOWN>",
    "ARCADIA_SOURCE_LAST_CHANGE": -1,
    "ARCADIA_SOURCE_PATH": "/",
    "ARCADIA_SOURCE_REVISION": -1,
    "ARCADIA_SOURCE_URL": "",
    "BRANCH": "unknown-vcs-branch",
    "BUILD_DATE": "",
    "BUILD_TIMESTAMP": 0,
    "BUILD_HOST": "localhost",
    "BUILD_USER": "nobody",
    "CUSTOM_VERSION": "",
    "RELEASE_VERSION": "",
    "PROGRAM_VERSION": "Arc info:\n    Branch: unknown-vcs-branch\n    Commit: 0000000000000000000000000000000000000000\n    Author: <UNKNOWN>\n    Summary: No VCS\n\n",
    "SCM_DATA": "Arc info:\n    Branch: unknown-vcs-branch\n    Commit: 0000000000000000000000000000000000000000\n    Author: <UNKNOWN>\n    Summary: No VCS\n",
    "VCS": "arc",
    "ARCADIA_PATCH_NUMBER": 0,
    "ARCADIA_TAG": ""
}`

type DynLibLink struct {
	alias     VFS
	probe     VFS
	probeRef  NodeRef
	soname    string
	fixElf    VFS
	fixElfRef NodeRef
}

func (e *EmitContext) emitLD(
	instance ModuleInstance,
	binaryName string,
	ccRefs []NodeRef,
	ccPaths []VFS,
	peerLDRefs []NodeRef,
	peerLibPaths []VFS,
	peerLinkCmdPaths []VFS,
	globalRefs []NodeRef,
	globalPaths []VFS,
	wholeArchiveRefs []NodeRef,
	wholeArchivePaths []VFS,
	wholeArchiveCmdPaths []VFS,
	dynamicRefs []NodeRef,
	dynamicPaths []VFS,
	objcopyRefs []NodeRef,
	objcopyPaths []VFS,
	sbomRefs []NodeRef,
	sbomPaths []VFS,
	peerCFlagsGlobal []ANY,
	peerLDValue CompilerFlagValue,
	ownLDValue CompilerFlagValue,
	peerRPathFlagsGlobal []ANY,
	objAddLibsGlobal []ANY,
	linkExcludeLibraries []ANY,
	exportsScript VFS,
	linkerScripts []VFS,
	programModuleTag STR,
	hostP *Platform,
	scripts ScriptDeps,
	emit *StreamingEmitter,
	vcsRef NodeRef,
	dyn *DynLibLink,
) NodeRef {
	peerLDFlagsGlobal, ownLDFlags := peerLDValue.Args, ownLDValue.Args
	localLDValue := e.localLinkerFlagValue(peerRPathFlagsGlobal)
	na := emit.nodeArenas()

	for _, input := range ldScriptInputs {
		e.cppStyleSource(input.any())
	}

	globalRefs, globalPaths, objcopyRefs, objcopyPaths = splitGlobalObjects(na, globalRefs, globalPaths, objcopyRefs, objcopyPaths)

	globalInputs := e.moduleGlobals
	pluginPaths := e.globalPlugins()
	pluginInputPaths := e.globalPluginInputs()
	peerWholeArchiveCount := len(wholeArchivePaths)
	ownScripts := len(linkerScripts)

	for _, input := range globalInputs {
		switch path.Ext(input.relString()) {
		case ".a":
			wholeArchivePaths = append(wholeArchivePaths, input)
		case ".ld":
			linkerScripts = append(linkerScripts, input)
		case ".supp":
			globalPaths = append(globalPaths, input)
		}
	}

	assert(len(objcopyRefs) == len(objcopyPaths), "emitLD: objcopyRefs/objcopyPaths length mismatch")

	cmdScripts := linkerScripts

	if ownScripts > 0 && len(linkerScripts) > ownScripts {
		cmdScripts = append(slices.Clone(linkerScripts[ownScripts:]), linkerScripts[:ownScripts]...)
	}

	binaryDir := instance.Path.relString()
	outputVFS := build(binaryDir, "/", binaryName)
	moduleEnv := Environment{s: &e.frame.ifEnv}
	envFull := hostP.toolEnv()
	emitCopy := moduleEnv.bool(envSoOutputs) || dyn == nil && (instance.Platform.Flags[envOPENSOURCE] == strYes || len(dynamicPaths) > 0)

	// The global variables of the module are its own values and those of its peers
	// (TGlobalVarsCollector, devtools/ymake/global_vars_collector.cpp), SRCS_GLOBAL the
	// global sources and the global objects of the peers (TModuleRestorer::MineGlobVars,
	// devtools/ymake/module_restorer.cpp).
	var sdcMetas []VFS

	for _, input := range e.globalSources {
		if strings.HasSuffix(input.relString(), ".sdcmeta") && !e.ownSdcGlobal(input) {
			sdcMetas = append(sdcMetas, input)
		}
	}

	wholeArchiveLibs := make([]ANY, 0, len(wholeArchiveCmdPaths)+len(wholeArchivePaths)-peerWholeArchiveCount)

	for _, p := range wholeArchiveCmdPaths {
		wholeArchiveLibs = append(wholeArchiveLibs, p.rel().any())
	}

	for _, p := range wholeArchivePaths[peerWholeArchiveCount:] {
		wholeArchiveLibs = append(wholeArchiveLibs, p.rel().any())
	}

	linkDir := path.Dir(outputVFS.relString())
	locals := []confMacroBinding{
		{name: strTARGET, values: na.anyList(outputVFS.any()), bound: true},
		{name: strAutoInput, values: vfsAnys(na, ccPaths), bound: true},
		{name: strPeers, values: vfsAnys(na, peerLinkCmdPaths), bound: true},
		{name: strSrcsGlobal, values: vfsAnys(na, concat(globalPaths, objcopyPaths, pluginPaths, pluginInputPaths, cmdScripts, sdcMetas, sbomPaths)), bound: true},
		{name: strLdflagsGlobal, values: concat(peerLDFlagsGlobal, ownLDFlags), bound: true, resources: resourceKeyUnion(peerLDValue.Resources, ownLDValue.Resources)},
		{name: strObjaddeLibGlobal, values: appendArgGroupStr(nil, objAddLibsGlobal), bound: true},
		{name: strWholeArchiveLibsValueGlobal, values: wholeArchiveLibs, bound: true},
		{name: strLinkExcludeLibrariesGlobal, values: linkExcludeLibraries, bound: true},
		{name: strRpathGlobal, values: peerRPathFlagsGlobal, bound: true},
		{name: strUserCflagsGlobal, values: concat(peerCFlagsGlobal, e.d.cc.OwnCFlagsGlobal), bound: true, resources: peerCompilerResourceKeys(e.d.cc.CFlagValues, len(e.d.cFlagsGlobal) > 0)},
		{name: strUserConlyflagsGlobal, values: concat(e.d.cc.PeerCOnlyFlagsGlobal, e.d.cc.OwnCOnlyFlagsGlobal), bound: true, resources: peerCompilerResourceKeys(e.d.cc.COnlyFlagValues, len(e.d.cOnlyFlagsGlobal) > 0)},
		// The command of a module runs in the directory of its target: TMakeModuleState
		// (devtools/ymake/mkcmd.cpp) takes CURDIR and BINDIR from the parent of the module.
		{name: strBINDIR, values: na.anyList(build(linkDir).any()), bound: true},
		{name: strCURDIR, values: na.anyList(source(linkDir).any()), bound: true},
	}

	link := e.renderLinkCommand(outputVFS, linkDir, locals)

	inputTail := na.vfs.alloc(2 + len(linkerScripts) + len(localLDValue.Inputs))[:0]

	inputTail = append(inputTail, ldSvnversionHVFS)

	if exportsScript != 0 {
		inputTail = append(inputTail, exportsScript)
	}

	inputTail = append(inputTail, linkerScripts...)
	inputTail = append(inputTail, localLDValue.Inputs...)

	na.vfs.commit(len(inputTail))

	inputTail = inputTail[:len(inputTail):len(inputTail)]

	extraChunks := [6][]VFS{}
	nExtra := 0

	if len(sbomPaths) > 0 {
		extraChunks[0] = na.vfsList(sbomPaths...)
		extraChunks[1] = na.srcChunk(linkSbomScriptVFS)

		nExtra = 2
	}

	if dyn != nil {
		extraChunks[nExtra] = scripts[ldLinkDynLibVFS.rel()]
		nExtra++

		if dyn.fixElf != 0 {
			extraChunks[nExtra] = na.srcChunk(dyn.fixElf)
			nExtra++
		}

		if dyn.probe != 0 {
			extraChunks[nExtra] = na.srcChunk(dyn.probe)
			nExtra++
		}
	}

	inputs := composeLDInputs(na, ccPaths, peerLibPaths, concat(pluginPaths, pluginInputPaths), globalPaths, wholeArchivePaths, dynamicPaths, objcopyPaths, scripts, emitCopy, na.rootInputList(inputTail, extraChunks[:nExtra]...)...)

	// The merge of the .sdcmeta of the module (_SDC_META_CMD of
	// build/internal/conf/project_specific/sdc/sdc.conf) reads them.
	if len(sdcMetas) > 0 || e.d.setVars.get(strUSE_SDC_META) == strYes {
		inputs = append(append(InputChunks(nil), inputs...), na.vfsList(buildInternalScriptsMergeSdcmetaPy), sdcMetas)
	}

	ccBuildRefs := na.objectBuildRefs(ccRefs, ccPaths)
	objcopyBuildRefs := na.objectBuildRefs(objcopyRefs, objcopyPaths)
	deps := na.noderefs.alloc(len(ccBuildRefs) + len(globalRefs) + len(pluginInputPaths) + len(peerLDRefs) + len(dynamicRefs) + len(objcopyBuildRefs) + len(sbomRefs) + 1)[:0]

	deps = append(deps, ccBuildRefs...)
	deps = append(deps, globalRefs...)

	for _, input := range pluginInputPaths {
		if info := e.codegen.use(input); info != nil {
			deps = append(deps, info.ProducerRef)
		}
	}

	deps = append(deps, peerLDRefs...)
	deps = append(deps, dynamicRefs...)
	deps = append(deps, objcopyBuildRefs...)
	deps = append(deps, sbomRefs...)
	deps = append(deps, vcsRef)
	na.noderefs.commit(len(deps))

	deps = deps[:len(deps):len(deps)]

	n := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: link.cmds,
		Env:  envFull, Inputs: inputs, Outputs: link.outputs,
		KV:           link.kv,
		Extra:        link.extra,
		Requirements: link.requirements,
		DepRefs:      deps,
		Resources:    instance.Platform.UsesLinkResources}, input: InputSpec{link: true, transitive: e.transitivePeerOutputs(peerLibPaths)},
	}

	if dyn != nil {
		foreign := na.noderefs.alloc(2)[:0]

		if dyn.fixElfRef != 0 {
			foreign = append(foreign, dyn.fixElfRef)
		}

		if dyn.probeRef != 0 {
			foreign = append(foreign, dyn.probeRef)
		}

		na.noderefs.commit(len(foreign))
		n.ForeignDepRefs = foreign[:len(foreign):len(foreign)]
	}

	if len(sdcMetas) > 0 || e.d.setVars.get(strUSE_SDC_META) == strYes {
		e.resolveNodeCodegenDeps(&n)
	}

	return e.emitModuleNode(n, true)
}

type renderedLink struct {
	cmds         []Cmd
	outputs      []VFS
	kv           *KV
	extra        *NodeExtra
	requirements *Requirements
}

// The link of a program or a dynamic library is the command of its module (.CMD, compiled
// by TModuleBuilder::AddLinkDep, devtools/ymake/module_builder.cpp): the command engine
// renders it with the inputs and the global variables of the module bound. The target is
// the main output, the outputs the command names follow it.
func (e *EmitContext) renderLinkCommand(target VFS, dir string, locals []confMacroBinding) renderedLink {
	ctx, d := e.ctx, e.d
	na := ctx.na
	text := e.instance.Platform.conf.moduleCommand(d.confModule)

	if text == "" {
		throwFmt("gen: %s: module %s has no command for its link", e.instance.Path.relString(), d.moduleStmt.Name.string())
	}

	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings = arena
		ev.locals, ev.auto = nil, false

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, d.moduleStmt.Name.str())

	ev.auto = true
	ev.locals = locals
	ev.buildDir, ev.inputDir = dir, dir

	ev.renderModuleCommand(e, internStr(text))

	outputs := na.vfs.alloc(len(ev.outputs) + len(ev.lateOuts) + 1)[:0]
	outputs = append(outputs, target)

	for _, output := range ev.outputs {
		if !slices.Contains(outputs, output.path) {
			outputs = append(outputs, output.path)
		}
	}

	for _, output := range ev.lateOuts {
		if !slices.Contains(outputs, output) {
			outputs = append(outputs, output)
		}
	}

	na.vfs.commit(len(outputs))

	link := renderedLink{cmds: na.cmdList(ev.cmds...), outputs: outputs[:len(outputs):len(outputs)], kv: ctx.sharedKV(ev.kv), requirements: ev.requirements()}

	if len(ev.kvExts) > 0 {
		link.extra = nodeExtraKVExts(append([]KVExt(nil), ev.kvExts...))
	}

	if len(ev.uris) > 0 {
		if link.extra == nil {
			link.extra = &NodeExtra{}
		}

		link.extra.ResourceURIs = append([]STR(nil), ev.uris...)
	}

	return link
}

func vfsAnys(na *NodeArenas, paths []VFS) []ANY {
	out := na.anys.alloc(len(paths))[:0]

	for _, p := range paths {
		out = append(out, p.any())
	}

	na.anys.commit(len(out))

	return out[:len(out):len(out)]
}

func splitGlobalObjects(na *NodeArenas, globalRefs []NodeRef, globalPaths []VFS, ownRefs []NodeRef, ownPaths []VFS) ([]NodeRef, []VFS, []NodeRef, []VFS) {
	objects := 0

	for _, p := range globalPaths {
		if isGlobalObject(p) {
			objects++
		}
	}

	if objects == 0 {
		return globalRefs, globalPaths, ownRefs, ownPaths
	}

	archiveRefs := na.noderefs.alloc(len(globalRefs) - objects)[:0]

	for i, p := range globalPaths {
		if !isGlobalObject(p) {
			archiveRefs = append(archiveRefs, globalRefs[i])
		}
	}

	na.noderefs.commit(len(archiveRefs))

	archivePaths := na.vfs.alloc(len(globalPaths) - objects)[:0]

	for _, p := range globalPaths {
		if !isGlobalObject(p) {
			archivePaths = append(archivePaths, p)
		}
	}

	na.vfs.commit(len(archivePaths))

	objRefs := na.noderefs.alloc(objects + len(ownRefs))[:0]

	for i, p := range globalPaths {
		if isGlobalObject(p) {
			objRefs = append(objRefs, globalRefs[i])
		}
	}

	objRefs = append(objRefs, ownRefs...)
	na.noderefs.commit(len(objRefs))

	objPaths := na.vfs.alloc(objects + len(ownPaths))[:0]

	for _, p := range globalPaths {
		if isGlobalObject(p) {
			objPaths = append(objPaths, p)
		}
	}

	objPaths = append(objPaths, ownPaths...)
	na.vfs.commit(len(objPaths))

	return archiveRefs[:len(archiveRefs):len(archiveRefs)], archivePaths[:len(archivePaths):len(archivePaths)], objRefs[:len(objRefs):len(objRefs)], objPaths[:len(objPaths):len(objPaths)]
}

func isGlobalObject(p VFS) bool {
	return srcExtClassOf(p.any()) == srcExtObject
}

func lDOutputPath(instance ModuleInstance, binaryName string) VFS {
	return build(instance.Path.relString(), "/", binaryName)
}

func emitVCSNode(emit *StreamingEmitter, host *Platform) NodeRef {
	na := emit.nodeArenas()
	output := bldVcsJson

	node := NodeSpec{Node: Node{Platform: host,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(internStr(currentYatoolPath()).any(),
			argFetch.any(),
			strBase64.any(),
			internStr(vcsJSONBase64).any(),
			output.any()))}),
		KV:           &ldKV2,
		Outputs:      na.vfsList(output),
		Requirements: &vcsRequirements},
	}

	node.extra().PresetUID = resourceFetchUID("base64:vcs.json:"+vcsJSONBase64, output.string())

	emit.deferPublication++

	defer func() { emit.deferPublication-- }()

	return emit.emitNode(node)
}

func composeLDCmdVcsInfo(na *NodeArenas, tc ModuleToolchain, vcsC VFS) []ANY {
	return na.anyList(
		tc.Python3,
		ldVcsInfoVFS.any(),
		argVcsVcsJson.any(),
		vcsC.any(),
		ldSvnInterfaceVFS.any(),
	)
}

func composeLDCmdVcsCompileForced(na *NodeArenas, p *Platform, tc ModuleToolchain, vcsC, vcsO VFS, moduleCFlags, peerCFlagsGlobal, moduleScopeCFlags, cOnlyFlags []ANY, env Environment, noCompilerWarnings, noWShadow, noOptimize, forceConsistentDebug bool) []ANY {
	bundle := compileFlagBundleFor(p)
	extraCFlags := compilerExtraCFlags(env)

	if noOptimize {
		bundle.CFlags = suppressOptimize(bundle.CFlags)
	}

	bound := len(extraCFlags) + 16 + 2*(len(debugPrefixMapFlags)+len(xclangDebugCompilationDir)) +
		len(bundle.ArchArgs) + len(p.SysrootArgs) + len(bundle.CFlags) +
		len(warningFlags) + 1 + len(bundle.Defines) +
		len(p.CFlags) + len(moduleCFlags) + len(peerCFlagsGlobal) +
		2*len(bundle.NoLibcBlock) + 1 + len(moduleScopeCFlags) + len(cOnlyFlags)

	cmdArgs := na.anys.alloc(bound)[:0]

	cmdArgs = append(cmdArgs, tc.CC.any())
	cmdArgs = appendAnyLists(cmdArgs, p.TargetArgs, bundle.ArchArgs)
	cmdArgs = append(cmdArgs, p.SysrootArgs...)
	cmdArgs = append(cmdArgs, extraCFlags...)

	cmdArgs = append(cmdArgs,
		argDashC.any(),
		argDashO.any(),
		vcsO.any(),
		vcsC.any(),
	)

	cmdArgs = append(cmdArgs, argIS.any())

	if forceConsistentDebug {
		cmdArgs = appendAnyLists(cmdArgs, debugPrefixMapFlags, xclangDebugCompilationDir)
	}

	preNoLibcExtras := concat(p.CFlags, moduleCFlags, peerCFlagsGlobal)

	cmdArgs = appendCompileFlagPipeline(cmdArgs, bundle, pickWarningFlags(noCompilerWarnings, noWShadow), bundle.Defines, preNoLibcExtras, moduleScopeCFlags)
	cmdArgs = append(cmdArgs, cOnlyFlags...)
	na.anys.commit(len(cmdArgs))

	return cmdArgs[:len(cmdArgs):len(cmdArgs)]
}

func composeLDCmdLinkSbom(na *NodeArenas, tc ModuleToolchain, lang, moddir STR, sbomJSON VFS, sbomPaths []VFS) []ANY {
	cmd := na.anys.alloc(10 + len(sbomPaths))[:0]

	cmd = append(cmd,
		tc.Python3,
		linkSbomScriptVFS.any(),
		strLang.any(), lang.any(),
		strModPath.any(), moddir.any(),
		strOutput.any(), sbomJSON.any(),
		strVcsInfo.any(), argVcsVcsJson.any(),
	)

	for _, p := range sbomPaths {
		cmd = append(cmd, p.any())
	}

	na.anys.commit(len(cmd))

	return cmd[:len(cmd):len(cmd)]
}

func composeLDCmdSbomObjcopy(na *NodeArenas, tc ModuleToolchain, sbomJSON, target VFS) []ANY {
	return na.anyList(
		tc.Objcopy.any(),
		strAddSection.any(),
		internV(".rosbomdata=", sbomJSON.prefix(), sbomJSON.relString()).any(),
		target.any(),
	)
}

func composeLDInputs(na *NodeArenas, ccPaths []VFS, peerLibPaths []VFS, pluginPaths []VFS, globalPaths []VFS, wholeArchivePaths []VFS, dynamicPaths []VFS, objcopyPaths []VFS, scripts ScriptDeps, emitCopy bool, extra ...[]VFS) InputChunks {
	peerLibChunk := na.vfsList(peerLibPaths...)

	var buildRootBlock []VFS

	dedupers.with(func(deduper *DeDuper) {
		for _, p := range peerLibPaths {
			deduper.add(p.strID())
		}

		buildRootBlock = na.vfs.alloc(len(pluginPaths) + len(globalPaths) + len(wholeArchivePaths) + len(dynamicPaths) + len(ccPaths) + len(objcopyPaths))[:0]

		appendBuildRoot := func(paths []VFS) {
			for _, p := range paths {
				if !deduper.add(p.strID()) {
					continue
				}

				buildRootBlock = append(buildRootBlock, p)
			}
		}

		appendBuildRoot(pluginPaths)
		appendBuildRoot(globalPaths)
		appendBuildRoot(wholeArchivePaths)
		appendBuildRoot(dynamicPaths)
		appendBuildRoot(ccPaths)
		appendBuildRoot(objcopyPaths)
		na.vfs.commit(len(buildRootBlock))

		buildRootBlock = buildRootBlock[:len(buildRootBlock):len(buildRootBlock)]
	})

	scriptChunks := [8][]VFS{}
	nScripts := 0

	for _, s := range ldScriptInputs {
		if s == copyFsToolsVFS && !emitCopy {
			continue
		}

		if cl := scripts[s.rel()]; cl != nil {
			scriptChunks[nScripts] = cl
		} else {
			scriptChunks[nScripts] = na.srcChunk(s)
		}

		nScripts++
	}

	chunks := na.inputs.alloc(2 + nScripts + len(extra))[:0]

	chunks = append(chunks, peerLibChunk, buildRootBlock)
	chunks = append(chunks, scriptChunks[:nScripts]...)
	chunks = append(chunks, extra...)
	na.inputs.commit(len(chunks))

	return InputChunks(chunks[:len(chunks):len(chunks)])
}

// The archives of the link closure that are not outputs of a direct peer, sorted: a module
// builds from its direct peers only, and reaches the others through them.
func (e *EmitContext) transitivePeerOutputs(paths []VFS) []VFS {
	var out []VFS

	for _, p := range paths {
		if !slices.Contains(e.directPeerOutputs, p) {
			out = append(out, p)
		}
	}

	slices.Sort(out)

	return out
}
