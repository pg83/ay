package main

func (ctx *GenCtx) setModuleOutput(reg *CodegenRegistry, owner VFS, platform *Platform, output VFS, ref NodeRef, moduleType TOK) {
	if output == 0 || ref == 0 {
		return
	}

	info, ok := reg.byRel.get(output.rel())

	if !ok {
		info = reg.na.geninfos.one()
		reg.store(info, GeneratedFileSpec{InputsOnly: true, OutputPath: output})
		reg.putRel(info)
	}

	if info.ModuleType != 0 && info.OwnerModule != 0 && info.OwnerModule != owner {
		return
	}

	if moduleType != 0 {
		info.ModuleType = moduleType
	}

	if info.OwnerModule != owner {
		info.OwnerModule = owner
		reg.noteOwner(info, ctx.ownerChain(owner, platform))
	}

	info.ProducerRef = ref
	ctx.emit.modules.add(uint32(ref))

	if moduleType != 0 {
		ctx.emit.moduleMain.add(uint32(ref))
	}
}

func (ctx *GenCtx) publishModuleOutputs(instance ModuleInstance, result *ModuleEmitResult) {
	reg := ctx.scannerFor(instance).codegen

	if result.ARPath != nil {
		ctx.setModuleOutput(reg, instance.Path, instance.Platform, *result.ARPath, result.ARRef, result.ModuleStmtName)
	}

	if result.LDPath != nil {
		ctx.setModuleOutput(reg, instance.Path, instance.Platform, *result.LDPath, result.LDRef, result.ModuleStmtName)
	}

	if result.GlobalPath != nil && result.GlobalRef != nil {
		ctx.setModuleOutput(reg, instance.Path, instance.Platform, *result.GlobalPath, *result.GlobalRef, 0)
	}

	if result.java != nil {
		ctx.setModuleOutput(reg, instance.Path, instance.Platform, result.java.target, result.java.outRef, result.ModuleStmtName)
	}

	// A ${global;output} of a command (the resource pack of a Python module) is linked
	// with the module but is not a module node: ymake gives target_properties.module_type
	// to the main output of a module and to its .global.a only, and BuildPlan
	// (devtools/ya/build/build_plan/build_plan.pyx) takes the build dependencies of a test
	// from the nodes of its project that have one.
}

func (ctx *GenCtx) projectModuleIndex(suites []*TestSuite) (map[VFS][]NodeRef, map[VFS][]NodeRef) {
	emit := ctx.emit

	var live BitSet
	var stack []NodeRef

	mark := func(root NodeRef) {
		if live.has(uint32(root)) {
			return
		}

		stack = append(stack[:0], root)

		for len(stack) > 0 {
			ref := stack[len(stack)-1]

			stack = stack[:len(stack)-1]

			node := emit.nodes.s[ref]

			if live.has(uint32(ref)) || node == nil {
				continue
			}

			live.add(uint32(ref))

			for dependency := range node.buildDeps(emit.fetchRefs) {
				stack = append(stack, dependency)
			}
		}
	}

	for _, ref := range emit.results {
		mark(ref)
	}

	for _, suite := range suites {
		if ctx.testSuiteSelected(suite) {
			for _, ref := range suite.deps {
				mark(ref)
			}
		}
	}

	projects := map[VFS][]NodeRef{}
	mainProjects := map[VFS][]NodeRef{}
	eligibleProjects := map[VFS]map[NodeRef]bool{}

	for _, node := range emit.nodes.s {
		if node == nil || !live.has(uint32(node.Ref)) || node.Platform == ctx.host || !node.Module && !emit.modules.has(uint32(node.Ref)) {
			continue
		}

		reg := ctx.scannerForPlatform(node.Platform).codegen

		for _, output := range node.Outputs {
			if info, _ := reg.byRel.get(output.rel()); info != nil && info.OwnerModule != 0 {
				projects[info.OwnerModule] = append(projects[info.OwnerModule], node.Ref)

				if info.ModuleType != 0 {
					eligible, ready := eligibleProjects[info.OwnerModule]

					if !ready {
						eligible = ctx.testDependencyMainRefs(info.OwnerModule)
						eligibleProjects[info.OwnerModule] = eligible
					}

					if eligible[node.Ref] {
						mainProjects[info.OwnerModule] = append(mainProjects[info.OwnerModule], node.Ref)
					}
				}

				break
			}
		}
	}

	return projects, mainProjects
}

func (ctx *GenCtx) moduleOutputIncludedDeps(info *GeneratedFileInfo) []IncludeDirective {
	for entry := range ctx.memo.each(info.OwnerModule.rel()) {
		r := entry.result

		if r == nil || moduleOutputPath(r) != info.OutputPath {
			continue
		}

		if isProgramModuleType(r.ModuleStmtName) || isDllModuleType(r.ModuleStmtName) {
			return []IncludeDirective{}
		}

		out := make([]IncludeDirective, 0, 1+len(r.PeerArchiveClosurePaths)+len(r.PeerSbomClosurePaths))

		if r.SbomComponentPath != nil {
			out = append(out, IncludeDirective{kind: includeQuoted, target: r.SbomComponentPath.any()})
		}

		for _, paths := range [...][]VFS{r.PeerArchiveClosurePaths, r.PeerSbomClosurePaths} {
			for _, p := range paths {
				out = append(out, IncludeDirective{kind: includeQuoted, target: p.any()})
			}
		}

		return out
	}

	return []IncludeDirective{}
}
