package main

type PchFileStmt struct {
	Header  ANY
	Output  ANY
	DeclSeq int
}

// GEN_PCH_FILE of build/internal/conf/project_specific/sdc/sdc.conf: the generator, its
// arguments and the compile flags of the prefix header all come from the configuration,
// so the command is rendered from its .CMD by the command engine.
//
// The include directories and the global variables of the command are filled in when the
// graph is rendered, from the module the render walk reaches the node from first
// (TJSONVisitor::AddAddincls and AddGlobalVars, devtools/ymake/json_visitor.cpp); its local
// variables stay those of this module. The node is emitted when a module first takes the
// header, and a module other than this one renders it in its scope.
func (e *EmitContext) emitPchFile(stmt PchFileStmt) {
	call := &ConfCall{macro: strGenPchFile, args: []ANY{stmt.Header, stmt.Output}}
	produced := e.renderConfCall(call)

	if len(produced.outputs) == 0 {
		return
	}

	node := produced.node
	ref := e.ctx.emit.reserve()
	pending := e.pendingEmit(func() {
		if user := e.ctx.currentEmit(); user != nil && user != e {
			node = e.renderInScopeOf(user, call).node
		}

		e.emitReservedNode(node, ref)
	})
	refs := e.ctx.na.refList(produced.toolRefs...)

	for _, output := range produced.outputs {
		e.register(GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: refs, OnUse: pending})
	}
}

// Renders a configured call of this module with the include directories and the global
// compile flags of another one, the way sharedObject assembles a compile in the scope of
// the earlier submodule.
func (e *EmitContext) renderInScopeOf(user *EmitContext, call *ConfCall) *ConfProduced {
	own, scope := e.d.cc, &user.d.cc
	env := own

	env.AddIncl, env.PeerAddInclGlobal, env.PchFlagsGlobal = scope.AddIncl, scope.PeerAddInclGlobal, scope.PchFlagsGlobal
	env.PeerCFlagsGlobal, env.OwnCFlagsGlobal = scope.PeerCFlagsGlobal, scope.OwnCFlagsGlobal
	env.PeerCXXFlagsGlobal, env.OwnCXXFlagsGlobal = scope.PeerCXXFlagsGlobal, scope.OwnCXXFlagsGlobal
	env.PeerCOnlyFlagsGlobal, env.OwnCOnlyFlagsGlobal = scope.PeerCOnlyFlagsGlobal, scope.OwnCOnlyFlagsGlobal
	env.CCBlocks = composeCCModuleArgBlocks(e.ctx.na, e.instance.Platform, &env)
	e.d.cc = env

	defer func() { e.d.cc = own }()

	return e.renderConfCall(call)
}
