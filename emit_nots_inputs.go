package main

import (
	"maps"
	"path"
	"slices"
	"strings"
)

const notsTier0Dir = notsRootDir + "/tier0-settings/src/"

var (
	strNotsToolConfigure = internStr("_NOTS_TOOL_CONFIGURE")
	notsSettingsSchema   = source(notsTier0Dir, "settings.schema.json")
	notsPnpmfile         = source(notsTier0Dir, "pnpmfile.mjs")
)

func (e *EmitContext) notsToolInput(value string) VFS {
	if rel, ok := strings.CutPrefix(value, "$S/"); ok {
		return sourceClean(rel)
	}

	if rel, ok := strings.CutPrefix(value, "$B/"); ok {
		return buildClean(rel)
	}

	return resolveSourceOrGeneratedVFS(e.ctx, e.instance, value, e.d.srcDirs)
}

func (e *EmitContext) notsPolicyPath(env Environment) VFS {
	if value := env.expandVariableView(env.string(envT0SettingsPath)); value != "" {
		return e.notsToolInput(value)
	}

	return 0
}

func (e *EmitContext) notsToolInputs(cmd *Cmd, inputs []VFS, env Environment, policy VFS) []VFS {
	module := e.d.confModule
	implementation := env.string(envTsNotsBuilderImpl)
	configured := module != nil && e.instance.Platform.conf.callsMacro(module, &module.notsTool, strNotsToolConfigure)

	if !configured || implementation == "python" {
		// The Python builder preserves the declaration from ts.conf.
		text := substMacroDeeply(env.string(envNotsTool), nil, env, nil, &moduleCommandExpansion)

		for ref := range macroRefs(text) {
			if ref.flags&modInput == 0 {
				continue
			}

			if ref.raw {
				inputs = append(inputs, e.notsToolInput(env.expandVariableView(ref.name)))

				continue
			}

			for _, value := range splitShellWords(env.expandVariableView(env.string(internEnv(ref.name)))) {
				inputs = append(inputs, e.notsToolInput(value))
			}
		}

		return inputs
	}

	// _NOTS_TOOL_CONFIGURE declares these on the tool invocation shared by
	// preparation and archive commands. The catalogs are read at configure time.
	if policy != 0 {
		inputs = append(inputs, policy)
	}

	if implementation == "typescript" && !env.is(envNotsBootstrapTypescript, strYes) && e.notsToolDir(env) == argNotsBootstrapDir {
		return inputs
	}

	archiver := e.notsResource(notsRootDir+"/bsdtar", "BSDTAR")
	na := e.ctx.na
	envSize := len(cmd.Env) + 1
	cmdEnv := na.envs.alloc(envSize)[:envSize:envSize]
	copy(cmdEnv, cmd.Env)
	cmdEnv[envSize-1] = EnvVar{Name: envNotsBsdtarPath, Value: build(archiver.Value.relString(), "/bsdtar").any()}
	na.envs.commit(envSize)
	cmd.Env = EnvVars(cmdEnv)
	cmd.Resources = resourceKeyUnion(cmd.Resources, []STR{archiver.FetchKey})
	inputs = append(inputs, notsSettingsSchema)

	if implementation == "" {
		inputs = append(inputs, notsPnpmfile)
	}

	return inputs
}

func notsHostTarballPlatform(env Environment) notsTarballPlatform {
	var os, cpu string

	switch {
	case env.is(envHostOsLinux, strYes):
		os = "linux"
	case env.is(envHostOsDarwin, strYes):
		os = "darwin"
	case env.is(envHostOsWindows, strYes):
		os = "win32"
	}

	switch {
	case env.is(envHostArchX8664, strYes):
		cpu = "x64"
	case env.is(envHostArchArm64, strYes):
		cpu = "arm64"
	case env.is(envHostArchX86, strYes):
		cpu = "ia32"
	}

	if os == "" || cpu == "" {
		return notsTarballPlatform{}
	}

	// The target's libc flags do not describe the Node.js executable.
	return notsTarballPlatform{os, cpu, "unknown"}
}

