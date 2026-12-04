package main

import (
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	peerPolicyNoMatch PeerPolicyDecision = iota
	peerPolicyAllow
	peerPolicyDeny

	peerPolicyPriority PeerPolicyTier = 0
	peerPolicyFallback PeerPolicyTier = 1
)

type PeerPolicyPattern struct {
	prefix         string
	prefixes       []string
	contains       string
	re             *regexp.Regexp
	exact          bool
	suffix         bool
	invalid        bool
	searchPrefixes bool
}

func literalPrefixes(re *syntax.Regexp) []string {
	switch re.Op {
	case syntax.OpLiteral:
		// The regexp can match an invalid UTF-8 byte as a replacement rune.
		if re.Flags&syntax.FoldCase != 0 || slices.Contains(re.Rune, utf8.RuneError) {
			return nil
		}

		return []string{string(re.Rune)}
	case syntax.OpCapture:
		return literalPrefixes(re.Sub[0])
	case syntax.OpAlternate:
		var out []string

		for _, sub := range re.Sub {
			prefixes := literalPrefixes(sub)

			if len(prefixes) == 0 {
				return nil
			}

			out = append(out, prefixes...)
		}

		return out
	case syntax.OpConcat:
		parts := re.Sub

		if len(parts) > 1 && parts[0].Op == syntax.OpBeginText {
			parts = parts[1:]
		}

		first := parts[0]
		head := literalPrefixes(first)

		if len(head) == 1 && len(parts) > 1 && (first.Op == syntax.OpLiteral || first.Op == syntax.OpCapture && first.Sub[0].Op == syntax.OpLiteral) {
			if tail := literalPrefixes(&syntax.Regexp{Op: syntax.OpConcat, Sub: parts[1:]}); len(tail) > 0 {
				for i := range tail {
					tail[i] = head[0] + tail[i]
				}

				return tail
			}
		}

		return head
	}

	return nil
}

func peerPolicyLiteral(value string, exact bool) (string, bool) {
	var b strings.Builder
	start := 0

	for i := 0; i < len(value); i++ {
		c := value[i]

		if c == '\\' && i+1 < len(value) && strings.IndexByte("-_./", value[i+1]) >= 0 {
			b.WriteString(value[start:i])
			i++
			start = i
		} else if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '/' || c == '-' || c == '_' || c == '.' && !exact) {
			return "", false
		}
	}

	if start == 0 {
		// Keep the compiled matcher independent of the source policy text.
		return strings.Clone(value), true
	}

	b.WriteString(value[start:])

	return b.String(), true
}

func peerPolicyPattern(pattern string) PeerPolicyPattern {
	if pattern == ".*" {
		return PeerPolicyPattern{}
	}

	value, exact := strings.CutSuffix(pattern, "$")

	if literal, ok := peerPolicyLiteral(value, exact); ok {
		return PeerPolicyPattern{prefix: literal, exact: exact}
	}

	if head, ok := strings.CutSuffix(value, ".*"); ok {
		if literal, ok := peerPolicyLiteral(head, true); ok {
			return PeerPolicyPattern{prefix: literal}
		}
	}

	if tail, ok := strings.CutPrefix(value, ".*"); ok {
		if literal, ok := peerPolicyLiteral(tail, true); ok && literal != "" {
			return PeerPolicyPattern{contains: literal, suffix: exact}
		}
	}

	anchored := "^" + pattern
	re, err := regexp.Compile(anchored)

	if err != nil {
		return PeerPolicyPattern{invalid: true}
	}

	compiled := PeerPolicyPattern{re: re}

	if parsed, err := syntax.Parse(anchored, syntax.Perl); err == nil {
		switch {
		case parsed.Op == syntax.OpConcat && parsed.Sub[0].Op == syntax.OpBeginText:
			compiled.prefixes = literalPrefixes(parsed)
		case parsed.Op == syntax.OpAlternate:
			// A top-level alternative can start anywhere in the directory.
			// Use its literals to rule out matches before running the regexp.
			compiled.prefixes = literalPrefixes(parsed)
			compiled.searchPrefixes = len(compiled.prefixes) > 0
		}
	}

	return compiled
}

func (p PeerPolicyPattern) matches(dir string) bool {
	switch {
	case p.invalid:
		return false
	case p.exact:
		return dir == p.prefix
	case p.suffix:
		return strings.HasSuffix(dir, p.contains)
	case p.contains != "":
		return strings.Contains(dir, p.contains)
	case p.searchPrefixes:
		for _, prefix := range p.prefixes {
			if strings.Contains(dir, prefix) {
				return p.re.MatchString(dir)
			}
		}

		return false
	}

	return strings.HasPrefix(dir, p.prefix) && (p.re == nil || p.re.MatchString(dir))
}

