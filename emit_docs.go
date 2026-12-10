package main

import (
	"path"
	"slices"
	"strings"
)

var (
	docsKV           = KV{P: pkDO, PC: pcLightCyan, ShowOut: true}
	docsRequirements = Requirements{CPU: 4, Network: nwRestricted, RAM: 32}
)

func (e *EmitContext) genDocs() *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	module := instance.Path.relString()

	var peers []VFS
	var closures [][]ResourceDecl

	var resourcePeers []string

	for _, self := range e.confSelfPeers() {
		peers = append(peers, self.result.DocsClosure...)
		closures = append(closures, self.result.ResourceGlobalClosure)
	}

	for _, p := range d.peerdirs {
		peer := p.string()

		if !e.docsPeerDirectory(p.str()) {
			continue
		}

		switch ctx.moduleName(peer) {
		case tokDocs, tokDocsLibrary, tokProtoLibrary:
		case tokResourcesLibrary:
			// PEERDIR_TAGS of the documentation modules (build/conf/docs.conf) take no
			// resource library: a PEERDIR of the makefile to one is reported, the resource
			// peers of the configuration (PEERDIR+=build/platform/yfm) are optional.
			if slices.Contains(d.explicitPeers, p) {
				e.incompatiblePeer(peer)

				continue
			}

			resourcePeers = append(resourcePeers, peer)

			continue
		case 0:
			continue
		default:
			e.incompatiblePeer(peer)

			continue
		}

		res := e.genPeerModule(e.derivePeerInstance(peer))

		if res == nil || res.excluded {
			e.incompatiblePeer(peer)

			continue
		}

		peers = append(peers, res.DocsClosure...)
		closures = append(closures, res.ResourceGlobalClosure)
	}

	if instance.Kind == KindDocsLib && d.docs.plantuml {
		resourcePeers = append(resourcePeers, "build/platform/java/jdk/jdk21")
	}

	globals := e.scriptModuleResources(closures, resourcePeers...)

	e.emitDeclaredProducers(nil)

	generated := dedup(e.outs)

	for _, out := range generated {
		e.codegen.use(out)
	}

	peers = dedup(peers)

	env := Environment{s: &e.frame.ifEnv}
	out := build(module, "/", env.string(envREALPRJNAME), env.string(envMODULE_SUFFIX))
	res := &ModuleEmitResult{ModuleStmtName: d.moduleStmt.Name, ResourceGlobalClosure: globals}

	switch instance.Kind {
	case KindBin:
		res.LDRef, res.LDPath = e.docsRender(out, peers, true), ptr(out)
		res.isPROGRAM = true
	case KindDocsLib:
		res.LDRef, res.LDPath = e.docsRender(out, peers, false), ptr(out)
		res.DocsClosure = []VFS{out}
	default:
		ref := e.docsLibrary(out, generated, instance.Kind == KindDocsInternal)

		res.ARRef, res.ARPath, res.LDRef, res.LDPath = ref, ptr(out), ref, ptr(out)
		res.DocsClosure = append(peers, out)
	}

	ctx.memoPut(instance, res)

	return res
}

func (e *EmitContext) docsNode(cmds []Cmd, inputs, buildFrom, outputs, needs []VFS, render, module bool, env EnvVars, resources []STR, foreign ...NodeRef) NodeRef {
	na := e.ctx.na

	node := NodeSpec{Node: Node{Module: module, Cmds: na.cmdList(cmds...), Inputs: na.rootInputList(na.vfsList(dedup(inputs)...)), Outputs: na.vfsList(outputs...),
		KV: &docsKV, Env: env, Platform: e.instance.Platform,
		Resources: na.strs.list(resources...), ForeignDepRefs: na.refList(foreign...)}, input: InputSpec{roots: na.inputList(na.vfsList(dedup(buildFrom)...))},
	}

	if render {
		node.Requirements = &docsRequirements
	}

	return e.emitLazyModuleNode(node, needs)
}

func (e *EmitContext) emitDocsCopy(c DocsCopy) {
	module := e.instance.Path.relString()
	dst := buildJoinClean(module, c.namespace)
	args := []string{"--source-root", "$(S)", "--build-root", "$(B)", "--src-dir", c.from, "--dst-dir", build(module).string() + "/" + c.namespace}

	args = append(args, c.files...)

	inputs := scriptInputs("copy_docs_files.py", "process_command_files.py")

	var outputs []VFS

	for _, file := range c.files {
		inputs = append(inputs, docsSource(strings.TrimRight(c.from, "/")+"/"+file))
		outputs = append(outputs, buildJoinClean(dst.relString(), file))
	}

	e.docsNode([]Cmd{e.pythonScriptCmd("copy_docs_files.py", args...)}, inputs, inputs, outputs, nil, false, false, envVarsVCS, usesPython3)
	e.outs = append(e.outs, outputs...)
}