func notsPrepareUsesPlatformArg(command string, env Environment, stack []ENV) bool {
	for ref, separator := range commandRefs(command) {
		if separator || ref.raw || ref.process || ref.flags&modHide != 0 {
			continue
		}

		variable := internedEnv(ref.name)
		if variable == envTsPrepareDepsPlatformArg {
			return true
		}

		if variable != 0 && len(stack) < cap(stack) && !slices.Contains(stack, variable) &&
			notsPrepareUsesPlatformArg(env.string(variable), env, append(stack, variable)) {
			return true
		}
	}

	return false
}

type notsProjectInputs struct {
	files         []VFS
	local, common map[string]any
	hasHooks      bool
	hasOverrides  bool
}

func (pm *IncludeParserManager) notsProjectInputs(dir string, pj map[string]any, policy VFS) notsProjectInputs {
	local, metadata := notsObject(pj["pnpm"]), notsObject(pj["nots"])
	localFile := source(dir, "/nots.yaml")

	var result notsProjectInputs

	if pm.fs.isFileVFS(localFile) {
		local = pm.notsYAML(localFile.relString())
		metadata = notsObject(local["nots"])
		result.files = append(result.files, localFile)
	}

	var common map[string]any
	var commonDir string

	if name := notsString(metadata["commonConfigPath"]); name != "" {
		file := sourceJoinClean(dir, name)

		common = pm.notsYAML(file.relString())
		commonDir = path.Dir(file.relString())
		result.files = append(result.files, file)
	}

	// The effective configuration rebases each file relative to where it is
	// declared. Local patches replace common patches for the same package.
	localPatches := notsObject(local["patchedDependencies"])

	for name, value := range notsObject(common["patchedDependencies"]) {
		if _, overridden := localPatches[name]; !overridden {
			result.files = append(result.files, sourceJoinClean(commonDir, notsString(value)))
		}
	}

	for _, value := range localPatches {
		result.files = append(result.files, sourceJoinClean(dir, notsString(value)))
	}

	localHooks, _ := local["pnpmfile"].([]any)
	commonHooks, _ := common["pnpmfile"].([]any)

	if len(localHooks)+len(commonHooks) > 0 && policy != 0 && policy.isSource() {
		pnpm := notsObject(pm.notsYAML(policy.relString())["pnpm"])
		types := notsObject(pnpm["supportedCustomSettings"])

		if types["pnpmfile"] == "string-list" {
			result.hasHooks = true

			for _, file := range commonHooks {
				result.files = append(result.files, sourceJoinClean(commonDir, notsString(file)))
			}

			for _, file := range localHooks {
				result.files = append(result.files, sourceJoinClean(dir, notsString(file)))
			}
		}
	}

	result.hasOverrides = len(notsObject(local["overrides"])) != 0 || len(notsObject(common["overrides"])) != 0
	result.local, result.common = local, common
	slices.SortFunc(result.files, vfsCompare)
	result.files = slices.Compact(result.files)

	return result
}

func (config notsProjectInputs) supportedArchitectures() any {
	localAxes, hasLocal := config.local["supportedArchitectures"]
	commonAxes := config.common["supportedArchitectures"]
	if !hasLocal {
		return commonAxes
	}

	localMap, localIsMap := localAxes.(map[string]any)
	commonMap, commonIsMap := commonAxes.(map[string]any)
	if !localIsMap || !commonIsMap {
		return localAxes
	}

	merged := maps.Clone(commonMap)
	for axis, value := range localMap {
		if commonValues, commonList := commonMap[axis].([]any); commonList {
			if localValues, localList := value.([]any); localList {
				value = slices.Concat(commonValues, localValues)
			}
		}
		merged[axis] = value
	}
	return merged
}
