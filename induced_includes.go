package main

import "strings"

type TypedInclude struct {
	Type    STR
	Include IncludeDirective
}

func preparedInducedIncludes(args []ANY) []TypedInclude {
	includes, _ := splitInducedDeps(args)

	return includes
}

func inducedDepsArgs(args []ANY) []ANY {
	_, plain := splitInducedDeps(args)

	return plain
}

func splitInducedDeps(args []ANY) ([]TypedInclude, []ANY) {
	var includes []TypedInclude
	var plain []ANY

	text := strings.Join(anyStrs(args), " ")

	for text = strings.TrimSpace(text); text != ""; text = strings.TrimSpace(text) {
		body, ok := strings.CutPrefix(text, "$_FMT_INDUCED_DEPS(")

		if !ok {
			word, rest, _ := strings.Cut(text, " ")

			plain = append(plain, internAny(word))
			text = rest

			continue
		}

		end, depth := 0, 1

		for end < len(body) && depth > 0 {
			switch body[end] {
			case '(':
				depth++
			case ')':
				depth--
			}

			end++
		}

		if depth != 0 {
			throwFmt("invalid _FMT_INDUCED_DEPS call: %s", text)
		}

		words := strings.Fields(body[:end-1])

		if len(words) == 0 {
			throwFmt("_FMT_INDUCED_DEPS expects a dependency type")
		}

		kind := internStr(words[0])

		for _, file := range words[1:] {
			includes = append(includes, TypedInclude{Type: kind, Include: IncludeDirective{kind: includeQuoted, target: includeTarget(internAny(file))}})
		}

		text = body[end:]
	}

	return includes, plain
}

// The induced dependencies a C header uses: TCHeaderIncludeProcessor
// (devtools/ymake/include_processors/cpp_processor.cpp) takes the types h and h+cpp.
func cHeaderInducedType(name string) bool {
	return name == "h" || name == "h+cpp"
}

// The induced dependencies a C-like source uses: TCLikeIncludeProcessor
// (devtools/ymake/include_processors/cpp_processor.cpp) takes the types cpp, h+cpp and xscpp.
func cSourceInducedType(name string) bool {
	return name == "cpp" || name == "h+cpp" || name == "xscpp"
}

// The induced dependencies a .proto uses: TProtoIncludeProcessor
// (devtools/ymake/include_processors/proto_processor.cpp) takes the type proto.
func protoInducedType(name string) bool {
	return name == "proto"
}

func (m *IncludeParserManager) usesInducedType(file VFS, kind STR) bool {
	// Every output uses the output includes, the type "*" (TUpdIter::RestoreOutputNodeInducedDeps).
	if kind == str5 {
		return true
	}

	parser, _ := m.registry.registeredParserFor(file.relString())
	name := kind.string()

	switch parser.(type) {
	case CIncludeDirectiveParser:
		if isHeaderSource(file.relString()) {
			return cHeaderInducedType(name)
		}

		return cSourceInducedType(name)
	case CythonIncludeDirectiveParser:
		return name == "pyx"
	case ProtoIncludeDirectiveParser, CfgProtoIncludeDirectiveParser:
		return protoInducedType(name)
	case GoCgoIncludeDirectiveParser:
		return name == "go"
	}

	return false
}

// The induced dependencies of a command: the ones each of its parsed inputs got from its own
// command and does not use itself, then the command's own INDUCED_DEPS. They belong to the
// command, not to one of its outputs, so they are taken once and every output gets the list.
func (e *EmitContext) commandInducedIncludes(own []TypedInclude, inputs []VFS) []TypedInclude {
	var inherited []TypedInclude

	for _, input := range inputs {
		if !input.isBuild() {
			continue
		}

		info, ok := e.codegen.byRel.get(input.rel())

		if !ok {
			continue
		}

		for _, include := range info.inducedIncludes() {
			if !e.ctx.parsers.usesInducedType(input, include.Type) {
				inherited = append(inherited, include)
			}
		}
	}

	if len(inherited) > 0 {
		return append(inherited, own...)
	}

	return own
}