func (e *EmitContext) docsLibrary(out VFS, generated []VFS, internal bool) NodeRef {
	docs := e.d.docs
	module := e.instance.Path.relString()
	bindir := build(module).string()

	var args []string

	for _, dir := range docs.dirs {
		ns := dir

		if internal {
			ns = "."
		}

		args = append(args, "--docs-dir", dir, ns)
	}

	ns := module

	if internal {
		ns = "."
	}

	args = append(args, "--bin-dir", bindir, ns)

	for _, out := range generated {
		args = append(args, out.string())
	}

	args = append(args, "--dest-dir", bindir+"/__s", "--source-root", "$(S)", "--build-root", "$(B)", "--srcs")

	for _, src := range docs.sources {
		args = append(args, src.string())
	}

	args = append(args, "--include-srcs")

	for _, src := range docs.includes {
		args = append(args, src.string())
	}

	if internal {
		args = append(args, "--skip-namespace", module+"/")
	}

	cmds := []Cmd{e.pythonScriptCmd("copy_docs_files_to_dir.py", args...), e.pythonScriptCmd("tar_sources.py", "--output", out.string(), "--input", bindir+"/__s")}
	inputs := append([]VFS{}, generated...)

	inputs = append(inputs, scriptInputs("copy_docs_files_to_dir.py", "process_command_files.py")...)
	inputs = append(inputs, docs.implicit...)
	inputs = append(inputs, docs.sources...)
	inputs = append(inputs, docs.includes...)
	inputs = append(inputs, buildScriptsTarSourcesPy)

	return e.docsNode(cmds, inputs, inputs, []VFS{out}, generated, false, true, envVarsVCS, usesPython3)
}

// The .CMD of DOCSBOOK and DOCSLIB (build/conf/docs.conf), $_DOCS_YFM_CMD and the manifest
// steps of the book, rendered from the configuration by the command engine with $TARGET and
// $PEERS of the module. What the configuration leaves to its macros is set the way they
// set it: PROCESS_DOCS (build/plugins/docs.py) puts the template variables of DOCS_VARS in
// $_DOCS_VARS_FLAG as --vars and a JSON string of their JSON object, and
// _DOCS_YFM_USE_PLANTUML, active in DOCSLIB, adds $_DOCS_PLANTUML_ENV to $_DOCS_ENV, the
// plantuml tool to $_DOCS_EXTRA_TOOLS and the font configuration to the peers.
func (e *EmitContext) docsRender(out VFS, peers []VFS, book bool) NodeRef {
	ctx, instance, d := e.ctx, e.instance, e.d
	docs := d.docs
	env := Environment{s: &e.frame.ifEnv}

	if docs.plantuml && !book {
		fontModule := "contrib/java/openjdk-fontconfig"

		if peerYaMakeExists(ctx.fs, source(fontModule)) {
			res := e.genPeerModule(ModuleInstance{Path: source(fontModule), Kind: KindLib, Platform: instance.Platform})

			if res.LDPath != nil {
				peers = append(peers, *res.LDPath)
			}
		}

		env.appendANYs(internEnv("_DOCS_ENV"), []ANY{internStr("$_DOCS_PLANTUML_ENV").any()})
		env.appendANYs(internEnv("_DOCS_EXTRA_TOOLS"), []ANY{internStr(`${hide;tool:"contrib/tools/plantuml"}`).any()})
	}

	if docs.varsJSON != "" {
		env.setString(internEnv("_DOCS_VARS_FLAG"), "--vars "+string(appendPyJSONString(nil, docs.varsJSON)))
	}

	text := instance.Platform.conf.moduleCommand(d.confModule)

	if text == "" {
		throwFmt("gen: %s: module %s has no .CMD", instance.Path.relString(), d.moduleStmt.Name.string())
	}

	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings = arena
		ev.locals = nil

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, d.moduleStmt.Name.str())

	targets := [1]ANY{out.any()}
	peerArgs := make([]ANY, len(peers))

	for i, peer := range peers {
		peerArgs[i] = peer.any()
	}

	ev.peers = peers
	ev.locals = []confMacroBinding{{name: strTARGET, values: targets[:], bound: true}, {name: strPeers, values: peerArgs, bound: true}}
	ev.render(ctx.cmdFragment(internStr(text)).script)

	node, _ := ev.node(e, out)

	node.Module = true

	return e.emitLazyModuleNode(node, peers)
}

// The checks TModuleBuilder makes of the directory a PEERDIR names, before it looks for a
// variant of the peer: the module's own directory, a file, a missing directory or one without
// ya.make, a makefile without modules. Reports false when the PEERDIR was rejected.
func (e *EmitContext) docsPeerDirectory(dir STR) bool {
	ctx, instance := e.ctx, e.instance
	where := makeFileWhere(instance.Path.relString())

	if !dir.cleanPath() {
		dir = internStr(path.Clean(dir.string()))
	}

	target := dir.source()

	if target == instance.Path {
		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: moduleNodeName(instance, &ModuleEmitResult{}, e.d.moduleStmt) + " has PEERDIR to its own dir"})

		return false
	}

	if !ctx.fs.listdir(dir).listable() {
		if present, isDir := ctx.fs.existsID(srcRootRel, dir); present && !isDir {
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "[[alt1]]PEERDIR[[rst]] to non-directory $S/" + dir.string()})

			return false
		}
	}

	if !ctx.fs.isFileID(dir, strYaMake) {
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "[[alt1]]PEERDIR[[rst]] to " + ctx.missingDirectory(dir) + "[[imp]]$S/" + dir.string() + "[[rst]]"})

		return false
	}

	if ctx.dirDeclaration(target, ctx.target) == nil {
		ctx.noModuleRef(target)
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "No modules for [[alt1]]PEERDIR[[rst]] in [[imp]]$S/" + dir.string() + "[[rst]]"})

		return false
	}

	return true
}
