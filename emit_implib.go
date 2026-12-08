package main

import "path/filepath"

type ImplibStmt struct {
	DeclSeq    int
	Args       []ANY
	Path       string
	FromBundle bool
}

func parseImplib(args []ANY) ImplibStmt {
	if len(args) < 2 {
		throwFmt("GENERATE_IMPLIB requires a library name and path")
	}

	s := ImplibStmt{Args: args, Path: args[1].string()}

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

// GENERATE_IMPLIB of build/ymake.core.conf builds the wrapper of an external dynamic
// library with contrib/tools/implib, and its .CMD names the tools of the clang resource
// the generator needs (--readelf, --cxxfilt) along with the target, the callback and the
// outputs, so the command is rendered from the configuration by the command engine.
func (e *EmitContext) emitImplib(stmt ImplibStmt) {
	produced := e.renderConfCall(&ConfCall{macro: tokGenerateImplib.str(), args: stmt.Args})

	if len(produced.outputs) == 0 {
		return
	}

	na := e.ctx.na
	node := produced.node
	ref := e.ctx.emit.reserve()
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })
	refs := na.refList(produced.toolRefs...)
	main := produced.outputs[0].path

	for _, output := range produced.outputs {
		spec := GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: refs,
			OnUse: pending, ProducerMainOut: main}

		if output.path != main {
			spec.ClosureLeaves = na.vfsList(main)
		}

		e.register(spec)

		if !output.noauto && generatedOutputAutoCompiles(output.path.relString()) {
			e.enqueueSrc(SrcMeta{Source: output.path.any(), Prio: stmtPrioDefault, Seq: stmt.DeclSeq})
		}
	}
}
