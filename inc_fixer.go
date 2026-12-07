package main

import "slices"

const (
	fixIncludes includeFixKind = iota
	fixIncludedSources
	fixInputLoop
	fixProducer
	fixBuildFromSources
	fixSearchIncludes
)

type FixID uint32

type includeFixKind uint8

type includeFix struct {
	scanner *IncludeScanner
	file    VFS
	kind    includeFixKind
	pending *PendingEmit
	search  *searchInputFix
	inputs  []VFS
	refs    []NodeRef
}

type searchInputFix struct {
	roots []VFS
	peers []FixID
}

type IncludeFixer struct {
	entries Vec[includeFix]
	ids     *BumpAllocator[FixID]
}

func newIncludeFixer() *IncludeFixer {
	ids := newBumpAllocator[FixID]()

	ids.markStrict()

	return &IncludeFixer{ids: ids}
}

func (s *IncludeScanner) includeFix(file VFS, kind includeFixKind) FixID {
	f := s.fixer

	for i := range f.entries.s {
		entry := &f.entries.s[i]

		if entry.scanner == s && entry.file == file && entry.kind == kind {
			return FixID(i + 1)
		}
	}

	f.entries.pushBack(includeFix{scanner: s, file: file, kind: kind})

	return FixID(f.entries.len())
}

func (s *IncludeScanner) addInputFix(node *Node, file VFS, kind includeFixKind) FixID {
	id := s.includeFix(file, kind)
	s.fixer.addNodeFix(node, id)
	return id
}

func (s *IncludeScanner) searchInputFix(roots []VFS, peers []FixID) FixID {
	if len(roots) == 0 {
		switch len(peers) {
		case 0:
			return 0
		case 1:
			return peers[0]
		}
	}

	f := s.fixer
	f.entries.pushBack(includeFix{scanner: s, kind: fixSearchIncludes, search: &searchInputFix{roots: roots, peers: peers}})
	return FixID(f.entries.len())
}

func (f *IncludeFixer) addNodeFix(node *Node, id FixID) {
	if fixes := node.inputFixes(); !slices.Contains(fixes, id) {
		n := len(fixes) + 1
		block := f.ids.alloc(n)[:n:n]

		copy(block, fixes)
		block[len(fixes)] = id
		f.ids.commit(len(block))
		node.extra().InputFixes = block[:len(block):len(block)]
	}
}

func (s *IncludeScanner) deferClosure(node *Node, cl Closure, kind includeFixKind) {
	if cl.incomplete {
		s.addInputFix(node, cl.self, kind)
	}
}

func (s *IncludeScanner) activateInclude(file VFS, selectProducer func(NodeRef)) {
	if s.fixVisited.has(uint32(file)) {
		return
	}

	entry, bound := s.codegen.files.get1(file)

	if bound && !entry.Deferred || file.isBuild() {
		s.fixVisited.add(uint32(file))
	}

	if file.isBuild() {
		if info := s.codegen.use(file); info != nil {
			selectProducer(info.ProducerRef)
		}

		entry = s.bindGeneratedIncludes(file)
	}

	for _, child := range entry.Paths {
		s.activateInclude(child, selectProducer)
	}
}

func (f *IncludeFixer) activate(id FixID, selectProducer func(NodeRef)) {
	entry := f.entries.s[id-1]

	if entry.pending != nil {
		f.entries.s[id-1].pending = nil
		entry.pending.fire()
	}

	s := entry.scanner

	switch entry.kind {
	case fixIncludedSources, fixInputLoop, fixBuildFromSources, fixSearchIncludes:
	default:
		s.activateInclude(entry.file, selectProducer)
	}
}

func (f *IncludeFixer) resolve(entry *includeFix, na *NodeArenas) {
	s := entry.scanner
	inputs := vfsScratches.get()
	refs := nodeRefScratches.get()

	add := func(file VFS) {
		inputs = append(inputs, file)

		if file.isBuild() {
			if info := s.codegen.lookup(file); info != nil {
				refs = append(refs, info.ProducerRef)
			}
		}
	}

	switch entry.kind {
	case fixIncludes:
		if entry.file.isBuild() {
			if info := s.codegen.lookup(entry.file); info != nil {
				refs = append(refs, info.ProducerRef)
			}
		}

		for _, bucket := range s.establishedClosure(entry.file).bucketList() {
			for _, file := range bucket {
				add(file)
			}
		}
	case fixIncludedSources, fixInputLoop, fixBuildFromSources:
		if info := s.codegen.lookup(entry.file); info != nil {
			var roots []VFS

			if entry.kind == fixInputLoop {
				inputs = append(inputs, info.inputLoopSources()...)
			}

			if entry.kind == fixBuildFromSources {
				if deps := info.buildFromDeps(); deps != nil {
					roots = deps.TemplateRoots
				}
			} else if included := info.includedInputs(); included != nil {
				roots = included.Roots
			}

			for _, root := range roots {
				s.establishedClosure(root).each(func(file VFS) {
					if file.isSource() {
						inputs = append(inputs, file)
					}
				})
			}
		}
	}

	entry.inputs = na.vfsList(inputs...)
	entry.refs = na.uniqueRefs(refs)
	vfsScratches.put(inputs)
	nodeRefScratches.put(refs)
}

