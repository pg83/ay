package main

import (
	"fmt"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
)

type PeerPolicyPattern struct {
	prefix   string
	prefixes []string
	contains string
	re       *regexp.Regexp
	exact    bool
	suffix   bool
	// A loose regex needs a directory that starts with a prefix of an anchored alternative
	// or contains a literal of an unanchored one; checked before the regex runs.
	altPrefixes []string
	altLiterals []string
	altFilter   bool
}

// The prefilter of a loose pattern: for each top-level alternative of the anchored
// pattern either its literal prefixes or a literal it must contain; none when an
// alternative has neither.
func (p *PeerPolicyPattern) setAltFilter(parsed *syntax.Regexp) {
	alternatives := []*syntax.Regexp{parsed}

	if parsed.Op == syntax.OpAlternate {
		alternatives = parsed.Sub
	}

	for _, alt := range alternatives {
		if prefixes := anchoredPrefixes(alt); len(prefixes) > 0 {
			p.altPrefixes = append(p.altPrefixes, prefixes...)

			continue
		}

		literal := requiredLiteral(alt)

		if literal == "" {
			p.altPrefixes, p.altLiterals = nil, nil

			return
		}

		p.altLiterals = append(p.altLiterals, literal)
	}

	p.altFilter = true
}

// The longest case-sensitive literal on the top level of a concatenation.
func requiredLiteral(re *syntax.Regexp) string {
	switch re.Op {
	case syntax.OpLiteral:
		if re.Flags&syntax.FoldCase == 0 {
			return string(re.Rune)
		}
	case syntax.OpCapture:
		return requiredLiteral(re.Sub[0])
	case syntax.OpConcat:
		best := ""

		for _, sub := range re.Sub {
			if literal := requiredLiteral(sub); len(literal) > len(best) {
				best = literal
			}
		}

		return best
	}

	return ""
}

// The directory prefixes a rule pattern can match only under: ymake matches the pattern
// anchored at its start (AnchorPattern, devtools/ymake/peers_rules.cpp) partially
// (TRE2Matcher, devtools/ymake/path_matcher.cpp), so only an alternative that begins at the
// anchor has a literal prefix, and "^a|b" matches b anywhere in the directory.
func anchoredPrefixes(re *syntax.Regexp) []string {
	switch re.Op {
	case syntax.OpCapture:
		return anchoredPrefixes(re.Sub[0])
	case syntax.OpAlternate:
		var out []string

		for _, sub := range re.Sub {
			prefixes := anchoredPrefixes(sub)

			if len(prefixes) == 0 {
				return nil
			}

			out = append(out, prefixes...)
		}

		return out
	case syntax.OpConcat:
		if len(re.Sub) < 2 || re.Sub[0].Op != syntax.OpBeginText {
			return nil
		}

		prefixes := literalPrefixes(&syntax.Regexp{Op: syntax.OpConcat, Sub: re.Sub[1:]})

		if slices.Contains(prefixes, "") {
			return nil
		}

		return prefixes
	}

	return nil
}

