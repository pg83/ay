package main

import (
	"slices"
	"strings"

	"github.com/zeebo/xxh3"
)

const (
	splitBucketBits = 18
	splitTailBits   = 24
	splitDepthBits  = 12
)

type GeneratedFileInfo struct {
	attributes      *GeneratedFileAttributes
	rare            *GeneratedFileRare
	id              uint32
	dir             STR
	GeneratorRefs   []NodeRef
	OutputPath      VFS
	SourcePath      VFS
	PrimaryInput    VFS
	OwnerModule     VFS
	OwnerSerial     uint32
	ProducerRef     NodeRef
	ProducerMainOut VFS
	ModuleType      TOK
	InputsOnly      bool
	ResourceObjcopy bool
	SharedCompile   bool
	OutputFlags     actionOutputFlags
}

type actionOutputFlags uint8

const (
	outputGlobal actionOutputFlags = 1 << iota
	outputNoAuto
	outputTemporary
	outputUndeclared
	outputMain
	outputToModule
)

func actionOutputModifiers(flags macroFlags) actionOutputFlags {
	var output actionOutputFlags
	if flags&modGlobal != 0 {
		output |= outputGlobal
	}
	if flags&modNoAuto != 0 {
		output |= outputNoAuto
	}
	if flags&modTmp != 0 {
		output |= outputTemporary
	}

	if flags&modMain != 0 {
		output |= outputMain
	}
	if flags&modAddToOuts != 0 {
		output |= outputToModule
	}
	return output
}

func (flags actionOutputFlags) queued() bool {
	return flags&(outputTemporary|outputUndeclared) == 0
}

type GeneratedFileRare struct {
	BuildInputs         []VFS
	OnUse               *PendingEmit
	ClosureLeaves       []VFS
	InputLoopSources    []VFS
	LateOutputs         []VFS
	IncludedBuildInputs []VFS
	IncludedInputs      *IncludedInputPlan
}

func (info *GeneratedFileInfo) rareFields() *GeneratedFileRare {
	if info.rare == nil {
		info.rare = &GeneratedFileRare{}
	}

	return info.rare
}

func (info *GeneratedFileInfo) buildInputs() []VFS {
	if info.rare != nil {
		return info.rare.BuildInputs
	}

	return nil
}

func (info *GeneratedFileInfo) onUse() *PendingEmit {
	if info.rare != nil {
		return info.rare.OnUse
	}

	return nil
}

func (info *GeneratedFileInfo) closureLeaves() []VFS {
	if info.rare != nil {
		return info.rare.ClosureLeaves
	}

	return nil
}

func (info *GeneratedFileInfo) inputLoopSources() []VFS {
	if info.rare != nil {
		return info.rare.InputLoopSources
	}

	return nil
}

func (info *GeneratedFileInfo) lateOutputs() []VFS {
	if info.rare != nil {
		return info.rare.LateOutputs
	}

	return nil
}

func (info *GeneratedFileInfo) includedBuildInputs() []VFS {
	if info.rare != nil {
		return info.rare.IncludedBuildInputs
	}

	return nil
}

func (info *GeneratedFileInfo) includedInputs() *IncludedInputPlan {
	if info.rare != nil {
		return info.rare.IncludedInputs
	}

	return nil
}

type GeneratedFileSpec struct {
	GztProto           *GztProtoProducer
	ModuleIncludedDeps *ModuleIncludedDeps
	ModuleInputs       *ModuleInputInfo
	CollectionPeers    *CollectionPeerInfo
	Nots               *NotsPrepared
	NotsInputs         []VFS
	Sandbox            *SandboxRecipe
	BuildInputs        []VFS
	OnUse              *PendingEmit
	Scoped             *ScopedCommand
	FbsFlatc           *FbsFlatcRecipe
	FbsNative          *FbsNativeRecipe
	GeneratorRefs      []NodeRef
	ClosureLeaves      []VFS
	InputLoopSources   []VFS
	LateOutputs        []VFS
	ParsedIncludes     ParsedIncludeSet

	IncludedBuildInputs []VFS
	IncludedInputs      *IncludedInputPlan
	OwnerChain          *ownerChain
	OutputPath          VFS
	SourcePath          VFS
	PrimaryInput        VFS
	OwnerModule         VFS
	OwnerSerial         uint32
	ProducerRef         NodeRef
	ProducerMainOut     VFS
	ModuleType          TOK
	InputsOnly          bool
	ResourceObjcopy     bool
	SharedCompile       bool
	OutputFlags         actionOutputFlags
}

