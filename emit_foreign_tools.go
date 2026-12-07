package main

import (
	"fmt"
	"slices"
)

type ForeignTool struct {
	path     ARG
	host     *ModuleEmitResult
	boundRef NodeRef
}

func (e *EmitContext) foreignToolResult(path ARG) *ModuleEmitResult {
	ctx := e.ctx

	if e.instance.Platform == ctx.host || e.instance.Platform == ctx.host.picVariant {
		return e.toolResult(path)
	}

	dirError := ctx.reportToolDir(path)

	if isJavaModuleType(ctx.moduleNameVFS(dirSourceOf(path.str()))) {
		return e.toolResult(path)
	}

	instance := ctx.rootInstanceVFS(dirSourceOf(path.str()), demandLinked)

	instance.Platform = e.instance.Platform

	if result := ctx.memoGet(instance); result != nil && result.ForeignTool != nil {
		ctx.consumeModuleWarnings(result)
		ctx.recordTool(result)

		return result
	}

	result := func() *ModuleEmitResult {
		ctx.emit.deferPublication++

		defer func() { ctx.emit.deferPublication-- }()

		return genModule(ctx, instance)
	}()

	ctx.reportToolResult(path, dirError, result, true)

	ctx.consumeModuleWarnings(result)

	ctx.moduleByRef.put(result.LDRef, result)

	result.ForeignTool = &ForeignTool{path: path}

	ctx.recordTool(result)

	return result
}

func (ctx *GenCtx) moduleBuildDeps(ref NodeRef) ([]NodeRef, bool) {
	for _, scanner := range []*IncludeScanner{ctx.scannerTarget, ctx.scannerHost, ctx.scannerTargetPIC} {
		if scanner != nil {
			if deps, ok := scanner.codegen.moduleBuildDeps.get(ref); ok {
				return deps, true
			}
		}
	}

	return nil, false
}

func (ctx *GenCtx) activateNodeInputs(node *Node, selectProducer func(NodeRef)) {
	if len(node.inputFixes()) == 0 {
		return
	}

	f := ctx.scannerTarget.fixer

	var added []NodeRef
	var registry *CodegenRegistry
	var buildDeps []NodeRef

	module := false

	for _, id := range node.inputFixes() {
		entry := f.entries.s[id-1]

		if entry.kind == fixSearchIncludes {
			continue
		}

		registry = entry.scanner.codegen
		buildDeps, module = registry.moduleBuildDeps.get(node.Ref)

		f.activate(id, func(ref NodeRef) {
			selectProducer(ref)

			if ref == node.Ref || slices.Contains(node.DepRefs, ref) && (!module || slices.Contains(buildDeps, ref)) {
				return
			}

			if added == nil {
				added = nodeRefScratches.get()
			}

			added = append(added, ref)
		})
	}

	if len(added) == 0 {
		return
	}

	refs := nodeRefScratches.get()

	refs = append(refs, node.DepRefs...)
	refs = append(refs, added...)

	node.DepRefs = ctx.na.uniqueRefs(refs)

	if module {
		refs = append(refs[:0], buildDeps...)
		refs = append(refs, added...)
		registry.moduleBuildDeps.put(node.Ref, ctx.na.uniqueRefs(refs))
	}

	nodeRefScratches.put(refs)
	nodeRefScratches.put(added)
}

func (ctx *GenCtx) foreignToolOf(ref NodeRef) *ModuleEmitResult {
	if result, ok := ctx.moduleByRef.get(ref); ok && result.ForeignTool != nil {
		return result
	}

	return nil
}

func (ctx *GenCtx) requireHostTool(path ARG) *ModuleEmitResult {
	host := ctx.toolResult(path)

	host.ToolRequired = true
	ctx.scannerHost.codegen.use(*host.LDPath)

	return host
}

