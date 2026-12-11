package main

import (
	"path"
	"slices"
	"strings"
)

var rustKV = KV{P: pkRS, PC: pcLightRed, ShowOut: true}

func (e *EmitContext) emitRustModule(result *ModuleEmitResult, peers []ResolvedPeer, globals []ResourceDecl) *ModuleEmitResult {
	ctx, instance, d, na := e.ctx, e.instance, e.d, e.ctx.na
	env := Environment{s: &e.frame.ifEnv}
	value := func(name string) string { return env.expand(env.string(internEnv(name))) }
	values := func(name string) []string { return strings.Fields(value(name)) }
	host := envRustHost(env)
	kind := value("_RUST_KIND")
	name := path.Base(instance.Path.relString())

	if len(d.moduleStmt.Args) > 0 {
		name = d.moduleStmt.Args[0].string()
	}

	out := build(instance.Path.relString(), "/", env.string(envMODULE_PREFIX), name, env.string(envMODULE_SUFFIX))
	outputs := []VFS{out}

	globals = e.scriptModuleResources([][]ResourceDecl{globals})
	result.ResourceGlobalClosure = globals

	// The commands of the module (COPY_FILE, RUN_PROGRAM ...) produce their outputs before
	// the crate reads them: ${input=TEXT:_RUST_INPUTS} of the crate command names a file
	// such a command writes into the build directory of the module.
	e.emitDeclaredProducers(nil)
	var direct, dependencies, native []VFS

	directPeers := map[VFS]bool{}

	for _, peer := range peers {
		if peer.result.ModuleStmtName == tokCrate && peer.result.ARPath != nil {
			directPeers[*peer.result.ARPath] = true
		}
	}

	for _, archive := range result.PeerArchiveClosurePaths {
		info := e.codegen.lookup(archive)

		if info != nil {
			switch info.ModuleType {
			case tokCrate:
				dependencies = append(dependencies, archive)

				if directPeers[archive] {
					direct = append(direct, archive)
				}

				continue
			case tokRustRuntime, tokCrateProcMacro, tokResourcesLibrary:
				continue
			}
		}

		native = append(native, archive)
	}

	inputs := append([]VFS{}, result.PeerArchiveClosurePaths...)

	var peerOutputs []VFS

	for _, peer := range peers {
		// .PEERDIR_POLICY=as_build_from of _RUST_BASE (build/conf/rust.conf): the crate
		// builds from the outputs of its peers, and takes their included inputs (the
		// closure of a peer output, includeNodeInputs).
		if out := moduleOutputPath(peer.result); out != 0 {
			peerOutputs = append(peerOutputs, out)
		}

		if info := e.codegen.moduleInputs(moduleOutputPath(peer.result)); info != nil {
			inputs = append(inputs, info.Includes...)
		}
	}

	inputs = append(inputs, result.PeerSbomClosurePaths...)

	refs := append([]NodeRef{}, result.PeerArchiveClosureRefs...)

	refs = append(refs, result.PeerSbomClosureRefs...)

	if sbomActive(ctx, instance) && sbomQualifies(d) {
		result.SbomComponentRef, result.SbomComponentPath = e.emitSbomComponent(name)
		inputs = append(inputs, *result.SbomComponentPath)
		refs = append(refs, *result.SbomComponentRef)
	}

	script := buildScriptsRustPy

	inputs = append(inputs, script)
	var textInputs, textTemplates, sourceTemplates []VFS

	input := func(file string) VFS {
		p := e.moduleSourceVFS(internAny(file))

		// ${input=TEXT:...} of _RUST_COMMAND (build/conf/rust.conf) is resolved as any input of
		// a command: a name in the build tree is found only when something produces it
		// (TPathResolver::CheckBuilt, devtools/ymake/resolver/path_resolver.cpp), else
		// TModuleResolver::ResolvePath (devtools/ymake/module_resolver.cpp) reports it.
		if p.isBuild() && e.codegen.lookup(p) == nil {
			ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(instance.Path.relString()), Error: "cannot find source file: " + ymakeVFS(p)})
		}

		inputs = append(inputs, p)
		textInputs = append(textInputs, p)

		if srcIsTemplate(p) && p.isSource() {
			sourceTemplates = append(sourceTemplates, p)
		} else if srcIsTemplate(p) {
			textTemplates = append(textTemplates, p)
		}

		return p
	}

	root := input(value("_RUST_ROOT"))

	for _, field := range []string{"_RUST_SOURCES", "_RUST_INPUTS"} {
		for _, file := range values(field) {
			input(file)
		}
	}

	target := rustTarget(instance.Platform, false)

	if host {
		target = rustTarget(ctx.host, true)
	}

	opt, debug := "0", "2"

	switch instance.Platform.BuildType {
	case "release", "minsizerel":
		opt, debug = "3", "0"
	case "relwithdebinfo":
		opt = "3"
	}

	sanitizer := env.string(envSANITIZER_TYPE)

	if sanitizer != "address" && sanitizer != "memory" && sanitizer != "thread" && sanitizer != "leak" {
		sanitizer = ""
	}

	args := []ANY{d.tc.Python3, script.any()}
	add := func(words ...string) { args = append(args, internAnys(words)...) }

	paths := func(files []VFS) {
		for _, file := range files {
			args = append(args, file.any())
		}
	}

	add("compile", "--rust-root", "$RUST_RESOURCE_GLOBAL", "--clang-root", "$CLANG20_RESOURCE_GLOBAL",
		"--source-root", "$(S)", "--build-root", "$(B)", "--manifest-dir", value("_RUST_MANIFEST_DIR"),
		"--kind", kind, "--mode", value("_RUST_MODE"), "--target", target, "--name", name,
		"--version", value("_RUST_VERSION"), "--edition", value("_RUST_EDITION"),
		"--opt-level", opt, "--debuginfo", debug, "--sanitizer="+sanitizer,
		"--crate-root", root.string(), "--output", out.string())

	if kind == "rlib" {
		stem := env.string(envMODULE_PREFIX) + name

		if host {
			stem += "-host"
		}

		metadata := build(instance.Path.relString(), "/", stem, ".rlib")
		info := build(instance.Path.relString(), "/", stem, ".build.tar")

		outputs = append(outputs, metadata, info)
		add("--metadata-output", metadata.string(), "--build-info-output", info.string())
	}

	if manifest := value("_RUST_MANIFEST"); manifest != "" {
		add("--manifest", input(manifest).string())
	}

	var toolRefs []NodeRef

	tool := func(dir string) VFS {
		ref, file := e.tool(internArg(dir))

		toolRefs = append(toolRefs, ref)
		inputs = append(inputs, file)

		return file
	}

	if dir := value("_RUST_BUILD_SCRIPT"); dir != "" {
		add("--build-script-program", tool(dir).string())
	}

	add("--features")
	add(values("_RUST_FEATURES")...)

	for _, flag := range values("_RUST_FLAGS") {
		add("--flag=" + flag)
	}

	add("--env")
	add(values("_RUST_ENV")...)

	for _, spec := range values("_RUST_BUILD_TOOLS") {
		name, dir, _ := strings.Cut(spec, "=")

		add(name + "=" + tool(dir).string())
	}

	add("--aliases")
	add(values("_RUST_ALIASES")...)
	var macros []VFS

	for _, dir := range values("_RUST_PROC_MACROS") {
		macros = append(macros, tool(dir))
	}

	add("--proc-macros")
	paths(macros)
	add("--direct")
	paths(direct)
	add("--dependencies")
	paths(dependencies)
	paths(macros)
	add("--native")
	paths(native)

	command := resourceGlobalArgumentValue(args, globals, &e.ctx.resourceEnv)

	ref := e.emitLazyModuleNode(NodeSpec{Node: Node{Module: true, Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(command.Args...)), Env: envVarsVCS}),
		Env:  envVarsVCS, Inputs: na.rootInputList(na.vfsList(dedup(inputs)...)), Outputs: na.vfsList(outputs...), KV: &rustKV,
		DepRefs: na.uniqueRefs(refs), ForeignDepRefs: na.uniqueRefs(toolRefs),
		Resources: na.strs.list(dedup(append(command.Resources, strYMakePython3Name))...), ResourceGlobals: globals}, input: InputSpec{roots: na.inputList(na.vfsList(script), na.vfsList(textInputs...), na.vfsList(peerOutputs...)), text: na.vfsList(textInputs...)},
	}, nil)

	e.publishCrateIncludedDeps(out, na.vfsList(textTemplates...), na.vfsList(sourceTemplates...), peerOutputs, result, d.moduleStmt.Name != tokRustRuntime && kind != "bin" && kind != "proc-macro")

	result.ARRef, result.LDRef = ref, ref
	result.ARPath, result.LDPath = ptr(out), ptr(out)
	result.ArchiveFile = out
	result.isPROGRAM = kind == "bin" || kind == "proc-macro"

	if d.moduleStmt.Name == tokRustRuntime {
		result.PeerArchiveClosurePaths, result.PeerArchiveClosureRefs = nil, nil
		result.PeerSbomClosurePaths, result.PeerSbomClosureRefs = nil, nil
	}

	return result
}