type CollectionPeerInfo struct {
	Modules   []ModuleInstance
	PassPeers bool
}

type IncludedInputPlan struct {
	Roots []VFS
}

type ModuleIncludedDeps struct {
	Inputs        []VFS
	Refs          []NodeRef
	TemplateRoots []VFS
	settle        func(*ModuleIncludedDeps)
	BuildFromOnly bool
}

func (info *GeneratedFileInfo) buildFromDeps() *ModuleIncludedDeps {
	if deps := info.moduleIncludedDeps(); deps != nil && deps.BuildFromOnly {
		return deps
	}
	return nil
}

func (d *ModuleIncludedDeps) settled() *ModuleIncludedDeps {
	if settle := d.settle; settle != nil {
		d.settle = nil
		settle(d)
	}

	return d
}

type ModuleInputInfo struct {
	Includes             []VFS
	CythonGlobalIncludes []VFS
	Globals              *ModuleGlobalInfo
	SearchIncludes       *[]VFS
	SearchFix            FixID
	PassPeers            bool
}

func (i *ModuleInputInfo) searchIncludes() []VFS {
	if i.SearchIncludes != nil {
		return *i.SearchIncludes
	}

	return nil
}

type ModuleGlobalInfo struct {
	Paths  []VFS
	Inputs []VFS
	Own    []VFS
}

type pendingEmitter interface {
	emitPending()
}

type PendingEmit struct {
	fn          func()
	emitter     pendingEmitter
	frame       *ModuleFrame
	publication *StreamingEmitter
}

func (p *PendingEmit) pendingEmitter() pendingEmitter {
	if p == nil {
		return nil
	}

	return p.emitter
}

func (p *PendingEmit) fire() {
	if p == nil || p.fn == nil && p.emitter == nil {
		return
	}

	fn, emitter, frame, publication := p.fn, p.emitter, p.frame, p.publication

	p.fn = nil
	p.emitter = nil
	p.frame = nil
	p.publication = nil

	if publication != nil {
		publication.deferPublication++

		defer func() { publication.deferPublication-- }()
	}

	if frame != nil {
		defer frame.release()
	}

	if emitter != nil {
		emitter.emitPending()
	} else {
		fn()
	}
}

func (f *ModuleFrame) release() {
	if f.pending--; f.pending == 0 && f.parked {
		f.parked = false

		ctx := f.emitCtx.ctx

		ctx.spareFrames = append(ctx.spareFrames, f)
	}
}

type CodegenRegistry struct {
	attributes      GeneratedFileAttributes
	infoCount       uint32
	inducedIncludes map[VFS][]TypedInclude
	files           ScannedFileCache
	moduleBuildDeps DenseMap[NodeRef, []NodeRef]
	byRel           DenseMap[STR, *GeneratedFileInfo]
	ownerSlots      []ownerSlot
	bySplit         *IntMap[splitLookup]
	opaqueIncludes  SparseMap[VFS, []VFS]
	splitGeneration uint32
	splitGens       []uint32
	splitTails      BitSet
	prefixDepths    []prefixDepth
	na              *NodeArenas

	moduleOutputDeps func(*GeneratedFileInfo) []IncludeDirective
}

type splitLookup struct {
	slot       uint32
	generation uint32
}

type prefixDepth struct {
	rel   STR
	depth int32
}

