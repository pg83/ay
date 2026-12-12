package main

import "slices"

// TModule::AddEntry (devtools/ymake/module_state.cpp) puts every output a submodule of a
// multimodule adds into the shared entries of its makefile, so the submodules that add the
// same output make one node. TNodeAddCtx::AddOutput (devtools/ymake/add_node_context_inline.h)
// marks the node for reassembly, so its command is the one the last of them adds, in the order
// OrderSubModules (devtools/ymake/config/config.cpp) processes the submodules: the local
// variables of the compile -- CFLAGS, CLANG_WARNINGS, the source flags, the wrapper -- are those
// of that submodule. The include directories and the global variables are substituted when the
// graph is rendered, from the module the JSON walk reaches the node through first
// (TJSONVisitor::AddAddincls and AddGlobalVars, devtools/ymake/json_visitor.cpp): in ay, the
// submodule that adds the output first.
type SharedCompileScope struct {
	addIncl, peerAddInclGlobal                                   []VFS
	pchFlagsGlobal                                               []ANY
	peerCFlagsGlobal, ownCFlagsGlobal, peerCXXFlagsGlobal        []ANY
	ownCXXFlagsGlobal, peerCOnlyFlagsGlobal, ownCOnlyFlagsGlobal []ANY
}

type sharedEntryKey struct {
	platform *Platform
	out      VFS
}

type sharedEntry struct {
	ref   NodeRef
	order int
	scope *SharedCompileScope
	// The command of a submodule that does not build from the object, while no module that
	// does has added it: it waits with the frame of its submodule held.
	waiting *PendingEmit
}

// The order of the submodule among those of its multimodule, or false for a module that is
// not a submodule.
func (e *EmitContext) submoduleOrder() (int, bool) {
	if module := e.d.confModule; module != nil && module.owner != 0 {
		return module.order, true
	}

	return 0, false
}

// The include directories and global variables of this module, which it renders a shared
// object it adds first with.
func (e *EmitContext) renderScope() *SharedCompileScope {
	if e.sharedScope == nil {
		cc := &e.d.cc
		e.sharedScope = &SharedCompileScope{
			addIncl: cc.AddIncl, peerAddInclGlobal: cc.PeerAddInclGlobal,
			pchFlagsGlobal:   slices.Clone(cc.PchFlagsGlobal),
			peerCFlagsGlobal: slices.Clone(cc.PeerCFlagsGlobal), ownCFlagsGlobal: slices.Clone(cc.OwnCFlagsGlobal),
			peerCXXFlagsGlobal: slices.Clone(cc.PeerCXXFlagsGlobal), ownCXXFlagsGlobal: slices.Clone(cc.OwnCXXFlagsGlobal),
			peerCOnlyFlagsGlobal: slices.Clone(cc.PeerCOnlyFlagsGlobal), ownCOnlyFlagsGlobal: slices.Clone(cc.OwnCOnlyFlagsGlobal),
		}
	}

	return e.sharedScope
}

// The node of an object this submodule compiles: the one a sibling submodule added first, if
// any. A later submodule assembles its command in place, with the scope of the first one; an
// earlier one leaves the command of the later one (skip).
//
// A submodule whose .EXTS leave the object out (TModuleBuilder::AddSource,
// devtools/ymake/module_builder.cpp: an output that is not an input of the module is only
// processed by its extension) still adds the node, and assembles its command when it is the
// later one; but the JSON walk reaches the node only through a module that builds from it, so
// the scope is always that of such a module. Until one adds the node, the command of the latest
// submodule that does not waits.
func (e *EmitContext) sharedCompile(src, out VFS, in *ModuleCCInputs, reserved NodeRef) (ref NodeRef, skip bool) {
	order, ok := e.submoduleOrder()

	if !ok {
		return reserved, false
	}

	key := sharedEntryKey{platform: e.instance.Platform, out: out}
	entry := e.ctx.sharedEntries[key]
	builds := e.moduleInput(out.relString())

	if entry == nil {
		if reserved == 0 {
			reserved = e.ctx.emit.reserve()
		}

		if e.ctx.sharedEntries == nil {
			e.ctx.sharedEntries = map[sharedEntryKey]*sharedEntry{}
		}

		entry = &sharedEntry{ref: reserved, order: order}
		e.ctx.sharedEntries[key] = entry

		if !builds {
			entry.waiting = e.waitSharedCompile(entry, src, out, *in)

			return reserved, true
		}

		entry.scope = e.renderScope()

		return reserved, false
	}

	if reserved != 0 && reserved != entry.ref {
		return reserved, false
	}

	if entry.scope == nil {
		if !builds {
			if entry.order < order {
				entry.waiting.drop()
				entry.order = order
				entry.waiting = e.waitSharedCompile(entry, src, out, *in)
			}

			return entry.ref, true
		}

		waiting := entry.waiting

		entry.scope, entry.waiting = e.renderScope(), nil

		if entry.order > order {
			waiting.fire()

			return entry.ref, true
		}

		waiting.drop()
		entry.order = order

		return entry.ref, false
	}

	if entry.order > order {
		return entry.ref, true
	}

	if entry.order < order {
		entry.order = order
		*in = e.inScope(*in, entry.scope)
	}

	return entry.ref, false
}