type PeerPolicyDecision uint8

type PeerPolicyTier uint8

type PeerPolicyRule struct {
	from     PeerPolicyPattern
	to       PeerPolicyPattern
	decision PeerPolicyDecision
	tier     PeerPolicyTier
}

type peerPolicySide struct {
	darts   *Darts
	prefix  [][]int
	exact   [][]int
	loose   []int
	anySet  BitSet
	matches Vec[uint64]
	scratch []int
	store   []int
}

type peerPolicySideBuilder struct {
	keys   []string
	index  map[string]int
	prefix [][]int
	exact  [][]int
	loose  []int
	any    []int
}

func (b *peerPolicySideBuilder) key(prefix string) int {
	if i, ok := b.index[prefix]; ok {
		return i
	}

	i := len(b.keys)

	b.keys = append(b.keys, prefix)
	b.prefix = append(b.prefix, nil)
	b.exact = append(b.exact, nil)
	b.index[prefix] = i

	return i
}

func (b *peerPolicySideBuilder) place(index int, pattern PeerPolicyPattern) {
	switch {
	case pattern.invalid:
	case pattern.contains != "" || pattern.exact && pattern.prefix == "":
		b.loose = append(b.loose, index)
	case pattern.exact:
		k := b.key(pattern.prefix)

		b.exact[k] = append(b.exact[k], index)
	case len(pattern.prefixes) > 0 && !pattern.searchPrefixes:
		for _, prefix := range pattern.prefixes {
			k := b.key(prefix)

			b.prefix[k] = append(b.prefix[k], index)
		}
	case pattern.prefix == "" && pattern.re == nil:
		b.any = append(b.any, index)
	case pattern.prefix == "":
		b.loose = append(b.loose, index)
	default:
		k := b.key(pattern.prefix)

		b.prefix[k] = append(b.prefix[k], index)
	}
}

func (b *peerPolicySideBuilder) side() peerPolicySide {
	side := peerPolicySide{darts: newDarts(b.keys), prefix: b.prefix, exact: b.exact, loose: b.loose}

	for _, index := range b.any {
		side.anySet.add(uint32(index))
	}

	return side
}

type PeerPolicies struct {
	rules         []PeerPolicyRule
	priorityCount int
	matchAll      [2]int
	from          peerPolicySide
	to            peerPolicySide
	errors        []string
}

func (pm *IncludeParserManager) peerPolicies(value string) *PeerPolicies {
	paths := strings.Fields(value)

	if len(paths) == 0 {
		return nil
	}

	key := internStr(value)

	if policies, ok := pm.cache.peerPolicies.get(key); ok {
		return policies
	}

	policies := &PeerPolicies{}
	patterns := map[string]PeerPolicyPattern{}

	var fallback []PeerPolicyRule

	compile := func(pattern string) PeerPolicyPattern {
		pattern = strings.TrimPrefix(pattern, "^")

		if compiled, ok := patterns[pattern]; ok {
			return compiled
		}

		compiled := peerPolicyPattern(pattern)

		patterns[pattern] = compiled

		return compiled
	}

	for _, file := range paths {
		priorityStart, fallbackStart := len(policies.rules), len(fallback)
		line := 0

		for raw := range strings.SplitSeq(string(concatChunks(pm.fs.read(file))), "\n") {
			text := strings.TrimSpace(raw)
			line++

			if text == "" || strings.HasPrefix(text, "#") {
				continue
			}

			fields := strings.Fields(text)
			policy := "DENY"

			if len(fields) == 4 {
				policy, fields = fields[0], fields[1:]
			}

			tier := peerPolicyPriority
			decision := peerPolicyDeny

			switch policy {
			case "ALLOW":
				decision = peerPolicyAllow
			case "FALLBACK_ALLOW":
				tier, decision = peerPolicyFallback, peerPolicyAllow
			case "FALLBACK_DENY":
				tier = peerPolicyFallback
			case "DENY", "DEFAULT":
			default:
				decision = peerPolicyNoMatch
			}

			if len(fields) != 3 || fields[1] != "->" || decision == peerPolicyNoMatch {
				bad := "Syntax error at line " + strconv.Itoa(line) + " in " + pm.fs.root() + "/" + file + ": " + strings.TrimRight(raw, "\r")

				policies.errors = append(policies.errors, bad)
				policies.rules = slices.Delete(policies.rules, priorityStart, len(policies.rules))
				fallback = slices.Delete(fallback, fallbackStart, len(fallback))

				break
			}

			rule := PeerPolicyRule{from: compile(fields[0]), to: compile(fields[2]), decision: decision, tier: tier}

			if tier == peerPolicyFallback {
				fallback = append(fallback, rule)
			} else {
				policies.rules = append(policies.rules, rule)
			}
		}
	}

	policies.priorityCount = len(policies.rules)
	policies.rules = append(policies.rules, fallback...)

	from := peerPolicySideBuilder{index: map[string]int{}}
	to := peerPolicySideBuilder{index: map[string]int{}}

	for i, rule := range policies.rules {
		from.place(i, rule.from)
		to.place(i, rule.to)
	}

	policies.from = from.side()
	policies.to = to.side()
	policies.matchAll = [2]int{policies.priorityCount, len(policies.rules)}

	for _, i := range to.any {
		if tier := policies.rules[i].tier; i < policies.matchAll[tier] && policies.from.anySet.has(uint32(i)) {
			policies.matchAll[tier] = i
		}
	}

	pm.cache.peerPolicies.put(key, policies)

	return policies
}

