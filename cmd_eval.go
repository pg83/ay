package main

import (
	"slices"
	"strings"
)

const (
	cmdValueInputs CmdValueKind = iota + 1
	cmdValueOutputs
	cmdValueTools
)

type CmdInput struct {
	path VFS
	text bool
}

type CmdOutput struct {
	path   VFS
	global bool
	noauto bool
}

type CmdTool struct {
	ref    NodeRef
	binary VFS
}

type CmdValueKind uint8

type CmdValue struct {
	kind  CmdValueKind
	first int32
	count int32
}

type CmdEval struct {
	e        *EmitContext
	name     STR
	locals   []confMacroBinding
	bindings BumpAllocator[confMacroBinding]
	inputs   []CmdInput
	outputs  []CmdOutput
	tools    []CmdTool
	coords   []int32
	values   []CmdValue
	words    []ANY
	args     []ANY
	text     []byte
	cmds     []Cmd
	env      EnvVars
	kv       KV
	kvExts   []KVExt
}

func (ctx *GenCtx) takeCmdEval() *CmdEval {
	if n := len(ctx.cmdEvals); n > 0 {
		ev := ctx.cmdEvals[n-1]

		ctx.cmdEvals = ctx.cmdEvals[:n-1]

		return ev
	}

	return &CmdEval{bindings: BumpAllocator[confMacroBinding]{next: bumpChunkInitial}}
}

func (c *confCommand) template() *CmdTemplate {
	if c.tpl == nil {
		c.tpl = parseCmdTemplate(c.cmd)
	}

	return c.tpl
}

func (e *EmitContext) emitConfCommand(name STR, args []ANY) {
	program := e.instance.Platform.conf.program
	command := program.commands[name.string()]
	macro := program.macros[name]

	if command == nil || macro == nil {
		throwFmt("%s: the configuration has no command for this macro", name.string())
	}

	tpl := command.template()
	ev := e.ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings = arena
		e.ctx.cmdEvals = append(e.ctx.cmdEvals, ev)
	}()

	ev.start(e, name, tpl)

	locals, failure := macro.sig.bind(args, &ev.bindings)

	if failure != "" {
		throwFmt("%s: %s", name.string(), failure)
	}

	ev.locals = locals
	ev.preevaluate(tpl.script)
	ev.render(tpl.script)
	ev.emit()
}

func (ev *CmdEval) start(e *EmitContext, name STR, tpl *CmdTemplate) {
	ev.e, ev.name = e, name
	ev.inputs, ev.outputs, ev.tools, ev.coords = ev.inputs[:0], ev.outputs[:0], ev.tools[:0], ev.coords[:0]
	ev.values = slices.Grow(ev.values[:0], int(tpl.slots))[:tpl.slots]
	clear(ev.values)
	ev.cmds, ev.env, ev.kvExts = ev.cmds[:0], ev.env[:0], ev.kvExts[:0]
	ev.kv = KV{}
}

func (ev *CmdEval) unsupported(what string) {
	throwFmt("%s: %s in the command template is not supported yet", ev.name.string(), what)
}

func (ev *CmdEval) local(name STR) ([]ANY, bool) {
	for i := range ev.locals {
		if ev.locals[i].name == name {
			return ev.locals[i].values, true
		}
	}

	return nil, false
}

func (ev *CmdEval) termWords(t CmdTerm, out []ANY) []ANY {
	switch t.kind {
	case cmdTermText:
		return append(out, t.text)
	case cmdTermVar:
		values, ok := ev.local(t.name)

		if !ok {
			ev.unsupported("variable $" + t.name.string())
		}

		return append(out, values...)
	case cmdTermXfm:
		return ev.renderXfm(t.xfm, out)
	}

	ev.unsupported("macro call $" + t.call.name.string())

	return out
}

func (ev *CmdEval) modText(arg CmdArg) string {
	ev.text = ev.text[:0]

	for _, t := range arg {
		mark := len(ev.words)

		ev.words = ev.termWords(t, ev.words)

		for _, w := range ev.words[mark:] {
			ev.text = append(ev.text, w.string()...)
		}

		ev.words = ev.words[:mark]
	}

	return string(ev.text)
}

func (ev *CmdEval) preevaluate(script CmdScript) {
	for _, command := range script {
		for _, arg := range command {
			for _, t := range arg {
				if t.kind == cmdTermXfm && t.xfm.cut < len(t.xfm.mods) {
					ev.preevaluateXfm(t.xfm)
				}
			}
		}
	}
}

