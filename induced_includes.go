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

func (s *IncludeScanner) usesInducedType(file VFS, kind STR) bool {
	// Every output uses the output includes, the type "*" (TUpdIter::RestoreOutputNodeInducedDeps).
	if kind == str5 {
		return true
	}

	parser, _ := s.parsers.registry.registeredParserFor(file.relString())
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

func (s *IncludeScanner) inheritInducedIncludes(output VFS, own []TypedInclude, inputs []VFS) {
	var inherited []TypedInclude

	for _, input := range inputs {
		for _, include := range s.codegen.inducedIncludes[input] {
			if !s.usesInducedType(input, include.Type) {
				inherited = append(inherited, include)
			}
		}
	}

	includes := own

	if len(inherited) > 0 {
		includes = append(inherited, own...)
	}

	if len(includes) == 0 {
		return
	}

	if s.codegen.inducedIncludes == nil {
		s.codegen.inducedIncludes = make(map[VFS][]TypedInclude)
	}

	s.codegen.inducedIncludes[output] = includes
}
