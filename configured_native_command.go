package main

import (
	"slices"
	"strings"
)

var (
	envCCWrapper = internEnv("_C_CPP_WRAPPER")

	// ymake removes escaping from the list separators in format_env values.
	commandEnvSeparators = strings.NewReplacer(`\:`, ":", `\;`, ";")
)

type ccCommandWrapper struct {
	command structuredCommand
	c, cxx  bool
}

func (e *EmitContext) initCCWrapper() {
	if !e.d.setVars.has(envCCWrapper.str()) || e.instance.Platform.MSVC {
		return
	}

	env := Environment{s: &e.frame.ifEnv}
	env.setStringID(envPchFlagsGlobal, joinAnysSTR(e.d.cc.PchFlagsGlobal, " "))
	conf := e.instance.Platform.conf
	usesWrapper := func(name string) bool {
		command := conf.program.commands[name]

		return command != nil && commandVariableUsage(command.cmd, env, envCCWrapper) != commandVariableUnused
	}

	e.ccWrapper = &ccCommandWrapper{
		command: conf.state.structuredTemplate(env.string(envCCWrapper)),
		c:       usesWrapper("_SRC_c"), cxx: usesWrapper("_SRC_cpp"),
	}
}

func (e *EmitContext) bindCCWrapper(source VFS, cxx bool) *configuredNativeCommand {
	wrapper := e.ccWrapper

	if cxx && !wrapper.cxx || !cxx && !wrapper.c || len(wrapper.command) == 0 {
		return nil
	}

	local := nativeCommandLocal("SRC", []ANY{source.any()})
	result := e.bindNativeCommand(wrapper.command, commandBindings{
		env: Environment{s: &e.frame.ifEnv}, locals: []confMacroBinding{local},
	}, ccKV)

	return &result
}

type configuredNativeCommand struct {
	args      []ANY
	inputs    []VFS
	tools     []VFS
	toolRefs  []NodeRef
	resources []STR
	env       EnvVars
	kv        KV
	extra     []KVExt
	cwd       ANY
}

func nativeCommandLocal(name string, values []ANY) confMacroBinding {
	return confMacroBinding{name: recentMacroLocals.intern(name), values: values, bound: true}
}

func (e *EmitContext) bindNativeCommand(command structuredCommand, bindings commandBindings, kv KV) configuredNativeCommand {
	result := configuredNativeCommand{kv: kv}
	bindings.conf = e.instance.Platform.conf
	bindings.env.resourceUses = &result.resources
	bindings.resolve = func(flags macroFlags, operand ANY) ANY {
		switch {
		case flags&modTool != 0:
			path := operand.string()

			if rooted, ok := moduleRootedVFS(e.instance.Path.relString(), path); ok {
				path = rooted.relString()
			}

			ref, tool := e.tool(internArg(cleanRel(path)))

			if !slices.Contains(result.tools, tool) {
				result.tools = append(result.tools, tool)
				result.toolRefs = append(result.toolRefs, ref)
			}

			return tool.any()
		default:
			path := e.configuredCommandInput(operand)

			if !slices.Contains(result.inputs, path) {
				result.inputs = append(result.inputs, path)
			}

			return path.any()
		}
	}
	effects := bindings.effects
	bindings.effects = &commandEffects{attribute: func(flags macroFlags, operand, value ANY) ANY {
		if effects != nil && effects.attribute != nil {
			value = effects.attribute(flags, operand, value)
		}
		if flags&modOutput != 0 {
			return copyFileOutputVFS(e.instance.Path.relString(), value.string()).any()
		}
		result.attribute(flags, value.string())
		return value
	}}

	var args [24]ANY
	result.args = e.ctx.na.anyList(bindings.appendArgs(args[:0], command)...)

	if len(bindings.env.s.resourceBindings) != 0 {
		for _, arg := range result.args {
			bindings.env.recordCommandResourcePaths(arg.string())
		}
		for _, entry := range result.env {
			bindings.env.recordCommandResourcePaths(entry.Value.string())
		}
	}

	return result
}

func (e *EmitContext) configuredCommandInput(operand ANY) VFS {
	resolved := resolveSourceANY(e.ctx, e.instance, operand, e.d.srcDirs)
	path := resolved.withGenerated(e.codegen, operand.string(), e.d.srcDirs)
	if path.isBuild() {
		return e.requireProducedInput("command input", operand.string(), path)
	}
	return path
}

func (c *configuredNativeCommand) attribute(flags macroFlags, value string) {
	switch {
	case flags&modEnv != 0:
		if name, val, ok := strings.Cut(value, "="); ok && name != "" {
			key := internEnv(name)
			value := internAny(commandEnvSeparators.Replace(val))

			for i, entry := range c.env {
				if key == entry.Name {
					c.env[i].Value = value

					return
				}
			}

			c.env = append(c.env, EnvVar{Name: key, Value: value})
		}
	case flags&modCwd != 0:
		c.cwd = cwdANY(value)
	case flags&modKeyValue != 0:
		c.extra = appendCommandKV(&c.kv, c.extra, value)
	}
}

func (c *configuredNativeCommand) commandEnv(na *NodeArenas, defaults EnvVars) EnvVars {
	if len(c.env) == 0 {
		return defaults
	}

	env := na.envs.alloc(len(c.env) + len(defaults))[:0]
	env = append(env, c.env...)

	for _, entry := range defaults {
		if !slices.ContainsFunc(c.env, func(value EnvVar) bool { return value.Name == entry.Name }) {
			env = append(env, entry)
		}
	}

	na.envs.commit(len(env))

	return env[:len(env):len(env)]
}