func newCodegenRegistry(na *NodeArenas) *CodegenRegistry {
	return &CodegenRegistry{
		na:             na,
		splitGens:      make([]uint32, 1<<splitBucketBits),
		prefixDepths:   make([]prefixDepth, 1<<splitDepthBits),
		opaqueIncludes: newSparseMap[VFS, []VFS](16),
		files:          ScannedFileCache{diagnostics: newSparseMap[uint32, *IncludeDiagnostics](16)},
		attributes: GeneratedFileAttributes{
			gztProto:        newSparseMap[uint32, *GztProtoProducer](16),
			collectionPeers: newSparseMap[uint32, *CollectionPeerInfo](64),
			nots:            newSparseMap[uint32, *NotsPrepared](16),
			notsInputs:      newSparseMap[uint32, []VFS](16),
			sandbox:         newSparseMap[uint32, *SandboxRecipe](256),
			fbsFlatc:        newSparseMap[uint32, *FbsFlatcRecipe](16),
			fbsNative:       newSparseMap[uint32, *FbsNativeRecipe](16),
		},
	}
}

type splitKey struct {
	tail    uint64
	base    string
	depth   int32
	hasTail bool
}

func splitKeyOf(suffix string) splitKey {
	slash := strings.LastIndexByte(suffix, '/')

	if slash < 0 {
		return splitKey{base: suffix, depth: 1}
	}

	return splitKey{tail: xxh3.HashString(suffix[strings.LastIndexByte(suffix[:slash], '/')+1:]), depth: int32(strings.Count(suffix, "/")) + 1, hasTail: true}
}

func pathDepth(rel string) int32 {
	if rel == "" {
		return 0
	}

	return int32(strings.Count(rel, "/")) + 1
}

func (k splitKey) tailOf(prefix VFS) uint64 {
	if k.hasTail {
		return k.tail
	}

	dir := prefix.relString()

	var buf [256]byte

	return xxh3.Hash(append(append(append(buf[:0], dir[strings.LastIndexByte(dir, '/')+1:]...), '/'), k.base...))
}

func splitBucket(tail uint64) uint32 {
	return uint32(mix64(tail)) & (1<<splitBucketBits - 1)
}

func splitTailBit(tail uint64, depth int32) uint32 {
	return uint32(mix64(tail^uint64(depth)*0x9e3779b97f4a7c15) >> (64 - splitTailBits))
}

func (r *CodegenRegistry) prefixDepth(prefix VFS) int32 {
	rel := prefix.rel()
	slot := &r.prefixDepths[uint32(rel)*0x9e3779b1>>(32-splitDepthBits)]

	if slot.rel != rel || rel == 0 {
		slot.rel, slot.depth = rel, pathDepth(rel.string())
	}

	return slot.depth
}

func (r *CodegenRegistry) putRel(info *GeneratedFileInfo) {
	r.byRel.put(info.OutputPath.rel(), info)
	r.splitChanged(info.OutputPath)
}

func (r *CodegenRegistry) splitChanged(output VFS) {
	key := splitKeyOf(output.relString())
	tail := key.tailOf(bldRootDirVFS)

	r.splitGeneration++
	r.splitGens[splitBucket(tail)]++
	r.splitTails.add(splitTailBit(tail, key.depth))
}

func (r *CodegenRegistry) use(path VFS) *GeneratedFileInfo {
	info := r.lookup(path)

	if info != nil && info.onUse() != nil {
		fireGenerated(info)
	}

	return info
}

//go:noinline
func fireGenerated(info *GeneratedFileInfo) {
	pending := info.rare.OnUse

	info.rare.OnUse = nil
	pending.fire()
}

func (r *CodegenRegistry) register(info GeneratedFileSpec) *GeneratedFileInfo {
	if existing, ok := r.byRel.get(info.OutputPath.rel()); ok {
		if existing.InputsOnly {
			info.ClosureLeaves = r.na.dedupClosure(info.ClosureLeaves, [][]VFS{existing.closureLeaves()})
			r.store(existing, info)
			r.noteOwner(existing, info.OwnerChain)
			r.splitChanged(existing.OutputPath)

			return existing
		}

		if existing.OwnerModule != info.OwnerModule || existing.OwnerSerial == info.OwnerSerial {
			throwFmt("CodegenRegistry: duplicate producer for %q (existing ref=%d, new ref=%d)",
				info.OutputPath.string(), existing.ProducerRef, info.ProducerRef)
		}

		discarded := r.na.geninfos.one()

		r.store(discarded, info)

		return discarded
	}

	stored := r.na.geninfos.one()

	r.store(stored, info)

	r.putRel(stored)
	r.noteOwner(stored, info.OwnerChain)

	return stored
}

