package main

func (e *EmitContext) visitConfiguredOutputs(name string, locals []confMacroBinding, visit func(VFS, actionOutputFlags)) bool {
	conf := e.instance.Platform.conf
	command := conf.program.commands[name]
	if command == nil || command.cmd == "" {
		return false
	}

	bindings := commandBindings{locals: locals, moduleVars: locals, env: Environment{s: &e.frame.ifEnv}, conf: conf}
	bindings.visitOutputs(conf.state.structuredMacroBody(command), func(flags macroFlags, operand ANY) {
		output := operand.vfs()
		if !output.isBuild() {
			output = copyFileOutputVFS(e.instance.Path.relString(), operand.string())
		}
		visit(output, actionOutputModifiers(flags))
	})
	return true
}

func (e *EmitContext) configuredOutputFlags(name, parameter string, out VFS, fallback actionOutputFlags) actionOutputFlags {
	flags := outputUndeclared
	args := [...]ANY{out.any()}
	locals := [...]confMacroBinding{nativeCommandLocal(parameter, args[:])}
	if !e.visitConfiguredOutputs(name, locals[:], func(output VFS, declared actionOutputFlags) {
		if output == out {
			flags = flags&^outputUndeclared | declared
		}
	}) {
		return fallback
	}
	return flags
}
