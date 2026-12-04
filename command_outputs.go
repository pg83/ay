package main

import "strings"

type runOutputPlan struct {
	paths   []VFS
	flags   []actionOutputFlags
	byToken map[ANY]VFS
	stdout  VFS
	main    VFS
}

func (p runOutputPlan) graphOutputs(na *NodeArenas) []VFS {
	if p.main == p.paths[0] {
		return na.vfsList(p.paths...)
	}

	// The graph starts with the main output. Queueing still uses the
	// coordinate order, including for direct archive members.
	outputs := na.vfs.alloc(len(p.paths))[:0]
	outputs = append(outputs, p.main)

	for _, output := range p.paths {
		if output != p.main {
			outputs = append(outputs, output)
		}
	}

	na.vfs.commit(len(outputs))

	return outputs[:len(outputs):len(outputs)]
}

type runOutputOperands struct {
	out, noAuto, global []ANY
	stdout              *ANY
	stdoutNoAuto        bool
}

func runScalar(value *ANY) []ANY {
	if value == nil {
		return nil
	}

	return []ANY{*value}
}

func (e *EmitContext) planRunOutputs(name string, operands runOutputOperands, args []ANY, locals []confMacroBinding) runOutputPlan {
	module := e.instance.Path.relString()
	groups := [...][]ANY{operands.out, operands.noAuto, operands.global}
	count := len(operands.out) + len(operands.noAuto) + len(operands.global)
	var byToken map[ANY]VFS

	if len(args) != 0 {
		// The renderer only substitutes file spellings supplied by the call.
		byToken = make(map[ANY]VFS, count+1)

		for _, group := range groups {
			for _, token := range group {
				byToken[token] = copyFileOutputVFS(module, token.string())
			}
		}

		if token := operands.stdout; token != nil {
			byToken[*token] = copyFileOutputVFS(module, token.string())
		}
	}

	mark, firstFlag := len(e.prodVFS), len(e.runOutputFlags)
	positions := make(map[VFS]int, count+1)

	add := func(output VFS, flags actionOutputFlags) {
		if output == 0 {
			return
		}

		if index := positions[output]; index != 0 {
			e.runOutputFlags[firstFlag+index-1] |= flags

			return
		}

		e.prodVFS = append(e.prodVFS, output)
		e.runOutputFlags = append(e.runOutputFlags, flags)
		positions[output] = len(e.prodVFS) - mark
	}

	var stdout VFS
	conf := e.instance.Platform.conf
	command := conf.program.commands[name]

	if command != nil && command.cmd != "" {
		var stdoutArgs, stdoutNoAutoArgs []ANY

		if operands.stdoutNoAuto {
			stdoutNoAutoArgs = runScalar(operands.stdout)
		} else {
			stdoutArgs = runScalar(operands.stdout)
		}

		var bindings [16]confMacroBinding
		call := append(bindings[:0], locals...)
		call = append(call, nativeCommandLocal("OUT", operands.out), nativeCommandLocal("OUT_NOAUTO", operands.noAuto),
			nativeCommandLocal("OUT_GLOBAL", operands.global), nativeCommandLocal("STDOUT", stdoutArgs),
			nativeCommandLocal("STDOUT_NOAUTO", stdoutNoAutoArgs))

		if count != 0 && len(args) != 0 && command.macro != nil {
			// ymake collects typed replacements while binding the call
			// arguments, then preevaluates the selected command expression.
			files := BareFileArgs{index: make(map[string]BareFileArg, count)}
			files.addRunArguments(command.macro.sig.keywords, call, byToken)

			for _, arg := range args {
				if output, _, _ := files.match(arg.string()); output != 0 {
					add(output, 0)
				}
			}
		}

		e.visitConfiguredOutputs(command, call, func(output VFS, flags macroFlags) {
			add(output, actionOutputModifiers(flags))

			if flags&modStdout != 0 {
				stdout = output
			}
		})
	} else {
		// Without a configured command, use the standard keyword declarations.
		for _, arg := range args {
			if output := byToken[arg]; output != 0 {
				add(output, 0)
			}
		}

		groupFlags := [...]actionOutputFlags{0, outputNoAuto, outputGlobal}

		for i, group := range groups {
			for _, token := range group {
				add(copyFileOutputVFS(module, token.string()), groupFlags[i])
			}
		}

		if operands.stdout != nil {
			stdout = copyFileOutputVFS(module, operands.stdout.string())
			var flags actionOutputFlags

			if operands.stdoutNoAuto {
				flags = outputNoAuto
			}

			add(stdout, flags)
		}
	}

	for token, path := range byToken {
		if positions[path] == 0 {
			delete(byToken, token)
		}
	}

	outputs := e.prodVFS[mark:]
	flags := e.runOutputFlags[firstFlag:]
	var main VFS

	if len(outputs) != 0 {
		main = outputs[0]

		for i, flag := range flags {
			if flag&outputMain != 0 {
				main = outputs[i]

				break
			}
		}
	}

	return runOutputPlan{paths: outputs[:len(outputs):len(outputs)], flags: flags[:len(flags):len(flags)], byToken: byToken, stdout: stdout, main: main}
}

func (files *BareFileArgs) addRunArguments(keywords []ConfKeyword, locals []confMacroBinding, byToken map[ANY]VFS) {
	for _, keyword := range keywords {
		if keyword.path == confKeywordPlain {
			continue
		}

		for _, binding := range locals {
			if binding.name != keyword.name {
				continue
			}

			for _, token := range binding.values {
				if token.vfs() != 0 {
					continue
				}

				text := token.string()
				if vfsHasPrefix(text) || strings.HasPrefix(text, "${BINDIR}/") || strings.HasPrefix(text, "${CURDIR}/") {
					continue
				}

				// Input and tool replacements take the argument slot too.
				var output VFS

				if keyword.path == confKeywordOutput {
					output = byToken[token]
				}

				files.add(text, output)
			}

			break
		}
	}
}

func (e *EmitContext) visitConfiguredOutputs(command *confCommand, locals []confMacroBinding, visit func(VFS, macroFlags)) {
	conf := e.instance.Platform.conf
	module := e.instance.Path.relString()
	bindings := commandBindings{locals: locals, moduleVars: locals, env: Environment{s: &e.frame.ifEnv}, conf: conf}
	bindings.visitOutputs(conf.state.structuredMacroBody(command), func(flags macroFlags, operand ANY) {
		if operand == 0 || operand == strEmpty.any() {
			return
		}

		output := operand.vfs()

		if !output.isBuild() {
			output = copyFileOutputVFS(module, operand.string())
		}

		visit(output, flags)
	})
}

func (e *EmitContext) configuredOutputFlags(name, parameter string, out VFS, fallback actionOutputFlags) actionOutputFlags {
	command := e.instance.Platform.conf.program.commands[name]

	if command == nil || command.cmd == "" {
		return fallback
	}

	flags := outputUndeclared
	args := [...]ANY{out.any()}
	locals := [...]confMacroBinding{nativeCommandLocal(parameter, args[:])}
	e.visitConfiguredOutputs(command, locals[:], func(output VFS, declared macroFlags) {
		if output == out {
			flags = flags&^outputUndeclared | actionOutputModifiers(declared)
		}
	})

	return flags
}
