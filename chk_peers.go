package main

import (
	"slices"
	"strings"
)

// TYMake::FindMissingPeerdirs (devtools/ymake/node_printer.cpp) checks every module of the
// graph that resolves includes: a file another module generates that the module uses through
// the includes of its sources must belong to a module the module reaches by PEERDIR, or the
// configuration fails with ChkPeers. TDirAssignPeerdirProc gives a generated file the modules
// it belongs to (the module whose command outputs it), TMissedPeerDetectProc collects them over
// the include closures, and at the module node a group of them is resolved when one of its
// modules is the module itself or one of its peers (TModuleRestorer::GetPeers, the UniqPeers
// TTransitivePeersCollector of devtools/ymake/module_restorer.cpp gathers), or lives in the
// directory of the module or of a peer (CheckByDirectories). ay keeps the directory of the
// module that registers a generated file, which is what CheckByDirectories compares.

// What TModule keeps for its UniqPeers: whether the module passes its peers to those that peer
// it (TModule::PassPeers, devtools/ymake/module_state.cpp) and its direct peers.
type PeerReach struct {
	pass  bool
	peers []peerReachEdge
}

type peerReachEdge struct {
	dir    VFS
	result *ModuleEmitResult
}

// TModule::PassPeers: $PASS_PEERS when the module sets it, else a Bundle or a static library
// (a Library node that does not build from its peers) passes them.
// Kept only when ChkPeers is reported, the one check that reads it.
func (e *EmitContext) peerReach(resolved []ResolvedPeer) *PeerReach {
	if !chkPeersReported {
		return nil
	}

	env := Environment{s: &e.frame.ifEnv}
	reach := &PeerReach{peers: make([]peerReachEdge, 0, len(resolved))}

	if kind, _ := env.s.lookup(envPassPeers); kind != envAbsent {
		reach.pass = utilIsTrue(env.string(envPassPeers))
	} else if conf, module := e.d.conf, e.d.confModule; conf != nil && module != nil {
		nodeType := conf.moduleProperty(module, "NODE_TYPE")
		reach.pass = nodeType == "Bundle" || nodeType == "Library" && !conf.moduleUsesPeers(module)
	}

	for _, peer := range resolved {
		reach.peers = append(reach.peers, peerReachEdge{dir: peer.path.source(), result: peer.result})
	}

	return reach
}

// The directories of the module and of its UniqPeers: the direct peers, and the peers of those
// that pass them (TTransitivePeersCollector::Collect).
func (e *EmitContext) peerReachDirs(resolved []ResolvedPeer) map[VFS]bool {
	dirs := map[VFS]bool{e.instance.Path: true}
	seen := map[*ModuleEmitResult]bool{}

	var walk func(edges []peerReachEdge)

	walk = func(edges []peerReachEdge) {
		for _, edge := range edges {
			dirs[edge.dir] = true

			if r := edge.result; r != nil && !seen[r] {
				seen[r] = true

				if r.peerReach != nil && r.peerReach.pass {
					walk(r.peerReach.peers)
				}
			}
		}
	}

	walk(e.peerReach(resolved).peers)

	return dirs
}

// The generated files of a bucket of an include closure, which many closures share.
func (ctx *GenCtx) generatedClosureMembers(bucket []VFS) []VFS {
	key := chkPeersBucketKey{first: &bucket[0], n: len(bucket)}

	if members, ok := ctx.chkPeersBuckets[key]; ok {
		return members
	}

	var members []VFS

	for _, v := range bucket {
		if v.isBuild() {
			members = append(members, v)
		}
	}

	if ctx.chkPeersBuckets == nil {
		ctx.chkPeersBuckets = map[chkPeersBucketKey][]VFS{}
	}

	ctx.chkPeersBuckets[key] = members

	return members
}

type chkPeersBucketKey struct {
	first *VFS
	n     int
}

// TMissedPeerDetectProc::Leave at the module node, for the include closures of the sources the
// module compiles.
func (e *EmitContext) checkMissingPeerdirs(resolved []ResolvedPeer) {
	if !chkPeersReported || e.d.dontResolveIncludes || len(e.includeClosures) == 0 {
		return
	}

	var used []VFS

	seen := map[VFS]bool{}

	consider := func(v VFS) {
		if seen[v] {
			return
		}

		seen[v] = true

		if info := e.codegen.lookup(v); info != nil && info.OwnerModule != 0 && info.OwnerModule != e.instance.Path {
			used = append(used, v)
		}
	}

	for _, closure := range e.includeClosures {
		if closure.self.isBuild() {
			consider(closure.self)
		}

		for _, bucket := range closure.bucketList() {
			if len(bucket) == 0 {
				continue
			}

			for _, v := range e.ctx.generatedClosureMembers(bucket) {
				consider(v)
			}
		}
	}

	if len(used) == 0 {
		return
	}

	dirs := e.peerReachDirs(resolved)

	slices.SortFunc(used, func(a, b VFS) int { return strings.Compare(a.relString(), b.relString()) })

	reported := map[VFS]bool{}

	for _, file := range used {
		owner := e.codegen.lookup(file).OwnerModule

		if dirs[owner] || reported[owner] {
			continue
		}

		reported[owner] = true

		e.ctx.onWarn(Warn{
			Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()),
			Error: "used a file [[imp]]" + ymakeVFS(file) + "[[rst]] belonging to modules ([[imp]]" + e.ctx.ownerModuleTarget(owner, e.instance.Platform) +
				"[[rst]]) which are not reachable by [[alt1]]PEERDIR[[rst]]",
		})
	}
}

// The main output of the module of a directory, as ToTargetStringBuf names a module node, or the
// directory when ay has not generated it.
func (ctx *GenCtx) ownerModuleTarget(dir VFS, platform *Platform) string {
	declaration := ctx.dirDeclaration(dir, platform)
	instance := ctx.rootInstanceForDeclarationVFS(dir, demandNone, declaration)

	instance.Platform = platform

	if result := ctx.memoGet(instance); result != nil {
		if output := moduleOutputPath(result); output != 0 {
			return ymakeVFS(output)
		}
	}

	return ymakeVFS(dir.rel().build())
}
