package main

import (
	"bytes"
	"strconv"
)

var (
	mergeKeyPlatform Platform
	mergeKeyUIDField = []byte(`,"self_uid":`)
)

// mergeIdenticalNodes keeps one node of every group that renders the same but for its
// platform. The uid ymake gives a node hashes its command, inputs, outputs and the uids of its
// dependencies, not the configuration that rendered it (devtools/ymake/export_json.cpp
// ComputeSelfUID, ComputeFullUID), and ya keeps the first node of every uid when it strips the
// graph it merged from the no-PIC, PIC and tool configurations in that order
// (devtools/ya/cpp/graph/graph.cpp MergeGraphs, TGraph::Strip). A module that the host and an
// identical target platform both build renders its nodes once for each of them here.
func (g *Graph) mergeIdenticalNodes(all []*Node, rank func(*Platform) int) {
	var seen, repeated BitSet

	found := false

	for _, n := range g.Graph {
		out := uint32(n.Outputs[0])

		if seen.has(out) {
			repeated.add(out)

			found = true
		} else {
			seen.add(out)
		}
	}

	if !found {
		return
	}

	cache := newJSONWriteCache()
	keys := map[string]NodeRef{}
	class := map[NodeRef]NodeRef{}

	var (
		buf      []byte
		classify func(NodeRef) NodeRef
	)

	classifyRefs := func(refs []NodeRef) []NodeRef {
		out := make([]NodeRef, len(refs))

		for i, r := range refs {
			out[i] = classify(r)
		}

		return out
	}

	classify = func(ref NodeRef) NodeRef {
		n := all[ref]

		if !repeated.has(uint32(n.Outputs[0])) {
			return ref
		}

		if c, ok := class[ref]; ok {
			return c
		}

		key := *n
		key.Platform = &mergeKeyPlatform
		key.DepRefs = classifyRefs(n.DepRefs)
		key.ForeignDepRefs = classifyRefs(n.ForeignDepRefs)

		buf = appendNode(buf[:0], &key, g.fetchRefs, false, nil, cache)
		buf = strconv.AppendUint(buf[:bytes.LastIndex(buf, mergeKeyUIDField)], uint64(n.uidSalt()), 10)

		c, ok := keys[string(buf)]

		if !ok {
			c = ref
			keys[string(buf)] = ref
		}

		class[ref] = c

		return c
	}

	keepers := map[NodeRef]NodeRef{}

	for _, n := range g.Graph {
		if !repeated.has(uint32(n.Outputs[0])) {
			continue
		}

		c := classify(n.Ref)

		if k, ok := keepers[c]; !ok || rank(n.Platform) < rank(all[k].Platform) {
			keepers[c] = n.Ref
		}
	}

	alias := map[NodeRef]NodeRef{}

	for ref, c := range class {
		if k := keepers[c]; k != ref {
			alias[ref] = k
		}
	}

	if len(alias) == 0 {
		return
	}

	nodes := g.Graph[:0]

	for _, n := range g.Graph {
		if k, ok := alias[n.Ref]; ok {
			if g.moduleMain.has(uint32(n.Ref)) {
				g.moduleMain.add(uint32(k))
			}

			continue
		}

		deps, depsChanged := aliasRefs(n.DepRefs, alias)
		foreign, foreignChanged := aliasRefs(n.ForeignDepRefs, alias)

		if depsChanged || foreignChanged {
			merged := *n
			merged.DepRefs = deps
			merged.ForeignDepRefs = foreign
			n = &merged
		}

		nodes = append(nodes, n)
	}

	g.Graph = nodes

	if results, changed := aliasRefs(g.Result, alias); changed {
		g.Result = results
	}
}

func aliasRefs(refs []NodeRef, alias map[NodeRef]NodeRef) ([]NodeRef, bool) {
	changed := false

	for _, r := range refs {
		if _, ok := alias[r]; ok {
			changed = true

			break
		}
	}

	if !changed {
		return refs, false
	}

	out := make([]NodeRef, 0, len(refs))
	added := make(map[NodeRef]bool, len(refs))

	for _, r := range refs {
		if k, ok := alias[r]; ok {
			r = k
		}

		if !added[r] {
			added[r] = true
			out = append(out, r)
		}
	}

	return out, true
}
