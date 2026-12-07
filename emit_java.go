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
	cmdEnv       EnvVars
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
	env := envVarsVCS[:len(envVarsVCS):len(envVarsVCS)]

	if len(extra) > 0 {
		env = append(append(make(EnvVars, 0, len(envVarsVCS)+len(extra)), envVarsVCS...), extra...)
	}

	for _, e := range extra {
		found := false

		for i := range b.env {
			if b.env[i].Name == e.Name {
				b.env[i] = e
				found = true
			}
		}

		if !found {
			b.env = append(b.env, e)
		}
	}

	b.cmds = append(b.cmds, Cmd{CmdArgs: b.ctx.na.chunkList(b.ctx.na.anyList(args...)), Cwd: cwd, Env: env})
}

func (b *javaNodeBuilder) rendered(jc *JavaCommand) {
	for _, tool := range jc.tools {
		b.deps = append(b.deps, tool.ref)
		b.input(tool.binary)
	}

	for _, input := range jc.inputs {
		b.input(input)
		b.deps = append(b.deps, b.use(input))
	}

	for _, e := range jc.cmd.Env {
		if slices.Contains(envVarsVCS, e) {
			continue
		}

		if i := slices.IndexFunc(b.env, func(have EnvVar) bool { return have.Name == e.Name }); i >= 0 {
			b.env[i] = e
		} else {
			b.env = append(b.env, e)
		}
	}

	b.cmds = append(b.cmds, jc.cmd)
	b.outputs = append(b.outputs, jc.outputs...)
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

	switch {
	case b.cmdEnv != nil:
		env = b.cmdEnv
	case len(b.env) > 0:
		env = append(append(EnvVars{}, envVarsVCS...), b.env...)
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

	proto := jm.unit.proto && len(jm.data.protoSrcs)+len(jm.data.evSrcs) != 0
	jar := jm.unit.kind == juJar

	if proto || jar {
		env := Environment{s: &frame.ifEnv}
		host := &JavaCmdHost{ctx: ctx, jm: jm, env: env}

		ctx.javaBindCommandVars(jm, env)

		if proto {
			ctx.javaRenderProtoCommands(jm, host)
		}

		if jar {
			compile := ctx.javaRenderVariable(host, strCompileJavaSrclist)

			jm.data.compileJava = &compile
		}

		if jar && jm.data.withKotlin {
			ctx.javaRenderKotlinCommands(jm, host)
		}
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

	add := func(tokens []ANY) {
		for _, token := range tokens {
			out := copyFileOutputVFS(jm.dir, token.string())

			if !jm.acceptsInput(out) {
				continue
			}

			jm.macroOuts = javaPushUniq(jm.macroOuts, out)
		}
	}

	for _, entry := range d.copyFiles {
		add([]ANY{internAny(entry.Dst)})
	}

	for _, stmt := range d.fromSandboxes {
		add(stmt.OUTFiles)
		add(stmt.OUTNoAutoFiles)
	}

	for _, entry := range d.bundles {
		add([]ANY{internAny(entry.Name)})
	}

	for _, stmt := range d.runPrograms {
		add(stmt.OUTFiles)

		if stmt.StdoutFile != nil && !stmt.StdoutNoAuto {
			add([]ANY{*stmt.StdoutFile})
		}
	}

	for _, stmt := range d.runPython {
		add(stmt.OUTFiles)
		add(stmt.OUTNoAutoFiles)

		if stmt.StdoutFile != nil {
			add([]ANY{*stmt.StdoutFile})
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

	var out []ResourceDecl

	seen := map[STR]bool{}

	add := func(decls []ResourceDecl) {
		for _, decl := range decls {
			if !seen[decl.GlobalVar] {
				seen[decl.GlobalVar] = true
				out = append(out, decl)
			}
		}
	}

	add(jm.globals)

	for e := range ctx.javaManagedPeersClosure(jm) {
		if e.java != nil {
			add(e.java.globals)
		} else {
			add(e.foreign.privateResourceGlobals)
		}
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

		for _, src := range d.protoSrcs {
			if extIsGztproto(src.string()) {
				ctx.gztProtoSource(jm.instance, resolveSourceOrGeneratedANY(ctx, jm.instance, src, d.srcDirs), scanCtx, jm.protoInclude)
			}
		}

		for _, src := range d.evSrcs {
			ctx.javaEmitEvProto(jm, scanCtx, resolveSourceVFS(ctx, jm.instance, src, d.srcDirs))
		}

		for i := range d.protoCommands {
			autoInputs = append(autoInputs, ctx.javaEmitProtoPB(jm, scanCtx, &d.protoCommands[i]))
		}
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
	args = append(args, d.javacOpts.curIDs...)
	args = append(args, strSource.any(), str11.any(), strTarget.any(), str11.any(), strDelim.any())

	for e := range closure {
		args = append(args, e.path.any())
	}

	args = append(args, strDelim.any(), strNoStdlib.any(), strModuleName.any(), internStr(jm.name).any())
	args = append(args, b.renderKotlincOpts(globals, d.kotlincOpts.cur)...)
	args = append(args, strJvmTarget.any(), internStr(javaKotlinJVMTarget(d.jdkReal)).any(), strYaEndCommandFile.any())

	b.cmd(args, bldRootDirVFS)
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
	case "26", "27":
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

func (ctx *GenCtx) javaEmitEvProto(jm *JavaModule, scanCtx *ScanContext, ev VFS) VFS {
	rel := ev.relString()
	out := build(jm.dir, "/", strings.TrimSuffix(path.Base(rel), path.Ext(rel)), "_ev.proto")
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

	return out
}

func (ctx *GenCtx) javaEmitProtoPB(jm *JavaModule, scanCtx *ScanContext, rc *JavaProtoCommand) VFS {
	b := ctx.javaBuilder(jm)

	b.cmds = append(b.cmds, rc.cmd)
	b.cmdEnv = rc.cmd.Env

	for _, tool := range rc.tools {
		b.deps = append(b.deps, tool.ref)
		b.input(tool.binary)
	}

	for _, input := range rc.inputs {
		b.input(input)
		b.deps = append(b.deps, b.use(input))
	}

	view := ctx.scannerForPlatform(jm.instance.Platform).walkClosure(rc.input, scanCtx, scanDomainProto)

	for _, bucket := range view.bucketList() {
		b.input(bucket...)

		for _, input := range bucket {
			b.deps = append(b.deps, b.use(input))
		}
	}

	b.kv, b.exts = rc.kv, rc.kvExts
	b.outputs = rc.outputs

	ref := ctx.emit.reserve()
	pending := ctx.javaPendingEmit(func() { b.emitTo(ref) })

	for _, out := range rc.outputs {
		ctx.javaReg(jm).register(GeneratedFileSpec{
			OutputPath:      out,
			OwnerModule:     jm.path,
			OwnerChain:      jm.owned,
			ProducerRef:     ref,
			ProducerMainOut: rc.outputs[0],
			OnUse:           pending,
		})
	}

	return rc.outputs[0]
}

type JavaCmdHost struct {
	ctx *GenCtx
	jm  *JavaModule
	env Environment
}

func (h *JavaCmdHost) cmdInstance() ModuleInstance {
	return h.jm.instance
}

func (h *JavaCmdHost) cmdVars() *EnvStore {
	return h.env.s
}

func (h *JavaCmdHost) cmdTool(name ARG) (NodeRef, VFS) {
	dir := name.str()

	if len(javaModuleUnits[h.ctx.moduleNameVFS(dir.source())]) != 0 {
		if res := h.ctx.javaPeerResult(h.jm, dir, false); res != nil && res.java != nil {
			target := res.java.target

			if info := h.ctx.scannerForPlatform(h.jm.instance.Platform).codegen.use(target); info != nil {
				return info.ProducerRef, target
			}

			return 0, target
		}
	}

	return h.ctx.toolRef(h.jm.instance.Platform, name)
}

func (h *JavaCmdHost) cmdInput(name ANY) VFS {
	return resolveSourceOrGeneratedANY(h.ctx, h.jm.instance, name, h.jm.data.srcDirs)
}

func (ctx *GenCtx) javaProtoInputs(jm *JavaModule) []VFS {
	d := jm.data
	inputs := make([]VFS, 0, len(d.protoSrcs)+len(d.evSrcs))

	var generated []VFS

	for _, src := range d.protoSrcs {
		input := resolveSourceOrGeneratedANY(ctx, jm.instance, src, d.srcDirs)

		if extIsGztproto(src.string()) {
			generated = append(generated, gztProtoOutput(input))
		} else {
			inputs = append(inputs, input)
		}
	}

	inputs = append(inputs, generated...)

	for _, src := range d.evSrcs {
		inputs = append(inputs, javaEvProtoOutput(jm, resolveSourceVFS(ctx, jm.instance, src, d.srcDirs)))
	}

	return inputs
}

func javaEvProtoOutput(jm *JavaModule, ev VFS) VFS {
	rel := ev.relString()

	return build(jm.dir, "/", strings.TrimSuffix(path.Base(rel), path.Ext(rel)), "_ev.proto")
}

func (ctx *GenCtx) javaBindCommandVars(jm *JavaModule, env Environment) {
	for _, decl := range ctx.javaResourceGlobals(jm) {
		env.setResource(decl)
	}

	if python := resourceDeclForName(resourcePatternYMakePython3); !env.hasBindingID(internEnvSTR(python.GlobalVar)) {
		python.FetchKey = python.Name
		env.setResource(python)
	}

	env.setString(envRealPrjName, jm.name)
}

func (ctx *GenCtx) javaRenderCommand(host *JavaCmdHost, name STR, script CmdScript, locals []confMacroBinding, main VFS) JavaCommand {
	ev := ctx.takeCmdEval()

	ev.start(ctx, host, name)

	if main != 0 {
		ev.setMainInput(main)
	}

	ev.locals = locals
	ev.render(script)

	if len(ev.cmds) != 1 {
		throwFmt("%s: %s must give one command", host.jm.dir, name.string())
	}

	jc := JavaCommand{cmd: ev.cmds[0], tools: slices.Clone(ev.tools), kv: ev.kv, kvExts: slices.Clone(ev.kvExts)}

	for _, in := range ev.inputs {
		jc.inputs = append(jc.inputs, in.path)
	}

	for _, out := range ev.outputs {
		jc.outputs = append(jc.outputs, out.path)
	}

	ev.locals = nil
	ctx.cmdEvals = append(ctx.cmdEvals, ev)

	return jc
}

func (ctx *GenCtx) javaRenderVariable(host *JavaCmdHost, name STR) JavaCommand {
	return ctx.javaRenderCommand(host, name, ctx.cmdFragment(internV("$", name.string())).script, nil, 0)
}

func (ctx *GenCtx) javaRenderProtoCommands(jm *JavaModule, host *JavaCmdHost) {
	program := jm.instance.Platform.conf.program
	command, macro := program.commands[strJavaProtoCmd.string()], program.macros[strJavaProtoCmd]

	if command == nil || macro == nil || len(macro.sig.positional) != 1 {
		throwFmt("%s: the configuration has no _JAVA_PROTO_CMD(File)", jm.dir)
	}

	include := make([]ANY, 0, 2+len(jm.protoInclude))

	include = append(include, bldRootDirVFS.any(), srcRootDirVFS.any())

	for _, dir := range jm.protoInclude {
		include = append(include, dir.any())
	}

	tpl := command.template()
	d := jm.data

	for _, input := range ctx.javaProtoInputs(jm) {
		file := [1]ANY{input.any()}

		locals := [2]confMacroBinding{
			{name: macro.sig.positional[0], values: file[:], bound: true},
			{name: strProtoInclude, values: include, bound: true},
		}

		rc := JavaProtoCommand{input: input, JavaCommand: ctx.javaRenderCommand(host, strJavaProtoCmd, tpl.script, locals[:], input)}

		if len(rc.outputs) == 0 {
			throwFmt("%s: _JAVA_PROTO_CMD gives no output", jm.dir)
		}

		d.protoCommands = append(d.protoCommands, rc)
	}
}

func (ctx *GenCtx) javaRenderKotlinCommands(jm *JavaModule, host *JavaCmdHost) {
	d := jm.data
	compile := ctx.javaRenderVariable(host, strCompileKt)

	d.compileKt = &compile

	if d.withKapt {
		d.kapt = append(d.kapt, ctx.javaRenderVariable(host, strRunKapt), ctx.javaRenderVariable(host, strAppendKaptGeneratedSrcs))
	}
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