func (r *CodegenRegistry) noteOwner(info *GeneratedFileInfo, chain *ownerChain) {
	if info.OwnerModule == 0 {
		return
	}

	slot := r.byRel.idx.get(uint32(info.OutputPath.rel()))

	if chain.tail != 0 && r.ownerSlots[chain.tail-1].slot == slot {
		return
	}

	r.ownerSlots = append(r.ownerSlots, ownerSlot{slot: slot})

	i := int32(len(r.ownerSlots))

	if chain.tail != 0 {
		r.ownerSlots[chain.tail-1].next = i
	} else {
		chain.head = i
	}

	chain.tail = i
}

type ownerChain struct {
	head, tail int32
}

type ownerSlot struct {
	slot uint32
	next int32
}

func (r *CodegenRegistry) forwardTemplateInputs(output VFS, templates, textTemplates []VFS) {
	info, ok := r.byRel.get(output.rel())

	if !ok {
		info = r.na.geninfos.one()
		r.store(info, GeneratedFileSpec{OutputPath: output, InputsOnly: true})
		r.putRel(info)
	}

	if deps := info.buildFromDeps(); deps != nil && len(deps.TemplateRoots) > 0 {
		// Registered module templates export their producers and BuildFrom
		// sources separately from the file's include closure.
		templates = slices.DeleteFunc(slices.Clone(templates), func(input VFS) bool {
			return slices.Contains(deps.TemplateRoots, input)
		})
	}

	if len(templates) > 0 {
		info.rareFields().ClosureLeaves = r.na.dedupClosure(info.closureLeaves(), [][]VFS{templates})
	}
	r.forwardOpaqueIncludes(output, textTemplates)
}

func (r *CodegenRegistry) forwardModuleIncludedDeps(output VFS, deps *ModuleIncludedDeps) {
	if deps == nil {
		return
	}

	info, ok := r.byRel.get(output.rel())

	if !ok {
		info = r.na.geninfos.one()
		r.store(info, GeneratedFileSpec{OutputPath: output, InputsOnly: true})
		r.putRel(info)
	}

	info.attributes.moduleIncludedDeps.put(info.id, deps)
}

func (r *CodegenRegistry) moduleIncludedDeps(input VFS) *ModuleIncludedDeps {
	if !input.isBuild() {
		return nil
	}

	if info, ok := r.byRel.get(input.rel()); ok {
		if deps := info.moduleIncludedDeps(); deps != nil {
			return deps.settled()
		}
	}

	return nil
}

func (r *CodegenRegistry) forwardOpaqueIncludes(output VFS, inputs []VFS) {
	if len(inputs) == 0 {
		return
	}

	previous, _ := r.opaqueIncludes.get(output)

	r.opaqueIncludes.put(output, r.na.dedupClosure(previous, [][]VFS{inputs}))
}

func (r *CodegenRegistry) shareInputLoop(members []VFS) {
	if len(members) < 2 {
		return
	}

	sources := vfsScratches.get()
	roots := vfsScratches.get()

	for _, member := range members {
		if info := r.lookup(member); info != nil {
			if info.SourcePath != 0 && info.SourcePath.isSource() {
				sources = append(sources, info.SourcePath)
			}

			sources = append(sources, info.inputLoopSources()...)

			if included := info.includedInputs(); included != nil {
				roots = append(roots, included.Roots...)
			}
		}
	}

	if len(sources)+len(roots) > 0 {
		shared := r.na.dedupClosure(sources)

		var included *IncludedInputPlan

		if len(roots) > 0 {
			included = &IncludedInputPlan{Roots: r.na.dedupClosure(roots)}
		}

		for _, member := range members {
			if info := r.lookup(member); info != nil {
				rare := info.rareFields()

				rare.InputLoopSources = shared
				rare.IncludedInputs = included
			}
		}
	}

	vfsScratches.put(sources)
	vfsScratches.put(roots)
}

