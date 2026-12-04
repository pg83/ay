package main

import "slices"

type runOutputPlan struct {
	paths   []VFS
	flags   []actionOutputFlags
	byToken map[ANY]VFS
	stdout  VFS
}

type runOutputOperands struct {
	out, noAuto, global []ANY
	stdout              *ANY
	stdoutNoAuto        bool
}

func (e *EmitContext) planRunOutputs(name string, operands runOutputOperands, args []ANY, locals []confMacroBinding) runOutputPlan {
	module := e.instance.Path.relString()
	groups := [...][]ANY{operands.out, operands.noAuto, operands.global}
	byToken := make(map[ANY]VFS, len(operands.out)+len(operands.noAuto)+len(operands.global)+1)
	for _, group := range groups {
		for _, token := range group {
			byToken[token] = copyFileOutputVFS(module, token.string())
		}
	}

	var stdout VFS
	var stdoutArgs, stdoutNoAutoArgs []ANY
	if token := operands.stdout; token != nil {
		stdout = copyFileOutputVFS(module, token.string())
		byToken[*token] = stdout
		if operands.stdoutNoAuto {
			stdoutNoAutoArgs = []ANY{*token}
		} else {
			stdoutArgs = []ANY{*token}
		}
	}

	mark := len(e.prodVFS)
	add := func(output VFS) {
		if output != 0 && !slices.Contains(e.prodVFS[mark:], output) {
			e.prodVFS = append(e.prodVFS, output)
		}
	}
	for _, arg := range args {
		add(byToken[arg])
	}
	for _, group := range groups {
		for _, token := range group {
			add(byToken[token])
		}
	}
	add(stdout)

	outputs := e.prodVFS[mark:]
	firstFlag := len(e.runOutputFlags)
	e.runOutputFlags = append(e.runOutputFlags, make([]actionOutputFlags, len(outputs))...)
	flags := e.runOutputFlags[firstFlag:]
	for i := range flags {
		flags[i] = outputUndeclared
	}
	var bindings [12]confMacroBinding
	call := append(bindings[:0], locals...)
	call = append(call, nativeCommandLocal("OUT", operands.out), nativeCommandLocal("OUT_NOAUTO", operands.noAuto),
		nativeCommandLocal("OUT_GLOBAL", operands.global), nativeCommandLocal("STDOUT", stdoutArgs),
		nativeCommandLocal("STDOUT_NOAUTO", stdoutNoAutoArgs))
	if !e.visitConfiguredOutputs(name, call, func(output VFS, declared actionOutputFlags) {
		if i := slices.Index(outputs, output); i >= 0 {
			flags[i] = flags[i]&^outputUndeclared | declared
		}
	}) {
		clear(flags)
		for _, token := range operands.noAuto {
			flags[slices.Index(outputs, byToken[token])] |= outputNoAuto
		}
		for _, token := range operands.global {
			flags[slices.Index(outputs, byToken[token])] |= outputGlobal
		}
		if operands.stdoutNoAuto && stdout != 0 {
			flags[slices.Index(outputs, stdout)] |= outputNoAuto
		}
	}

	n := 0
	for i, flag := range flags {
		out := outputs[i]
		if flag&outputUndeclared != 0 {
			if stdout == out {
				stdout = 0
			}
			continue
		}
		outputs[n], flags[n] = out, flag
		n++
	}
	if n != len(outputs) {
		dedupers.with(func(seen *DeDuper) {
			for _, output := range outputs[:n] {
				seen.addStable(output.strID())
			}
			for token, output := range byToken {
				if !seen.has(output.strID()) {
					delete(byToken, token)
				}
			}
		})
	}
	e.prodVFS = e.prodVFS[:mark+n]
	e.runOutputFlags = e.runOutputFlags[:firstFlag+n]
	return runOutputPlan{paths: outputs[:n:n], flags: flags[:n:n], byToken: byToken, stdout: stdout}
}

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
