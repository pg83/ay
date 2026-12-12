package main

import (
	"fmt"
	"slices"
	"strings"
)

const (
	peerRequested PeerRequest = 1 << (36 + iota)
	peerGo
	peerOptional
	peerExplicit
)

func genRequestedPeer(ctx *GenCtx, request ModuleInstance) *ModuleEmitResult {
	if entry, ok := ctx.memoEntry(request); ok {
		if entry.result == nil {
			return nil
		}

		if entry.resolved == 0 {
			if request.Demand != demandNone {
				ctx.consumeModuleWarnings(entry.result)
			} else if ctx.warningSink != nil && entry.result.deferredWarnings != nil {
				ctx.warningSink.dependencies = append(ctx.warningSink.dependencies, entry.result.deferredWarnings)
			}

			return entry.result
		}

		peer := request

		peer.Peer, peer.PeerFrom, peer.PeerTags = 0, 0, 0
		peer.Kind = ModuleKind(entry.resolved >> 8 & 15)
		peer.Language = Language(entry.resolved >> 1 & 15)
		peer.Demand = ModuleDemand(entry.resolved & variantDemandMask >> variantDemandShift)
		peer.Alt = uint8(entry.resolved >> 12 & maxSubmoduleAlt)

		if entry.resolved&variantPIC != 0 {
			peer.Platform = peer.Platform.pic()
		}

		return genModule(ctx, peer)
	}

	if request.Peer&peerOptional != 0 && !peerYaMakeExists(ctx.fs, request.Path) {
		ctx.memoPut(request, nil)

		return nil
	}

	var declaration *ModuleStmt

	entered := request

	entered.Peer, entered.PeerFrom, entered.PeerTags = 0, 0, 0

	exc := try(func() {
		declaration = ctx.declaredModule(entered)
	})

	if exc != nil {
		if request.Demand != demandNone && !ctx.keepGoing && ctx.emit.deferPublication == 0 {
			throw(exc)
		}

		warning := Warn{Kind: WarnModuleFailed, Message: fmt.Sprintf("%s: %s", request.Path.relString(), exc.Error())}
		result := &ModuleEmitResult{missingMakefile: !ctx.fs.isFileID(request.Path.rel(), strYaMake)}

		if request.Demand == demandNone || ctx.emit.deferPublication > 0 {
			result.deferredWarnings = &moduleWarnings{own: []Warn{warning}}

			if ctx.warningSink != nil {
				ctx.warningSink.dependencies = append(ctx.warningSink.dependencies, result.deferredWarnings)
			}
		} else {
			ctx.onWarn(warning)
		}

		ctx.memoPut(request, result)

		return result
	}

	peer, result := ctx.resolvePeerInstance(request, declaration)

	if result == nil {
		ctx.memoPut(request, nil)

		return nil
	}

	ctx.memoPutResolved(request, result, ctx.instanceVariant(peer))

	return result
}

type PeerRequest uint64

func makePeerRequest(d *ModuleData) PeerRequest {
	r := peerRequested

	if d.moduleStmt != nil && isGoModuleType(d.moduleStmt.Name) {
		r |= peerGo
	}

	return r
}

func consumerPeerTags(d *ModuleData, env Environment) STR {
	if d.confModule == nil {
		return 0
	}

	bound, raw := env.s.lookup(envPeerdirTags)

	if bound == envAbsent {
		return internBytes(nil)
	}

	env.recordResourceUse(envPeerdirTags)

	key := expansionKey(uint32(raw), expansionPeerTags|uint32(bound)<<4)

	if words, ok := expansionMemo.find(key, env); ok {
		return words[0].str()
	}

	text := raw.string()

	if bound == envVFS {
		text = VFS(uint32(raw)).string()
	}

	var buf [256]byte

	joined := buf[:0]

	for f := range strings.FieldsSeq(env.expandVariableView(text)) {
		if len(joined) != 0 {
			joined = append(joined, ' ')
		}

		joined = append(joined, f...)
	}

	tags := internBytes(joined)

	expansionMemo.end(key, tags.any())

	return tags
}