func (side *peerPolicySide) matching(rules []PeerPolicyRule, dir STR, self func(PeerPolicyRule) PeerPolicyPattern) []int {
	if row := dirRows.rowOf(dir); int(row) < len(side.matches.s) {
		if m := side.matches.s[row]; m != 0 {
			off, n := uint32(m>>32), uint32(m)-1

			return side.store[off : off+n : off+n]
		}
	}

	return side.matchingSlow(rules, dir, self)
}

func (side *peerPolicySide) matchingSlow(rules []PeerPolicyRule, dir STR, self func(PeerPolicyRule) PeerPolicyPattern) []int {
	row := dirRows.rowFor(dir)
	path := dir.string()
	matches := side.scratch[:0]

	side.darts.walk(path, func(key int, whole bool) {
		for _, index := range side.prefix[key] {
			if re := self(rules[index]).re; re == nil || re.MatchString(path) {
				matches = append(matches, index)
			}
		}

		if whole {
			matches = append(matches, side.exact[key]...)
		}
	})

	for _, index := range side.loose {
		if self(rules[index]).matches(path) {
			matches = append(matches, index)
		}
	}

	slices.Sort(matches)
	matches = slices.Compact(matches)
	side.scratch = matches[:0]

	off := len(side.store)

	side.store = append(side.store, matches...)
	side.matches.ensureLen(int(row) + 1)
	side.matches.s[row] = uint64(off)<<32 | uint64(len(matches)+1)

	return side.store[off:len(side.store):len(side.store)]
}

func ruleFrom(rule PeerPolicyRule) PeerPolicyPattern {
	return rule.from
}

func ruleTo(rule PeerPolicyRule) PeerPolicyPattern {
	return rule.to
}

func (p *PeerPolicies) match(from, to STR, tier PeerPolicyTier) PeerPolicyDecision {
	if p == nil {
		return peerPolicyNoMatch
	}

	start, end := 0, p.priorityCount

	if tier == peerPolicyFallback {
		start, end = p.priorityCount, len(p.rules)
	}

	if start == end {
		return peerPolicyNoMatch
	}

	froms := p.from.matching(p.rules, from, ruleFrom)
	tos := p.to.matching(p.rules, to, ruleTo)
	limit := p.matchAll[tier]

	if start != 0 {
		fromStart, _ := slices.BinarySearch(froms, start)
		toStart, _ := slices.BinarySearch(tos, start)

		froms, tos = froms[fromStart:], tos[toStart:]
	}

	// An earlier rule can match either both directory lists or one list and a wildcard.
	for len(froms) > 0 || len(tos) > 0 {
		fromIndex, toIndex := limit, limit

		if len(froms) > 0 {
			fromIndex = froms[0]
		}

		if len(tos) > 0 {
			toIndex = tos[0]
		}

		index := min(fromIndex, toIndex)

		if index >= limit {
			break
		}

		switch {
		case fromIndex == toIndex:
			return p.rules[index].decision
		case fromIndex < toIndex:
			if p.to.anySet.has(uint32(index)) {
				return p.rules[index].decision
			}

			froms = froms[1:]
		default:
			if p.from.anySet.has(uint32(index)) {
				return p.rules[index].decision
			}

			tos = tos[1:]
		}
	}

	if limit < end {
		return p.rules[limit].decision
	}

	return peerPolicyNoMatch
}