// TJSONVisitor::PrepareLeaving (devtools/ymake/json_visitor.cpp) with --add-inputs: a .in
// file the module node builds from gives the module its included inputs and its included
// deps (the FIXME(YMAKE-2169) branch), a node that builds from the module output takes the
// included inputs of the output as its inputs and its included deps as its deps, and a
// module that passes its peers (TModule::PassPeers, devtools/ymake/module_state.cpp: a
// Bundle such as _RUST_BASE of build/conf/rust.conf, unless PASS_PEERS is set as in
// RUST_RUNTIME) adds the included deps of its direct peers to its own. The templates of
// the crate are the closure of its output for a node that builds from it directly; the
// included deps ride with the output (ModuleIncludedDeps), so they also reach a node that
// builds from a crate which peers this one, while the included inputs do not.
func (e *EmitContext) publishCrateIncludedDeps(out VFS, templates, sourceTemplates, peerOutputs []VFS, result *ModuleEmitResult, passPeers bool) {
	reg, scanner, na := e.codegen, e.scanner, e.ctx.na

	if len(templates)+len(sourceTemplates) > 0 {
		reg.forwardTemplateInputs(out, templates, sourceTemplates)
	}

	var archives []VFS
	var archiveRefs []NodeRef

	if passPeers {
		archives, archiveRefs = result.PeerArchiveClosurePaths, result.PeerArchiveClosureRefs
	} else {
		peerOutputs = nil
	}

	if len(templates)+len(archives)+len(peerOutputs) == 0 {
		return
	}

	reg.forwardModuleIncludedDeps(out, &ModuleIncludedDeps{settle: func(deps *ModuleIncludedDeps) {
		inputs := slices.Clone(archives)
		refs := slices.Clone(archiveRefs)

		add := func(path VFS) {
			if !slices.Contains(inputs, path) {
				inputs = append(inputs, path)
			}
		}

		for _, template := range templates {
			cl, _ := scanner.closure(template)

			cl.each(func(path VFS) {
				if info := reg.lookup(path); info != nil && path.isBuild() {
					add(path)
					refs = append(refs, info.ProducerRef)
				}
			})
		}

		for _, peer := range peerOutputs {
			if peerDeps := reg.moduleIncludedDeps(peer); peerDeps != nil {
				for _, path := range peerDeps.Inputs {
					add(path)
				}

				refs = append(refs, peerDeps.Refs...)
			}
		}

		deps.Inputs, deps.Refs = na.vfsList(inputs...), na.refList(dedupRefs(refs)...)
	}})
}
