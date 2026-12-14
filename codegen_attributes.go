package main

type GeneratedFileAttributes struct {
	gztProto           SparseMap[uint32, *GztProtoProducer]
	moduleIncludedDeps DenseMap[uint32, *ModuleIncludedDeps]
	moduleInputs       DenseMap[uint32, *ModuleInputInfo]
	collectionPeers    SparseMap[uint32, *CollectionPeerInfo]
	sandbox            SparseMap[uint32, *SandboxRecipe]
	scoped             DenseMap[uint32, *ScopedCommand]
	parsedIncludes     DenseMap[uint32, ParsedIncludeSet]
	fbsFlatc           SparseMap[uint32, *FbsFlatcRecipe]
	fbsNative          SparseMap[uint32, *FbsNativeRecipe]
	inducedIncludes    SparseMap[uint32, []TypedInclude]
}

func (info *GeneratedFileInfo) gztProto() *GztProtoProducer {
	value, _ := info.attributes.gztProto.get(info.id)

	return value
}

func (info *GeneratedFileInfo) moduleIncludedDeps() *ModuleIncludedDeps {
	value, _ := info.attributes.moduleIncludedDeps.get(info.id)

	return value
}

func (info *GeneratedFileInfo) moduleInputs() *ModuleInputInfo {
	value, _ := info.attributes.moduleInputs.get(info.id)

	return value
}

func (info *GeneratedFileInfo) collectionPeers() *CollectionPeerInfo {
	value, _ := info.attributes.collectionPeers.get(info.id)

	return value
}

func (info *GeneratedFileInfo) sandbox() *SandboxRecipe {
	value, _ := info.attributes.sandbox.get(info.id)

	return value
}

func (info *GeneratedFileInfo) scoped() *ScopedCommand {
	value, _ := info.attributes.scoped.get(info.id)

	return value
}

func (info *GeneratedFileInfo) parsedIncludes() ParsedIncludeSet {
	value, _ := info.attributes.parsedIncludes.get(info.id)

	return value
}

func (info *GeneratedFileInfo) fbsFlatc() *FbsFlatcRecipe {
	value, _ := info.attributes.fbsFlatc.get(info.id)

	return value
}

func (info *GeneratedFileInfo) fbsNative() *FbsNativeRecipe {
	value, _ := info.attributes.fbsNative.get(info.id)

	return value
}

// The induced dependencies (INDUCED_DEPS) of the command that produced the file, by type.
func (info *GeneratedFileInfo) inducedIncludes() []TypedInclude {
	value, _ := info.attributes.inducedIncludes.get(info.id)

	return value
}

// ymake keeps the induced dependencies of a command as properties of its node, which every
// output of the command reads (TUpdIter::GetPropsToUse, devtools/ymake/add_iter.cpp): the
// record of each output takes the list of its command. An output that a later command of a
// sibling submodule adds again takes the list of that command, the one ymake reassembles.
func (r *CodegenRegistry) setInducedIncludes(output VFS, includes []TypedInclude) {
	if len(includes) == 0 {
		return
	}

	if info, ok := r.byRel.get(output.rel()); ok {
		r.attributes.inducedIncludes.put(info.id, includes)
	}
}

func (r *CodegenRegistry) store(dst *GeneratedFileInfo, spec GeneratedFileSpec) {
	r.infoCount++
	var rare *GeneratedFileRare

	if spec.BuildInputs != nil || spec.OnUse != nil || spec.ClosureLeaves != nil || spec.InputLoopSources != nil || spec.LateOutputs != nil || spec.ModuleOutputs != nil || spec.IncludedBuildInputs != nil || spec.IncludedInputs != nil {
		rare = r.na.genRares.one()
		*rare = GeneratedFileRare{
			BuildInputs:         spec.BuildInputs,
			OnUse:               spec.OnUse,
			ClosureLeaves:       spec.ClosureLeaves,
			InputLoopSources:    spec.InputLoopSources,
			LateOutputs:         spec.LateOutputs,
			ModuleOutputs:       spec.ModuleOutputs,
			IncludedBuildInputs: spec.IncludedBuildInputs,
			IncludedInputs:      spec.IncludedInputs,
		}
	}

	*dst = GeneratedFileInfo{attributes: &r.attributes, rare: rare, id: r.infoCount,
		GeneratorRefs:   spec.GeneratorRefs,
		OutputPath:      spec.OutputPath,
		SourcePath:      spec.SourcePath,
		PrimaryInput:    spec.PrimaryInput,
		OwnerModule:     spec.OwnerModule,
		OwnerSerial:     spec.OwnerSerial,
		ProducerRef:     spec.ProducerRef,
		ProducerMainOut: spec.ProducerMainOut,
		ModuleType:      spec.ModuleType,
		InputsOnly:      spec.InputsOnly,
		ResourceObjcopy: spec.ResourceObjcopy,
	}

	if spec.GztProto != nil {
		r.attributes.gztProto.put(dst.id, spec.GztProto)
	}

	if spec.ModuleIncludedDeps != nil {
		r.attributes.moduleIncludedDeps.put(dst.id, spec.ModuleIncludedDeps)
	}

	if spec.ModuleInputs != nil {
		r.attributes.moduleInputs.put(dst.id, spec.ModuleInputs)
	}

	if spec.CollectionPeers != nil {
		r.attributes.collectionPeers.put(dst.id, spec.CollectionPeers)
	}

	if spec.Sandbox != nil {
		r.attributes.sandbox.put(dst.id, spec.Sandbox)
	}

	if spec.Scoped != nil {
		r.attributes.scoped.put(dst.id, spec.Scoped)
	}

	if spec.FbsFlatc != nil {
		r.attributes.fbsFlatc.put(dst.id, spec.FbsFlatc)
	}

	if spec.FbsNative != nil {
		r.attributes.fbsNative.put(dst.id, spec.FbsNative)
	}

	for _, bucket := range spec.ParsedIncludes {
		if bucket != nil {
			r.attributes.parsedIncludes.put(dst.id, spec.ParsedIncludes)

			break
		}
	}
}

func (info *GeneratedFileInfo) specification() GeneratedFileSpec {
	return GeneratedFileSpec{
		GztProto:            info.gztProto(),
		ModuleIncludedDeps:  info.moduleIncludedDeps(),
		ModuleInputs:        info.moduleInputs(),
		CollectionPeers:     info.collectionPeers(),
		Sandbox:             info.sandbox(),
		BuildInputs:         info.buildInputs(),
		OnUse:               info.onUse(),
		Scoped:              info.scoped(),
		FbsFlatc:            info.fbsFlatc(),
		FbsNative:           info.fbsNative(),
		GeneratorRefs:       info.GeneratorRefs,
		ClosureLeaves:       info.closureLeaves(),
		InputLoopSources:    info.inputLoopSources(),
		LateOutputs:         info.lateOutputs(),
		ModuleOutputs:       info.moduleOutputs(),
		ParsedIncludes:      info.parsedIncludes(),
		IncludedBuildInputs: info.includedBuildInputs(),
		IncludedInputs:      info.includedInputs(),
		OutputPath:          info.OutputPath,
		SourcePath:          info.SourcePath,
		PrimaryInput:        info.PrimaryInput,
		OwnerModule:         info.OwnerModule,
		OwnerSerial:         info.OwnerSerial,
		ProducerRef:         info.ProducerRef,
		ProducerMainOut:     info.ProducerMainOut,
		ModuleType:          info.ModuleType,
		InputsOnly:          info.InputsOnly,
		ResourceObjcopy:     info.ResourceObjcopy,
	}
}
