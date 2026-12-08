package main

import "path/filepath"

// The commands of build/conf/project_specific/gpu_codegen.conf: every output of one
// call goes to TModuleBuilder::AddSource (devtools/ymake/module_builder.cpp), which
// first makes an output with a module input extension a link input of the module
// (regardless of the noauto flag) and only then skips a noauto output.
func (e *EmitContext) emitGpuCodegen(stmt *GpuCodegenStmt) {
	stmt.Vars.restore(Environment{s: &e.frame.ifEnv})

	produced := e.renderConfCall(&ConfCall{macro: stmt.Macro, args: stmt.Args})

	for _, output := range produced.outputs {
		if info := e.codegen.lookup(output.path); info != nil && info.OwnerModule == e.instance.Path && info.OwnerSerial == e.frame.serial {
			e.ctx.onWarn(Warn{Kind: WarnDupSrc, Where: makeFileWhere(e.instance.Path.relString()),
				Error: ymakeVFS(output.path) + " was already added in this project. Skip command: " + stmt.Macro.string()})

			return
		}
	}

	node := produced.node
	ref := e.ctx.emit.reserve()
	main := node.Outputs[0]
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })

	for _, output := range produced.outputs {
		spec := GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: e.ctx.na.refList(produced.toolRefs...), OnUse: pending}

		if output.path != main {
			spec.ProducerMainOut = main
		}

		e.register(spec)

		switch ext := filepath.Ext(output.path.relString()); {
		case ext == ".o" || ext == ".obj" || ext == ".a" || ext == ".lib":
			e.collectObj(ref, output.path, SrcMeta{Prio: stmtPrioDefault, Seq: stmt.DeclSeq})
		case output.noauto:
		case generatedOutputAutoCompiles(output.path.relString()):
			e.enqueueSrc(SrcMeta{Source: output.path.any(), Prio: stmtPrioDefault, Seq: stmt.DeclSeq})
		}
	}
}
