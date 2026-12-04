package main

import (
	"path"
	"slices"
	"strings"
)

var (
	javaReqCPU4         = Requirements{CPU: 4, Network: nwRestricted, RAM: 32}
	javaReqNetworkAll   = Requirements{CPU: 1, Network: nwFull, RAM: 32}
	resourceGlobalBases = map[STR]STR{}
	recentResourceNames recentSTRs
)

var recentResourcePaths struct {
	root   [4]VFS
	suffix [4]string
	path   [4]ANY
	next   int
}

type javaNodeBuilder struct {
	inputContext *EmitContext
	inputRoots   []VFS
	textInputs   []VFS
	ctx          *GenCtx
	p            *Platform
	cmds         []Cmd
	inputs       []VFS
	modulePeers  []VFS
	outputs      []VFS
	deps         []NodeRef
	resources    []STR
	kv           KV
	exts         []KVExt
	req          *Requirements
	env          EnvVars
}

func (b *javaNodeBuilder) useResource(id STR) {
	for _, r := range b.resources {
		if r == id {
			return
		}
	}

	b.resources = append(b.resources, id)
}

func (b *javaNodeBuilder) cmd(args []ANY, cwd VFS, extra ...EnvVar) {
	b.cmdIn(args, cwd.cwd(), extra...)
}

func (b *javaNodeBuilder) cmdIn(args []ANY, cwd ANY, extra ...EnvVar) {
	b.cmdChunks(b.ctx.na.chunkList(b.ctx.na.anyList(args...)), cwd, extra...)
}

func (b *javaNodeBuilder) cmdChunks(args ArgChunks, cwd ANY, extra ...EnvVar) {
	for _, e := range extra {
		b.env.setCommandEntry(e)
	}

	env := b.ctx.javaCommandEnvironment(extra)
	b.cmds = append(b.cmds, Cmd{CmdArgs: args, Cwd: cwd, Env: env})
}

func (ctx *GenCtx) javaCommandEnvironment(entries EnvVars) EnvVars {
	if len(entries) == 0 {
		return envVarsVCS
	}

	slot := &ctx.javaEnvMemo[min(len(entries), len(ctx.javaEnvMemo)-1)]
	*slot = entries.withCommandDefaults(ctx.na, *slot)
	return *slot
}

func (b *javaNodeBuilder) input(vs ...VFS) {
	b.inputs = append(b.inputs, vs...)
}

func (b *javaNodeBuilder) script(v VFS) VFS {
	b.inputs = append(b.inputs, v)

	return v
}

func (b *javaNodeBuilder) python(script VFS) []ANY {
	b.useResource(strYMakePython3Name)

	return []ANY{javaPython3.any(), b.script(script).any()}
}

func (b *javaNodeBuilder) fsTools(args ...ANY) []ANY {
	out := b.python(antlr4FsToolsVFS)

	b.script(buildScriptsProcessCommandFilesPy)

	return append(out, args...)
}

func (b *javaNodeBuilder) setKV(p ProcKind, pc PColor, showOut bool) {
	b.kv.P = p
	b.kv.PC = pc
	b.kv.ShowOut = b.kv.ShowOut || showOut
}

func (ctx *GenCtx) javaBuilderReq(jm *JavaModule, req *Requirements) *javaNodeBuilder {
	b := ctx.javaBuilder(jm)

	b.req = req

	return b
}

func (ctx *GenCtx) javaBuilder(jm *JavaModule) *javaNodeBuilder {
	return &javaNodeBuilder{ctx: ctx, p: jm.instance.Platform}
}

func (ctx *GenCtx) javaReg(jm *JavaModule) *CodegenRegistry {
	return ctx.scannerForPlatform(jm.instance.Platform).codegen
}

func (b *javaNodeBuilder) use(out VFS) NodeRef {
	if info := b.ctx.scannerForPlatform(b.p).codegen.use(out); info != nil {
		return info.ProducerRef
	}

	return 0
}

