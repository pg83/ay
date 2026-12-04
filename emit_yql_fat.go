package main

import "slices"

const yqlInternalizedExports = "_YQL_INTERNALIZED_EXPORTS"

func (e *EmitContext) emitYqlFatArchive(env Environment, archives, globals []VFS, archiveRefs, globalRefs []NodeRef) (NodeRef, VFS) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	dir := instance.Path.relString()
	name := env.expand(env.string(envREALPRJNAME))
	primary := buildJoined(dir, env.expand(env.string(envMODULE_PREFIX))+name+env.expand(env.string(envMODULE_SUFFIX)))
	vcsSource := build(dir, "/__vcs_version__.c")
	vcsObject := build(dir, "/__vcs_version__.c", d.unit.objectSuffix(instance.Platform))
	conf := instance.Platform.conf
	command := conf.moduleProperty(d.confModule, moduleCommand).string()
	bind := func(name string, values ...ANY) confMacroBinding {
		return confMacroBinding{name: internStr(name), values: values, bound: true}
	}
	bindPaths := func(name string, paths []VFS) confMacroBinding {
		args := make([]ANY, len(paths))

		for i, path := range paths {
			args[i] = path.any()
		}

		return bind(name, args...)
	}

	locals := [...]confMacroBinding{
		bind("TARGET", primary.any()),
		bind("REALPRJNAME", internAny(name)),
		bind("ARCADIA_BUILD_ROOT", argB.any()),
		bind("AR_TOOL", d.tc.AR.any()),
		bind("YMAKE_PYTHON3", d.tc.Python3),
		bindPaths("AUTO_INPUT", e.outs),
		bind("VCS_C_OBJ", vcsObject.any()),
		bindPaths("SRCS_GLOBAL", globals),
		bindPaths("PEERS", archives),
		bind("TOOLCHAIN_ENV"),
	}

	// Expand the configured command while keeping the link inputs as lists.
	policy := substPolicy{command: true, keepModifiers: true, literal: func(name string) bool {
		switch name {
		case yqlInternalizedExports, "GENERATE_MF", "GENERATE_VCS_C_INFO_NODEP":
			return true
		}

		for _, local := range locals {
			if local.name.string() == name {
				return true
			}
		}

		return false
	}}

	text := commandWithRef(substMacroDeeply(command, nil, env, nil, &policy), yqlInternalizedExports)

	if text == "" {
		throwFmt("gen: %s: missing configured YQL internalization command", dir)
	}

	outputs := []VFS{primary}
	var inputs []VFS
	scope := commandBindings{
		locals: locals[:], env: env, conf: conf,
		resolve: func(_ macroFlags, operand ANY) ANY {
			file := e.resolveModuleSourceVFS(operand, d.srcDirs)
			inputs = append(inputs, file)

			return file.any()
		},
		effects: &commandEffects{attribute: func(flags macroFlags, _, operand ANY) ANY {
			if flags&modOutput != 0 {
				file := copyFileOutputVFS(dir, operand.string())
				if !slices.Contains(outputs, file) {
					outputs = append(outputs, file)
				}
				return file.any()
			}
			return operand
		}},
	}

	args := scope.appendArgs(make([]ANY, 0, len(e.outs)+len(archives)+len(globals)+24), conf.state.structuredTemplate(text))
	toolEnv := ctx.host.toolEnv()
	var vcsResources []STR
	compileEnv := env
	compileEnv.resourceUses = &vcsResources
	vcsFlags := compilerCommandFlags(d.cFlags, compileEnv).Args
	peerFlags := concat(d.cc.PeerCFlagsGlobal, d.cc.OwnCFlagsGlobal)
	cOnlyFlags := compilerCommandFlags(concat(d.cc.COnlyFlags, d.cc.PeerCOnlyFlagsGlobal, d.cc.OwnCOnlyFlagsGlobal), compileEnv).Args
	vcsCompile := composeLDCmdVcsCompile(na, instance.Platform, d.tc, vcsSource, vcsObject, vcsFlags, peerFlags, d.moduleScopeCFlags, cOnlyFlags, compileEnv, d.flags.NoCompilerWarnings, d.flags.NoWShadow, d.noOptimize)
	vcsResources = resourceKeyUnion(vcsResources, peerCompilerResourceKeys(d.cc.CFlagValues, len(d.cFlagsGlobal) > 0), peerCompilerResourceKeys(d.cc.COnlyFlagValues, len(d.cOnlyFlagsGlobal) > 0))
	cmds := na.cmdList(
		Cmd{CmdArgs: na.chunkList(composeLDCmdVcsInfo(na, d.tc, vcsSource)), Env: envVarsVCS},
		Cmd{CmdArgs: na.chunkList(vcsCompile), Env: toolEnv, Resources: vcsResources},
		Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Cwd: bldRootDirVFS.cwd(), Env: toolEnv},
	)
	inputs = append(inputs, ldVcsInfoVFS, ldSvnInterfaceVFS, ldSvnversionHVFS)

	refs := na.refList(concat(na.objectBuildRefs(e.refs, e.outs), archiveRefs, globalRefs, []NodeRef{ctx.vcsRef})...)
	node := Node{Platform: instance.Platform, Cmds: cmds, Env: toolEnv,
		KV: &ldKV, Outputs: na.vfsList(outputs...),
		Inputs:  na.rootInputList(e.outs, archives, globals, na.vfsList(inputs...)),
		DepRefs: refs, Resources: instance.Platform.UsesPython3Clang,
	}
	ref := e.emitModuleNode(NodeSpec{Node: node}, true)

	for _, out := range outputs {
		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, ProducerMainOut: primary, ModuleType: d.moduleStmt.Name})
	}

	return ref, primary
}
