package main

import "strings"

func (s *ConfState) docsRenderEnv(env Environment, na *NodeArenas) EnvVars {
	text := env.str(envDocsYfmCmdline)
	refs, ok := s.docsRenderEnvRefs.get(text)

	if !ok {
		refs = parseDocsRenderEnvRefs(text.string())
		s.docsRenderEnvRefs.put(text, refs)
	}

	values := map[string]string{}

	s.expandCommandEnv(refs, env, values, 0)

	if len(values) == 0 {
		return envVarsVCS
	}

	for _, entry := range envVarsVCS {
		name := entry.Name.string()

		if _, ok := values[name]; !ok {
			values[name] = entry.Value.string()
		}
	}

	return na.envList(sortedEnvVars(values)...)
}

func parseDocsRenderEnvRefs(text string) []macroRef {
	var refs []macroRef
	var render bool
	end := 0

	for ref := range macroRefs(text) {
		// Check for command separators between macro references.
		if strings.Contains(text[end:ref.start], "&&") {
			if render {
				return refs
			}

			refs = refs[:0]
		}

		end = ref.end
		render = render || !ref.raw && ref.name == "YFM_TOOL_RESOURCE_GLOBAL"

		if ref.flags&modEnv != 0 || !ref.raw && ref.flags == 0 && ref.name == "_DOCS_ENV" {
			refs = append(refs, ref)
		}
	}

	if render {
		return refs
	}

	return nil
}

func (s *ConfState) expandCommandEnv(refs []macroRef, env Environment, values map[string]string, depth int) {
	if depth == confMacroCallStackSize {
		throwFmt("config error: recursion in command environment")
	}

	for _, ref := range refs {
		if ref.flags&modEnv != 0 {
			value := ref.name

			if !ref.raw {
				value = env.string(internedEnv(ref.name))
			}

			for _, assignment := range splitShellWords(env.expand(value)) {
				if name, val, _ := strings.Cut(assignment, "="); name != "" {
					values[name] = val
				}
			}

			continue
		}

		text := env.str(internedEnv(ref.name))
		nested, ok := s.commandEnvRefs.get(text)

		if !ok {
			for child := range macroRefs(text.string()) {
				if child.flags&modEnv != 0 || !child.raw && child.flags == 0 {
					nested = append(nested, child)
				}
			}

			s.commandEnvRefs.put(text, nested)
		}

		s.expandCommandEnv(nested, env, values, depth+1)
	}
}