func (b *javaNodeBuilder) emitTo(ref NodeRef) {
	platform := b.p
	na := b.ctx.na
	env := envVarsVCS

	if len(b.cmds) == 1 {
		env = b.cmds[0].Env
	} else if len(b.env) > 0 {
		env = b.ctx.javaCommandEnvironment(b.env)
	}

	kv := new(KV)

	*kv = b.kv

	node := NodeSpec{Node: Node{Platform: platform,
		Cmds: na.cmdList(b.cmds...),
		Env:  env, KV: kv,
		Extra:        nodeExtraKVExts(b.exts),
		Outputs:      na.vfsList(b.outputs...),
		Requirements: b.req,
		DepRefs:      na.refList(dedupRefs(b.deps)...),
		Resources:    b.resources},
	}

	if b.inputContext == nil {
		node.Inputs = na.rootInputList(na.dedupClosure(b.inputs))
	} else {
		roots := na.dedupClosure(b.inputRoots)

		node.Inputs = na.rootInputList(roots)
		node.input.roots = node.Inputs
		node.input.text = b.textInputs
		b.inputContext.resolveNodeCodegenDeps(&node)

		var inputs []VFS

		dedupers.with(func(deduper *DeDuper) {
			for _, in := range roots {
				deduper.addStable(in.strID())
			}

			inputs = na.vfs.alloc(len(b.inputs))[:0]

			for _, in := range b.inputs {
				if deduper.addStable(in.strID()) {
					inputs = append(inputs, in)
				}
			}

			na.vfs.commit(len(inputs))
		})

		node.Inputs = na.rootInputList(inputs[:len(inputs):len(inputs)], node.Inputs...)
	}

	b.ctx.emit.emitReservedNodePtr(&node.Node, ref)
}

func dedupVFSKeepOrder(vs []VFS) []VFS {
	seen := make(map[VFS]bool, len(vs))
	out := vs[:0:0]

	for _, v := range vs {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}

	return out
}

func (jm *JavaModule) outputs() []VFS {
	d := jm.data

	switch jm.unit.kind {
	case juContrib, juExternal:
		outs := []VFS{jm.target, build(jm.dir, "/", jm.name, "-sources.jar")}

		if jm.unit.kind == juContrib && d.sbomComponent {
			outs = append(outs, build(jm.dir, "/", jm.name, ".component.sbom"))
		}

		return outs
	case juIJar, juTest:
		return []VFS{jm.target}
	case juRunnable:
		return jm.runnableOutputs()
	case juJar:
		outs := []VFS{jm.target}

		if d.withKotlin {
			outs = append(outs, build(jm.dir, "/all-kt-sources.txt"))
		}

		if jm.unit.sub == KindJavaFull && d.abiJar && d.withKotlin && !d.uberjar {
			outs = append(outs, build(jm.dir, "/", jm.name, "-stripped.jar"))
		}

		if d.sourcesJar {
			outs = append(outs, build(jm.dir, "/", jm.name, "-sources.jar"))
		}

		if d.lintLevel != "none" {
			outs = append(outs, build(jm.dir, "/lint-java.srclst"))
		}

		return outs
	}

	return nil
}

func (ctx *GenCtx) javaRegisterOutputs(jm *JavaModule, frame *ModuleFrame) {
	if jm.unit.fbs {
		ctx.javaRegisterFbsSources(jm)
	}

	if jm.unit.kind == juJar {
		ctx.javaRegisterSwigJsrcs(jm)
		ctx.javaRegisterRunPrograms(jm)
	}

	ctx.javaRegisterProducers(jm, frame)
	ctx.javaRegisterFiles(jm)

	bindCompile := jm.unit.kind == juJar || jm.unit.kind == juExternal
	bindProto := jm.unit.proto && len(jm.data.protoSrcs)+len(jm.data.evSrcs) != 0
	// Bind against the active module and its registered producers.
	env := Environment{s: &frame.ifEnv}
	if bindCompile || bindProto {
		ctx.javaBindCommandResources(jm, env)
	}
	if bindCompile {
		ctx.javaBindCompileCommands(jm, env)
	}
	if bindProto {
		ctx.javaBindProtoCommands(jm, env)
	}

	outs := jm.outputs()

	if len(outs) == 0 {
		return
	}

	jm.outRef = ctx.emit.reserve()

	pending := ctx.javaPendingEmit(func() { ctx.javaEmit(jm) })
	reg := ctx.javaReg(jm)

	if jm.unit.kind == juExternal {
		node := ctx.na.nodes.one()

		*node = Node{Ref: jm.outRef, Outputs: outs}

		scanner := ctx.scannerForPlatform(jm.instance.Platform)
		id := scanner.addInputFix(node, outs[0], fixProducer)

		scanner.fixer.entries.s[id-1].pending = pending
		pending = nil
		ctx.emit.nodes.s[jm.outRef] = node
	}

	for _, out := range outs {
		reg.register(GeneratedFileSpec{
			OutputPath:      out,
			OwnerModule:     jm.path,
			OwnerChain:      jm.owned,
			ProducerRef:     jm.outRef,
			ProducerMainOut: outs[0],
			OnUse:           pending,
		})
	}

	if deps := ctx.javaIncludedDeps(jm); deps != nil {
		reg.forwardModuleIncludedDeps(jm.target, deps)
	}
}