func (ev *CmdEval) preevaluateXfm(x *CmdXfm) {
	mark := len(ev.words)

	ev.words = ev.termWords(x.body, ev.words)

	words := ev.words[mark:]

	var value CmdValue

	for i := len(x.mods) - 1; i >= x.cut; i-- {
		mod := &x.mods[i]

		switch mod.fn {
		case cmdFnInput:
			if len(mod.args) != 1 || ev.modText(mod.args[0]) != "TEXT" {
				ev.unsupported("an input without the TEXT context")
			}

			value = ev.addInputs(words, true)
		case cmdFnOutput:
			value = ev.addOutputs(words)
		case cmdFnTool:
			value = ev.addTools(words)
		case cmdFnGlobal, cmdFnNoAutoSrc:
			if value.kind != cmdValueOutputs {
				throwFmt("%s: modifier %s must be applied to outputs", ev.name.string(), mod.fn.name())
			}

			for _, c := range ev.coords[value.first : value.first+value.count] {
				if mod.fn == cmdFnGlobal {
					ev.outputs[c].global = true
				} else {
					ev.outputs[c].noauto = true
				}
			}
		default:
			ev.unsupported("modifier " + mod.fn.name())
		}
	}

	ev.words = ev.words[:mark]
	ev.values[x.slot] = value
}

func (ev *CmdEval) addInputs(words []ANY, text bool) CmdValue {
	value := CmdValue{kind: cmdValueInputs, first: int32(len(ev.coords))}

	for _, w := range words {
		path := w.vfs()

		if path == 0 {
			ev.unsupported("an input that is not a resolved path")
		}

		c := len(ev.inputs)

		for i := range ev.inputs {
			if ev.inputs[i] == (CmdInput{path: path, text: text}) {
				c = i

				break
			}
		}

		if c == len(ev.inputs) {
			ev.inputs = append(ev.inputs, CmdInput{path: path, text: text})
		}

		ev.coords = append(ev.coords, int32(c))
	}

	value.count = int32(len(ev.coords)) - value.first

	return value
}

func (ev *CmdEval) addOutputs(words []ANY) CmdValue {
	value := CmdValue{kind: cmdValueOutputs, first: int32(len(ev.coords))}

	for _, w := range words {
		path := w.vfs()

		if path == 0 {
			name := w.string()

			if name == "" {
				throwFmt("%s: unexpected empty path", ev.name.string())
			}

			if strings.ContainsRune(name, '$') {
				ev.unsupported("an output under a root variable")
			}

			path = build(ev.e.instance.Path.relString(), "/", name)
		}

		c := len(ev.outputs)

		for i := range ev.outputs {
			if ev.outputs[i].path == path {
				c = i

				break
			}
		}

		if c == len(ev.outputs) {
			ev.outputs = append(ev.outputs, CmdOutput{path: path})
		}

		ev.coords = append(ev.coords, int32(c))
	}

	value.count = int32(len(ev.coords)) - value.first

	return value
}

func (ev *CmdEval) addTools(words []ANY) CmdValue {
	value := CmdValue{kind: cmdValueTools, first: int32(len(ev.coords))}

	for _, w := range words {
		ref, binary := ev.e.tool(internArg(w.string()))

		ev.coords = append(ev.coords, int32(len(ev.tools)))
		ev.tools = append(ev.tools, CmdTool{ref: ref, binary: binary})
	}

	value.count = int32(len(ev.coords)) - value.first

	return value
}

func (ev *CmdEval) valueWords(value CmdValue, out []ANY) []ANY {
	for _, c := range ev.coords[value.first : value.first+value.count] {
		switch value.kind {
		case cmdValueInputs:
			out = append(out, ev.inputs[c].path.any())
		case cmdValueOutputs:
			out = append(out, ev.outputs[c].path.any())
		default:
			out = append(out, ev.tools[c].binary.any())
		}
	}

	return out
}

func (ev *CmdEval) renderXfm(x *CmdXfm, out []ANY) []ANY {
	mark := len(out)

	if x.cut < len(x.mods) {
		out = ev.valueWords(ev.values[x.slot], out)
	} else {
		out = ev.termWords(x.body, out)
	}

	for i := x.cut - 1; i >= 0; i-- {
		mod := &x.mods[i]
		words := out[mark:]

		switch mod.fn {
		case cmdFnHide:
			out = out[:mark]
		case cmdFnKeyValue:
			ev.setKV(words)

			out = out[:mark]
		case cmdFnSetEnv:
			for _, w := range words {
				ev.setEnv(w.string())
			}

			out = out[:mark]
		case cmdFnPre:
			if len(mod.args) != 1 {
				throwFmt("%s: modifier pre expects a prefix", ev.name.string())
			}

			prefix := ev.modText(mod.args[0])

			for j, w := range words {
				words[j] = internV(prefix, w.string()).any()
			}
		case cmdFnRootRel:
			for j, w := range words {
				path := w.vfs()

				if path == 0 {
					ev.unsupported("rootrel of a value that is not a path")
				}

				words[j] = path.rel().any()
			}
		default:
			ev.unsupported("modifier " + mod.fn.name())
		}
	}

	return out
}

