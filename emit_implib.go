package main

import (
	"path/filepath"
	"slices"
)

var implibKV = KV{P: pkIL, PC: pcYellow}

type ImplibStmt struct {
	DeclSeq int
	Path    string
	Locals  []confMacroBinding
}

func (d *ModuleData) addImplib(conf *Conf, args []ANY) {
	macro := conf.alias(tokGenerateImplib.str())

	if macro == nil || len(macro.sig.positional) < 2 {
		throwFmt("GENERATE_IMPLIB: missing configured library name and path parameters")
	}

	binding := conf.state.bind(macro, args)

	if binding.failure != "" {
		throwFmt("GENERATE_IMPLIB: %s", binding.failure)
	}

	positional := binding.locals[len(macro.sig.keywords):]

	d.implibs = append(d.implibs, ImplibStmt{
		DeclSeq: d.nextDeclSeq(),
		Path:    positional[1].values[0].string(),
		Locals:  binding.locals,
	})
	d.linkExcludeLibraries = append(d.linkExcludeLibraries, positional[0].values[0])
	recordHandledMacro(tokGenerateImplib, args)
}

func implibOutputs(module, path string) []VFS {
	base := filepath.Base(path)

	return []VFS{build(module, "/", base, ".init.c"), build(module, "/", base, ".tramp.S")}
}

func (e *EmitContext) configuredImplib(stmt ImplibStmt) (structuredCommand, commandBindings) {
	conf := e.instance.Platform.conf
	command := conf.program.commands[tokGenerateImplib.string()]

	if command == nil || command.cmd == "" {
		throwFmt("GENERATE_IMPLIB: missing configured command")
	}

	return conf.state.structuredCommand(command), commandBindings{locals: stmt.Locals, env: Environment{s: &e.frame.ifEnv}, conf: conf}
}

func (e *EmitContext) implibCommand(stmt ImplibStmt) (Cmd, InputChunks, []NodeRef) {
	command, scope := e.configuredImplib(stmt)

	var resources []STR
	var toolStorage, inputStorage [2]VFS
	var refStorage [2]NodeRef
	tools, files, refs := toolStorage[:0], inputStorage[:0], refStorage[:0]

	scope.env.resourceUses = &resources
	scope.resolve = func(flags macroFlags, operand ANY) ANY {
		if flags&modTool != 0 {
			ref, path := e.tool(internArg(operand.string()))

			if !slices.Contains(tools, path) {
				tools, refs = append(tools, path), append(refs, ref)
			}

			return path.any()
		}

		path := e.runProgramInputVFSOf(operand)

		if !slices.Contains(files, path) {
			files = append(files, path)
		}

		return path.any()
	}

	var words [16]ANY
	args := scope.appendArgs(words[:0], command)

	if len(tools) == 0 {
		throwFmt("GENERATE_IMPLIB: missing tool in configured command")
	}

	na := e.ctx.na
	var chunks [2][]VFS
	inputs := na.inputList(na.vfsList(tools...), appendRootInputRuns(chunks[:0], na.vfsList(files...))...)

	return Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: envVarsVCS, Resources: resources}, inputs, na.refList(refs...)
}

func (e *EmitContext) emitImplib(stmt ImplibStmt) {
	na := e.ctx.na
	cmd, inputs, tools := e.implibCommand(stmt)
	outs := na.vfsList(implibOutputs(e.instance.Path.relString(), stmt.Path)...)
	ref := e.ctx.emit.reserve()

	pending := e.pendingEmit(func() {
		e.emitReservedNode(NodeSpec{Node: Node{Platform: e.instance.Platform,
			Cmds: na.cmdList(cmd),
			Env:  envVarsVCS, Inputs: inputs, Outputs: outs,
			KV:             &implibKV,
			ForeignDepRefs: tools}, input: InputSpec{roots: inputs[1:]},
		}, ref)
	})

	for i, out := range outs {
		var leaves []VFS

		if i > 0 {
			leaves = na.vfsList(outs[0])
		}

		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, OnUse: pending, ProducerMainOut: outs[0], ClosureLeaves: leaves})
		e.enqueueSrc(SrcMeta{Source: out.any(), Prio: stmtPrioDefault})
	}
}