func (r *CodegenRegistry) inheritParsedIncludes(output VFS, producer NodeRef, inherited ParsedIncludeSet) {
	info := r.lookup(output)

	if info == nil || info.ProducerRef != producer {
		return
	}

	parsed := info.parsedIncludes()

	for _, pair := range [...][2]ParsedIncludeBucket{
		{parsedIncludesAll, parsedIncludesLocal},
		{parsedIncludesAll, parsedIncludesAll},
		{parsedIncludesHeader, parsedIncludesHeader},
		{parsedIncludesCpp, parsedIncludesCpp},
	} {
		added := inherited[pair[0]]

		if len(added) == 0 {
			continue
		}

		previous := parsed[pair[1]]
		merged := r.na.dirs.alloc(len(previous) + len(added))
		k := copy(merged, previous)

		k += copy(merged[k:], added)
		r.na.dirs.commit(k)
		parsed[pair[1]] = merged[:k:k]
	}

	info.attributes.parsedIncludes.put(info.id, parsed)
}

func (r *CodegenRegistry) setMainOut(ref NodeRef, outputs []VFS) {
	for _, out := range outputs {
		if info := r.lookup(out); info != nil && info.ProducerRef == ref {
			info.ProducerMainOut = outputs[0]
		}
	}
}

func (r *CodegenRegistry) lookup(path VFS) *GeneratedFileInfo {
	if !path.isBuild() {
		return nil
	}

	info, _ := r.byRel.get(path.rel())

	if info != nil && info.InputsOnly {
		return nil
	}

	return info
}

func (r *CodegenRegistry) moduleType(path VFS) TOK {
	info, _ := r.byRel.get(path.rel())

	return info.ModuleType
}

func (r *CodegenRegistry) moduleInputs(path VFS) *ModuleInputInfo {
	info, _ := r.byRel.get(path.rel())

	if info == nil {
		return nil
	}

	return info.moduleInputs()
}

func (r *CodegenRegistry) setModuleInputs(output VFS, moduleType TOK, value ModuleInputInfo) {
	info, ok := r.byRel.get(output.rel())

	if !ok {
		info = r.na.geninfos.one()
		r.store(info, GeneratedFileSpec{OutputPath: output, InputsOnly: true, ModuleType: moduleType})
		r.putRel(info)
	}

	inputs := info.moduleInputs()

	if inputs == nil {
		inputs = r.na.moduleInputs.one()
		info.attributes.moduleInputs.put(info.id, inputs)
	}

	*inputs = value
}

func (r *CodegenRegistry) lookupSTR(id STR) *GeneratedFileInfo {
	info, _ := r.byRel.get(id)

	if info != nil && info.InputsOnly {
		return nil
	}

	return info
}

func (r *CodegenRegistry) lookupSplit(prefix VFS, suffixID STR) *GeneratedFileInfo {
	info := r.lookupSplitAny(prefix, suffixID, splitKeyOf(suffixID.string()))

	if info != nil && info.InputsOnly {
		return nil
	}

	return info
}

func (info *GeneratedFileInfo) includable() bool {
	return !info.InputsOnly || info.ModuleType != 0
}

func (r *CodegenRegistry) lookupIncludeSTR(id STR) *GeneratedFileInfo {
	info, _ := r.byRel.get(id)

	if info != nil && !info.includable() {
		return nil
	}

	return info
}

func (r *CodegenRegistry) lookupIncludeSplit(prefix VFS, suffixID STR, key splitKey) *GeneratedFileInfo {
	info := r.lookupSplitAny(prefix, suffixID, key)

	if info != nil && !info.includable() {
		return nil
	}

	return info
}

func (r *CodegenRegistry) moduleOutputIncludes(path VFS) ([]IncludeDirective, bool) {
	info, _ := r.byRel.get(path.rel())

	if info == nil || !info.InputsOnly || info.ModuleType == 0 || r.moduleOutputDeps == nil {
		return nil, false
	}

	set := info.parsedIncludes()

	if set[parsedIncludesLocal] == nil {
		set[parsedIncludesLocal] = r.moduleOutputDeps(info)
		info.attributes.parsedIncludes.put(info.id, set)
	}

	return set[parsedIncludesLocal], true
}