func (jm *JavaModule) acceptsInput(out VFS) bool {
	ext := path.Ext(out.relString())

	switch jm.unit.kind {
	case juJar:
		if ext != ".jsrc" && ext != ".java" && ext != ".jar" && ext != ".mf" && ext != ".gentar" && ext != ".kt" {
			return false
		}
	case juExternal:
		if ext != ".jsrc" && ext != ".java" && ext != ".jar" && ext != ".mf" {
			return false
		}
	}

	return true
}

func (ctx *GenCtx) javaRegisterFiles(jm *JavaModule) {
	reg := ctx.javaReg(jm)

	for _, file := range jm.data.buildFiles {
		if v, _ := moduleRootedVFS(jm.dir, file); strings.HasPrefix(v.relString(), jm.dir+"/") && reg.lookup(v) != nil {
			ctx.onWarn(Warn{Kind: WarnDupSrc, Where: makeFileWhere(jm.dir), Error: ymakeVFS(v) + " was already added in this project. Skip command: 0"})
		}
	}

	for _, file := range jm.data.files {
		dst := copyFileOutputVFS(jm.dir, file)

		if !jm.acceptsInput(dst) {
			continue
		}

		jm.macroOuts = append(jm.macroOuts, dst)

		if reg.lookup(dst) != nil {
			continue
		}

		src := copyFileInputVFS(ctx.fs, jm.path, file)
		ref := ctx.emit.reserve()

		pending := ctx.javaPendingEmit(func() {
			node := composeCPNode(jm.instance, src, dst, nil, ModuleToolchain{Python3: javaPython3.any()}, ctx.scripts, ctx.na)

			ctx.emit.emitReservedNodePtr(&node.Node, ref)
		})

		reg.register(GeneratedFileSpec{
			OutputPath:      dst,
			SourcePath:      src,
			OwnerModule:     jm.path,
			OwnerChain:      jm.owned,
			ProducerRef:     ref,
			ProducerMainOut: dst,
			OnUse:           pending,
		})
	}
}

func (ctx *GenCtx) javaRegisterProducers(jm *JavaModule, frame *ModuleFrame) {
	if len(jm.data.fromSandboxes) == 0 && len(jm.data.runPython) == 0 && len(jm.data.copyFiles) == 0 && len(jm.data.runPrograms) == 0 && len(jm.data.bundles) == 0 {
		return
	}

	d := &frame.d

	d.reset()

	d.moduleStmt = &ModuleStmt{Name: jm.stmt}
	d.unit.Type = jm.stmt
	d.fromSandboxes = append(d.fromSandboxes, jm.data.fromSandboxes...)
	d.runPython = append(d.runPython, jm.data.runPython...)
	d.copyFiles = append(d.copyFiles, jm.data.copyFiles...)
	d.runPrograms = append(d.runPrograms, jm.data.runPrograms...)
	d.bundles = append(d.bundles, jm.data.bundles...)
	d.srcDirs = append(d.srcDirs, jm.data.srcDirs...)
	d.tc = ModuleToolchain{Python3: javaPython3.any()}
	d.cc.TC = d.tc
	d.scanCtx = newModuleScanContext(ctx, jm.instance, d, nil, nil, nil, nil)

	frame.peerCtx = PeerContext{ResourceGlobals: ctx.javaResourceGlobals(jm)}

	e := newEmitContextIn(frame, ctx, jm.instance, d, &frame.peerCtx)

	e.emitDeclaredProducers(nil)

	// Module input extensions take precedence over noauto, including for
	// redirected stdout. Other outputs enter through explicit source bindings.
	for _, index := range e.prodOrder {
		for _, out := range e.prodPos[index].outs {
			if info := e.codegen.lookup(out); info != nil && jm.acceptsInput(info.OutputPath) {
				jm.macroOuts = javaPushUniq(jm.macroOuts, info.OutputPath)
			}
		}
	}
}

