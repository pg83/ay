package main

import (
	"slices"
	"strings"
	"unsafe"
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
// it (TModule::PassPeers, devtools/ymake/module_state.h) and, when it does, its direct peers.
type PeerReach struct {
	pass  bool
	peers []peerReachEdge
	// The owners of the generated files the module includes that its own check found among
	// its UniqPeers: a module it passes its peers to reaches them too.
	owners []VFS
	walk   uint32
	// The directory the last check queued the module under.
	walkDir VFS
}

type peerReachEdge struct {
	dir    VFS
	result *ModuleEmitResult
}

// TModule::PassPeers: $PASS_PEERS when the module sets it, else a Bundle or a static library
// (a Library node that does not build from its peers) passes them.
// Kept only when ChkPeers is reported, the one check that reads it.
func (e *EmitContext) peerReach(resolved []ResolvedPeer, owners []VFS) *PeerReach {
	if !chkPeersReported {
		return nil
	}

	env := Environment{s: &e.frame.ifEnv}
	reach := &PeerReach{}

	if kind, _ := env.s.lookup(envPassPeers); kind != envAbsent {
		reach.pass = utilIsTrue(env.string(envPassPeers))
	} else if conf, module := e.d.conf, e.d.confModule; conf != nil && module != nil {
		nodeType := conf.moduleProperty(module, "NODE_TYPE")
		reach.pass = nodeType == "Bundle" || nodeType == "Library" && !conf.moduleUsesPeers(module)
	}

	if reach.pass {
		reach.owners = owners
		reach.peers = make([]peerReachEdge, 0, len(resolved))

		for _, peer := range resolved {
			reach.peers = append(reach.peers, peerReachEdge{dir: peer.path.source(), result: peer.result})
		}
	}

	return reach
}

// The owners among the given ones whose directory is not that of a UniqPeer of the module: the
// direct peers, and the peers of those that pass them (TTransitivePeersCollector::Collect),
// level by level until every owner is found. The owners found are moved behind the ones left.
func (e *EmitContext) unreachedOwners(resolved []ResolvedPeer, owners []VFS) []VFS {
	ctx := e.ctx

	ctx.chkPeersWalk++

	stamp := ctx.chkPeersWalk
	left := owners
	queue := ctx.chkPeersQueue[:0]

	defer func() { ctx.chkPeersQueue = queue[:0] }()

	reach := func(dir VFS) bool {
		if i := slices.Index(left, dir); i >= 0 {
			left[i], left[len(left)-1] = left[len(left)-1], left[i]
			left = left[:len(left)-1]
		}

		return len(left) == 0
	}

	// The UniqPeers of a peer that passes them are UniqPeers of the module, so the owners its
	// own check found among them are reached without walking them again.
	known := func(result *ModuleEmitResult) bool {
		if result == nil || result.peerReach == nil || !result.peerReach.pass {
			return false
		}

		for _, dir := range result.peerReach.owners {
			if reach(dir) {
				return true
			}
		}

		return false
	}

	// A peer is looked at once, however many of the peers reach it: it is marked when queued.
	queued := func(result *ModuleEmitResult, dir VFS) bool {
		if result == nil || result.peerReach == nil {
			return false
		}

		if r := result.peerReach; r.walk == stamp && r.walkDir == dir {
			return true
		}

		result.peerReach.walk, result.peerReach.walkDir = stamp, dir

		return false
	}

	for _, peer := range resolved {
		dir := peer.path.source()

		if queued(peer.result, dir) {
			continue
		}

		if reach(dir) || known(peer.result) {
			return nil
		}

		queue = append(queue, peer.result)
	}

	for i := 0; i < len(queue); i++ {
		result := queue[i]

		if result == nil || result.peerReach == nil || !result.peerReach.pass {
			continue
		}

		for _, edge := range result.peerReach.peers {
			if queued(edge.result, edge.dir) {
				continue
			}

			if reach(edge.dir) || known(edge.result) {
				return nil
			}

			queue = append(queue, edge.result)
		}
	}

	return left
}

// A bucket of an include closure by its interned elements, which many closures share.
type chkPeersBucketKey struct {
	data uintptr
	n    int
}

// The modules that generate the files of a bucket, taken once every file has its producer
// (a placeholder of the registry has none yet), and the last check that went through it.
type chkPeersBucketOwners struct {
	visit    uint32
	start, n uint32
	final    bool
}

// The modules that generate the files the include closures of the module reach, each bucket
// once.
func (e *EmitContext) eachClosureOwner(fn func(VFS)) {
	ctx := e.ctx

	ctx.chkPeersVisit++

	visit := ctx.chkPeersVisit

	if ctx.chkPeersBuckets == nil {
		ctx.chkPeersBuckets = map[chkPeersBucketKey]chkPeersBucketOwners{}
	}

	for _, closure := range e.includeClosures {
		if closure.self.isBuild() {
			if info := e.codegen.lookup(closure.self); info != nil {
				fn(info.OwnerModule)
			}
		}

		for _, bucket := range closure.bucketList() {
			e.eachBucketOwner(bucket, visit, fn)
		}
	}
}

func (e *EmitContext) eachBucketOwner(bucket []VFS, visit uint32, fn func(VFS)) {
	// A chunk holds files of one root (BucketCache.appendRuns, mergeRuns): only the files of
	// the build root are generated.
	if len(bucket) == 0 || !bucket[0].isBuild() {
		return
	}

	ctx := e.ctx

	{
		key := chkPeersBucketKey{data: uintptr(unsafe.Pointer(unsafe.SliceData(bucket))), n: len(bucket)}
		state := ctx.chkPeersBuckets[key]

		if state.visit == visit {
			return
		}

		state.visit = visit

		if !state.final {
			start := len(ctx.chkPeersOwners)
			final := true

			for _, v := range bucket {
				if !v.isBuild() {
					continue
				}

				info := e.codegen.lookup(v)

				if info == nil || info.InputsOnly {
					final = false

					continue
				}

				if !slices.Contains(ctx.chkPeersOwners[start:], info.OwnerModule) {
					ctx.chkPeersOwners = append(ctx.chkPeersOwners, info.OwnerModule)
				}
			}

			if !final {
				ctx.chkPeersBuckets[key] = state

				for _, owner := range ctx.chkPeersOwners[start:] {
					fn(owner)
				}

				ctx.chkPeersOwners = ctx.chkPeersOwners[:start]

				return
			}

			state.final, state.start, state.n = true, uint32(start), uint32(len(ctx.chkPeersOwners)-start)
		}

		ctx.chkPeersBuckets[key] = state

		for _, owner := range ctx.chkPeersOwners[state.start : state.start+state.n] {
			fn(owner)
		}
	}
}

// The module that generates a file, when it is not the module itself.
func (e *EmitContext) foreignOwner(v VFS) VFS {
	if info := e.codegen.lookup(v); info != nil && info.OwnerModule != e.instance.Path {
		return info.OwnerModule
	}

	return 0
}

// TMissedPeerDetectProc::Leave at the module node, for the include closures of the sources the
// module compiles. The owners found among the UniqPeers of the module are returned.
func (e *EmitContext) checkMissingPeerdirs(resolved []ResolvedPeer) []VFS {
	if !chkPeersReported || e.d.dontResolveIncludes || len(e.includeClosures) == 0 {
		return nil
	}

	var owners []VFS

	e.eachClosureOwner(func(owner VFS) {
		if owner != 0 && owner != e.instance.Path && !slices.Contains(owners, owner) {
			owners = append(owners, owner)
		}
	})

	unreached := e.unreachedOwners(resolved, owners)
	reached := owners[len(unreached):]

	if len(unreached) == 0 {
		return reached
	}

	var used []VFS

	seen := map[VFS]bool{}

	consider := func(v VFS) {
		if !seen[v] && slices.Contains(unreached, e.foreignOwner(v)) {
			seen[v] = true
			used = append(used, v)
		}
	}

	for _, closure := range e.includeClosures {
		if closure.self.isBuild() {
			consider(closure.self)
		}

		closure.each(func(v VFS) {
			if v.isBuild() {
				consider(v)
			}
		})
	}

	slices.SortFunc(used, func(a, b VFS) int { return strings.Compare(a.relString(), b.relString()) })

	reported := map[VFS]bool{}

	for _, file := range used {
		owner := e.foreignOwner(file)

		if reported[owner] {
			continue
		}

		reported[owner] = true

		e.ctx.onWarn(Warn{
			Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()),
			Error: "used a file [[imp]]" + ymakeVFS(file) + "[[rst]] belonging to modules ([[imp]]" + e.ctx.ownerModuleTarget(owner, e.instance.Platform) +
				"[[rst]]) which are not reachable by [[alt1]]PEERDIR[[rst]]",
		})
	}

	return reached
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
