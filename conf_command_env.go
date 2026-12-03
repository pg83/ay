package main

import "strings"

func docsRenderEnv(env Environment, na *NodeArenas) EnvVars {
	text := env.string(envDocsYfmCmdline)
	start, end := 0, len(text)
	render := false

	for ref, separator := range commandRefs(text) {
		if separator {
			if render {
				end = ref.start

				break
			}

			start = ref.end
		} else if !ref.raw && ref.name == "YFM_TOOL_RESOURCE_GLOBAL" {
			render = true
		}
	}

	if !render {
		return envVarsVCS
	}

	scope := env
	scope.resourceUses = nil
	command := substMacroDeeply(text[start:end], nil, scope, nil, &substPolicy{command: true, keepModifiers: true})

	var values map[string]string

	for ref := range commandRefs(command) {
		if ref.flags&modEnv == 0 {
			continue
		}

		value := ref.name

		if !ref.raw {
			value = env.string(internedEnv(ref.name))
		}

		for _, assignment := range splitShellWords(env.expand(value)) {
			if name, val, _ := strings.Cut(assignment, "="); name != "" {
				if values == nil {
					values = map[string]string{}
				}

				values[name] = val
			}
		}
	}

	if len(values) == 0 {
		return envVarsVCS
	}

	for _, entry := range envVarsVCS {
		name := entry.Name.string()

		if _, ok := values[name]; !ok {
			values[name] = entry.Value.string()
		}
	}

	return na.envList(sortedEnvVars(values)...)
}