func (p *Platform) allowPeer(from, to STR, onWarn func(Warn)) bool {
	if p.peerPolicies.match(from, to, peerPolicyPriority) != peerPolicyDeny {
		return true
	}

	onWarn(Warn{
		Kind:  WarnModuleFailed,
		Where: makeFileWhere(from.string()),
		Error: "[[alt1]]PEERDIR[[rst]] from [[imp]]$S/" + from.string() + "[[rst]] to [[imp]]$S/" + to.string() +
			"[[rst]] is prohibited by peerdir policy and skipped.\nSee https://docs.yandex-team.ru/ya-make/manual/common/peerdir_rules#policy for details",
	})

	return false
}

type LocalPeerPolicyRule struct {
	pattern  *PeerPolicyPattern
	decision PeerPolicyDecision
}

type ModulePeerPolicies struct {
	from []LocalPeerPolicyRule
	to   []LocalPeerPolicyRule
}

func peerPolicyMacroValue(args []ANY) (ENV, STR) {
	if len(args) == 0 {
		return 0, 0
	}

	var variable ENV

	switch args[0].string() {
	case "FROM":
		variable = envPeerFromPolicy
	case "TO":
		variable = envPeerToPolicyOverride
	default:
		return 0, 0
	}

	if len(args) < 3 {
		return variable, 0
	}

	mode := args[1].string()

	if mode != "ALLOW" && mode != "DENY" {
		return variable, 0
	}

	var value strings.Builder

	for i, arg := range args[2:] {
		pattern := arg.string()

		if pattern == "ALLOW" || pattern == "DENY" || pattern == "" {
			return variable, 0
		}

		if i != 0 {
			value.WriteByte(' ')
		}

		value.WriteString(mode)
		value.WriteByte(' ')
		value.WriteString(pattern)
	}

	return variable, internStr(value.String())
}

func peerPolicyMacroError(variable ENV) string {
	name := strPeerPolicy.string()

	if variable != 0 {
		name = variable.string()
	}

	return name + " requires exactly one ALLOW or DENY mode and at least one pattern per invocation"
}

func appendPeerPolicyMacro(args []ANY, env Environment, originals *SetVars, dir string, onWarn func(Warn)) {
	variable, value := peerPolicyMacroValue(args)

	if value == 0 {
		onWarn(Warn{Kind: WarnBadMacroArgs, Where: makeFileWhere(dir), Error: peerPolicyMacroError(variable)})

		return
	}

	values := []ANY{value.any()}

	env.appendANYs(variable, values)
	originals.append(variable.str(), values)
}

type PeerOverrideAccess uint8

const (
	peerOverridePublic PeerOverrideAccess = iota
	peerOverrideUnknown
	peerOverridePrivate
)

func (p *Platform) protectsPeerOverride() bool {
	if p.peerOverride == peerOverrideUnknown {
		unprivate := p.ifEnv.expandVariableView(p.ifEnv.string(envUnprivateVars))
		name := strPeerToPolicyOverride.string()

		p.peerOverride = peerOverridePrivate

		for variable := range strings.FieldsSeq(unprivate) {
			if variable == name {
				p.peerOverride = peerOverridePublic

				break
			}
		}
	}

	return p.peerOverride == peerOverridePrivate
}

func (ctx *GenCtx) warnPrivatePeerOverride(macro STR, dir string, line int, onWarn func(Warn)) {
	row, col := ctx.statementEnd(dir, line, macro.string())

	onWarn(Warn{Kind: WarnSyntax, Where: makeFileWhere(dir), Error: macro.string() + " cannot write private variable [[alt1]]" + strPeerToPolicyOverride.string() + "[[rst]] in a makefile", Row: row, Column: col})
}

func peerPolicySetter(name STR) bool {
	switch name {
	case strSetAppend, strSetAppendWithGlobal, strEnable, strDisable:
		return true
	}

	return false
}

func (e Environment) mayHavePeerPolicy(id ENV) bool {
	s := e.s

	return int(id) < len(s.kind) && s.kind[id] != envAbsent && (!s.val[id].isEmpty() || s.pending.has(uint32(id)))
}

