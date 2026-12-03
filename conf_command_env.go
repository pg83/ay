package main

import "strings"

func docsRenderEnv(env Environment, na *NodeArenas) EnvVars {
	return configuredCommandEnv(env.string(envDocsYfmCmdline), "YFM_TOOL_RESOURCE_GLOBAL", env, na)
}

func commandWithRef(text, name string) string {
	start := 0
	matched := false

	for ref, separator := range commandRefs(text) {
		if separator {
			if matched {
				return text[start:ref.start]
			}

			start = ref.end
		} else if !ref.raw && ref.name == name {
			matched = true
		}
	}

	if matched {
		return text[start:]
	}

	return ""
}

func configuredCommandEnv(text, commandVar string, env Environment, na *NodeArenas) EnvVars {
	command := commandWithRef(text, commandVar)

	if command != "" {
		text = command
	}

	// Record resource use only while expanding environment assignments.
	scope := env
	scope.resourceUses = nil
	expanded := substMacroDeeply(text, nil, scope, nil, &substPolicy{
		command:       true,
		keepModifiers: true,
		literal:       func(name string) bool { return name == commandVar },
	})

	// An expanded alias can supply the executable reference or a command separator.
	if command == "" || strings.Contains(expanded, "&&") {
		expanded = commandWithRef(expanded, commandVar)
	}

	var values map[string]string

	for ref := range commandRefs(expanded) {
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
