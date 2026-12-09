package main

import (
	"bytes"
	"unsafe"
)

func scanGoImports(data []byte, emit func(importPath []byte)) {
	s := data
	i := 0
	n := len(s)

	view := func(start, end int) string {
		if start == end {
			return ""
		}

		return unsafe.String(&s[start], end-start)
	}

	skipSpace := func() {
		for i < n {
			switch {
			case s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n':
				i++
			case s[i] == '/' && i+1 < n && s[i+1] == '/':
				for i < n && s[i] != '\n' {
					i++
				}
			case s[i] == '/' && i+1 < n && s[i+1] == '*':
				end := bytes.Index(s[i+2:], blockCommentClose)

				if end < 0 {
					i = n

					return
				}

				i += 2 + end + 2
			default:
				return
			}
		}
	}

	word := func() string {
		start := i

		for i < n && (s[i] == '_' || s[i] == '.' || 'a' <= s[i]|0x20 && s[i]|0x20 <= 'z' || '0' <= s[i] && s[i] <= '9') {
			i++
		}

		return view(start, i)
	}

	importPath := func() []byte {
		skipSpace()

		if i < n && (s[i] == '_' || s[i] == '.' || isGoIdentStart(s[i])) {
			word()
			skipSpace()
		}

		if i >= n || s[i] != '"' && s[i] != '`' {
			return nil
		}

		quote := s[i]

		i++

		start := i

		for i < n && s[i] != quote {
			i++
		}

		p := s[start:i]

		if i < n {
			i++
		}

		return p
	}

	for {
		skipSpace()

		if i >= n {
			return
		}

		kw := word()

		switch kw {
		case "package":
			skipSpace()
			word()
		case "import":
			skipSpace()

			if i < n && s[i] == '(' {
				i++

				for {
					skipSpace()

					if i >= n {
						return
					}

					if s[i] == ')' {
						i++

						break
					}

					if p := importPath(); p != nil {
						emit(p)
					} else {
						i++
					}
				}
			} else {
				if p := importPath(); p != nil {
					emit(p)
				}
			}
		default:
			return
		}
	}
}

func isGoIdentStart(c byte) bool {
	return c == '_' || 'a' <= c|0x20 && c|0x20 <= 'z'
}

type GoCgoIncludeDirectiveParser struct{}

func (GoCgoIncludeDirectiveParser) parse(rel string, data [][]byte, a *BumpAllocator[IncludeDirective]) ParsedIncludeSet {
	src := joinChunksScratch(data, false)

	var set ParsedIncludeSet

	imports := countedDirectives(a, func(block []IncludeDirective) int {
		k := 0

		scanGoImports(src, func(importPath []byte) {
			if k < len(block) {
				block[k] = IncludeDirective{kind: includeGoImport, target: internBytes(importPath).any()}
			}

			k++
		})

		return k
	})

	if len(imports) > 0 {
		set[parsedIncludesGoImports] = imports
	}

	if !goMayHaveCIncludes(src) {
		return set
	}

	comments := goCommentBodies(src)

	if len(comments) == 0 {
		return set
	}

	local := countedDirectives(a, func(block []IncludeDirective) int {
		k := 0

		for _, c := range comments {
			k = parseCIncludes(c, block, k)
		}

		return k
	})

	if len(local) > 0 {
		set[parsedIncludesLocal] = local
	}

	return set
}

func goMayHaveCIncludes(data []byte) bool {
	for p := 0; ; p++ {
		i := bytes.IndexByte(data[p:], '#')

		if i < 0 {
			return false
		}

		p += i

		if q := skipWSAndBlockComments(data, p+1); bytesHasPrefixAt(data, q, "include") || bytesHasPrefixAt(data, q, "import") {
			return true
		}
	}
}

// ScanGoImports (devtools/ymake/include_parsers/go_import_parser.rl6) reads the C includes of
// the comments at the head of a Go file only: at the start of each line it takes the
// whitespace and the block comments, then an import statement or a // comment; on anything
// else it stops at a var, func, type, const or interface and skips the rest of any other
// line, so a comment after code on its line or after the first declaration is not read.
func goCommentBodies(data []byte) [][]byte {
	var out [][]byte

	n, i := len(data), 0

	for i < n {
		for i < n {
			if c := data[i]; c == ' ' || c == '\t' || c == '\v' || c == '\f' || c == '\r' {
				i++

				continue
			}

			if data[i] == '/' && i+1 < n && data[i+1] == '*' {
				start := i + 2
				end := bytes.Index(data[start:], blockCommentClose)

				if end < 0 {
					return out
				}

				out = append(out, data[start:start+end])
				i = start + end + 2

				continue
			}

			break
		}

		if i >= n {
			break
		}

		if data[i] == '/' && i+1 < n && data[i+1] == '/' {
			start := i + 2

			for i < n && data[i] != '\n' {
				i++
			}

			out = append(out, data[start:i])

			continue
		}

		for _, keyword := range goDeclarationKeywords {
			if bytesHasPrefixAt(data, i, keyword) {
				return out
			}
		}

		next := bytes.IndexByte(data[i:], '\n')

		if next < 0 {
			return out
		}

		i += next + 1
	}

	return out
}

var goDeclarationKeywords = [...]string{"var", "func", "type", "const", "interface"}
