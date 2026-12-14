package main

import (
	"path"
	"slices"
	"strings"
)

var rosKV = KV{P: pkRS, PC: pcCyan}

type ConfCall struct {
	macro STR
	args  []ANY
	// The source a per-source command is built for: outputs marked norel go next to it
	// and the objects of a source in a subdirectory under _/ of the module.
	main VFS
}

type ConfProduced struct {
	node     NodeSpec
	toolRefs []NodeRef
	outputs  []CmdOutput
	includes []ANY
	inputs   []VFS
	sources  []VFS
	// The induced dependencies the command declares (induced_deps) and its inputs that
	// are parsed (not input=TEXT), whose induced dependencies its outputs inherit.
	induced []TypedInclude
	parsed  []VFS
	// The command read CURDIR or BINDIR: rendered for another module it may differ.
	readDirs bool
}

func (e *EmitContext) renderConfCall(call *ConfCall, extra ...confMacroBinding) *ConfProduced {
	program := e.instance.Platform.conf.program
	command, macro := program.commands[call.macro.string()], program.macros[call.macro]

	if command == nil || macro == nil {
		throwFmt("%s: the configuration has no command for this macro", call.macro.string())
	}

	ev := e.ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.locals, ev.auto, ev.inline, ev.textWords, ev.renames = nil, false, false, nil, nil

		e.ctx.cmdEvals = append(e.ctx.cmdEvals, ev)
	}()

	ev.start(e.ctx, e, call.macro)

	if call.main != 0 {
		ev.setMainInput(call.main)
	}

	// ConvertArgsToPositionalArrays (devtools/ymake/module_builder.cpp): the typed
	// keyword values found in the other arguments become ${<mods>"<value>"} first, and
	// TCommands::TInliner parses the argument values of such a macro as command syntax
	// (quotes, escapes, ${comma:""}).
	args := call.args
	ev.inline, ev.textWords = macro.sig.deepReplaces(), nil

	var known []ANY

	if ev.inline {
		if deep := deepReplaceArgs(&macro.sig, anyStrs(call.args)); deep != nil {
			args = make([]ANY, len(call.args))

			for i, arg := range call.args {
				args[i] = arg

				if deep[i] != arg.string() {
					args[i] = internStr(deep[i]).any()
					known = append(known, args[i])
				}
			}
		}
	} else if slices.ContainsFunc(args, strHasDollar) {
		args = make([]ANY, 0, len(call.args))

		for _, arg := range call.args {
			if !strHasDollar(arg) {
				args = append(args, arg)

				continue
			}

			for word := range strings.FieldsSeq(ev.vars.expand(arg.string())) {
				args = append(args, pathAny(internStr(word)))
			}
		}
	}

	locals, failure := macro.sig.bind(args, &ev.bindings)

	if failure != "" {
		throwFmt("%s: %s", call.macro.string(), failure)
	}

	ev.auto = true
	ev.locals = append(locals, extra...)

	// TCommands::Preevaluate (devtools/ymake/command_store.cpp) collects the inputs and
	// outputs the arguments named (the SpecFiles of the call) before the command's own.
	for _, arg := range known {
		ev.renderDeepArg(arg, nil)
	}

	ev.render(command.template().script)

	if renames := ev.mainFirstRenames(); renames != nil {
		ev.start(e.ctx, e, call.macro)

		if call.main != 0 {
			ev.setMainInput(call.main)
		}

		ev.renames = renames

		for _, arg := range known {
			ev.renderDeepArg(arg, nil)
		}

		ev.render(command.template().script)
		ev.renames = nil
	}

	node, toolRefs := ev.node(e, 0)
	produced := &ConfProduced{node: node, toolRefs: toolRefs, outputs: append([]CmdOutput(nil), ev.outputs...), includes: append([]ANY(nil), ev.includes...), induced: append([]TypedInclude(nil), ev.induced...), readDirs: ev.readDirs}

	for _, input := range ev.inputs {
		if !input.text {
			produced.parsed = append(produced.parsed, input.path)
		}

		if input.path.isBuild() {
			produced.inputs = append(produced.inputs, input.path)
		}

		if !slices.Contains(produced.sources, input.path) {
			produced.sources = append(produced.sources, input.path)
		}
	}

	return produced
}

