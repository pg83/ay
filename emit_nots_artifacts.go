package main

import "strings"

var (
	strTsRuntimeBinConfigure = internStr("_TS_RUNTIME_BIN_CONFIGURE")
	strNotsCopyLibatomic     = internStr(`$COPY_CMD $WITH_NODEJS_ROOT/libs/libatomic.so.1 ${output:".nots-runtime/libatomic.so.1"}`)
	notsPostbuildExpansion   = substPolicy{command: true, keepModifiers: true, emptyUnknown: true}
	envTsFor                 = internEnv("TS_FOR")
	envTsForDir              = internEnv("TS_FOR_DIR")
	envYMakePython3Global    = internEnv("YMAKE_PYTHON3_RESOURCE_GLOBAL")
)

func configureNotsRuntimeCopies(fs *Tree, dir string, env Environment, onWarn func(Warn)) {
	nodejs, bun := env.is(envNotsWithNodejsBin, strYes), env.is(envNotsWithBunBin, strYes)

	if !nodejs && !bun {
		return
	}

	sourceDir := dir

	if env.string(envTsFor) != "" {
		configured := env.expandVariableView(env.string(envTsForDir))
		sourceDir = moduleSourceRel("", strings.TrimPrefix(configured, "$S/"))
	}

	const runtimeDir = ".nots-runtime"

	// ya make can expose outputs through symlinks in the source tree.
	if fs.backend.nonSymlinkExists(joinRel(dir, runtimeDir)) ||
		sourceDir != dir && fs.backend.nonSymlinkExists(joinRel(sourceDir, runtimeDir)) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(dir), Error: ".nots-runtime is reserved for WITH_NODEJS_BIN/WITH_BUN_BIN outputs"})

		return
	}

	if nodejs {
		env.setString(envNotsCopyNodejsCmd, `$COPY_CMD $WITH_NODEJS_ROOT/node ${output:".nots-runtime/node"}`)
		// Target resource selection supplies _TARGET_NEEDS_LIBATOMIC before emission.
		env.setStringID(envNotsCopyLibatomicCmd, strNotsCopyLibatomic)
	}

	if bun {
		env.setString(envNotsCopyBunCmd, `$COPY_CMD $WITH_BUN_RESOURCE_GLOBAL/bun ${output:".nots-runtime/bun"}`)
	}
}

func (e *EmitContext) appendNotsPostbuild(env Environment, cmds []Cmd, inputs, outputs []VFS) ([]Cmd, []VFS, []VFS, []STR) {
	if env.is(envNotsCopyNodejsCmd, strEmpty) && env.is(envNotsCopyBunCmd, strEmpty) && env.is(envNotsCopyLibatomicCmd, strEmpty) {
		return cmds, inputs, outputs, nil
	}

	postbuild := env.string(envNotsPostbuildCmd)
	if postbuild == "" {
		return cmds, inputs, outputs, nil
	}

	command := e.instance.Platform.conf.moduleProperty(e.d.confModule, moduleCommand).string()
	use := commandVariableUsage(command, env, envNotsPostbuildCmd)
	if use == commandVariableUnused {
		return cmds, inputs, outputs, nil
	}

	if env.is(envNotsCopyLibatomicCmd, strNotsCopyLibatomic) && !env.is(envNotsTargetNeedsLibatomic, strYes) {
		env.setStringID(envNotsCopyLibatomicCmd, strEmpty)
	}

	if !env.hasBindingID(envYMakePython3Global) {
		env.setVFS(envYMakePython3Global, build("resources/", resourcePatternYMakePython3))
	}

	var resources []STR
	env.resourceUses = &resources
	text := substMacroDeeply(postbuild, nil, env, nil, &notsPostbuildExpansion)

	appendCommand := func(text string) {
		var args []ANY
		args, inputs, outputs = e.configuredModuleCommandArgs(text, env, inputs, outputs)

		if use == commandVariableActive && len(args) != 0 {
			na := e.ctx.na
			cmds = append(cmds, Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: envVarsVCS})
		}
	}

	start := 0

	for ref, separator := range commandRefs(text) {
		if separator {
			appendCommand(text[start:ref.start])
			start = ref.end
		}
	}

	appendCommand(text[start:])

	return cmds, inputs, outputs, resources
}
