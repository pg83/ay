package main

import "slices"

type ConfiguredAction struct {
	Name     string
	Command  *confCommand
	Args     []ANY
	Settings *ConfiguredActionSettings
	DeclSeq  int
}

func (d *ModuleData) addConfiguredAction(name string, command *confCommand, args []ANY, settings *ConfiguredActionSettings) {
	operands := astArgs.alloc(len(args))[:len(args):len(args)]
	copy(operands, args)
	astArgs.commit(len(operands))
	d.configuredActions = append(d.configuredActions, ConfiguredAction{Name: name, Command: command, Args: operands, Settings: settings, DeclSeq: d.nextDeclSeq()})
}

type ConfiguredActionSettings struct {
	values   []ConfAssignment
	prepared bool
}

type configuredActionCapture struct {
	start, end int
	settings   *ConfiguredActionSettings
}

func (c *configuredActionCapture) snapshot(env Environment) *ConfiguredActionSettings {
	s := env.s
	s.settleAll()
	end := len(s.confWrites)
	if c.settings != nil && c.end == end {
		return c.settings
	}

	settings := &ConfiguredActionSettings{}
	for _, key := range s.confWrites[c.start:end] {
		if !slices.ContainsFunc(settings.values, func(binding ConfAssignment) bool { return binding.key == key }) {
			settings.values = append(settings.values, ConfAssignment{key: key, value: confEnvValue(env, key)})
		}
	}

	c.end, c.settings = end, settings
	return settings
}

func (s *ConfiguredActionSettings) prepare(env Environment) {
	if s == nil || s.prepared {
		return
	}

	// Actions from one setup share a snapshot. Most modules keep those same
	// values through emission, so bind only settings that subsequently changed.
	s.values = slices.DeleteFunc(s.values, func(binding ConfAssignment) bool {
		return confEnvValue(env, binding.key) == binding.value
	})
	s.prepared = true
}

func (s *ConfiguredActionSettings) bind(env Environment, restore []ConfAssignment) []ConfAssignment {
	for _, binding := range s.values {
		key := binding.key
		restore = append(restore, ConfAssignment{key: key, value: confEnvValue(env, key)})
		env.s.kind[key], env.s.val[key] = binding.value.kind, binding.value.value
	}

	return restore
}

type configuredActionScratch struct {
	expansion ConfiguredActionExpansion
	effects   commandEffects
	arena     BumpAllocator[confMacroBinding]
	bindings  [16]confMacroBinding
	inputs    [2]VFS
	outputs   [8]ConfiguredActionOutput
	steps     [2]ConfiguredActionStep
	words     [16]ANY
	induced   []TypedInclude
}

var configuredActionScratches = newSliceScratchPool[configuredActionScratch](1)

func releaseConfiguredActionScratch(work []configuredActionScratch) {
	scratch := &work[0]
	scratch.expansion = ConfiguredActionExpansion{}
	scratch.induced = nil
	clear(scratch.bindings[:])
	clear(scratch.steps[:])
	configuredActionScratches.put(work)
}

func (s *configuredActionScratch) inducedInclude(kind STR, value ANY) {
	s.induced = append(s.induced, TypedInclude{Type: kind, Include: IncludeDirective{
		kind: includeCommandInduced, target: includeTarget(value),
	}})
}

func (e *EmitContext) expandConfiguredAction(action ConfiguredAction, scratch *configuredActionScratch, planning bool) []ANY {
	expansion := &scratch.expansion
	*expansion = ConfiguredActionExpansion{emit: e, planning: planning, inputs: scratch.inputs[:0],
		outputs: scratch.outputs[:0], attributes: scratch.steps[:0]}
	scratch.arena = BumpAllocator[confMacroBinding]{chunk: scratch.bindings[:]}

	if scratch.effects.bindings == nil {
		scratch.effects = commandEffects{attribute: expansion.attribute, bindings: &scratch.arena,
			endCommand: expansion.endCommand, inducedInclude: scratch.inducedInclude}
	}

	conf := e.instance.Platform.conf
	env := Environment{s: &e.frame.ifEnv}
	if action.Settings != nil && len(action.Settings.values) != 0 {
		var restore [16]ConfAssignment
		previous := action.Settings.bind(env, restore[:0])
		defer func() {
			for _, binding := range previous {
				env.s.kind[binding.key], env.s.val[binding.key] = binding.value.kind, binding.value.value
			}
		}()
	}

	var globals [3]confMacroBinding
	var moduleVars []confMacroBinding

	if !planning {
		env.resourceUses = &expansion.resources
		moduleVars = e.configuredActionCompilerVars(globals[:0], env)
	}

	bindings := commandBindings{
		conf: conf, env: env, planning: planning, discardArgs: planning, moduleVars: moduleVars,
		resolve: expansion.resolve, effects: &scratch.effects,
	}
	argv := bindings.appendMacroCommand(scratch.words[:0], action.Command, action.Args, action.Name)

	if !planning {
		expansion.endCommand()
		if len(env.s.resourceBindings) != 0 {
			for _, arg := range argv {
				env.recordCommandResourcePaths(arg.string())
			}
		}
	}

	return argv
}