func literalPrefixes(re *syntax.Regexp) []string {
	switch re.Op {
	case syntax.OpLiteral:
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
		head := literalPrefixes(re.Sub[0])

		if len(head) == 1 && len(re.Sub) > 1 && (re.Sub[0].Op == syntax.OpLiteral || re.Sub[0].Op == syntax.OpCapture && re.Sub[0].Sub[0].Op == syntax.OpLiteral) {
			if tail := literalPrefixes(&syntax.Regexp{Op: syntax.OpConcat, Sub: re.Sub[1:]}); len(tail) > 0 {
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

	for i := 0; i < len(value); i++ {
		c := value[i]

		if c == '\\' && i+1 < len(value) && strings.IndexByte("-_./", value[i+1]) >= 0 {
			i++
			c = value[i]
		} else if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '/' || c == '-' || c == '_' || c == '.' && !exact) {
			return "", false
		}

		b.WriteByte(c)
	}

	return b.String(), true
}

func peerPolicyPattern(pattern string) PeerPolicyPattern {
	pattern = strings.TrimPrefix(pattern, "^")

	if pattern == ".*" {
		return PeerPolicyPattern{}
	}

	value, exact := strings.CutSuffix(pattern, "$")

	if literal, ok := peerPolicyLiteral(value, exact); ok {
		return PeerPolicyPattern{prefix: literal, exact: exact}
	}

	if head, ok := strings.CutSuffix(value, ".*"); ok {
		if literal, ok := peerPolicyLiteral(head, false); ok {
			return PeerPolicyPattern{prefix: literal}
		}
	}

	if tail, ok := strings.CutPrefix(value, ".*"); ok {
		if literal, ok := peerPolicyLiteral(tail, exact); ok && literal != "" {
			return PeerPolicyPattern{contains: literal, suffix: exact}
		}
	}

	compiled := PeerPolicyPattern{re: regexp.MustCompile("^" + pattern)}

	if parsed, err := syntax.Parse("^"+pattern, syntax.Perl); err == nil {
		simple := parsed.Simplify()
		compiled.prefixes = anchoredPrefixes(simple)

		if len(compiled.prefixes) == 0 {
			compiled.setAltFilter(simple)
		}
	}

	return compiled
}

func (p PeerPolicyPattern) matches(dir string) bool {
	switch {
	case p.suffix:
		return strings.HasSuffix(dir, p.contains)
	case p.contains != "":
		return strings.Contains(dir, p.contains)
	}

	if p.altFilter && !slices.ContainsFunc(p.altPrefixes, func(prefix string) bool { return strings.HasPrefix(dir, prefix) }) &&
		!slices.ContainsFunc(p.altLiterals, func(literal string) bool { return strings.Contains(dir, literal) }) {
		return false
	}

	return strings.HasPrefix(dir, p.prefix) && (p.re == nil || p.re.MatchString(dir))
}

type PeerPolicyRule struct {
	from     PeerPolicyPattern
	to       PeerPolicyPattern
	allow    bool
	fallback bool
}

type peerPolicySide struct {
	darts   *Darts
	prefix  [][]int
	exact   [][]int
	loose   []int
	any     []int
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
	case pattern.contains != "":
		b.loose = append(b.loose, index)
	case pattern.exact:
		k := b.key(pattern.prefix)

		b.exact[k] = append(b.exact[k], index)
	case pattern.re != nil && len(pattern.prefixes) > 0:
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
	side := peerPolicySide{darts: newDarts(b.keys), prefix: b.prefix, exact: b.exact, loose: b.loose, any: b.any}

	for _, index := range b.any {
		side.anySet.add(uint32(index))
	}

	return side
}

type PeerPolicies struct {
	rules    []PeerPolicyRule
	priority int
	from     peerPolicySide
	to       peerPolicySide
	// The rules that take any directory on both sides.
	anyBoth []int
	errors  []string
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
	from := peerPolicySideBuilder{index: map[string]int{}}
	to := peerPolicySideBuilder{index: map[string]int{}}

	compile := func(pattern string) PeerPolicyPattern {
		if compiled, ok := patterns[pattern]; ok {
			return compiled
		}

		compiled := peerPolicyPattern(pattern)

		patterns[pattern] = compiled

		return compiled
	}

	var all []PeerPolicyRule

	for _, file := range paths {
		var rules []PeerPolicyRule

		bad := ""

		for line, raw := range strings.Split(string(concatChunks(pm.fs.read(file))), "\n") {
			text := strings.TrimSpace(raw)

			if text == "" || strings.HasPrefix(text, "#") {
				continue
			}

			fields := strings.Fields(text)
			policy := "DENY"

			if len(fields) == 4 {
				policy, fields = fields[0], fields[1:]
			}

			policy, fallback := strings.CutPrefix(policy, "FALLBACK_")

			if len(fields) != 3 || fields[1] != "->" || (policy != "ALLOW" && policy != "DENY" && (policy != "DEFAULT" || fallback)) {
				bad = "Syntax error at line " + strconv.Itoa(line+1) + " in " + pm.fs.root() + "/" + file + ": " + strings.TrimRight(raw, "\r")

				break
			}

			rules = append(rules, PeerPolicyRule{from: compile(fields[0]), to: compile(fields[2]), allow: policy == "ALLOW", fallback: fallback})
		}

		if bad != "" {
			policies.errors = append(policies.errors, bad)

			continue
		}

		all = append(all, rules...)
	}

	slices.SortStableFunc(all, func(a, b PeerPolicyRule) int {
		switch {
		case a.fallback == b.fallback:
			return 0
		case b.fallback:
			return -1
		}

		return 1
	})

	for _, rule := range all {
		if !rule.fallback {
			policies.priority++
		}

		from.place(len(policies.rules), rule.from)
		to.place(len(policies.rules), rule.to)
		policies.rules = append(policies.rules, rule)
	}

	policies.from = from.side()
	policies.to = to.side()

	for _, index := range policies.from.any {
		if policies.to.anySet.has(uint32(index)) {
			policies.anyBoth = append(policies.anyBoth, index)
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

func (p *PeerPolicies) match(from, to STR, fallback bool) (allow, matched bool) {
	if p == nil {
		return false, false
	}

	lo, hi := 0, p.priority

	if fallback {
		lo, hi = p.priority, len(p.rules)
	}

	if lo == hi {
		return false, false
	}

	if index := p.firstMatch(from, to, lo, hi); index >= 0 {
		return p.rules[index].allow, true
	}

	return false, false
}

// The first rule in [lo, hi) that matches the pair, -1 for none: one whose patterns match
// the two directories, or take any directory. A pair matches a few patterns on each side
// and a few dozen rules take any directory on one side, so the rules the consumer matches
// are looked up among the ones the provider does, and the rules that take any consumer
// among the ones the provider matches by pattern.
func (p *PeerPolicies) firstMatch(from, to STR, lo, hi int) int {
	froms := p.from.matching(p.rules, from, ruleFrom)
	tos := p.to.matching(p.rules, to, ruleTo)
	first := hi

	for _, index := range froms {
		if index >= first {
			break
		}

		if index < lo {
			continue
		}

		if _, ok := slices.BinarySearch(tos, index); ok || p.to.anySet.has(uint32(index)) {
			first = index

			break
		}
	}

	for _, index := range tos {
		if index >= first {
			break
		}

		if index >= lo && p.from.anySet.has(uint32(index)) {
			first = index

			break
		}
	}

	for _, index := range p.anyBoth {
		if index >= first {
			break
		}

		if index >= lo {
			first = index

			break
		}
	}

	if first == hi {
		return -1
	}

	return first
}

// The first rule of each tier that matches the pair, -1 for none: the priority rules come
// first (TPeersRules::Finalize partitions them stably), so the first matching rule decides
// for MatchPriority and, when it is a fallback one, for the fallback MatchGlobal.
func (p *PeerPolicies) firstInTiers(from, to STR) (priority, fallback int) {
	priority, fallback = -1, -1

	if p == nil || len(p.rules) == 0 {
		return
	}

	switch index := p.firstMatch(from, to, 0, len(p.rules)); {
	case index < 0:
	case index < p.priority:
		priority = index
	default:
		fallback = index
	}

	return
}

func (p *Platform) allowPeer(from, to STR, onWarn func(Warn)) bool {
	if allow, matched := p.peerPolicies.match(from, to, false); allow || !matched {
		return true
	}

	// TAddIterStBase::Enter on EPeerSearchStatus::DeprecatedByRules (devtools/ymake/add_iter.cpp).
	onWarn(Warn{
		Kind: WarnModuleFailed, Where: makeFileWhere(from.string()),
		Message: fmt.Sprintf("PEERDIR from %s to %s is prohibited by peerdir policy and skipped", from.string(), to.string()),
		Error: "[[alt1]]PEERDIR[[rst]] from [[imp]]$S/" + from.string() + "[[rst]] to [[imp]]$S/" + to.string() +
			"[[rst]] is prohibited by peerdir policy and skipped.\nSee https://docs.yandex-team.ru/ya-make/manual/common/peerdir_rules#policy for details",
	})

	return false
}

func peerPolicyWords(args []ANY) (ENV, []ANY) {
	if len(args) < 3 {
		return 0, nil
	}

	variable := envPeerToPolicyOverride

	switch args[0] {
	case kwFROM.any():
		variable = envPeerFromPolicy
	case kwTO.any():
	default:
		return 0, nil
	}

	mode := args[1].string()

	if mode != "ALLOW" && mode != "DENY" {
		return 0, nil
	}

	words := make([]ANY, 0, 2*(len(args)-2))

	for _, pattern := range args[2:] {
		if text := pattern.string(); text == "ALLOW" || text == "DENY" {
			return 0, nil
		}

		words = append(words, args[1], pattern)
	}

	return variable, words
}
