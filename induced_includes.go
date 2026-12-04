package main

import "strings"

var (
	inducedHeaderAndCpp = internStr("h+cpp")
	inducedXsCpp        = internStr("xscpp")
)

const preparedInducedDepsCall = "$_FMT_INDUCED_DEPS("

type TypedInclude struct {
	Type    STR
	Include IncludeDirective
}

func preparedInducedIncludes(args []ANY) []TypedInclude {
	includes, _ := splitInducedDeps(strings.Join(anyStrs(args), " "), false)

	return includes
}

func inducedDepsArgs(args []ANY) []ANY {
	_, plain := splitInducedDeps(strings.Join(anyStrs(args), " "), true)

	return plain
}

func splitInducedDeps(text string, keepPlain bool) ([]TypedInclude, []ANY) {
	var includes []TypedInclude
	var plain []ANY

	for text = strings.TrimSpace(text); text != ""; text = strings.TrimSpace(text) {
		body, ok := strings.CutPrefix(text, preparedInducedDepsCall)

		if !ok {
			word, rest, _ := strings.Cut(text, " ")

			if keepPlain {
				plain = append(plain, internAny(word))
			}

			text = rest

			continue
		}

		end := macroArgsEnd(body)

		if end == 0 {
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

func usesCppInducedType(bucket ParsedIncludeBucket, kind STR) bool {
	switch bucket {
	case parsedIncludesHeader:
		return kind == strH || kind == inducedHeaderAndCpp
	case parsedIncludesCpp:
		return kind == strCpp2 || kind == inducedHeaderAndCpp || kind == inducedXsCpp
	}

	return false
}

func (s *IncludeScanner) usesInducedType(file VFS, kind STR) bool {
	parser, _ := s.parsers.registry.registeredParserFor(file.relString())
	name := kind.string()

	switch parser := parser.(type) {
	case CIncludeDirectiveParser:
		return usesCppInducedType(parser.inducedBucket, kind)
	case CythonIncludeDirectiveParser:
		return name == "pyx"
	case ProtoIncludeDirectiveParser, CfgProtoIncludeDirectiveParser:
		return name == "proto"
	case GoCgoIncludeDirectiveParser:
		return name == "go"
	}

	return false
}

func (s *IncludeScanner) inheritInducedIncludes(output VFS, own []TypedInclude, inputs []VFS) {
	s.codegen.setInducedIncludes(output, s.inheritedInducedIncludes(own, inputs))
}

func (s *IncludeScanner) inheritedInducedIncludes(own []TypedInclude, inputs []VFS) []TypedInclude {
	var inherited []TypedInclude

	for _, input := range inputs {
		for _, include := range s.codegen.inducedIncludes[input] {
			if !s.usesInducedType(input, include.Type) {
				inherited = append(inherited, include)
			}
		}
	}

	if len(inherited) > 0 {
		return append(inherited, own...)
	}

	return own
}

func (r *CodegenRegistry) setInducedIncludes(output VFS, includes []TypedInclude) {
	if len(includes) == 0 {
		return
	}

	if r.inducedIncludes == nil {
		r.inducedIncludes = make(map[VFS][]TypedInclude)
	}

	r.inducedIncludes[output] = includes
}
