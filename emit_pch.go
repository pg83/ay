package main

type PchFileStmt struct {
	Header  ANY
	Output  ANY
	DeclSeq int
}

// GEN_PCH_FILE of build/internal/conf/project_specific/sdc/sdc.conf: the generator, its
// arguments and the compile flags of the prefix header all come from the configuration,
// so the command is rendered from its .CMD by the command engine.
func (e *EmitContext) emitPchFile(stmt PchFileStmt) {
	produced := e.renderConfCall(&ConfCall{macro: strGenPchFile, args: []ANY{stmt.Header, stmt.Output}})

	if len(produced.outputs) == 0 {
		return
	}

	node := produced.node
	ref := e.ctx.emit.reserve()
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })
	refs := e.ctx.na.refList(produced.toolRefs...)

	for _, output := range produced.outputs {
		e.register(GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: refs, OnUse: pending})
	}
}
