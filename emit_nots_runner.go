package main

import (
	"slices"
	"strconv"
	"strings"
)

var (
	notsRunnerKV           = KV{P: pkNots}
	notsRunnerRequirements = Requirements{CPU: 1, RAM: 32, Network: nwRestricted}
	moduleCommandExpansion = substPolicy{command: true, keepModifiers: true}
)

func (e *EmitContext) genNotsBundleRunner(env Environment) *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	conf := instance.Platform.conf
	command := conf.moduleProperty(d.confModule, moduleCommand).string()
	primary := lDOutputPath(instance, env.expand(env.string(envREALPRJNAME))+env.expand(env.string(envMODULE_SUFFIX)))
	closure := e.resourcesLibraryPeerClosure(e.resourceDeclarations())

	for _, resource := range closure.resourceGlobals {
		env.setResource(resource)
	}

	env.setVFS(envModuleTarget, primary)

	args, inputs, outputs := e.notsRunnerCommand(command, env, primary)

	var deps []NodeRef

	if sbomActive(ctx, instance) {
		if ref, file := pythonToolchainSbomComponent(ctx, instance.Platform); ref != nil && file != nil {
			deps = append(deps, *ref)
			inputs = append(inputs, *file)
		}
	}

	var resources []STR

	for _, decl := range closure.resourceGlobals {
		root := decl.Value.string()

		if slices.ContainsFunc(args, func(arg ANY) bool {
			return arg.vfs() == decl.Value || arg.vfs() != 0 && strings.HasPrefix(arg.string(), root+"/")
		}) {
			emitResourceFetch(ctx, decl)
			resources = append(resources, decl.FetchKey)
		}
	}

	na := ctx.na

	outputs = na.vfsList(dedup(outputs)...)

	node := NodeSpec{Node: Node{
		Platform: instance.Platform, Module: true,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: envVarsVCS}),
		Env:  envVarsVCS, Inputs: na.rootInputList(na.vfsList(dedup(inputs)...)), Outputs: outputs,
		KV: &notsRunnerKV, Requirements: &notsRunnerRequirements, DepRefs: na.refList(deps...), Resources: resources,
		Extra: &NodeExtra{UIDSalt: internStr(hostPlatformKey(ctx.host))},
	}}

	e.resolveNodeCodegenDeps(&node)

	if conf.moduleProperty(d.confModule, modulePeerPolicy).string() == "as_build_from" && len(closure.archivePaths) != 0 {
		e.appendNotsRunnerPeers(&node.Node, closure, conf.moduleProperty(d.confModule, moduleUsesPeersLateOutputs) == strYes)
	}

	ref := ctx.emit.emitNodePtr(&node.Node)

	for _, output := range outputs {
		e.register(GeneratedFileSpec{OutputPath: output, ProducerRef: ref, ProducerMainOut: primary})
	}

	result := &ModuleEmitResult{
		ModuleStmtName: d.moduleStmt.Name, ARPath: &primary, ARRef: ref, LDPath: &primary, LDRef: ref,
		isPROGRAM:             conf.moduleProperty(d.confModule, moduleNodeType).string() != "Bundle",
		ResourceGlobalClosure: closure.resourceGlobals, InducedDeps: d.inducedDeps,
	}

	ctx.memoPut(instance, result)

	return result
}

func (e *EmitContext) appendNotsRunnerPeers(node *Node, closure ResourcesLibraryPeerClosure, useLateOutputs bool) {
	inputs := slices.Clone(closure.archivePaths)
	deps := append(slices.Clone(node.DepRefs), closure.archiveRefs...)

	for _, archive := range closure.archivePaths {
		info := e.codegen.use(archive)

		if useLateOutputs && info != nil {
			for _, output := range info.lateOutputs() {
				if late := e.codegen.use(output); late != nil {
					inputs = append(inputs, output)
					deps = append(deps, late.ProducerRef)
				}
			}
		}
	}

	na := e.ctx.na
	peerInputs := na.inputList(na.vfsList(dedup(inputs)...))

	node.Inputs = appendInputChunks(na, node.Inputs, peerInputs)
	node.DepRefs = na.refList(dedupRefs(deps)...)
}

func (e *EmitContext) notsRunnerCommand(command string, env Environment, primary VFS) ([]ANY, []VFS, []VFS) {
	text := substMacroDeeply(command, nil, env, nil, &moduleCommandExpansion)
	args, inputs, outputs := e.configuredModuleCommandArgs(text, env, nil, []VFS{primary})

	if len(args) == 0 {
		throwFmt("gen: %s: NOTS_BUNDLE_RUNNER requires a command", e.instance.Path.relString())
	}

	return args, inputs, outputs
}

func (e *EmitContext) configuredModuleCommandArgs(text string, env Environment, inputs, outputs []VFS) ([]ANY, []VFS, []VFS) {
	var rendered strings.Builder

	end := 0

	for ref := range macroRefs(text) {
		rendered.WriteString(text[end:ref.start])
		end = ref.end

		value := ref.name

		if !ref.raw && ref.flags != 0 {
			value = env.expand(env.string(internEnv(value)))
		}

		var file VFS

		switch {
		case ref.flags&modInput != 0:
			file = e.resolveModuleSourceVFS(internAny(value), e.d.srcDirs)
			inputs = append(inputs, file)
		case ref.flags&modOutput != 0:
			file = copyFileOutputVFS(e.instance.Path.relString(), value)
			outputs = append(outputs, file)
		case ref.flags&modHide != 0:
			continue
		default:
			throwFmt("gen: %s: unresolved command reference %s", e.instance.Path.relString(), text[ref.start:ref.end])
		}

		if ref.flags&modHide == 0 {
			rendered.WriteString(strconv.Quote(file.string()))
		}
	}

	rendered.WriteString(text[end:])

	return shellWordANYs(rendered.String()), inputs, outputs
}
