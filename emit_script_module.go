package main

func (e *EmitContext) pythonScriptCmd(script string, args ...string) Cmd {
	na := e.ctx.na
	head := []ANY{e.d.tc.Python3, source("build/scripts/", script).any()}

	for _, arg := range args {
		head = append(head, internStr(arg).any())
	}

	return Cmd{CmdArgs: na.chunkList(na.anyList(head...)), Env: envVarsVCS}
}

func scriptInputs(scripts ...string) []VFS {
	inputs := make([]VFS, 0, len(scripts))

	for _, script := range scripts {
		inputs = append(inputs, source("build/scripts/", script))
	}

	return inputs
}

func (e *EmitContext) emitLazyModuleNode(node NodeSpec, needs []VFS, ownedOutputs ...VFS) NodeRef {
	var templates []VFS
	roots := node.input.roots

	if roots == nil {
		roots = node.Inputs
	}

	for _, chunk := range roots {
		for _, input := range chunk {
			if input.isBuild() && srcIsTemplate(input) && e.codegen.lookup(input) != nil {
				templates = append(templates, input)
			}
		}
	}

	templates = e.ctx.na.dedupClosure(templates)
	includedBuilds := templates

	if node.Module && len(templates) > 0 {
		// The .in BuildFrom rule also exports the template's included
		// producers. Their source inputs follow a separate edge.
		var builds []VFS

		for _, template := range templates {
			e.includeClosure(template).each(func(file VFS) {
				if file.isBuild() {
					builds = append(builds, file)
				}
			})
		}

		includedBuilds = e.ctx.na.dedupClosure(builds)
	}

	return e.registerLazyModuleOutputs(node, needs, ownedOutputs, includedBuilds, templates)
}

func (e *EmitContext) registerLazyModuleOutputs(node NodeSpec, needs, ownedOutputs, includedBuilds, templates []VFS) NodeRef {
	ctx, reg, na := e.ctx, e.codegen, e.ctx.na
	ref := ctx.emit.reserve()

	needs = append([]VFS{}, needs...)

	for _, chunk := range node.Inputs {
		for _, input := range chunk {
			if input.isBuild() {
				needs = append(needs, input)
			}
		}
	}

	needs = dedup(needs)

	refs := append([]NodeRef{}, node.DepRefs...)

	for _, chunk := range node.Inputs {
		for _, input := range chunk {
			if info := reg.lookup(input); info != nil {
				refs = append(refs, info.ProducerRef)
			}
		}
	}

	node.DepRefs = na.refList(dedupRefs(refs)...)

	pending := e.pendingEmit(func() {
		if node.Module {
			previous := ctx.pushFrame()

			ctx.frames[ctx.frameDepth-1] = e.frame

			defer func() {
				ctx.frames[ctx.frameDepth-1] = previous
				ctx.popFrame()
			}()
		}

		for _, input := range needs {
			reg.use(input)
		}

		e.emitReservedNode(node, ref)
	})

	if len(ownedOutputs) == 0 {
		ownedOutputs = node.Outputs
	}

	var moduleDeps *ModuleIncludedDeps
	var includedInputs *IncludedInputPlan

	if len(templates) > 0 {
		if node.Module {
			moduleDeps = &ModuleIncludedDeps{BuildFromOnly: true, TemplateRoots: templates}
		} else {
			includedInputs = &IncludedInputPlan{Roots: templates}
		}
	}

	for _, out := range ownedOutputs {
		reg.register(GeneratedFileSpec{
			OutputPath: out, OwnerModule: e.instance.Path, OwnerChain: e.frame.owned, OwnerSerial: e.frame.serial,
			ProducerRef: ref, OnUse: pending, IncludedBuildInputs: includedBuilds,
			IncludedInputs: includedInputs, ModuleIncludedDeps: moduleDeps,
		})

		if moduleDeps != nil {
			reg.forwardOpaqueIncludes(out, includedBuilds)
		}
	}

	return ref
}

func (e *EmitContext) scriptModuleResources(closures [][]ResourceDecl, peers ...string) []ResourceDecl {
	for _, peer := range peers {
		if !peerYaMakeExists(e.ctx.fs, source(peer)) {
			continue
		}

		closures = append(closures, e.genPeerModule(ModuleInstance{Path: source(peer), Kind: KindLib, Platform: e.instance.Platform}).ResourceGlobalClosure)
	}

	var globals []ResourceDecl

	dedupers.with(func(deduper *DeDuper) {
		globals = dedupSharedWith(deduper, e.ctx.declSlices, closures...)
	})

	e.frame.peerCtx = PeerContext{ResourceGlobals: globals}
	e.peers = &e.frame.peerCtx
	e.d.tc = resolveModuleToolchain(e.ctx, globals, e.instance.Platform)

	if e.d.tc.Python3 == 0 {
		e.d.tc.Python3 = bldResourcesYMAKEPYTHON3BinPython3.any()
	}

	e.d.cc.TC = e.d.tc

	e.d.scanCtx = newModuleScanContext(e.ctx, e.instance, e.d,
		e.ctx.na.vfsList(dedup(e.d.addIncl, e.d.addInclGlobal)...), nil, nil,
		e.ctx.na.vfsList(dedup(e.d.protoAddInclGlobal, e.d.protoAddIncl)...))

	return globals
}

func (e *EmitContext) scriptModuleResult(ref NodeRef, out VFS, peers []VFS, globals []ResourceDecl) *ModuleEmitResult {
	res := &ModuleEmitResult{ARRef: ref, ARPath: ptr(out), LDRef: ref, LDPath: ptr(out), ModuleStmtName: e.d.moduleStmt.Name, ResourceGlobalClosure: globals}

	res.JavaClosure = append(append([]VFS{}, peers...), out)

	languages := []Language{e.instance.Language, LangNone, LangCPP}

	if e.d.multimodule != 0 && e.instance.Language != LangCPP {
		languages = languages[:1]
	}

	for _, kind := range []ModuleKind{KindLib, KindBin} {
		for _, language := range languages {
			for _, demand := range []ModuleDemand{demandNone, demandSelf, demandLinked} {
				alias := e.instance

				alias.Kind, alias.Language, alias.Demand = kind, language, demand
				e.ctx.memoPut(alias, res)
			}
		}
	}

	return res
}
