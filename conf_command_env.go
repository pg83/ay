package main

import (
	"slices"
	"strings"
)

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

type commandVariableUse uint8

const (
	commandVariableUnused commandVariableUse = iota
	commandVariableHidden
	commandVariableActive
)

func commandVariableUsage(text string, env Environment, name ENV) commandVariableUse {
	var stack [confMacroCallStackSize]ENV
	return commandVariableUseIn(text, env, name, stack[:0])
}

func commandVariableUseIn(text string, env Environment, name ENV, stack []ENV) commandVariableUse {
	var usage commandVariableUse

	for ref, separator := range commandRefs(text) {
		if separator || ref.raw || ref.process {
			continue
		}

		variable := internedEnv(ref.name)
		var use commandVariableUse
		if variable == name {
			use = commandVariableActive
		} else if variable != 0 && len(stack) < cap(stack) && !slices.Contains(stack, variable) {
			value := env.string(variable)
			if strings.ContainsRune(value, '$') {
				use = commandVariableUseIn(value, env, name, append(stack, variable))
			}
		}

		if use == commandVariableActive && ref.flags&modHide == 0 {
			return commandVariableActive
		}
		if use != commandVariableUnused {
			usage = commandVariableHidden
		}
	}

	return usage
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
