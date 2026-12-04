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

func configuredCommandText(text, commandVar string, env Environment) string {
	command := commandWithRef(text, commandVar)

	if command != "" {
		text = command
	}

	// Resource use is recorded when the selected operands are rendered.
	env.resourceUses = nil
	expanded := substMacroDeeply(text, nil, env, nil, &substPolicy{
		command:       true,
		keepModifiers: true,
		literal:       func(name string) bool { return name == commandVar },
	})

	// An expanded alias can supply the executable reference or a command separator.
	if command == "" || strings.Contains(expanded, "&&") {
		return commandWithRef(expanded, commandVar)
	}

	return expanded
}

func configuredCommandEnv(text, commandVar string, env Environment, na *NodeArenas) EnvVars {
	expanded := configuredCommandText(text, commandVar, env)
	values := map[string]string{}

	for ref := range commandRefs(expanded) {
		if ref.flags&modEnv == 0 {
			continue
		}

		value := ref.name

		if !ref.raw {
			value = env.string(internedEnv(ref.name))
		}

		setCommandEnvironment(values, env.expand(value))
	}

	return commandEnvironment(values, na, nil)
}

func commandEnvironment(values map[string]string, na *NodeArenas, previous EnvVars) EnvVars {
	if len(values) == 0 {
		return envVarsVCS
	}

	for _, entry := range envVarsVCS {
		name := entry.Name.string()

		if _, ok := values[name]; !ok {
			values[name] = entry.Value.string()
		}
	}

	if len(values) == len(previous) {
		same := true

		for _, entry := range previous {
			if value, ok := values[entry.Name.string()]; !ok || value != entry.Value.string() {
				same = false

				break
			}
		}

		if same {
			return previous
		}
	}

	return na.envList(sortedEnvVars(values)...)
}

func setCommandEnvironment(values map[string]string, text string) {
	for _, assignment := range splitShellWords(text) {
		if name, value, _ := strings.Cut(assignment, "="); name != "" {
			values[name] = value
		}
	}
}

func appendCommandKV(kv *KV, exts []KVExt, text string) []KVExt {
	key, value, _ := strings.Cut(text, " ")
	switch key {
	case "p":
		if index := slices.Index(procKindStr[:], value); index >= 0 {
			kv.P = ProcKind(index)
			return exts
		}
	case "pc":
		if index := slices.Index(pColorStr[:], value); index >= 0 {
			kv.PC = PColor(index)
			return exts
		}
	case "disable_cache":
		kv.DisableCache = value == "" || stringIsTruthy(value)
		return exts
	case "show_out":
		kv.ShowOut = value == "" || stringIsTruthy(value)
		return exts
	case "soe":
		kv.Soe = value == "" || stringIsTruthy(value)
		return exts
	}
	return append(exts, KVExt{Key: key, Val: value})
}
