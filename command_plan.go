package main

import (
	"slices"
	"strings"
)

// A command plan folds ordinary command aliases while their bindings match.
// The remaining operands are positional bindings and typed inputs. Recipes
// with other expressions use the structured command binder directly.
type commandPlan struct {
	guards      []ExpansionStep
	parts       []commandPlanPart
	inputs      []ANY
	leading     []ANY
	leadingRefs []commandPlanPatch
	leadingSet  bool
	fixed       int
	lists       int
}

type commandPlanPart struct {
	words []ANY
	slot  int // negative for a typed input, positive for a scalar
}

type commandPlanPatch struct {
	index int
	slot  int
}

type commandPlanParams struct {
	scalars        []STR
	firstPerAction int // scalars from this position vary per output
	files          STR
	empty          []STR
}

func (s *ConfState) prepareCommand(env Environment, variable ENV, params commandPlanParams, attributes macroFlags) *commandPlan {
	p := &commandPlan{}
	if !p.addReference(s, env, params, attributes, macroRef{name: variable.string()}, 0) {
		return nil
	}
	for len(p.parts) != 0 {
		part := p.parts[0]
		if part.words != nil {
			p.leading = append(p.leading, part.words...)
		} else {
			if part.slot == 0 || part.slot > params.firstPerAction {
				break
			}
			p.leadingRefs = append(p.leadingRefs, commandPlanPatch{index: len(p.leading), slot: part.slot})
			p.leading = append(p.leading, 0)
		}
		p.parts = p.parts[1:]
	}
	p.fixed -= len(p.leading)
	if ownershipOn {
		registerOwnedSlice(p.leading)
	}
	return p
}

func (p *commandPlan) addWord(word ANY) {
	p.fixed++
	if last := len(p.parts) - 1; last >= 0 && p.parts[last].words != nil {
		p.parts[last].words = append(p.parts[last].words, word)
	} else {
		p.parts = append(p.parts, commandPlanPart{words: []ANY{word}})
	}
}

func (p *commandPlan) addReference(s *ConfState, env Environment, params commandPlanParams, attributes macroFlags, ref macroRef, depth int) bool {
	if ref.flags&(modEnv|modKeyValue|modRequirements) != 0 && ref.flags&attributes == 0 {
		return true
	}
	if ref.raw && ref.flags == modInput {
		if !strings.ContainsRune(ref.name, '$') {
			p.inputs = append(p.inputs, internAny(ref.name))
			p.parts = append(p.parts, commandPlanPart{slot: -len(p.inputs)})
			p.fixed++
			return true
		}
	}
	if ref.raw || ref.process || ref.flags != 0 && ref.flags != modQuote {
		return false
	}
	name := internStr(ref.name)
	if i := slices.Index(params.scalars, name); i >= 0 {
		p.parts = append(p.parts, commandPlanPart{slot: i + 1})
		p.fixed++
		return true
	}
	if name == params.files {
		p.parts = append(p.parts, commandPlanPart{})
		p.lists++
		return true
	}
	if slices.Contains(params.empty, name) {
		return true
	}
	if ref.flags != 0 || depth == confMacroCallStackSize {
		return false
	}
	id := internEnvSTR(name)
	kind, value := env.s.lookup(id)
	guard := ExpansionStep{id: id, kind: kind, val: value}
	if !slices.Contains(p.guards, guard) {
		p.guards = append(p.guards, guard)
	}
	binding := env.lookupValueENV(id, false)
	switch {
	case binding.vfs != 0:
		p.addWord(binding.vfs.any())
	case binding.single == "":
	case plainCommandWord(binding.single):
		p.addWord(internAny(binding.single))
	default:
		for _, arg := range s.structuredTemplate(binding.single) {
			if len(arg.terms) != 1 {
				return false
			}
			term := arg.terms[0]
			if term.call != nil || term.choice != nil || term.test.op != 0 {
				return false
			}
			if term.ref == nil {
				p.addWord(internAny(term.literal))
			} else if !p.addReference(s, env, params, attributes, term.ref.macroRef, depth+1) {
				return false
			}
		}
	}
	return true
}

func (p *commandPlan) matches(env Environment) bool {
	if p == nil || env.resourceUses != nil || expansionMemo.tracing {
		return false
	}
	s := env.s
	for _, guard := range p.guards {
		var kind EnvKind
		var value STR
		if len(s.appends) != 0 && s.pending.has(uint32(guard.id)) {
			kind, value = s.lookup(guard.id)
		} else if int(guard.id) < len(s.kind) {
			kind, value = s.kind[guard.id], s.val[guard.id]
		}
		if kind != guard.kind || kind != envAbsent && value != guard.val {
			return false
		}
	}
	return true
}

func (p *commandPlan) bind(env Environment, na *NodeArenas, scalars []ANY, files []VFS, inputs []ANY) ArgChunks {
	head := p.bindLeading(env, na, scalars, inputs)
	n := p.fixed + p.lists*len(files)
	words := na.anys.alloc(n)[:0:n]
	for _, part := range p.parts {
		switch {
		case part.words != nil:
			words = append(words, part.words...)
		case part.slot != 0:
			words = append(words, commandPlanOperand(env, part.slot, scalars, inputs))
		default:
			for _, path := range files {
				words = append(words, path.any())
			}
		}
	}
	na.anys.commit(len(words))
	if len(head) == 0 {
		return na.chunkList(words)
	}
	return na.chunkList(head, words)
}

func commandPlanOperand(env Environment, slot int, scalars, inputs []ANY) ANY {
	if slot < 0 {
		return inputs[-slot-1]
	}
	return commandOperand(env, scalars[slot-1])
}

func (p *commandPlan) bindLeading(env Environment, na *NodeArenas, scalars, inputs []ANY) []ANY {
	// Each input has already been resolved in the current module. Retain the
	// shared argv only when its typed operands and scalar bindings still match.
	head := p.leading
	if !p.leadingSet {
		for _, ref := range p.leadingRefs {
			head[ref.index] = commandPlanOperand(env, ref.slot, scalars, inputs)
		}
		p.leadingSet = true
		return head
	}
	shared := true
	for _, ref := range p.leadingRefs {
		word := commandPlanOperand(env, ref.slot, scalars, inputs)
		if head[ref.index] != word {
			if shared {
				head = na.anyList(head...)
				shared = false
			}
			head[ref.index] = word
		}
	}
	return head
}