func (e *EmitContext) configuredActionCompilerVars(out []confMacroBinding, env Environment) []confMacroBinding {
	cc := &e.d.cc
	for _, variable := range [...]struct {
		name  string
		peers []ANY
	}{
		{"USER_CFLAGS_GLOBAL", cc.PeerCFlagsGlobal},
		{"USER_CXXFLAGS_GLOBAL", cc.PeerCXXFlagsGlobal},
		{"USER_CONLYFLAGS_GLOBAL", cc.PeerCOnlyFlagsGlobal},
	} {
		if len(variable.peers) == 0 {
			continue
		}

		args := variable.peers
		if own := env.string(internEnv(variable.name)); own != "" {
			args = appendQuotedWords(slices.Clone(args), own, 1)
		}

		out = append(out, nativeCommandLocal(variable.name, args))
	}

	return out
}

func (e *EmitContext) configuredActionPosition(index int, action ConfiguredAction) ProducerPos {
	action.Settings.prepare(Environment{s: &e.frame.ifEnv})
	work := configuredActionScratches.get()[:1]
	defer releaseConfiguredActionScratch(work)
	e.expandConfiguredAction(action, &work[0], true)
	expansion := &work[0].expansion

	mark := len(e.prodVFS)
	for _, output := range expansion.outputs {
		if output.flags&(modNoAuto|modTmp) == 0 {
			e.prodVFS = append(e.prodVFS, output.path)
		}
	}

	auto := int32(len(e.prodVFS) - mark)
	for _, output := range expansion.outputs {
		if output.flags&(modNoAuto|modTmp) != 0 {
			e.prodVFS = append(e.prodVFS, output.path)
		}
	}

	return ProducerPos{kind: prodConfiguredAction, index: index, outs: e.prodVFSTake(mark),
		ins: e.ctx.na.vfsList(expansion.inputs...), autoOutputs: auto}
}

func (e *EmitContext) configuredActionInputs(expansion *ConfiguredActionExpansion) InputChunks {
	// ymake's JSON renderer emits sorted build dependencies, including the
	// primary output of a multi-output producer, before explicit inputs.
	var scratch [8]VFS
	inputs := append(scratch[:0], expansion.tools...)

	for _, input := range expansion.inputs {
		if producer := e.codegen.lookup(input); producer != nil {
			inputs = append(inputs, input)

			if main := producer.ProducerMainOut; main != 0 && main != input {
				inputs = append(inputs, main)
			}
		}
	}

	slices.SortFunc(inputs, vfsCompare)
	inputs = slices.Compact(inputs)

	for _, input := range expansion.inputs {
		if !slices.Contains(inputs, input) {
			inputs = append(inputs, input)
		}
	}

	na := e.ctx.na

	return na.rootInputList(na.vfsList(inputs...))
}

func (e *EmitContext) emitConfiguredAction(action ConfiguredAction) {
	na := e.ctx.na
	work := configuredActionScratches.get()[:1]
	defer releaseConfiguredActionScratch(work)
	argv := e.expandConfiguredAction(action, &work[0], false)
	expansion := &work[0].expansion

	var paths [8]VFS
	outputs := paths[:0]
	unique := expansion.outputs[:0]
	for _, output := range expansion.outputs {
		if i := slices.Index(outputs, output.path); i >= 0 {
			unique[i].flags |= output.flags

			continue
		}
		outputs = append(outputs, output.path)
		unique = append(unique, output)
	}

	hasRealOutput := slices.ContainsFunc(unique, func(output ConfiguredActionOutput) bool {
		return output.flags&modTmp == 0
	})
	if !e.checkActionOutputs(action.Name, outputs, hasRealOutput) {
		return
	}

	var cmdScratch [2]Cmd
	commands := cmdScratch[:0]
	for _, step := range expansion.attributes {
		args, rest := splitCommandArgs(argv)
		argv = rest

		if len(args) > 0 {
			commands = append(commands, Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: step.env, Cwd: step.cwd})
		}
	}

	for _, input := range expansion.inputs {
		e.collectCPPStyleInputs(input)
	}

	node := NodeSpec{Node: Node{Platform: e.instance.Platform, Env: configuredActionEnvironment(na, commands), KV: ptr(expansion.kv),
		Cmds: na.cmdList(commands...), Inputs: e.configuredActionInputs(expansion),
		Outputs: na.vfsList(outputs...), ForeignDepRefs: na.refList(expansion.toolRefs...), Resources: na.strs.list(expansion.resources...)}}
	if len(expansion.exts) != 0 {
		node.Extra = nodeExtraKVExts(na.exts.list(expansion.exts...))
	}

	ref := e.ctx.emit.reserve()
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })
	parsed := ParsedIncludeSet{parsedIncludesLocal: na.dirList(expansion.includes...)}

	for _, output := range unique {
		flags := actionOutputModifiers(output.flags)
		e.registerActionOutput(GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, ProducerMainOut: outputs[0],
			OnUse: pending, GeneratorRefs: node.ForeignDepRefs, ParsedIncludes: parsed, OutputFlags: flags})
		e.codegen.setInducedIncludes(output.path, work[0].induced)
	}

	for _, output := range unique {
		if output.flags&(modNoAuto|modTmp) == 0 {
			e.enqueueSrc(SrcMeta{Source: output.path.any(), Prio: stmtPrioDefault, Global: output.flags&modGlobal != 0})
		}
	}
}

func configuredActionEnvironment(na *NodeArenas, commands []Cmd) EnvVars {
	switch len(commands) {
	case 0:
		return envVarsVCS
	case 1:
		return commands[0].Env
	}

	// The node's compatibility environment takes the last assignment of
	// each name. Each command also carries its own environment.
	values := make(map[string]string)
	for _, cmd := range commands {
		for _, entry := range cmd.Env {
			values[entry.Name.string()] = entry.Value.string()
		}
	}

	return commandEnvironment(values, na, nil)
}