func (ev *CmdEval) setKV(words []ANY) {
	var key, value string

	switch len(words) {
	case 1:
		var ok bool

		key, value, ok = strings.Cut(words[0].string(), " ")

		if !ok {
			value = "yes"
		}
	case 2:
		key, value = words[0].string(), words[1].string()
	default:
		throwFmt("%s: bad KV item count", ev.name.string())
	}

	switch key {
	case "p":
		ev.kv.P = procKindByName(value)
	case "pc":
		ev.kv.PC = pColorByName(value)
	case "show_out":
		ev.kv.ShowOut = value == "yes"
	default:
		for i := range ev.kvExts {
			if ev.kvExts[i].Key == key {
				ev.kvExts[i].Val = value

				return
			}
		}

		ev.kvExts = append(ev.kvExts, KVExt{Key: key, Val: value})
	}
}

func procKindByName(name string) ProcKind {
	for i, s := range procKindStr {
		if s == name {
			return ProcKind(i)
		}
	}

	throwFmt("unknown node kind %q", name)

	return pkNone
}

func pColorByName(name string) PColor {
	for i, s := range pColorStr {
		if s == name {
			return PColor(i)
		}
	}

	throwFmt("unknown node color %q", name)

	return pcNone
}

func (ev *CmdEval) setEnv(def string) {
	name, value, _ := strings.Cut(def, "=")

	if name == "" {
		return
	}

	if strings.ContainsAny(value, "'\"\\") {
		ev.unsupported("a quoted or escaped environment value")
	}

	id := internEnv(name)

	for i := range ev.env {
		if ev.env[i].Name == id {
			ev.env[i].Value = internAny(value)

			return
		}
	}

	ev.env = append(ev.env, EnvVar{Name: id, Value: internAny(value)})
}

func (ev *CmdEval) render(script CmdScript) {
	na := ev.e.ctx.na

	for _, command := range script {
		ev.args = ev.args[:0]
		ev.env = append(ev.env[:0], envVarsVCS...)

		for _, arg := range command {
			if len(arg) == 1 {
				ev.args = ev.termWords(arg[0], ev.args)

				continue
			}

			mark := len(ev.args)

			ev.text = ev.text[:0]

			for _, t := range arg {
				ev.args = ev.termWords(t, ev.args)

				if len(ev.args)-mark > 1 {
					ev.unsupported("a list inside a concatenated argument")
				}

				if len(ev.args) > mark {
					ev.text = append(ev.text, ev.args[mark].string()...)
					ev.args = ev.args[:mark]
				}
			}

			ev.args = append(ev.args, internBytes(ev.text).any())
		}

		ev.cmds = append(ev.cmds, Cmd{CmdArgs: na.chunkList(na.anyList(ev.args...)), Env: na.envList(ev.env...)})
	}
}

func (ev *CmdEval) emit() {
	e := ev.e
	na := e.ctx.na

	if len(ev.cmds) != 1 {
		ev.unsupported("a script of several commands")
	}

	var refs []NodeRef
	var binaries, sources, text []VFS

	for _, tool := range ev.tools {
		refs = append(refs, tool.ref)
		binaries = append(binaries, tool.binary)
	}

	for _, input := range ev.inputs {
		if !input.text {
			ev.unsupported("an input that is scanned for includes")
		}

		if input.path.isBuild() && e.codegen.use(input.path) == nil {
			throwFmt("%s: no producer for %s", ev.name.string(), input.path.string())
		}

		sources = append(sources, input.path)
		text = append(text, input.path)
	}

	outputs := na.vfs.alloc(len(ev.outputs))[:0]

	for _, output := range ev.outputs {
		if !output.noauto {
			ev.unsupported("an output that is added to the module sources")
		}

		outputs = append(outputs, output.path)
	}

	na.vfs.commit(len(outputs))

	toolRefs := na.refList(refs...)
	kv := ev.e.ctx.sharedKV(ev.kv)
	cmd := ev.cmds[0]

	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(cmd), Env: cmd.Env,
		Inputs:         na.rootInputList(na.vfsList(binaries...), appendRootInputRuns(nil, sources)...),
		Outputs:        outputs[:len(outputs):len(outputs)],
		KV:             kv,
		ForeignDepRefs: toolRefs}, input: InputSpec{text: text},
	}

	if len(ev.kvExts) > 0 {
		node.Extra = nodeExtraKVExts(append([]KVExt(nil), ev.kvExts...))
	}

	ref := e.emitNode(node)

	for _, output := range ev.outputs {
		e.register(GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: toolRefs})

		if output.global {
			e.moduleGlobals = append(e.moduleGlobals, output.path)
			e.moduleGlobalInputs = append(e.moduleGlobalInputs, output.path)
		}
	}
}

func (ctx *GenCtx) sharedKV(kv KV) *KV {
	if shared, ok := ctx.cmdKVs[kv]; ok {
		return shared
	}

	if ctx.cmdKVs == nil {
		ctx.cmdKVs = map[KV]*KV{}
	}

	shared := &kv

	ctx.cmdKVs[kv] = shared

	return shared
}