func (r *CodegenRegistry) lookupSplitAny(prefix VFS, suffixID STR, split splitKey) *GeneratedFileInfo {
	generation := r.splitGeneration

	if suffixID.cleanPath() {
		tail := split.tailOf(prefix)

		if generation = r.splitGens[splitBucket(tail)]; generation == 0 {
			return nil
		}

		if !r.splitTails.has(splitTailBit(tail, r.prefixDepth(prefix)+split.depth)) {
			return nil
		}
	}

	key := splitMix64(uint32(prefix.rel()), uint32(suffixID))

	if r.bySplit != nil {
		if cached := r.bySplit.get(key); cached != nil {
			if cached.slot != 0 {
				return *unsafeAt(r.byRel.vals.s, uint64(cached.slot))
			}

			if cached.generation == generation {
				return nil
			}
		}
	}

	prefixRel := prefix.relString()
	rel := suffixID

	if prefixRel != "" {
		rel = internedV(prefixRel, "/", suffixID.string())
	}

	var info *GeneratedFileInfo

	if rel != 0 {
		info, _ = r.byRel.get(rel)
	}

	if (info == nil || info.InputsOnly) && suffixID != strEmpty && !suffixID.cleanPath() {
		joined := suffixID.string()

		if prefixRel != "" {
			joined = prefixRel + "/" + joined
		}

		if normalized := interned(cleanRel(joined)); normalized != 0 {
			if alt, _ := r.byRel.get(normalized); alt != nil && (info == nil || !alt.InputsOnly) {
				info = alt
			}
		}
	}

	if r.bySplit == nil {
		r.bySplit = newIntMap[splitLookup](1 << 15)
	}

	var slot uint32

	if info != nil {
		slot = r.byRel.idx.get(uint32(info.OutputPath.rel()))
	}

	r.bySplit.put(key, splitLookup{slot: slot, generation: generation})

	return info
}

func (r *CodegenRegistry) mustInfo(path VFS) *GeneratedFileInfo {
	info := r.lookup(path)

	assert(info != nil, "CodegenRegistry: unregistered path")

	return info
}

func (r *CodegenRegistry) generatorRefsFor(closure Closure) []NodeRef {
	refs := nodeRefScratches.get()

	closure.each(func(path VFS) {
		if info := r.lookup(path); info != nil {
			refs = append(refs, info.GeneratorRefs...)
		}
	})

	var result []NodeRef

	if len(refs) > 0 {
		result = r.na.uniqueRefs(refs)
	}

	nodeRefScratches.put(refs)

	return result
}

func (r *CodegenRegistry) buildParsedFor(out VFS) ParsedIncludeSet {
	if info := r.use(out); info != nil {
		return info.parsedIncludes()
	}

	return ParsedIncludeSet{}
}

func (r *CodegenRegistry) moduleSourceInputs(chain ownerChain, owner VFS, suffix string) []VFS {
	var inputs []VFS
	var slots []uint32

	for i := chain.head; i != 0; i = r.ownerSlots[i-1].next {
		slots = append(slots, r.ownerSlots[i-1].slot)
	}

	slices.Sort(slots)

	slots = slices.Compact(slots)

	for _, slot := range slots {
		info := r.byRel.vals.s[slot]

		if info == nil || info.OwnerModule != owner || info.PrimaryInput == 0 {
			continue
		}

		if strings.HasSuffix(info.PrimaryInput.relString(), suffix) && !slices.Contains(inputs, info.PrimaryInput) {
			inputs = append(inputs, info.PrimaryInput)
		}
	}

	return inputs
}

func (info *GeneratedFileInfo) providesSourceInclude(source VFS, d IncludeDirective) bool {
	return info != nil && info.SourcePath == source && info.providesOutputInclude(d)
}

func (info *GeneratedFileInfo) providesOutputInclude(d IncludeDirective) bool {
	if d.kind != includeQuoted || d.target.vfs() != 0 {
		return false
	}

	rel := normalisePath(pathDir(info.OutputPath.relString()) + "/" + d.target.string())

	for _, entry := range info.parsedIncludes().bucket(parsedIncludesLocal) {
		if v := entry.target.vfs(); v.isBuild() && v.relString() == rel {
			return true
		}
	}

	return false
}