func (ctx *GenCtx) bindForeignTools() {
	var weakModules []NodeRef

	var selected BitSet
	var deferred []NodeRef

	stack := append([]NodeRef(nil), ctx.emit.results...)

	selectProducer := func(ref NodeRef) {
		stack = append(stack, ref)
	}

	for {
		for len(stack) > 0 {
			ref := stack[len(stack)-1]

			stack = stack[:len(stack)-1]

			if selected.has(uint32(ref)) {
				continue
			}

			node := ctx.emit.nodes.s[ref]

			if node == nil {
				deferred = append(deferred, ref)

				continue
			}

			selected.add(uint32(ref))
			ctx.activateNodeInputs(node, selectProducer)

			var foreign map[NodeRef]NodeRef

			for _, dep := range node.ForeignDepRefs {
				result, ok := ctx.moduleByRef.get(dep)

				if !ok {
					continue
				}

				if tool := result.ForeignTool; tool != nil {
					if tool.host == nil {
						tool.host = ctx.toolResult(tool.path)
					}

					ctx.requireHostTool(tool.path)

					if foreign == nil {
						foreign = make(map[NodeRef]NodeRef)
					}

					foreign[dep] = tool.host.LDRef
				} else if result.ToolPath != 0 {
					ctx.requireHostTool(result.ToolPath)
				}
			}

			deps, module := ctx.moduleBuildDeps(ref)

			if !module {
				deps = node.DepRefs
			} else if !slices.Equal(deps, node.DepRefs) {
				weakModules = append(weakModules, ref)
			}

			stack = append(stack, deps...)

			for _, dep := range node.ForeignDepRefs {
				if selectedRef, ok := foreign[dep]; ok {
					dep = selectedRef
				}

				stack = append(stack, dep)
			}

			for _, resource := range node.Resources {
				if dep, ok := node.resourceRef(resource, ctx.emit.fetchRefs); ok {
					// The fetch registry contains emitted leaves. Selecting one
					// requires no input activation or host tool binding.
					selected.add(uint32(dep))
				}
			}
		}

		emitted := ctx.flushFbsFlatcRecipes()
		rest := deferred[:0]

		for _, ref := range deferred {
			if ctx.emit.nodes.s[ref] != nil {
				stack = append(stack, ref)
			} else {
				rest = append(rest, ref)
			}
		}

		deferred = rest

		if len(stack) == 0 && !emitted {
			break
		}
	}

	// Process the weak frontier in visitor order, after the build edges have
	// selected their producers. Module include and Search edges already live
	// on the node. Only still-unselected producers need a visit here.
	visit := func(ref NodeRef) {
		if !selected.has(uint32(ref)) && ctx.emit.nodes.s[ref] != nil {
			stack = ctx.activateSelectedInputs(&selected, append(stack, ref))
		}
	}
	visitRoots := func(roots []NodeRef) {
		for _, ref := range slices.Backward(roots) {
			visit(ref)
		}
	}

	publications := ctx.emit.publicationRoots
	visitRoots(ctx.emit.results)
	visitRoots(publications)
	for _, owner := range slices.Backward(weakModules) {
		stack = ctx.activateWeakModuleInputs(&selected, stack, owner)
	}

	ctx.emit.exportEligible = selected

	for _, node := range ctx.emit.nodes.s {
		if node == nil {
			continue
		}

		copied := false

		for i, dep := range node.ForeignDepRefs {
			target := ctx.foreignToolOf(dep)

			if target == nil {
				continue
			}

			tool := target.ForeignTool
			host, _ := ctx.tools.get(tool.path)

			if host == nil || !host.ToolRequired {
				if ctx.emit.exportEligible.has(uint32(node.Ref)) {
					ctx.onWarn(Warn{Kind: WarnToolConf, Message: fmt.Sprintf("%s: Tool is not found in a host graph", tool.path.string())})
				}

				continue
			}

			tool.host = host

			if !copied {
				node.ForeignDepRefs = ctx.na.refList(node.ForeignDepRefs...)
				copied = true
			}

			node.ForeignDepRefs[i] = ctx.foreignToolRef(target)
		}
	}
}