func (b *javaNodeBuilder) macroOuts(jm *JavaModule) {
	for _, out := range jm.macroOuts {
		b.input(out)
		b.deps = append(b.deps, b.use(out))
	}
}

func (ctx *GenCtx) javaPendingEmit(fn func()) *PendingEmit {
	p := ctx.na.pending.one()

	*p = PendingEmit{fn: fn, publication: ctx.emit.pendingPublication()}

	return p
}

func (ctx *GenCtx) javaEmit(jm *JavaModule) {
	switch jm.unit.kind {
	case juContrib:
		ctx.javaEmitContrib(jm)
	case juExternal:
		ctx.javaEmitExternal(jm)
	case juJar:
		ctx.javaEmitJar(jm)
	case juIJar:
		ctx.javaEmitIJar(jm)
	case juRunnable:
		ctx.javaEmitRunnable(jm)
	case juTest:
		ctx.javaEmitTest(jm)
	}
}

func (ctx *GenCtx) javaEmitTest(jm *JavaModule) {
	closure := ctx.javaManagedPeersClosure(jm)
	runBf := build(jm.dir, "/run-bf.txt")
	b := ctx.javaBuilder(jm)
	w := b.python(buildScriptsWriterPy)

	b.script(buildScriptsProcessCommandFilesPy)

	w = append(w, strFile.any(), runBf.any(), strQ.any(), strM.any(), strYaStartCommandFile.any())

	for _, p := range javaClosureJars(closure, srcExtJar) {
		w = append(w, p.any())
	}

	b.cmd(append(w, strYaEndCommandFile.any()), 0)
	b.cmd(append(b.python(buildScriptsMakeManifestFromBfPy), runBf.any(), jm.target.any()), 0)
	b.closure(closure, ctx.javaManagedLen(jm))
	b.macroOuts(jm)
	b.setKV(pkJT, pcNone, false)
	b.outputs = []VFS{jm.target}
	b.emitModule(jm)
}

func (ctx *GenCtx) javaResourceGlobals(jm *JavaModule) []ResourceDecl {
	if jm.resourceGlobalsDone {
		return jm.resourceGlobals
	}

	// Peer resolution can generate modules and borrow the deduper.
	managed := ctx.javaManagedOf(jm)
	out := slices.Clip(jm.globals)

	if len(managed.mods)+len(managed.foreign) != 0 {
		dedupers.with(func(seen *DeDuper) {
			for _, decl := range jm.globals {
				seen.addStable(decl.strID())
			}

			add := func(decls []ResourceDecl) {
				for _, decl := range decls {
					if seen.addStable(decl.strID()) {
						out = append(out, decl)
					}
				}
			}

			for _, id := range managed.mods {
				add(ctx.jc.byID[id].globals)
			}
			for _, peer := range managed.foreign {
				add(peer.foreign.privateResourceGlobals)
			}
		})
	}

	jm.resourceGlobals, jm.resourceGlobalsDone = out[:len(out):len(out)], true

	return jm.resourceGlobals
}

func resourceGlobalBase(global STR) STR {
	if base, ok := resourceGlobalBases[global]; ok {
		return base
	}

	base := internStr(strings.TrimSuffix(global.string(), resourceGlobalSuffix))

	resourceGlobalBases[global] = base

	return base
}

func javaGlobalsOf(decls []ResourceDecl) map[STR]VFS {
	out := make(map[STR]VFS, len(decls))

	for _, decl := range decls {
		out[resourceGlobalBase(decl.GlobalVar)] = decl.Value
	}

	return out
}

func (ctx *GenCtx) javaGlobals(jm *JavaModule) map[STR]VFS {
	if jm.globalsByName != nil {
		return jm.globalsByName
	}

	jm.globalsByName = javaGlobalsOf(ctx.javaResourceGlobals(jm))

	return jm.globalsByName
}

