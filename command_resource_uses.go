package main

import (
	"slices"
	"strings"
)

func (e Environment) setResource(decl ResourceDecl) {
	id := internEnvSTR(decl.GlobalVar)

	e.setVFS(id, decl.Value)

	at := e.s.resourceBindingIndex(id)

	e.s.resourceBindings = append(e.s.resourceBindings, EnvResourceBinding{})
	copy(e.s.resourceBindings[at+1:], e.s.resourceBindings[at:])
	e.s.resourceBindings[at] = EnvResourceBinding{id: id, key: decl.FetchKey}
}

func (e Environment) recordResourceUse(id ENV) {
	if e.resourceUses != nil {
		at := e.s.resourceBindingIndex(id)

		if at < len(e.s.resourceBindings) && e.s.resourceBindings[at].id == id {
			if key := e.s.resourceBindings[at].key; key != 0 && !slices.Contains(*e.resourceUses, key) {
				*e.resourceUses = append(*e.resourceUses, key)
			}
		}
	}
}

// Compiler flags and platform tool paths can already have been expanded
// before they enter the command. Record resources in the rendered operands.
func (e Environment) recordCommandResourcePaths(text string) {
	const root = "$(B)/resources/"

	for _, path, ok := strings.Cut(text, root); ok; _, path, ok = strings.Cut(path, root) {
		name := path
		if end := strings.IndexAny(path, "/:;, \t\r\n\"'"); end >= 0 {
			name = path[:end]
		}

		e.recordResourceUse(internedEnvRecent(name + resourceGlobalSuffix))
	}
}

func resourceKeyUnion(groups ...[]STR) []STR {
	var out []STR

	for _, group := range groups {
		for _, key := range group {
			if !slices.Contains(out, key) {
				out = append(out, key)
			}
		}
	}

	return out
}

func compilerValueResourceKeys(values []CompilerFlagValue) []STR {
	var out []STR

	for _, value := range values {
		out = resourceKeyUnion(out, value.Resources)
	}

	return out
}

func (e *StreamingEmitter) commandResources(n *Node) {
	resources := e.resourceScratch[:0]

	for _, cmd := range n.Cmds {
		for _, key := range cmd.Resources {
			ref, found := n.resourceRef(key, e.fetchRefs)
			duplicate := slices.Contains(n.Resources, key) || slices.Contains(resources, key)

			if found && !duplicate {
				for _, old := range n.Resources {
					if other, ok := n.resourceRef(old, e.fetchRefs); ok && other == ref {
						duplicate = true

						break
					}
				}
			}

			if !duplicate {
				resources = append(resources, key)
			}
		}
	}

	if len(resources) > 0 {
		joined := append(append(e.resourceJoined[:0], n.Resources...), resources...)

		n.Resources = e.na.strs.list(joined...)
		e.resourceJoined = joined[:0]
	}

	e.resourceScratch = resources[:0]
}

func commonCompilerFlagValue(in ModuleCCInputs, p *Platform) CompilerFlagValue {
	value := compilerCommandFlags(in.CFlags, in.CompilerEnv)

	value.Args = concat(p.CFlags, value.Args, in.PeerCFlagsGlobal, in.OwnCFlagsGlobal)
	value.Resources = resourceKeyUnion(value.Resources, in.FlagResourceUses[compilerFlagsCommon], compilerValueResourceKeys(in.CFlagValues))

	return value
}

func peerCompilerResourceKeys(values []CompilerFlagValue, hasOwn bool) []STR {
	if hasOwn {
		values = values[:len(values)-1]
	}

	return compilerValueResourceKeys(values)
}

func commandTokenValue(args []ANY, env Environment) CompilerFlagValue {
	var uses []STR
	env.resourceUses = &uses

	values := expandStmtTokens(args, env)

	return CompilerFlagValue{Args: values, Resources: uses}
}

type EnvResourceBinding struct {
	id  ENV
	key STR
}

func (s *EnvStore) resourceBindingIndex(id ENV) int {
	lo, hi := 0, len(s.resourceBindings)

	for lo < hi {
		mid := int(uint(lo+hi) >> 1)

		if s.resourceBindings[mid].id < id {
			lo = mid + 1
		} else {
			hi = mid
		}
	}

	return lo
}

func (s *EnvStore) clearResourceBinding(id ENV) {
	at := s.resourceBindingIndex(id)

	if at < len(s.resourceBindings) && s.resourceBindings[at].id == id {
		copy(s.resourceBindings[at:], s.resourceBindings[at+1:])
		s.resourceBindings = s.resourceBindings[:len(s.resourceBindings)-1]
	}
}
