package main

var tarjans TarjanPool

type TarjanScratch struct {
	slots map[VFS]int
	nodes []tarjanNode
}

type tarjanNode struct {
	index   int32
	low     int32
	onStack bool
	emitted bool
}

type TarjanCtx struct {
	scratch            TarjanScratch
	stack              []VFS
	next               int32
	closure            IdSet
	g                  *ScanCtx
	hits               uint64
	visitV             VFS
	emitIncomplete     bool
	emitHasDiagnostics bool
	childFn            func(VFS)
}

func (t *TarjanScratch) reset(uint32) {
	if t.slots == nil {
		t.slots = make(map[VFS]int, 512)
	} else {
		clear(t.slots)
	}

	t.nodes = t.nodes[:0]
}

func (t *TarjanScratch) visited(v VFS) bool {
	_, ok := t.slots[v]

	return ok
}

func (t *TarjanScratch) discover(v VFS, idx int32) {
	t.slots[v] = len(t.nodes)
	t.nodes = append(t.nodes, tarjanNode{index: idx, low: idx, onStack: true})
}

func (t *TarjanScratch) onStackHas(v VFS) bool {
	i, ok := t.slots[v]

	return ok && t.nodes[i].onStack
}

func (t *TarjanScratch) lowOf(v VFS) int32 {
	return t.nodes[t.slots[v]].low
}

func (t *TarjanScratch) indexOf(v VFS) int32 {
	return t.nodes[t.slots[v]].index
}

func (t *TarjanScratch) setLow(v VFS, x int32) {
	t.nodes[t.slots[v]].low = x
}

func (t *TarjanScratch) setOnStack(v VFS, b bool) {
	t.nodes[t.slots[v]].onStack = b
}

type TarjanPool struct {
	free []*TarjanCtx
}

func (p *TarjanPool) get() *TarjanCtx {
	if n := len(p.free); n > 0 {
		tc := p.free[n-1]

		p.free = p.free[:n-1]

		return tc
	}

	return &TarjanCtx{}
}

func (p *TarjanPool) put(tc *TarjanCtx) {
	p.free = append(p.free, tc)
}

func (tc *TarjanCtx) runSCC(g *ScanCtx, root VFS) uint64 {
	tc.scratch.reset(vfsBound())
	tc.stack = tc.stack[:0]
	tc.next = 0
	tc.g = g
	tc.hits = 0

	if tc.childFn == nil {
		tc.childFn = tc.visitChild
	}

	tc.strongconnect(root)
	tc.g = nil

	return tc.hits
}

func (tc *TarjanCtx) visitChild(w VFS) {
	if _, cached := tc.g.cachedWindow(w); cached {
		tc.hits++

		return
	}

	v := tc.visitV

	if !tc.scratch.visited(w) {
		tc.strongconnect(w)

		tc.visitV = v

		if tc.scratch.lowOf(w) < tc.scratch.lowOf(v) {
			tc.scratch.setLow(v, tc.scratch.lowOf(w))
		}
	} else if tc.scratch.onStackHas(w) && tc.scratch.indexOf(w) < tc.scratch.lowOf(v) {
		tc.scratch.setLow(v, tc.scratch.indexOf(w))
	}
}

func (tc *TarjanCtx) spliceChild(ch VFS) {
	if tc.scratch.onStackHas(ch) {
		tc.emitMember(ch)

		return
	}

	cl, _ := tc.g.scanner.closure(ch)
	tc.emitIncomplete = tc.emitIncomplete || cl.incomplete
	if tc.closure.has(ch) {
		return
	}

	tc.emitHasDiagnostics = tc.emitHasDiagnostics || cl.hasDiagnostics
	tc.g.spliceClosure(cl)

	if main := tc.g.opaqueMainOut(ch); main != 0 {
		tc.g.scanner.buckets.spliceOne(&tc.closure, main)
	}
}

func (tc *TarjanCtx) emitMember(v VFS) {
	entry := &tc.scratch.nodes[tc.scratch.slots[v]]
	if entry.emitted {
		return
	}
	entry.emitted = true

	scanner := tc.g.scanner
	buckets := scanner.buckets
	children, _ := scanner.codegen.files.get1(v)
	tc.emitIncomplete = tc.emitIncomplete || children.Deferred
	tc.emitHasDiagnostics = tc.emitHasDiagnostics || children.Diagnostics != nil
	buckets.spliceOne(&tc.closure, v)

	for _, input := range tc.g.opaqueInputs(v) {
		buckets.spliceOne(&tc.closure, input)
	}

	// A loop has one included-input list. Members enter it on first
	// visit, and edges leaving the loop append their completed lists
	// before the visitor continues to the next edge.
	for _, child := range children.Paths {
		tc.spliceChild(child)
	}

	if main := tc.g.mainOut(v); main != 0 {
		buckets.spliceOne(&tc.closure, main)
	}
}

func (tc *TarjanCtx) emitMembers(members []VFS) {
	self := members[0]
	buckets := tc.g.scanner.buckets
	tc.closure.reset(vfsBound())
	tc.closure.add(self)
	buckets.resetScratch(self)
	tc.emitIncomplete = false
	tc.emitHasDiagnostics = false
	tc.emitMember(self)

	cl := buckets.storeScratch(self)
	cl.incomplete = !tc.g.readOnly && tc.emitIncomplete
	cl.hasDiagnostics = tc.emitHasDiagnostics
	tc.g.storeLoopClosure(members, cl)
}

func (tc *TarjanCtx) sccStart() int {
	v := tc.visitV
	sccStart := len(tc.stack) - 1

	for tc.stack[sccStart] != v {
		sccStart--
	}

	return sccStart
}

func (tc *TarjanCtx) strongconnect(v VFS) {
	tc.next++
	tc.scratch.discover(v, tc.next)
	tc.stack = append(tc.stack, v)
	tc.visitV = v

	tc.g.forEachResolvedChildID(v, tc.childFn)

	if tc.scratch.lowOf(v) != tc.scratch.indexOf(v) {
		return
	}

	sccStart := tc.sccStart()
	members := tc.stack[sccStart:]

	tc.emitMembers(members)

	for _, u := range members {
		tc.scratch.setOnStack(u, false)
	}

	tc.stack = tc.stack[:sccStart]
}