func (b *javaNodeBuilder) resourcePath(globals map[STR]VFS, name, suffix string) ANY {
	id := recentResourceNames.interned(name)
	v, ok := globals[id]

	if !ok {
		return internStr(suffix).any()
	}

	b.useResource(id)

	c := &recentResourcePaths

	for i := range c.root {
		if c.root[i] == v && c.path[i] != 0 && c.suffix[i] == suffix {
			return c.path[i]
		}
	}

	path := internV(v.string(), suffix)

	c.root[c.next], c.suffix[c.next], c.path[c.next] = v, path.string()[len(path.string())-len(suffix):], path.any()
	c.next = (c.next + 1) & 3

	return path.any()
}

func javaJDKResource(jdk string) string {
	return "JDK" + jdk
}

func (ctx *GenCtx) javaEmitContrib(jm *JavaModule) {
	d := jm.data
	b := ctx.javaBuilder(jm)
	bindir := jm.path.rel().build()
	srcJar := build(jm.dir, "/", jm.name, "-sources.jar")
	globals := ctx.javaGlobals(jm)
	jdk := javaJDKResource(d.jdkReal)

	b.outputs = jm.outputs()

	fetch := func(id STR, out VFS) {
		args := b.python(buildScriptsFetchFromSandboxPy)

		b.script(buildScriptsFetchFromPy)

		args = append(args,
			strResourceFile.any(), internV("$(RESOURCE_ROOT)/sbr/", id.string(), "/resource").any(),
			strResourceId.any(), id.any(),
			strCopyTo.any(), out.any())

		b.cmd(args, bindir)
		b.setKV(pkSB, pcYellow, true)
		b.req = &javaReqNetworkAll
	}

	switch {
	case !d.jarResource.isEmpty():
		fetch(d.jarResource, jm.target)
	case d.localJar != "":
		local := source(jm.dir, "/", d.localJar)

		b.input(local)
		b.cmd(b.fsTools(strCopy.any(), local.any(), jm.target.any()), 0)
		b.setKV(pkFS, pcYellow, false)
	default:
		mf := build(jm.dir, "/", jm.name, ".jar.__vcs_version__.mf")

		b.cmd(append(b.python(ldVcsInfoVFS), strOutputJava.any(), bldVcsJson.any(), mf.any()), 0)
		b.cmd([]ANY{b.resourcePath(globals, jdk, "/bin/jar"), strCfvm.any(), jm.target.any(), mf.any(), str4.any()}, bindir)
		b.setKV(pkFS, pcYellow, false)
		b.deps = append(b.deps, ctx.vcsRef)
	}

	switch {
	case !d.srcResource.isEmpty():
		fetch(d.srcResource, srcJar)
	case d.localSourcesJar != "":
		local := source(jm.dir, "/", d.localSourcesJar)

		b.input(local)
		b.cmd(b.fsTools(strCopy.any(), local.any(), srcJar.any()), 0)
		b.setKV(pkFS, pcYellow, false)
	default:
		fake := build(jm.dir, "/fake-src")

		b.cmd(b.fsTools(strMd.any(), fake.any()), 0)
		b.cmd([]ANY{b.resourcePath(globals, jdk, "/bin/jar"), strCfvm2.any(), srcJar.any(), str4.any()}, fake)
		b.setKV(pkFS, pcYellow, false)
	}

	if d.sbomComponent {
		args := append(b.python(source(sbomGenScriptRel)), strOutput.any(), build(jm.dir, "/", jm.name, ".component.sbom").any(),
			strType.any(), strLibrary.any(), strPath.any(), jm.path.rel().any(), strVer.any())

		if d.modver != "" {
			args = append(args, internStr(d.modver).any())
		}

		args = append(args, strLang.any(), strJava4.any())

		b.cmd(args, 0)
	}

	b.emitModule(jm)
}