func (f *IncludeFixer) resolveSearch(entry *includeFix, na *NodeArenas) {
	search := entry.search
	if search == nil {
		return
	}

	scanner := entry.scanner
	inputs := vfsScratches.get()
	refs := nodeRefScratches.get()

	if len(search.roots) > 0 {
		// Follow the include edges that configuration has bound. Resolving
		// new paths here would visit Search-only files outside FindLostIncludes.
		paths := scanner.collectSearchIncludes(search.roots, nil, vfsScratches.get())
		for _, path := range paths {
			info := scanner.codegen.lookup(path)
			inputs = append(inputs, path)
			if main := info.ProducerMainOut; main != 0 && main != path {
				inputs = append(inputs, main)
			}
			refs = append(refs, info.ProducerRef)
		}
		vfsScratches.put(paths)
	}

	for _, id := range search.peers {
		peer := &f.entries.s[id-1]
		f.resolveSearch(peer, na)
		inputs = append(inputs, peer.inputs...)
		refs = append(refs, peer.refs...)
	}

	entry.inputs = na.dedupClosure(inputs)
	entry.refs = na.uniqueRefs(refs)
	entry.search = nil
	vfsScratches.put(inputs)
	nodeRefScratches.put(refs)
}

func (kind includeFixKind) buildFrom() bool {
	return kind == fixBuildFromSources || kind == fixSearchIncludes
}

func (f *IncludeFixer) finish(e *StreamingEmitter) {
	for i := range f.entries.s {
		entry := &f.entries.s[i]
		if entry.kind != fixSearchIncludes {
			f.resolve(entry, e.na)
		}
	}

	for _, node := range e.nodes.s {
		if node == nil || len(node.inputFixes()) == 0 || !e.exportEligible.has(uint32(node.Ref)) {
			continue
		}

		n := 0
		var inputGroups [4][]VFS
		var refGroups [4][]NodeRef
		buildFrom, refs := inputGroups[:0], refGroups[:0]

		for _, id := range node.inputFixes() {
			entry := &f.entries.s[id-1]

			if entry.kind == fixSearchIncludes {
				f.resolveSearch(entry, e.na)
			}
			if entry.kind.buildFrom() {
				if len(entry.inputs) != 0 {
					buildFrom = append(buildFrom, entry.inputs)
				}
			} else {
				n += len(entry.inputs)
			}
			if len(entry.refs) != 0 {
				refs = append(refs, entry.refs)
			}
		}

		if n > 0 {
			extra := e.na.vfs.alloc(n)
			k := 0

			for _, id := range node.inputFixes() {
				if entry := &f.entries.s[id-1]; !entry.kind.buildFrom() {
					k += copy(extra[k:], entry.inputs)
				}
			}

			e.na.vfs.commit(k)
			node.Inputs = appendInputChunks(e.na, node.Inputs, e.na.inputList(extra[:k:k]))
		}
		if len(buildFrom) > 0 {
			dedupers.with(func(seen *DeDuper) {
				for _, chunk := range node.Inputs {
					for _, input := range chunk {
						seen.addStable(input.strID())
					}
				}
				added := vfsScratches.get()
				for _, chunk := range buildFrom {
					for _, input := range chunk {
						if seen.addStable(input.strID()) {
							added = append(added, input)
						}
					}
				}
				if len(added) > 0 {
					node.Inputs = appendInputChunks(e.na, node.Inputs, e.na.inputList(e.na.vfsList(added...)))
				}
				vfsScratches.put(added)
			})
		}

		if len(refs) > 0 {
			appendResolvedRefs(e.na, node, refs)
		}
	}
}

func appendResolvedRefs(na *NodeArenas, node *Node, refs [][]NodeRef) {
	added := nodeRefScratches.get()
	base := node.DepRefs
	seen := dedupers.get()

	for i, old := range base {
		if !seen.addStable(old.strID()) {
			base = base[:i]
			for _, rest := range node.DepRefs[i+1:] {
				if seen.addStable(rest.strID()) {
					added = append(added, rest)
				}
			}
			break
		}
	}
	for _, group := range refs {
		for _, ref := range group {
			if ref != node.Ref && seen.addStable(ref.strID()) {
				added = append(added, ref)
			}
		}
	}
	dedupers.put(seen)

	if len(added) != 0 || len(base) != len(node.DepRefs) {
		node.DepRefs = na.refsJoined(base, added)
	}
	nodeRefScratches.put(added)
}