func (pm *IncludeParserManager) modulePeerPolicies(env Environment, dir string) *ModulePeerPolicies {
	if env.resourceUses == nil && !env.mayHavePeerPolicy(envPeerFromPolicy) && !env.mayHavePeerPolicy(envPeerToPolicyOverride) {
		return nil
	}

	from, to := env.stringID(envPeerFromPolicy), env.stringID(envPeerToPolicyOverride)

	if from.isEmpty() && to.isEmpty() || env.bool(envOPENSOURCE) {
		return nil
	}

	if strHasDollar(from.any()) {
		from = env.expandVariableSTR(from.string())
	}

	if strHasDollar(to.any()) {
		to = env.expandVariableSTR(to.string())
	}

	key := [2]STR{from, to}

	if rules, ok := pm.cache.localPeerPolicies[key]; ok {
		return rules
	}

	if pm.cache.localPeerPolicies == nil {
		pm.cache.localPeerPolicies = map[[2]STR]*ModulePeerPolicies{}
		pm.cache.localPeerPatterns = map[string]*PeerPolicyPattern{}
	}

	rules := &ModulePeerPolicies{
		from: pm.localPeerRules(from.string(), envPeerFromPolicy, dir),
		to:   pm.localPeerRules(to.string(), envPeerToPolicyOverride, dir),
	}

	pm.cache.localPeerPolicies[key] = rules

	return rules
}

func (pm *IncludeParserManager) localPeerRules(value string, variable ENV, dir string) []LocalPeerPolicyRule {
	words := strings.Fields(value)

	var rules []LocalPeerPolicyRule

	for i := 0; i+1 < len(words); i += 2 {
		decision := peerPolicyDeny

		switch words[i] {
		case "ALLOW":
			decision = peerPolicyAllow
		case "DENY", "DEFAULT":
		default:
			throwFmt("%s: unknown %s policy %q", dir, variable.string(), words[i])
		}

		pattern := strings.TrimPrefix(words[i+1], "^")
		matcher := pm.cache.localPeerPatterns[pattern]

		if matcher == nil {
			compiled := peerPolicyPattern(pattern)

			matcher = &compiled
			pm.cache.localPeerPatterns[pattern] = matcher
		}

		rules = append(rules, LocalPeerPolicyRule{matcher, decision})
	}

	return rules
}

func matchLocalPeerPolicy(rules []LocalPeerPolicyRule, dir STR) PeerPolicyDecision {
	path := dir.string()

	for _, rule := range rules {
		if rule.pattern.matches(path) {
			return rule.decision
		}
	}

	return peerPolicyNoMatch
}

func (p *PeerPolicies) needsDirectPeerCheck(consumer, provider *ModulePeerPolicies) bool {
	return p != nil && p.priorityCount != len(p.rules) || consumer != nil && len(consumer.to) != 0 || provider != nil && len(provider.from) != 0
}

func (p *PeerPolicies) checkDirectPeer(from, to STR, consumer, provider *ModulePeerPolicies, onWarn func(Warn)) {
	if from == to {
		return
	}

	decision := peerPolicyNoMatch

	if consumer != nil && len(consumer.to) != 0 {
		decision = matchLocalPeerPolicy(consumer.to, to)
	}

	if decision == peerPolicyNoMatch && provider != nil && len(provider.from) != 0 {
		decision = matchLocalPeerPolicy(provider.from, from)
	}

	if decision == peerPolicyNoMatch && p != nil {
		decision = p.match(from, to, peerPolicyFallback)
	}

	// Priority keeps the outcome of earlier validation, including its implicit-peer exemptions.
	if decision == peerPolicyDeny && p.match(from, to, peerPolicyPriority) == peerPolicyNoMatch {
		onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(from.string()), Error: "[[alt1]]PEERDIR[[rst]] from [[imp]]$S/" + from.string() + "[[rst]] to [[imp]]$S/" + to.string() + "[[rst]] is prohibited by peerdir policy."})
	}
}

func (p *Platform) checkTransitivePeer(from, to STR, onWarn func(Warn)) {
	if p.peerPolicies.match(from, to, peerPolicyPriority) == peerPolicyDeny {
		onWarn(Warn{Kind: WarnModuleFailed, Where: makeFileWhere(from.string()), Error: "Transitive [[alt1]]PEERDIR[[rst]] from [[imp]]$S/" + from.string() + "[[rst]] to [[imp]]$S/" + to.string() + "[[rst]] is prohibited by peerdir policy. Use EXCLUDE or DEPENDENCY_MANAGEMENT to avoid this dependency."})
	}
}