func (ctx *GenCtx) javaEmitExternal(jm *JavaModule) {
	d := jm.data
	globals := ctx.javaGlobals(jm)
	closure := ctx.javaManagedPeersClosure(jm)
	srcJar := build(jm.dir, "/", jm.name, "-sources.jar")
	b := ctx.javaBuilderReq(jm, &javaReqCPU4)
	autoInputs := append([]VFS{}, jm.macroOuts...)

	if jm.unit.proto {
		scanCtx := newScanContext(ctx.na, ctx.parsers, nil, nil, nil, includeScannerBasePaths(jm.instance.Platform))

		scanCtx.protoInclude = ctx.na.vfsList(jm.protoInclude...)

		for _, recipe := range d.protoCommands {
			if extIsGztproto(recipe.source.relString()) {
				ctx.gztProtoSource(jm.instance, recipe.source, scanCtx, jm.protoInclude)
			}
		}

		for _, recipe := range d.protoCommands {
			if extIsEv(recipe.source.relString()) {
				ctx.javaEmitEvProto(jm, scanCtx, recipe.source, recipe.input)
			}

			autoInputs = append(autoInputs, ctx.javaEmitProtoPB(jm, scanCtx, recipe))
		}

		d.protoCommands = nil
	}

	jdk := javaJDKResource(d.jdkReal)
	extJDK := "JDK17"

	if d.hasPerModuleJDK {
		extJDK = jdk
	}

	args := b.python(buildScriptsCompileJavaPy)

	args = append(args,
		strYaStartCommandFile.any(),
		strJavaBin.any(), b.resourcePath(globals, extJDK, "/bin/java"),
		strJavacBin.any(), b.resourcePath(globals, extJDK, "/bin/javac"),
		strJarBin.any(), b.resourcePath(globals, jdk, "/bin/jar"),
		strKotlinCompiler.any(), b.resourcePath(globals, "KOTLIN_COMPILER", "/kotlin-compiler.jar"),
		strJarOutput.any(), jm.target.any(),
		strSrcsJarOutput.any(), srcJar.any(),
	)

	for _, in := range autoInputs {
		args = append(args, in.any())
	}

	args = append(args, strDelim.any())
	args = b.appendJavacOpts(args, d.javacOpts)
	args = append(args, strSource.any(), str11.any(), strTarget.any(), str11.any(), strDelim.any())

	for e := range closure {
		args = append(args, e.path.any())
	}

	args = append(args, strDelim.any(), strNoStdlib.any(), strModuleName.any(), internStr(jm.name).any())
	args = append(args, b.renderKotlincOpts(globals, d.kotlincOpts.cur)...)
	args = append(args, strJvmTarget.any(), internStr(javaKotlinJVMTarget(d.jdkReal)).any(), strYaEndCommandFile.any())

	b.compileCommand(args, d.compileEnv)
	b.input(autoInputs...)

	for _, s := range []string{"build/scripts/java_command_file.py", "build/scripts/process_command_files.py", "build/scripts/javac_daemon_client.py", "build/scripts/JavacDaemon.jar", "build/scripts/canonicalize_java_abi_jar.py"} {
		b.script(source(s))
	}

	b.setKV(pkJV, pcLightBlue, true)
	b.outputs = []VFS{jm.target, srcJar}
	b.closure(closure, ctx.javaManagedLen(jm))

	for _, in := range autoInputs {
		b.deps = append(b.deps, b.use(in))
	}

	b.emitModule(jm)
}

func javaKotlinJVMTarget(jdk string) string {
	switch jdk {
	case "8":
		return "1.8"
	case "26":
		return "25"
	}

	return jdk
}

func (b *javaNodeBuilder) closure(closure javaClosureSeq, n int) {
	b.inputs = slices.Grow(b.inputs, n)
	b.deps = slices.Grow(b.deps, n)

	for e := range closure {
		ref := NodeRef(0)

		switch {
		case e.java != nil:
			ref = b.use(e.path)
		case e.foreign.LDPath != nil:
			ref = e.foreign.LDRef

			if lazy := b.use(e.path); lazy != 0 {
				ref = lazy
			}
		case e.foreign.GlobalPath != nil && e.foreign.GlobalRef != nil && e.path == *e.foreign.GlobalPath:
			ref = *e.foreign.GlobalRef
		}

		if ref != 0 {
			b.inputs = append(b.inputs, e.path)
			b.deps = append(b.deps, ref)
		}
	}
}

