package main

import (
	"slices"
	"strings"
)

type goVetCommand struct {
	key          goVetCommandKey
	bindings     []goVetBinding
	args         []ANY
	sourceInputs []VFS
	buildInputs  []VFS
	toolInputs   []VFS
	toolRefs     []NodeRef
	outputs      []goVetOutput
}

type goVetCommandKey struct {
	vet, ydx      STR
	debugRelative bool
}

type goVetBinding struct {
	key   ENV
	value ConfValue
}

type goVetOutput struct {
	path     VFS
	variable ENV
	ref      macroRef
}

func (e *EmitContext) goVetCommand() goVetCommand {
	env := Environment{s: &e.frame.ifEnv}
	conf := e.instance.Platform.conf
	policy := e.ctx.goLintPolicy()
	if policy.clearVet && !env.is(envGoVetLintConfigs, strEmpty) && !policy.allows(e.instance.Path) {
		// _GO_PROCESS_SRCS clears the config list before GO_VET_OUTPUT expands.
		env.setStringID(envGoVetLintConfigs, strEmpty)
		conf.set(env, envGoVetLintConfigs, &e.d.setVars)
	}

	key := goVetCommandKey{env.str(envGoVetOutput), env.str(envGoYdxFile), env.bool(envGoDebugPathRelative)}
	srcs := goToolCmdSources
	if key.debugRelative {
		srcs = goToolCmdSourcesRelative
	}
	if key.vet == strEmpty && key.ydx == strEmpty {
		return goVetCommand{args: srcs, sourceInputs: goToolScriptInputsChunk}
	}

	for _, command := range conf.goVetCommands {
		if command.key == key && command.matches(env) {
			return command
		}
	}

	command, shared := e.compileGoVetCommand(key, env, srcs)
	if shared && len(conf.goVetCommands) < expansionMemoDepth {
		conf.goVetCommands = append(conf.goVetCommands, command)
	}
	return command
}

func (c *goVetCommand) matches(env Environment) bool {
	for _, binding := range c.bindings {
		if confEnvValue(env, binding.key) != binding.value {
			return false
		}
	}
	return true
}