func (ctx *GenCtx) activateWeakModuleInputs(selected *BitSet, stack []NodeRef, owner NodeRef) []NodeRef {
	refs := ctx.emit.nodes.s[owner].DepRefs
	for _, ref := range refs {
		if !selected.has(uint32(ref)) && ctx.emit.nodes.s[ref] != nil {
			deps, _ := ctx.moduleBuildDeps(owner)
			dedupers.with(func(seen *DeDuper) {
				for _, dep := range deps {
					seen.addStable(dep.strID())
				}

				for _, dep := range refs {
					if !selected.has(uint32(dep)) && seen.addStable(dep.strID()) {
						stack = append(stack, dep)
					}
				}
			})

			return ctx.activateSelectedInputs(selected, stack)
		}
	}

	return stack
}

func (e *StreamingEmitter) reachableNodes(roots []NodeRef) BitSet {
	var visited BitSet

	stack := make([]NodeRef, 0, len(roots))

	for _, ref := range roots {
		if !visited.has(uint32(ref)) {
			visited.add(uint32(ref))
			stack = append(stack, ref)
		}
	}

	for len(stack) > 0 {
		node := e.nodes.s[stack[len(stack)-1]]

		stack = stack[:len(stack)-1]

		if node == nil {
			continue
		}

		for _, dep := range node.DepRefs {
			if !visited.has(uint32(dep)) {
				visited.add(uint32(dep))
				stack = append(stack, dep)
			}
		}

		for _, dep := range node.ForeignDepRefs {
			if !visited.has(uint32(dep)) {
				visited.add(uint32(dep))
				stack = append(stack, dep)
			}
		}

		for _, pat := range node.Resources {
			if dep, ok := node.resourceRef(pat, e.fetchRefs); ok && !visited.has(uint32(dep)) {
				visited.add(uint32(dep))
				stack = append(stack, dep)
			}
		}
	}

	return visited
}

func (ctx *GenCtx) foreignToolRef(target *ModuleEmitResult) NodeRef {
	tool := target.ForeignTool

	if tool.boundRef != 0 {
		return tool.boundRef
	}

	if *target.LDPath == *tool.host.LDPath {
		return tool.host.LDRef
	}

	tool.boundRef = ctx.emitToolMove(tool.host, *target.LDPath)

	return tool.boundRef
}

func (ctx *GenCtx) emitToolMove(host *ModuleEmitResult, to VFS) NodeRef {
	from := *host.LDPath

	return ctx.emit.emitNode(NodeSpec{Node: Node{Platform: ctx.host,
		Cmds:   ctx.na.cmdList(Cmd{CmdArgs: ctx.na.chunkList(ctx.na.anyList(strBinMv.any(), from.any(), to.any()))}),
		Inputs: ctx.na.inputList(ctx.na.vfsList(from)), Outputs: ctx.na.vfsList(to),
		DepRefs: ctx.na.refList(host.LDRef),
		KV:      &KV{P: pkCP, PC: pcLightBlue}},
	})
}

func (ctx *GenCtx) toolFor(p *Platform, path ARG) *ModuleEmitResult {
	host := ctx.toolResult(path)
	suffix := p.programSuffix()

	if !host.isPROGRAM || suffix == ctx.host.programSuffix() {
		return host
	}

	if res, ok := ctx.targetTools.get(path); ok {
		return res
	}

	res := *host
	to := build(host.LDPath.relString(), suffix)

	ctx.emit.deferPublication++
	res.LDRef = ctx.emitToolMove(host, to)
	ctx.emit.deferPublication--
	res.LDPath = &to
	ctx.moduleByRef.put(res.LDRef, &res)
	ctx.targetTools.put(path, &res)

	return &res
}

func (ctx *GenCtx) toolRef(p *Platform, path ARG) (NodeRef, VFS) {
	res := ctx.toolFor(p, path)

	if res.LDPath == nil {
		throwFmt("gen: tool %s has no linkable output", path.string())
	}

	return res.LDRef, *res.LDPath
}

func (e *EmitContext) tool(path ARG) (NodeRef, VFS) {
	return e.ctx.toolRef(e.instance.Platform, path)
}

func (e *EmitContext) toolResult(path ARG) *ModuleEmitResult {
	return e.ctx.toolFor(e.instance.Platform, path)
}
