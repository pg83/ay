package main

import (
	"path/filepath"
	"strings"
)

var implibKV = KV{P: pkIL, PC: pcYellow}

type ImplibStmt struct {
	DeclSeq    int
	Path       string
	Soname     string
	Callback   string
	FromBundle bool
}

func parseImplib(args []ANY) ImplibStmt {
	if len(args) < 2 {
		throwFmt("GENERATE_IMPLIB requires a library name and path")
	}

	s := ImplibStmt{Path: args[1].string(), Callback: "_"}

	for i := 2; i < len(args); i++ {
		switch args[i] {
		case kwFROM_BUNDLE.any():
			s.FromBundle = true
		case kwSONAME.any(), kwDLOPEN_CALLBACK.any():
			key := args[i].string()

			i++

			if i == len(args) {
				throwFmt("GENERATE_IMPLIB: %s requires a value", key)
			}

			if key == "SONAME" {
				s.Soname = args[i].string()
			} else {
				s.Callback = args[i].string()
			}
		default:
			throwFmt("GENERATE_IMPLIB: unexpected argument %q", args[i].string())
		}
	}

	return s
}

func implibOutputs(module, path string) []VFS {
	base := filepath.Base(path)

	return []VFS{build(module, "/", base, ".init.c"), build(module, "/", base, ".tramp.S")}
}

func implibConditional(text string, open int, bundled bool) (string, int) {
	body := text[open+1:]
	end := macroArgsEnd(body)

	if end == 0 {
		throwFmt("GENERATE_IMPLIB: unclosed IF in configured command")
	}

	args := strings.Fields(body[:end-1])

	if len(args) != 5 || args[0] != "${parse_bool:FROM_BUNDLE}" || args[1] != "THEN" || args[3] != "ELSE" {
		throwFmt("GENERATE_IMPLIB: unsupported IF in configured command: %s", body[:end-1])
	}

	if bundled {
		return args[2], open + 1 + end
	}

	return args[4], open + 1 + end
}

func implibCommandWord(value string) string {
	return string(appendResolvedMacroPath(nil, value, modQuoteEach, false))
}

func (e *EmitContext) implibCommand(stmt ImplibStmt) (Cmd, VFS, VFS, NodeRef) {
	command := e.instance.Platform.conf.program.commands[tokGenerateImplib.string()]

	if command == nil || command.cmd == "" {
		throwFmt("GENERATE_IMPLIB: missing configured command")
	}

	var toolRef NodeRef
	var toolPath, libInput VFS
	var resources []STR

	env := Environment{s: &e.frame.ifEnv, resourceUses: &resources}

	policy := substPolicy{command: true, rewrite: func(text string, ref macroRef) (string, int) {
		switch {
		case ref.flags&modHide != 0:
			return "", ref.end
		case ref.flags&modTool != 0 && ref.raw:
			toolRef, toolPath = e.tool(internArg(ref.name))

			return implibCommandWord(toolPath.string()), ref.end
		case ref.name == "IF" && ref.end < len(text) && text[ref.end] == '(':
			return implibConditional(text, ref.end, stmt.FromBundle)
		case ref.name == "Path" && ref.flags&modInput != 0:
			libInput = e.runProgramInputVFS(stmt.Path)

			return implibCommandWord(libInput.string()), ref.end
		case ref.name == "Path":
			return implibCommandWord(stmt.Path), ref.end
		case ref.name == "DLOPEN_CALLBACK":
			return implibCommandWord(stmt.Callback), ref.end
		case ref.name == "SONAME":
			if stmt.Soname == "" {
				return "", ref.end
			}

			return ref.prefix + implibCommandWord(stmt.Soname), ref.end
		}

		return "", 0
	}}

	text := substMacroDeeply(command.cmd, nil, env, nil, &policy)

	var words [16]ANY

	args := words[:0]

	valid := eachShellToken(text, 0, true, func(word STR) {
		if word == 0 {
			throwFmt("GENERATE_IMPLIB: expected a single configured command")
		}

		args = append(args, pathAny(word))
	})

	if !valid {
		throwFmt("GENERATE_IMPLIB: unclosed quote in configured command")
	}

	if toolPath == 0 {
		throwFmt("GENERATE_IMPLIB: missing tool in configured command")
	}

	na := e.ctx.na

	return Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: envVarsVCS, Resources: resources}, toolPath, libInput, toolRef
}

func (e *EmitContext) emitImplib(stmt ImplibStmt) {
	na := e.ctx.na
	cmd, toolPath, libInput, toolRef := e.implibCommand(stmt)
	outs := na.vfsList(implibOutputs(e.instance.Path.relString(), stmt.Path)...)
	ref := e.ctx.emit.reserve()

	pending := e.pendingEmit(func() {
		inputs := na.inputList(na.vfsList(toolPath))

		if libInput != 0 {
			inputs = na.inputList(na.vfsList(toolPath), na.vfsList(libInput))
		}

		e.emitReservedNode(NodeSpec{Node: Node{Platform: e.instance.Platform,
			Cmds: na.cmdList(cmd),
			Env:  envVarsVCS, Inputs: inputs, Outputs: outs,
			KV:             &implibKV,
			ForeignDepRefs: na.refList(toolRef)}, input: InputSpec{roots: inputs[1:]},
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
