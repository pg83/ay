package main

func (ctx *GenCtx) emitStartModuleResults(instance ModuleInstance, result *ModuleEmitResult) {
	if result.noStartTarget {
		return
	}

	for _, ref := range ctx.moduleResultRefs(instance, result) {
		ctx.emit.result(ref)
	}
}

func (ctx *GenCtx) moduleResultRefs(instance ModuleInstance, result *ModuleEmitResult) (refs []NodeRef) {
	reg := ctx.scannerFor(instance).codegen
	output, ref := result.ARPath, result.ARRef

	if result.java != nil {
		output, ref = &result.java.target, result.java.outRef
	} else if result.LDPath != nil {
		output, ref = result.LDPath, result.LDRef
	}

	if output != nil && ref != 0 {
		reg.use(*output)
		refs = append(refs, ref)
	}

	if !result.staticLibrary {
		return refs
	}

	if result.GlobalRef != nil {
		refs = append(refs, *result.GlobalRef)
	}

	for _, ref := range result.GlobalObjectRefs {
		if ref != 0 {
			refs = append(refs, ref)
		}
	}

	if inputs := reg.moduleInputs(moduleOutputPath(result)); inputs != nil && inputs.Globals != nil {
		for _, global := range inputs.Globals.Own {
			if info := reg.lookup(global); info != nil && info.ModuleType == 0 && info.OwnerModule == instance.Path {
				reg.use(global)
				refs = append(refs, info.ProducerRef)
			}
		}
	}

	if len(refs) > 1 {
		refs = dedupRefs(refs)
	}

	return refs
}
