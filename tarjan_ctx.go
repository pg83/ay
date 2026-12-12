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
}

type TarjanCtx struct {
	scratch            TarjanScratch
	stack              []VFS
	next               int32
	closure            IdSet
	g                  ClosureSink
	hits               uint64
	visitV             VFS
	emitK              int
	emitHasDiagnostics bool
	emitBuf            []VFS
	childFn            func(VFS)
	emitFn             func([]VFS) (int, bool)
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

type ClosureSink interface {
	forEachChild(v VFS, fn func(VFS))
	opaqueInputs(v VFS) []VFS

	mainOut(v VFS) VFS

	opaqueMainOut(v VFS) VFS

	cachedWindow(v VFS) (window Closure, cached bool)

	emitClosure(members []VFS, fill func(block []VFS) (int, bool))

	hasOwnDiagnostics(v VFS) bool

	windowSubsumed(v VFS) bool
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

func (tc *TarjanCtx) runSCC(g ClosureSink, root VFS) uint64 {
	tc.scratch.reset(vfsBound())
	tc.stack = tc.stack[:0]
	tc.next = 0
	tc.g = g
	tc.hits = 0

	if tc.childFn == nil {
		tc.childFn = tc.visitChild
		tc.emitFn = tc.emitMembers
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
	} else if tc.scratch.indexOf(w) < tc.scratch.lowOf(v) {
		tc.scratch.setLow(v, tc.scratch.indexOf(w))
	}
}

func (tc *TarjanCtx) spliceChild(ch VFS) {
	if tc.scratch.onStackHas(ch) {
		return
	}

	if tc.g.windowSubsumed(ch) {
		return
	}

	cl, _ := tc.g.cachedWindow(ch)

	tc.emitHasDiagnostics = tc.emitHasDiagnostics || cl.hasDiagnostics
	tc.emitK = cl.spliceInto(&tc.closure, tc.emitBuf, tc.emitK)

	if main := tc.g.opaqueMainOut(ch); main != 0 {
		tc.emitK = tc.closure.spliceOne(main, tc.emitBuf, tc.emitK)
	}
}

// The list of an include loop is the one TJSONVisitor (devtools/ymake/json_visitor.cpp) gathers
// from the file of the loop the walk enters first: the files in the order the walk visits
// them, each file of the loop followed by the lists of the files out of it that it includes.
func (tc *TarjanCtx) emitMembers(block []VFS) (int, bool) {
	members := tc.emitMembersSlice()

	tc.emitHasDiagnostics = false

	for _, u := range members {
		tc.emitHasDiagnostics = tc.emitHasDiagnostics || tc.g.hasOwnDiagnostics(u)
	}

	tc.emitBuf = block
	tc.emitK = 0
	tc.visitMember(members[0])
	tc.emitBuf = nil

	return tc.emitK, tc.emitHasDiagnostics
}

func (tc *TarjanCtx) visitMember(u VFS) {
	if tc.closure.has(u) {
		return
	}

	tc.emitK = tc.closure.spliceOne(u, tc.emitBuf, tc.emitK)

	for _, input := range tc.g.opaqueInputs(u) {
		tc.emitK = tc.closure.spliceOne(input, tc.emitBuf, tc.emitK)
	}

	tc.g.forEachChild(u, func(ch VFS) {
		switch {
		case ch == u:
		case tc.scratch.onStackHas(ch):
			tc.visitMember(ch)
		default:
			tc.spliceChild(ch)
		}
	})

	if main := tc.g.mainOut(u); main != 0 {
		tc.emitK = tc.closure.spliceOne(main, tc.emitBuf, tc.emitK)
	}
}

func (tc *TarjanCtx) emitMembersSlice() []VFS {
	return tc.stack[tc.sccStart():]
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

	tc.g.forEachChild(v, tc.childFn)

	if tc.scratch.lowOf(v) != tc.scratch.indexOf(v) {
		return
	}

	sccStart := tc.sccStart()
	members := tc.stack[sccStart:]

	tc.closure.reset(vfsBound())
	tc.g.emitClosure(members, tc.emitFn)

	for _, u := range members {
		tc.scratch.setOnStack(u, false)
	}

	tc.stack = tc.stack[:sccStart]
}