func (ctx *GenCtx) javaEmitEvProto(jm *JavaModule, scanCtx *ScanContext, ev, out VFS) {
	b := ctx.javaBuilder(jm)

	b.cmd(b.fsTools(strCopy.any(), ev.any(), out.any()), 0)
	b.input(ev)

	view := ctx.scannerForPlatform(jm.instance.Platform).walkClosure(ev, scanCtx, scanDomainProto)

	for _, bucket := range view.bucketList() {
		b.input(bucket...)
	}

	b.setKV(pkEV, pcYellow, false)
	b.outputs = []VFS{out}

	ref := ctx.emit.reserve()

	ctx.javaReg(jm).register(GeneratedFileSpec{
		OutputPath:      out,
		OwnerModule:     jm.path,
		OwnerChain:      jm.owned,
		ProducerRef:     ref,
		ProducerMainOut: out,
		OnUse:           ctx.javaPendingEmit(func() { b.emitTo(ref) }),
	})
}

type javaProtoCommand struct {
	source  VFS
	input   VFS
	outputs []VFS
	inputs  []javaProtoInput
	cmd     Cmd
}

type javaProtoInput struct {
	path VFS
	tool NodeRef
}

func javaProtoOutputPath(dir string, flags macroFlags, operand ANY, name string) VFS {
	switch {
	case vfsHasPrefix(name):
		name = name[vfsPrefixLen:]
	case operand.vfs() != 0 && flags&modCutPath != 0:
		// A transformed basename keeps its input directory until the output
		// path is made relative to the module or to the build root.
		name = joinRel(path.Dir(operand.vfs().relString()), name)
	default:
		return buildJoinClean(dir, name)
	}

	if flags&modNoRel == 0 {
		name = joinRel(dir, composeSrcDirOutputRel(dir, name))
	}

	return buildClean(name)
}

func (ctx *GenCtx) javaBindProtoCommands(jm *JavaModule, env Environment) {
	d := jm.data
	conf := jm.instance.Platform.conf
	const name = "_JAVA_PROTO_CMD"
	command, macro := conf.program.commands[name], conf.alias(internStr(name))

	if command == nil || macro == nil || len(macro.sig.positional) != 1 {
		throwFmt("%s: missing configured Java protoc command with one file parameter", jm.dir)
	}

	commands := make([]javaProtoCommand, 0, len(d.protoSrcs)+len(d.evSrcs))
	var gazetteer []javaProtoCommand

	for _, src := range d.protoSrcs {
		input := resolveSourceOrGeneratedANY(ctx, jm.instance, src, d.srcDirs)

		if extIsGztproto(src.string()) {
			gazetteer = append(gazetteer, javaProtoCommand{source: input, input: gztProtoOutput(input)})
		} else {
			commands = append(commands, javaProtoCommand{source: input, input: input})
		}
	}

	commands = append(commands, gazetteer...)

	for _, src := range d.evSrcs {
		input := resolveSourceVFS(ctx, jm.instance, src, d.srcDirs)
		base := path.Base(input.relString())
		proto := build(jm.dir, "/", strings.TrimSuffix(base, path.Ext(base)), "_ev.proto")
		commands = append(commands, javaProtoCommand{source: input, input: proto})
	}

	include := make([]ANY, 2, 2+len(jm.protoInclude))
	include[0], include[1] = bldRootDirVFS.any(), srcRootDirVFS.any()

	for _, dir := range jm.protoInclude {
		include = append(include, dir.any())
	}

	var file [1]ANY
	var envScratch [8]EnvVar
	vars := EnvVars(envScratch[:0])
	var resources []STR
	var inputs []javaProtoInput
	var outputs []VFS
	var cwd ANY
	type inputOperand struct {
		operand ANY
		isTool  bool
	}

	resolved := map[inputOperand]javaProtoInput{}
	env.resourceUses = &resources
	locals := [...]confMacroBinding{
		{name: macro.sig.positional[0], values: file[:], bound: true},
		{name: internStr("_PROTO__INCLUDE"), values: include, bound: true},
	}
	scope := commandBindings{
		locals:     locals[:],
		moduleVars: locals[1:],
		env:        env,
		conf:       conf,
		resolve: func(flags macroFlags, operand ANY) ANY {
			isTool := flags&modTool != 0

			if !isTool && operand == file[0] {
				return operand
			}

			key := inputOperand{operand, isTool}
			input, ok := resolved[key]

			if !ok {
				switch {
				case isTool:
					input.tool, input.path = ctx.toolRef(jm.instance.Platform, internArgSTR(operand.relOrSelf()))
				case operand.vfs() != 0:
					input.path = cleanVFS(operand.vfs())
				default:
					input.path = ctx.programInputVFS(jm.instance, d.srcDirs, operand.string())
				}

				resolved[key] = input
			}

			if !slices.Contains(inputs, input) {
				inputs = append(inputs, input)
			}

			return input.path.any()
		},
		effects: &commandEffects{attribute: func(flags macroFlags, operand, value ANY) ANY {
			switch {
			case flags&modOutput != 0:
				out := javaProtoOutputPath(jm.dir, flags, operand, value.string())
				outputs = javaPushUniq(outputs, out)
				return out.any()
			case flags&modCwd != 0:
				cwd = cwdANY(value.string())
			case flags&modEnv != 0:
				vars.setCommandAttribute(flags, value.string())
			}
			return value
		}},
	}

	recipe := conf.state.structuredCommand(command)
	var previous javaProtoCommand

	for i := range commands {
		node := &commands[i]
		file[0] = node.input.any()
		cwd, inputs, outputs, resources = 0, inputs[:0], outputs[:0], resources[:0]
		vars = vars[:0]

		var scratch [32]ANY
		args := scope.appendArgs(scratch[:0], recipe)

		if len(outputs) == 0 {
			throwFmt("%s: configured Java protoc command has no output", jm.dir)
		}

		node.outputs = ctx.na.vfsList(outputs...)
		node.inputs = previous.inputs
		usedResources := previous.cmd.Resources

		if !slices.Equal(node.inputs, inputs) {
			node.inputs = slices.Clone(inputs)
		}

		if !slices.Equal(usedResources, resources) {
			usedResources = ctx.na.strs.list(resources...)
		}

		node.cmd = Cmd{CmdArgs: ctx.na.chunkList(ctx.na.anyList(args...)), Cwd: cwd,
			Env: vars.withCommandDefaults(ctx.na, previous.cmd.Env), Resources: usedResources}
		previous = *node
	}

	d.protoCommands = commands
	d.protoSrcs, d.evSrcs = nil, nil
}

