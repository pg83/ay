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
	// Whether the scope is that of a module that builds from the object.
	built bool
	// The command of the latest submodule that does not build from the object, while no module
	// that does has added it: kept, with the frame of its submodule, to be assembled again in
	// the scope of such a module.
	recompose *PendingEmit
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
// processed by its extension) still adds the node with its command, which the module that
// builds from the object, when one comes, renders in its own scope: the JSON walk reaches the
// object through that module (TJSONVisitor::FindModule, devtools/ymake/json_visitor.cpp).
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

		entry = &sharedEntry{ref: reserved, order: order, scope: e.renderScope(), built: builds}
		e.ctx.sharedEntries[key] = entry

		if !builds {
			entry.recompose = e.recomposeSharedCompile(entry, src, out, *in)
		}

		return reserved, false
	}

	if reserved != 0 && reserved != entry.ref {
		return reserved, false
	}

	if builds && !entry.built {
		recompose := entry.recompose

		entry.scope, entry.built, entry.recompose = e.renderScope(), true, nil

		if entry.order > order {
			recompose.fire()

			return entry.ref, true
		}

		recompose.drop()
		entry.order = order

		return entry.ref, false
	}

	if entry.order > order {
		return entry.ref, true
	}

	if entry.order < order {
		entry.order = order

		if !builds && !entry.built {
			entry.recompose.drop()
			entry.recompose = e.recomposeSharedCompile(entry, src, out, *in)
		}

		*in = e.inScope(*in, entry.scope)
	}

	return entry.ref, false
}

// The command of a submodule that does not build from a shared object, assembled again in the
// scope of the module that first builds from it.
func (e *EmitContext) recomposeSharedCompile(entry *sharedEntry, src, out VFS, in ModuleCCInputs) *PendingEmit {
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
	name  TOK
	owner STR
}

type multimoduleDir struct {
	path     VFS
	platform *Platform
}

// TDirParser (devtools/ymake/makefile_loader.cpp) reads the makefile of a multimodule for every
// submodule its tags allow, whichever submodule a PEERDIR or a start directory asked for, the
// ones that disable START_TARGET included: they are configured, though they are not results, and
// the outputs they share with the submodules the walk reaches are theirs to assemble when they
// come later in the order. The JSON walk does not start from them, so they are configured after
// everything the walk reaches, and the multimodules their own peers reach in turn.
func (ctx *GenCtx) configureOtherSubmodules() {
	for len(ctx.otherSubmodules) > 0 {
		pending := ctx.otherSubmodules

		ctx.otherSubmodules = nil

		for _, p := range pending {
			ctx.configureSubmodules(p.first, p.name, p.owner)
		}
	}
}

// A submodule of a multimodule was configured: its makefile configures the other ones too.
func (ctx *GenCtx) noteMultimodule(instance ModuleInstance, declaration *ModuleStmt) {
	owner := multimoduleOwner(declaration)

	if owner == 0 {
		return
	}

	conf := instance.Platform.conf

	if conf.submoduleShapes(owner) == nil && conf.portedShapes(owner) == nil {
		return
	}

	key := multimoduleDir{path: instance.Path, platform: instance.Platform}

	if ctx.multimoduleDirs[key] {
		return
	}

	if ctx.multimoduleDirs == nil {
		ctx.multimoduleDirs = map[multimoduleDir]bool{}
	}

	ctx.multimoduleDirs[key] = true

	first := ctx.rootInstanceForDeclarationVFS(instance.Path, demandNone, declaration)

	first.Platform = instance.Platform
	ctx.otherSubmodules = append(ctx.otherSubmodules, otherSubmodules{first: first, name: declaration.Name, owner: owner})
}

func (ctx *GenCtx) configureSubmodules(first ModuleInstance, name TOK, owner STR) {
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

		if ctx.memoGet(sibling) == nil && !ctx.tagsLeaveOut(sibling, name, owner) {
			genSiblingModule(ctx, sibling)
		}
	}
}
