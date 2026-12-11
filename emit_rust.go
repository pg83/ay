package main

import (
	"path"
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

	var peerTemplates, peerOutputs []VFS

	for _, peer := range peers {
		// .PEERDIR_POLICY=as_build_from of _RUST_BASE (build/conf/rust.conf): the crate
		// builds from the outputs of its peers, and takes their included inputs.
		if out := moduleOutputPath(peer.result); out != 0 {
			peerOutputs = append(peerOutputs, out)
		}

		if info := e.codegen.moduleInputs(moduleOutputPath(peer.result)); info != nil {
			inputs = append(inputs, info.Includes...)
			inputs = append(inputs, info.Templates...)
			peerTemplates = append(peerTemplates, info.Templates...)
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
	var textInputs, textTemplates []VFS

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

		if srcIsTemplate(p) {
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
		Resources: na.strs.list(dedup(append(command.Resources, strYMakePython3Name))...), ResourceGlobals: globals}, input: InputSpec{roots: na.inputList(na.vfsList(script), na.vfsList(textInputs...), na.vfsList(peerTemplates...), na.vfsList(peerOutputs...)), text: na.vfsList(append(textInputs, peerTemplates...)...)},
	}, nil)

	if len(textTemplates) > 0 {
		// The .in rule of the JSON visitor (devtools/ymake/json_visitor.cpp): the included
		// deps and the included inputs of a template go to the node that builds from it, so
		// a module that links the archive of the crate sees its templates and a module
		// behind another peer does not. They are included deps of the crate, which a crate
		// that peers it takes in (IsDirectPeerdirDep with PassPeers), so such a crate also
		// sees what the templates include: the .in inputs of their producers, as the
		// templates are roots of its node.
		e.codegen.setModuleTemplates(out, na.vfsList(textTemplates...))
	}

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