func (e *EmitContext) compileGoVetCommand(key goVetCommandKey, env Environment, srcs []ANY) (goVetCommand, bool) {
	command := goVetCommand{key: key, sourceInputs: goToolScriptInputsChunk}
	shared := true
	record := func(variable ENV) {
		for _, binding := range command.bindings {
			if binding.key == variable {
				return
			}
		}
		command.bindings = append(command.bindings, goVetBinding{variable, confEnvValue(env, variable)})
	}
	policy := substPolicy{command: true, keepModifiers: true, emptyUnknown: true, rewrite: func(_ string, ref macroRef) (string, int) {
		if ref.process {
			shared = false
		} else if !ref.raw && ref.flags == 0 {
			record(internEnv(ref.name))
		}
		return "", 0
	}}
	expand := func(text string) string { return substMacroDeeply(text, nil, env, nil, &policy) }
	text := expand(key.vet.string() + " " + key.ydx.string())
	rendered := make([]byte, 0, len(text))
	var sources []VFS
	end := 0

	for ref := range macroRefs(text) {
		rendered = append(rendered, text[end:ref.start]...)
		end = ref.end
		ref.prefix, ref.suffix = ref.affixes(nil, env, nil, &policy)
		var variable ENV
		if !ref.raw {
			variable = internEnv(ref.name)
		}
		if ref.flags&(modOutput|modHide) == modOutput|modHide {
			// Bind hidden output names when emitting the module. Their per-module
			// names need not invalidate the memoized arguments and inputs.
			if ref.raw {
				ref.name = expand(ref.name)
			}
			command.outputs = append(command.outputs, goVetOutput{variable: variable, ref: ref})
			continue
		}

		value := ref.name
		if variable != 0 {
			record(variable)
			value = env.string(variable)
		}
		value = expand(value)
		var literal [1]string
		values := literal[:]
		if ref.raw {
			literal[0] = value
		} else {
			values = splitShellWords(value)
		}

		for i, value := range values {
			if value == "" {
				continue
			}
			valueWithMods, keep := applyMacroMods(&ref, value, ref.prefix, ref.suffix)
			if !keep {
				continue
			}
			switch {
			case ref.flags&modTool != 0:
				dir := value
				if rooted, ok := moduleRootedVFS(e.instance.Path.relString(), dir); ok {
					dir = rooted.relString()
				}
				producer, tool := e.tool(internArg(cleanRel(dir)))
				command.toolInputs = append(command.toolInputs, tool)
				command.toolRefs = append(command.toolRefs, producer)
				valueWithMods, _ = applyMacroMods(&ref, tool.string(), ref.prefix, ref.suffix)
			case ref.flags&modInput != 0:
				var input VFS
				if vfsHasPrefix(value) {
					input = internClean(value)
				} else {
					// Resolving an unrooted filename depends on the module's
					// source directories and its registered producers.
					shared = false
					input = e.runProgramInputVFS(value)
				}
				if input.isBuild() {
					command.buildInputs = append(command.buildInputs, input)
				} else {
					sources = append(sources, input)
				}
				valueWithMods, _ = applyMacroMods(&ref, input.string(), ref.prefix, ref.suffix)
			case ref.flags&modOutput != 0:
				shared = false
				output := copyFileOutputVFS(e.instance.Path.relString(), valueWithMods)
				command.outputs = append(command.outputs, goVetOutput{path: output})
				valueWithMods = output.string()
			}
			if ref.flags&modHide == 0 {
				if i != 0 {
					rendered = append(rendered, ' ')
				}
				rendered = appendResolvedMacroPath(rendered, valueWithMods, ref.flags|modQuoteEach, false)
			}
		}
	}

	rendered = append(rendered, text[end:]...)
	command.args = append(shellWordANYs(bytesString(rendered)), srcs...)
	if len(sources) != 0 {
		command.sourceInputs = slices.Concat(command.sourceInputs, dedup(sources))
	}
	if ownershipOn {
		registerOwnedSlice(command.args)
		registerOwnedSlice(command.sourceInputs)
		registerOwnedSlice(command.buildInputs)
		registerOwnedSlice(command.toolInputs)
	}
	return command, shared
}

func (c *goVetCommand) moduleOutputs(e *EmitContext, primary VFS, extra VFS) []VFS {
	env := Environment{s: &e.frame.ifEnv}
	na := e.ctx.na
	n := 1 + len(c.outputs)
	if extra != 0 {
		n++
	}
	outputs := na.vfs.alloc(n)[:0]
	outputs = append(outputs, primary)
	for _, output := range c.outputs {
		path := output.path
		if path == 0 {
			value := output.ref.name
			if output.variable != 0 {
				value = env.string(output.variable)
				if strings.ContainsRune(value, '$') {
					value = env.expandVariableView(value)
				}
			}
			if value == "" {
				continue
			}
			if filename, keep := applyMacroMods(&output.ref, value, output.ref.prefix, output.ref.suffix); keep {
				path = copyFileOutputVFS(e.instance.Path.relString(), filename)
			}
		}
		if path != 0 && !slices.Contains(outputs, path) {
			outputs = append(outputs, path)
		}
	}
	if extra != 0 {
		outputs = append(outputs, extra)
	}
	na.vfs.commit(len(outputs))
	return outputs[:len(outputs):len(outputs)]
}

func (c *goVetCommand) bindInputs(e *EmitContext, node *NodeSpec, generated InputChunks) {
	na := e.ctx.na
	if len(c.buildInputs) != 0 {
		builds := na.inputList(c.buildInputs)
		generated = appendInputChunks(na, generated, builds)
		node.Inputs = appendInputChunks(na, node.Inputs, builds)
	}
	e.resolveGoBuildFromDeps(node, generated)
	if len(c.toolInputs) != 0 {
		node.Inputs = appendInputChunks(na, node.Inputs, na.inputList(c.toolInputs))
		node.DepRefs = na.uniqueRefs(node.DepRefs, c.toolRefs)
	}
}
