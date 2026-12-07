package main

import "slices"

func yqlFatArchiveOutput(dir, name string, env Environment) VFS {
	return buildJoined(dir, env.expand(env.string(envMODULE_PREFIX))+name+env.expand(env.string(envMODULE_SUFFIX)))
}

func (e *EmitContext) emitYqlFatArchive(env Environment, archives, globals []VFS, archiveRefs, globalRefs []NodeRef) (NodeRef, VFS) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	dir := instance.Path.relString()
	name := env.expand(env.string(envREALPRJNAME))
	primary := yqlFatArchiveOutput(dir, name, env)
	vcsSource := build(dir, "/__vcs_version__.c")
	vcsObject := build(dir, "/__vcs_version__.c", d.unit.objectSuffix(instance.Platform))
	conf := instance.Platform.conf
	command := conf.moduleProperty(d.confModule, moduleCommand).string()
	bind := func(name string, values ...ANY) confMacroBinding {
		return nativeCommandLocal(name, values)
	}
	bindPaths := func(name string, paths []VFS) confMacroBinding {
		args := make([]ANY, len(paths))
		for i, path := range paths {
			args[i] = path.any()
		}
		return bind(name, args...)
	}

	bundle := compileFlagBundleFor(instance.Platform)
	if d.noOptimize {
		bundle.CFlags = suppressOptimize(bundle.CFlags)
	}
	moduleFlags := compilerCommandFlags(d.cFlags, env).Args
	peerFlags := concat(d.cc.PeerCFlagsGlobal, d.cc.OwnCFlagsGlobal)
	cFlags := appendVcsCFlags(nil, instance.Platform, bundle, moduleFlags, peerFlags, d.moduleScopeCFlags,
		d.flags.NoCompilerWarnings, d.flags.NoWShadow)
	cOnlyFlags := compilerCommandFlags(concat(d.cc.COnlyFlags, d.cc.PeerCOnlyFlagsGlobal, d.cc.OwnCOnlyFlagsGlobal), env).Args

	locals := [...]confMacroBinding{
		bind("TARGET", primary.any()),
		bind("REALPRJNAME", internAny(name)),
		bind("ARCADIA_BUILD_ROOT", argB.any()),
		bind("AR_TOOL", d.tc.AR.any()),
		bind("YMAKE_PYTHON3", d.tc.Python3),
		bindPaths("AUTO_INPUT", e.outs),
		bind("VCS_C", vcsSource.any()),
		bind("VCS_C_OBJ", vcsObject.any()),
		bindPaths("SRCS_GLOBAL", globals),
		bindPaths("PEERS", archives),
		bind("C_COMPILER", d.tc.CC.any()),
		bind("C_FLAGS_PLATFORM", appendAnyLists(nil, instance.Platform.TargetArgs, bundle.ArchArgs, instance.Platform.SysrootArgs)...),
		bind("EXTRA_C_FLAGS", compilerExtraCFlags(env)...),
		bind("CFLAGS", cFlags...),
		bind("CONLYFLAGS", cOnlyFlags...),
		bind("TOOLCHAIN_ENV"),
	}

	outputs := []VFS{primary}
	var inputs, tools []VFS
	var toolRefs []NodeRef
	var outputIncludes []IncludeDirective
	type commandStep struct {
		cmd Cmd
		env map[string]string
	}
	var stepSpace [4]commandStep
	steps := stepSpace[:0]
	var cwd ANY
	var resources []STR
	var commandEnv map[string]string
	kv := ldKV
	var exts []KVExt
	toolEnv := ctx.host.toolEnv()
	env.resourceUses = &resources
	scope := commandBindings{
		locals: locals[:], moduleVars: locals[:], env: env, conf: conf,
		resolve: func(flags macroFlags, operand ANY) ANY {
			if flags&modTool != 0 {
				ref, tool := e.tool(internArgSTR(operand.relOrSelf()))
				if !slices.Contains(tools, tool) {
					tools, toolRefs = append(tools, tool), append(toolRefs, ref)
				}
				return tool.any()
			}

			file := e.ctx.programInputVFS(instance, d.srcDirs, operand.string())
			if !slices.Contains(inputs, file) {
				inputs = append(inputs, file)
			}
			return file.any()
		},
		effects: &commandEffects{
			attribute: func(flags macroFlags, _, value ANY) ANY {
				if flags&modOutputInclude != 0 {
					outputIncludes = append(outputIncludes, IncludeDirective{kind: includeQuoted, outputInclude: true, target: includeTarget(value)})
				}
				switch {
				case flags&modOutput != 0:
					file := copyFileOutputVFS(dir, value.string())
					if !slices.Contains(outputs, file) {
						outputs = append(outputs, file)
					}
					return file.any()
				case flags&modCwd != 0:
					cwd = cwdANY(value.string())
				case flags&modEnv != 0:
					if commandEnv == nil {
						commandEnv = make(map[string]string)
					}
					setCommandEnvironment(commandEnv, value.string())
				case flags&modKeyValue != 0:
					exts = appendCommandKV(&kv, exts, value.string())
				}
				return value
			},
			endCommand: func() {
				steps = append(steps, commandStep{Cmd{Cwd: cwd, Resources: resources}, commandEnv})
				cwd, resources, commandEnv = 0, nil, nil
			},
		},
	}

	args := make([]ANY, 0, len(e.outs)+len(archives)+len(globals)+24)
	args = scope.appendArgs(args, conf.state.structuredTemplate(command))
	scope.effects.endCommand()

	var vcsRef []NodeRef
	var commandSpace [4]Cmd
	cmds := commandSpace[:0]
	for _, section := range steps {
		var words []ANY
		words, args = splitCommandArgs(args)
		if len(words) == 0 {
			continue
		}

		step := section.cmd
		step.Env = toolEnv
		if index := slices.Index(words, strVcsVcsJson.any()); index >= 0 {
			words[index] = argVcsVcsJson.any()
			step.Env = envVarsVCS
			vcsRef = []NodeRef{ctx.vcsRef}
		}
		if values := section.env; len(values) != 0 {
			for _, entry := range step.Env {
				key := entry.Name.string()
				if _, overridden := values[key]; !overridden {
					values[key] = entry.Value.string()
				}
			}
			step.Env = commandEnvironment(values, na, nil)
		}
		if len(env.s.resourceBindings) != 0 {
			env.resourceUses = &step.Resources
			for _, word := range words {
				env.recordCommandResourcePaths(word.string())
			}
		}
		step.CmdArgs = na.chunkList(na.anyList(words...))
		cmds = append(cmds, step)
	}

	if len(cmds) == 0 {
		throwFmt("gen: %s: missing configured YQL FAT archive command", dir)
	}

	// A path can be produced and consumed by different steps of this action.
	inputs = slices.DeleteFunc(inputs, func(input VFS) bool { return slices.Contains(outputs, input) })

	// The emission frame reuses its object list for later modules.
	roots := na.rootInputList(na.vfsList(e.outs...), archives, globals, na.vfsList(inputs...))
	inputChunks := roots
	if len(tools) > 0 {
		inputChunks = na.inputList(na.vfsList(tools...), roots...)
	}
	refs := na.refList(concat(na.objectBuildRefs(e.refs, e.outs), archiveRefs, globalRefs, vcsRef)...)
	node := Node{Platform: instance.Platform, Cmds: na.cmdList(cmds...), Env: toolEnv,
		KV: &kv, Extra: nodeExtraKVExts(exts), Outputs: na.vfsList(outputs...),
		Inputs: inputChunks, DepRefs: refs, ForeignDepRefs: na.refList(toolRefs...),
		Resources: instance.Platform.UsesPython3Clang,
	}
	ref := e.emitModuleNode(NodeSpec{Node: node, input: InputSpec{roots: roots}}, true)
	parsed := ParsedIncludeSet{parsedIncludesLocal: na.dirs.list(outputIncludes...)}
	for _, out := range outputs {
		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, ProducerMainOut: primary,
			ModuleType: d.moduleStmt.Name, ParsedIncludes: parsed})
	}

	return ref, primary
}