func (e *EmitContext) rosCall(meta SrcMeta) *ConfCall {
	if meta.Conf != nil {
		return meta.Conf
	}

	return &ConfCall{macro: tokRosMsgCmd.str(), args: []ANY{meta.Source}}
}

func (e *EmitContext) rosProduced(meta SrcMeta) *ConfProduced {
	if produced, ok := e.rosRendered[meta.Seq]; ok {
		return produced
	}

	include := make([]ANY, len(e.d.scanCtx.rosInclude))

	for i, dir := range e.d.scanCtx.rosInclude {
		include[i] = dir.rel().any()
	}

	produced := e.renderConfCall(e.rosCall(meta), confMacroBinding{name: strRosInclude, values: include, bound: true})

	if e.rosRendered == nil {
		e.rosRendered = map[int]*ConfProduced{}
	}

	e.rosRendered[meta.Seq] = produced

	return produced
}

func (e *EmitContext) rosOutputPaths(meta SrcMeta) []VFS {
	produced := e.rosProduced(meta)
	outs := make([]VFS, len(produced.outputs))

	for i, output := range produced.outputs {
		outs[i] = output.path
	}

	return outs
}

func rosInducedHeader(dep VFS) string {
	dir := path.Dir(dep.relString())

	if path.Base(dir) == "msg" {
		dir = path.Dir(dir)
	}

	return dir + "/" + strings.TrimSuffix(path.Base(dep.relString()), ".msg")
}

func (e *EmitContext) emitRosSource(meta SrcMeta) {
	ctx, d := e.ctx, e.d
	src := e.sourceForEmission(meta)
	produced := e.rosProduced(meta)

	if len(produced.outputs) == 0 {
		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: "macro 8 resulted in no outputs, can't add to graph"})

		return
	}

	node := produced.node
	ref := ctx.emit.reserve()
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })

	e.scanner.walkClosure(src, d.scanCtx, scanDomainRos)

	children, _ := e.scanner.cachedChildren(src)
	split := Environment{s: &e.frame.ifEnv}.string(envRosSplitGeneration) == "yes"
	base := strings.TrimSuffix(path.Base(src.relString()), ".msg")

	var declared []IncludeDirective

	for _, include := range produced.includes {
		declared = append(declared, IncludeDirective{kind: includeQuoted, target: includeTarget(include)})
	}

	main := produced.outputs[0].path

	for _, output := range produced.outputs {
		out := output.path
		parsed := declared
		name := path.Base(out.relString())

		switch suffix, own := strings.CutPrefix(name, base); {
		case !split:
			if ext := path.Ext(name); ext == ".h" || isCCSourceExt(name) {
				for _, dep := range children {
					parsed = append(parsed[:len(parsed):len(parsed)], IncludeDirective{kind: includeQuoted, target: includeTarget(internStr(rosInducedHeader(dep) + ".h").any())})
				}
			}
		case own && (suffix == ".h" || suffix == "_zero_copy.h" || suffix == "_ros_converter.h"):
			for _, dep := range children {
				parsed = append(parsed[:len(parsed):len(parsed)], IncludeDirective{kind: includeQuoted, target: includeTarget(internStr(rosInducedHeader(dep) + suffix).any())})
			}
		}

		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, ProducerMainOut: main, GeneratorRefs: ctx.na.refList(produced.toolRefs...), ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: parsed}, OnUse: pending})

		if output.noauto {
			continue
		}

		if isCCSourceExt(out.relString()) {
			child := meta

			child.Source, child.Conf, child.Global = out.any(), nil, output.global
			e.enqueueSrc(child)
		} else if strings.HasSuffix(out.relString(), ".go") {
			e.collectGoAutoSource(out, meta.Seq)
		}
	}
}

func (e *EmitContext) emitRosEmpty() {
	produced := e.renderConfCall(&ConfCall{macro: strGoRosEmpty})
	node := produced.node
	ref := e.ctx.emit.reserve()
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })

	for _, output := range produced.outputs {
		e.register(GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, OnUse: pending})
		e.collectGoAutoSource(output.path, 0)
	}
}