func (ctx *GenCtx) resolvePeerInstance(request ModuleInstance, declaration *ModuleStmt) (ModuleInstance, *ModuleEmitResult) {
	peer, rules := request, request.Peer

	peer.Peer, peer.PeerFrom, peer.PeerTags = 0, 0, 0

	var name TOK

	if declaration != nil {
		name = declaration.Name
	}

	if request.PeerTags != 0 {
		if result, selected := ctx.selectPeerVariant(&peer, request, declaration); selected {
			return peer, result
		}
	}

	if peer.Language == LangPy2 && !hasPy2Variant(name) {
		peer.Language = LangCPP
	}

	peer = ctx.finishPeerInstance(peer, rules, name)

	return peer, genModule(ctx, peer)
}

func (ctx *GenCtx) finishPeerInstance(peer ModuleInstance, rules PeerRequest, name TOK) ModuleInstance {
	if rules&peerGo != 0 && peer.Demand == demandNone && (peer.Language == LangGo || isGoModuleType(name)) {
		peer.Demand = demandSelf
	}

	if name == tokGoDll {
		peer.Platform = peer.Platform.pic()
	}

	if peer.Demand == demandNone && ctx.roots[peer] {
		peer.Demand = ctx.rootDemand
	}

	if rules&peerGo != 0 && name == tokRosLibrary && peer.Language == LangGo {
		cpp := peer

		cpp.Language, cpp.Demand = LangCPP, demandNone
		genModule(ctx, cpp)
	}

	return peer
}

func (ctx *GenCtx) selectPeerVariant(peer *ModuleInstance, request ModuleInstance, declaration *ModuleStmt) (*ModuleEmitResult, bool) {
	if declaration == nil {
		return nil, false
	}

	owner := multimoduleOwner(declaration)
	shapes := peer.Platform.conf.submoduleShapes(owner)

	if shapes == nil {
		return nil, false
	}

	tags := ctx.peerTagSet(request.PeerTags)

	for _, variant := range peer.Platform.conf.peerVariants(owner) {
		if !slices.Contains(tags, variant.tag) {
			continue
		}

		shape, ok := shapes[variant.sub]

		if !ok {
			throwFmt("gen: %s: PEERDIR to %s selects %s of %s, which ay does not model", request.PeerFrom.relString(), peer.Path.relString(), variant.sub.string(), owner.string())
		}

		candidate := *peer

		candidate.Kind, candidate.Language, candidate.Alt = shape.kind, shape.language, shape.alt
		candidate = ctx.finishPeerInstance(candidate, request.Peer, declaration.Name)

		result := genModule(ctx, candidate)

		if result.excluded {
			continue
		}

		*peer = candidate

		return result, true
	}

	return nil, true
}

func (ctx *GenCtx) peerTagSet(tags STR) []STR {
	if set, ok := ctx.peerTagSets[tags]; ok {
		return set
	}

	var set []STR

	for tag := range strings.FieldsSeq(tags.string()) {
		set = append(set, internStr(tag))
	}

	if ctx.peerTagSets == nil {
		ctx.peerTagSets = map[STR][]STR{}
	}

	ctx.peerTagSets[tags] = set

	return set
}

// TModule::ImportPeerdirTags (devtools/ymake/module_state.cpp) and the peer search of
// TUpdIter (devtools/ymake/add_iter.cpp): an explicit PEERDIR from a module with a tag
// checks the tag of the peer in every directory (TMatchPeerRequest::CheckAll), not only in
// a multimodule one, whose variant the tags already select. The peer passes when its tag is
// one of PEERDIR_TAGS, the empty tag being __EMPTY__ there.
func (e *EmitContext) peerTagsAllow(env Environment, peer VFS, result *ModuleEmitResult) bool {
	consumerTag := env.string(envMODULE_TAG)

	if consumerTag == "" || e.instance.Platform.conf.portedShapes(multimoduleOwner(e.ctx.dirDeclaration(peer, e.instance.Platform))) != nil {
		return true
	}

	tags := consumerPeerTags(e.d, env)

	if tags == 0 || tags.string() == "" {
		return true
	}

	peerTag := result.ModuleTag

	for _, tag := range e.ctx.peerTagSet(tags) {
		if tag == peerTag || peerTag.string() == "" && tag.string() == "__EMPTY__" {
			return true
		}
	}

	return false
}