func (ctx *GenCtx) javaEmitProtoPB(jm *JavaModule, scanCtx *ScanContext, recipe javaProtoCommand) VFS {
	b := ctx.javaBuilder(jm)
	b.cmds = []Cmd{recipe.cmd}

	for _, input := range recipe.inputs {
		b.input(input.path)

		ref := input.tool

		if ref == 0 {
			ref = b.use(input.path)
		}

		b.deps = append(b.deps, ref)
	}

	protoVFS := recipe.input
	b.input(protoVFS)
	b.deps = append(b.deps, b.use(protoVFS))

	view := ctx.scannerForPlatform(jm.instance.Platform).walkClosure(protoVFS, scanCtx, scanDomainProto)

	for _, bucket := range view.bucketList() {
		b.input(bucket...)

		for _, input := range bucket {
			b.deps = append(b.deps, b.use(input))
		}
	}

	b.setKV(pkPB, pcYellow, false)
	b.outputs = recipe.outputs

	ref := ctx.emit.reserve()
	pending := ctx.javaPendingEmit(func() { b.emitTo(ref) })
	reg := ctx.javaReg(jm)
	out := recipe.outputs[0]

	for _, output := range recipe.outputs {
		reg.register(GeneratedFileSpec{
			OutputPath:      output,
			OwnerModule:     jm.path,
			OwnerChain:      jm.owned,
			ProducerRef:     ref,
			ProducerMainOut: out,
			OnUse:           pending,
		})
	}

	return out
}

func (b *javaNodeBuilder) renderKotlincOpts(globals map[STR]VFS, opts []string) []ANY {
	out := make([]ANY, 0, len(opts))

	for _, o := range opts {
		if strings.Contains(o, javaKotlinCompilerGlobal) {
			kc := b.resourcePath(globals, "KOTLIN_COMPILER", "")

			o = strings.ReplaceAll(o, javaKotlinCompilerGlobal, kc.string())
		}

		if !strings.ContainsRune(o, '$') {
			out = append(out, internStr(o).any())

			continue
		}

		values, _ := commandArgumentExpression(o, func(name string, _ bool) ([]ANY, string) {
			return nil, ""
		})

		out = append(out, values...)
	}

	return out
}
