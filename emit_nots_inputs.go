package main

import (
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

var strNotsToolConfigure = internStr("_NOTS_TOOL_CONFIGURE")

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

type notsToolCommand struct {
	args      []ANY
	env       EnvVars
	inputs    []VFS
	toolPaths []VFS
	toolRefs  []NodeRef
	resources []STR
}

func (e *EmitContext) notsToolCommand(env Environment, resources []STR) notsToolCommand {
	cmd := notsToolCommand{env: envVarsVCS, resources: resources}
	env.resourceUses = &cmd.resources
	text := substMacroDeeply(env.string(envNotsTool), nil, env, nil, &moduleCommandExpansion)
	var rendered strings.Builder
	var assignments map[string]string
	end := 0

	for ref := range macroRefs(text) {
		rendered.WriteString(text[end:ref.start])
		end = ref.end

		switch {
		case ref.flags&modEnv != 0:
			value := ref.name
			if !ref.raw {
				value = env.string(internedEnv(value))
			}

			for _, assignment := range splitShellWords(env.expand(value)) {
				if key, val, ok := strings.Cut(assignment, "="); ok && key != "" {
					if assignments == nil {
						assignments = make(map[string]string, len(envVarsVCS)+1)
						for _, binding := range envVarsVCS {
							assignments[binding.Name.string()] = binding.Value.string()
						}
					}

					assignments[key] = val
				}
			}

		case ref.flags&(modTool|modInput) != 0:
			var literal [1]string
			values := literal[:]
			if ref.raw {
				literal[0] = env.expandVariable(ref.name)
			} else {
				values = splitShellWords(env.expandVariableView(env.string(internedEnv(ref.name))))
			}

			for _, value := range values {
				if value == "" {
					continue
				}

				var file VFS

				if ref.flags&modTool != 0 {
					dir := strings.TrimPrefix(value, "$S/")
					if rooted, ok := moduleRootedVFS(e.instance.Path.relString(), dir); ok {
						dir = rooted.relString()
					}

					producer, tool := e.tool(internArg(cleanRel(dir)))
					cmd.toolRefs = append(cmd.toolRefs, producer)
					cmd.toolPaths = append(cmd.toolPaths, tool)
					file = tool
				} else {
					file = e.notsToolInput(value)
					cmd.inputs = append(cmd.inputs, file)
				}

				if ref.flags&modHide == 0 {
					rendered.WriteString(strconv.Quote(file.string()))
					if len(values) > 1 {
						rendered.WriteByte(' ')
					}
				}
			}

		case ref.flags&modHide == 0:
			rendered.WriteString(env.expand(text[ref.start:ref.end]))
		}
	}

	rendered.WriteString(text[end:])
	cmd.args = shellWordANYs(rendered.String())

	if assignments != nil {
		cmd.env = e.ctx.na.envList(sortedEnvVars(assignments)...)
	}

	return cmd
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

type notsProjectInputs struct {
	// Effective configuration inputs precede any additional local patches
	// loaded directly by actions that install node_modules.
	files          []VFS
	local, common  map[string]any
	effectiveCount int
	hasHooks       bool
	hasOverrides   bool
}

func (c notsProjectInputs) effectiveFiles() []VFS {
	return c.files[:c.effectiveCount]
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
	commonPatches := notsObject(common["patchedDependencies"])
	localHooks, _ := local["pnpmfile"].([]any)
	commonHooks, _ := common["pnpmfile"].([]any)
	overrides := len(notsObject(local["overrides"])) != 0 || len(notsObject(common["overrides"])) != 0
	var types map[string]any

	if (len(localPatches)+len(commonPatches)+len(localHooks)+len(commonHooks) > 0 || overrides) && policy != 0 && policy.isSource() {
		pnpm := notsObject(pm.notsYAML(policy.relString())["pnpm"])
		types = notsObject(pnpm["supportedCustomSettings"])
	}

	patchSetting := types == nil || types["patchedDependencies"] == "patch-map"

	if patchSetting {
		for name, value := range commonPatches {
			if _, overridden := localPatches[name]; !overridden {
				result.files = append(result.files, sourceJoinClean(commonDir, notsString(value)))
			}
		}

		for _, value := range localPatches {
			result.files = append(result.files, sourceJoinClean(dir, notsString(value)))
		}
	}

	if len(localHooks)+len(commonHooks) > 0 && types["pnpmfile"] == "string-list" {
		result.hasHooks = true

		for _, file := range commonHooks {
			result.files = append(result.files, sourceJoinClean(commonDir, notsString(file)))
		}

		for _, file := range localHooks {
			result.files = append(result.files, sourceJoinClean(dir, notsString(file)))
		}
	}

	result.hasOverrides = overrides && (types == nil || types["overrides"] == "dependency-map")
	result.local, result.common = local, common
	slices.SortFunc(result.files, vfsCompare)
	result.files = slices.Compact(result.files)
	result.effectiveCount = len(result.files)

	if !patchSetting {
		for _, value := range localPatches {
			result.files = append(result.files, sourceJoinClean(dir, notsString(value)))
		}

		local := result.files[result.effectiveCount:]
		slices.SortFunc(local, vfsCompare)
		result.files = result.files[:result.effectiveCount+len(slices.Compact(local))]
	}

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