// The command of a submodule that does not build from a shared object, assembled with the scope
// of the module that first builds from it.
func (e *EmitContext) waitSharedCompile(entry *sharedEntry, src, out VFS, in ModuleCCInputs) *PendingEmit {
	return e.pendingEmit(func() {
		e.composeCompile(src, out, e.inScope(in, entry.scope), entry.ref)
	})
}

// The inputs of a compile with the include directories and global variables of the module the
// shared object is rendered in.
func (e *EmitContext) inScope(in ModuleCCInputs, scope *SharedCompileScope) ModuleCCInputs {
	env := *in.ModuleCompileEnv

	env.CFlags = in.CFlags
	env.AddIncl, env.PeerAddInclGlobal, env.PchFlagsGlobal = scope.addIncl, scope.peerAddInclGlobal, scope.pchFlagsGlobal
	env.PeerCFlagsGlobal, env.OwnCFlagsGlobal = scope.peerCFlagsGlobal, scope.ownCFlagsGlobal
	env.PeerCXXFlagsGlobal, env.OwnCXXFlagsGlobal = scope.peerCXXFlagsGlobal, scope.ownCXXFlagsGlobal
	env.PeerCOnlyFlagsGlobal, env.OwnCOnlyFlagsGlobal = scope.peerCOnlyFlagsGlobal, scope.ownCOnlyFlagsGlobal
	env.CCBlocks = composeCCModuleArgBlocks(e.ctx.na, e.instance.Platform, &env)

	in.ModuleCompileEnv, in.AddIncl, in.CCBlocks = &env, env.AddIncl, &env.CCBlocks

	return in
}

type otherSubmodules struct {
	first ModuleInstance
	owner STR
}

// TDirParser (devtools/ymake/makefile_loader.cpp) reads the makefile of a multimodule for every
// submodule its tags allow, the ones that disable START_TARGET included: they are configured,
// though they are not results, and the outputs they share with the start targets are theirs to
// assemble when they come later in the order. The JSON walk does not start from them, so a
// start directory configures them after everything the walk reaches.
func (ctx *GenCtx) configureOtherSubmodules() {
	for _, pending := range ctx.otherSubmodules {
		ctx.configureSubmodules(pending.first, pending.owner)
	}

	ctx.otherSubmodules = nil
}

func (ctx *GenCtx) configureSubmodules(first ModuleInstance, owner STR) {
	conf := first.Platform.conf
	shapes := conf.submoduleShapes(owner)

	if shapes == nil {
		shapes = conf.portedShapes(owner)
	}

	for _, variant := range conf.peerVariants(owner) {
		shape, ok := shapes[variant.sub]

		if !ok {
			continue
		}

		sibling := first

		sibling.Kind, sibling.Language, sibling.Alt, sibling.Demand = shape.kind, shape.language, shape.alt, demandNone
		sibling.Peer, sibling.PeerFrom, sibling.PeerTags = 0, 0, 0

		if ctx.memoGet(sibling) == nil {
			genSiblingModule(ctx, sibling)
		}
	}
}
