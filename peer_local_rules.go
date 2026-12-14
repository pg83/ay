package main

import (
	"slices"
	"strings"
)

// A module-local peer rule of TAppliedPeersRules (devtools/ymake/peers_rules.cpp): the
// matcher of TPeersRules::GetLocalMatcher, the pattern anchored at the start of the
// directory (AnchorPattern) and built by IPathMatcher::Construct.
type peerLocalRule struct {
	pattern PeerPolicyPattern
	allow   bool
}

// TAppliedPeersRules::LoadLocalRules reads the "mode pattern" pairs that _PEERDIR_POLICY
// stores in PEERDIR_FROM_POLICY and _PEERDIR_TO_POLICY_OVERRIDE; TModule::
// SetupPeerdirRestrictions (devtools/ymake/module_state.cpp) installs them outside of
// OPENSOURCE only.
func loadPeerLocalRules(env Environment, variable ENV) []peerLocalRule {
	value := env.string(variable)

	if value == "" || env.bool(envOPENSOURCE) {
		return nil
	}

	words := strings.Fields(env.expand(value))

	var rules []peerLocalRule

	for i := 0; i+1 < len(words); i += 2 {
		rules = append(rules, peerLocalRule{pattern: peerPolicyPattern(words[i+1]), allow: words[i] == "ALLOW"})
	}

	return rules
}

// TModule::IsDirectPeerAllowed with TAppliedPeersRules::CheckDirectPeer: when the consumer
// has overrides, the provider has rules of its own or the configuration has fallback
// rules, a matching priority rule allows the edge (it was checked when the PEERDIR was
// added), then the first consumer override matching the provider directory decides, then
// the first provider rule matching the consumer directory, then the fallback rules, and
// at last the default, ALLOW.
func (p *Platform) directPeerAllowed(from, to STR, overrides, provider []peerLocalRule) bool {
	policies := p.peerPolicies
	fallback := policies != nil && policies.priority != len(policies.rules)

	if len(overrides) == 0 && len(provider) == 0 && !fallback {
		return true
	}

	priority, fallbackRule := policies.firstInTiers(from, to)

	if priority >= 0 {
		return true
	}

	for i := range overrides {
		if rule := &overrides[i]; rule.pattern.matches(to.string()) {
			return rule.allow
		}
	}

	for i := range provider {
		if rule := &provider[i]; rule.pattern.matches(from.string()) {
			return rule.allow
		}
	}

	if fallbackRule >= 0 {
		return policies.rules[fallbackRule].allow
	}

	return true
}

// CheckDirectPeerPolicies (devtools/ymake/transitive_requirements_check.cpp) checks every
// direct peer of a module but the ones of its own multimodule.
func (e *EmitContext) checkDirectPeerPolicies(resolved []ResolvedPeer, overrides []peerLocalRule) {
	from := e.instance.Path.rel()

	for _, peer := range resolved {
		if peer.result == nil || peer.path == from {
			continue
		}

		if !e.instance.Platform.directPeerAllowed(from, peer.path, overrides, peer.result.peerFromRules) {
			e.ctx.reportPeerPolicy(from, peer.path, false)
		}
	}
}

// The attributes of a Java module that TModule::FinalizeConfig
// (devtools/ymake/module_state.cpp) takes from HAS_MANAGEABLE_PEERS,
// DEPENDENCY_MANAGEMENT_TRANSPARENT and CONSUME_NON_MANAGEABLE_PEERS, with its local rules.
type javaPeerRules struct {
	requireDM     bool
	transparent   bool
	consumeNative bool
	from          []peerLocalRule
	overrides     []peerLocalRule
}

// ymake reports the policy errors in stages of their own after the graph is built and its
// loops are dumped (devtools/ymake/main.cpp): CheckTransitiveRequirements, then
// CheckDirectPeerPolicies; ay keeps them until the last pass of the generation.
func (ctx *GenCtx) reportPeerPolicy(from, to STR, transitive bool) {
	// The message names the directories of the two modules, which print with their root
	// ($S/) as every ymake path does.
	message := "[[alt1]]PEERDIR[[rst]] from [[imp]]$S/" + from.string() + "[[rst]] to [[imp]]$S/" + to.string() + "[[rst]] is prohibited by peerdir policy."
	stage := &ctx.peerPolicyErrors[1]

	if transitive {
		message = "Transitive " + message + " Use EXCLUDE or DEPENDENCY_MANAGEMENT to avoid this dependency."
		stage = &ctx.peerPolicyErrors[0]
	}

	*stage = append(*stage, Warn{Kind: WarnModuleFailed, Where: makeFileWhere(from.string()), Error: message})
}

func (ctx *GenCtx) flushPeerPolicyErrors(onWarn func(Warn)) {
	for _, stage := range ctx.peerPolicyErrors {
		for _, w := range stage {
			onWarn(w)
		}
	}
}

// The peer policies of a Java module. CheckDirectPeerPolicies checks the direct peers
// dependency management selected for a module that requires it (the versions in place of
// their proxies, and the native peers when it consumes them), its other edges only to
// native peers; TConstraintsChecker::Check (both in
// devtools/ymake/transitive_requirements_check.cpp) checks the managed closure of such a
// module against the priority rules alone (TModule::ImportPeerdirRules,
// devtools/ymake/module_state.cpp).
func (ctx *GenCtx) javaCheckPeerPolicies(jm *JavaModule) {
	rules := &jm.data.peerRules
	platform := jm.instance.Platform
	from := jm.path.rel()
	var seen []STR

	direct := func(to STR, provider []peerLocalRule) {
		if to == from || slices.Contains(seen, to) {
			return
		}

		seen = append(seen, to)

		if !platform.directPeerAllowed(from, to, rules.overrides, provider) {
			ctx.reportPeerPolicy(from, to, false)
		}
	}

	if rules.requireDM {
		for _, peer := range jm.direct {
			direct(peer.m.path.rel(), peer.m.data.peerRules.from)
		}
	} else {
		for _, peer := range jm.managedPeers {
			direct(peer.path.rel(), peer.data.peerRules.from)
		}
	}

	for _, peer := range jm.unmanageable {
		direct(internStr(peer.dir), peer.res.peerFromRules)
	}

	if !rules.requireDM || rules.transparent || platform.peerPolicies == nil || platform.peerPolicies.priority == 0 {
		return
	}

	for _, id := range ctx.javaManagedOf(jm).mods {
		to := ctx.jc.byID[id].path.rel()

		if allow, matched := platform.peerPolicies.match(from, to, false); matched && !allow {
			ctx.reportPeerPolicy(from, to, true)
		}
	}
}
