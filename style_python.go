package main

import (
	"strconv"
	"strings"
	"text/scanner"
)

// stylePython reads the literal declarations used by the lint plugins.
// Keep token positions so declarations can be read in their own scope.
type stylePython struct {
	scan   scanner.Scanner
	source string
	text   string
	kind   rune
	offset int
	indent int
	line   int
}

func newStylePython(file, source string) *stylePython {
	p := &stylePython{source: source}
	p.scan.Init(strings.NewReader(source))
	p.scan.Filename, p.scan.Mode = file, scanner.ScanIdents
	p.next()

	return p
}

func (p *stylePython) next() {
	for {
		switch p.scan.Peek() {
		case ' ', '\t', '\r', '\n', '\f':
			p.scan.Next()
		case '#':
			for c := p.scan.Next(); c != '\n' && c != scanner.EOF; c = p.scan.Next() {
			}
		default:
			goto token
		}
	}

token:
	pos := p.scan.Pos()
	p.offset, p.indent = pos.Offset, -1

	if pos.Line != p.line {
		p.indent = pos.Column - 1
	}

	switch quote := p.scan.Peek(); quote {
	case '\'', '"':
		p.kind = scanner.String
		p.scanString(byte(quote))
	default:
		p.kind = p.scan.Scan()
	}

	end := p.scan.Pos()
	p.line, p.text = end.Line, p.source[pos.Offset:end.Offset]
}

func (p *stylePython) scanString(quote byte) {
	start := p.offset
	width := pythonQuoteWidth(p.source[start:])

	for range width {
		p.scan.Next()
	}

	for p.scan.Peek() != scanner.EOF {
		if i := p.scan.Pos().Offset; p.source[i] == quote && strings.HasPrefix(p.source[i:], p.source[start:start+width]) {
			for range width {
				p.scan.Next()
			}

			return
		}

		if p.scan.Next() == '\\' {
			p.scan.Next()
		}
	}

	throwFmt("%s: unterminated Python string", p.scan.Filename)
}

func pythonQuoteWidth(text string) int {
	if len(text) >= 3 && text[0] == text[1] && text[1] == text[2] {
		return 3
	}

	return 1
}

func (p *stylePython) ident() string {
	if p.kind != scanner.Ident {
		throwFmt("%s: expected a Python name, got %q", p.scan.Filename, p.text)
	}

	name := p.text
	p.next()

	return name
}

func (p *stylePython) literal() string {
	if p.kind != scanner.String {
		throwFmt("%s: expected a Python string, got %q", p.scan.Filename, p.text)
	}

	width := pythonQuoteWidth(p.text)
	value := p.text[width : len(p.text)-width]
	p.next()

	if !strings.ContainsRune(value, '\\') && p.kind != scanner.String {
		return value
	}

	var decoded strings.Builder

	for {
		before, rest, escaped := strings.Cut(value, "\\")
		decoded.WriteString(before)

		if !escaped {
			break
		}

		switch rest[0] {
		case '\'', '"':
			decoded.WriteByte(rest[0])
			value = rest[1:]
		case '\n':
			value = rest[1:]
		default:
			char, _, tail, err := strconv.UnquoteChar(value[len(before):], 0)
			if err != nil {
				throwFmt("%s: unsupported Python string escape in %q", p.scan.Filename, value)
			}

			decoded.WriteRune(char)
			value = tail
		}
	}

	if p.kind == scanner.String {
		decoded.WriteString(p.literal())
	}

	return decoded.String()
}

func (p *stylePython) expect(token string) {
	if p.text != token {
		throwFmt("%s: expected %q in Python declaration, got %q", p.scan.Filename, token, p.text)
	}

	p.next()
}

func (p *stylePython) items(end string, item func()) {
	for p.text != end {
		item()

		if p.text != end {
			p.expect(",")
		}
	}

	p.next()
}

func (p *stylePython) sequence(item func()) {
	if p.text == "[" {
		p.next()
		p.items("]", item)

		return
	}

	p.expect("(")
	p.items(")", item)
}

type stylePythonDecls struct {
	file, source string
	values       map[[2]string]int
}

func readStylePythonDecls(file, source string) stylePythonDecls {
	d := stylePythonDecls{file, source, map[[2]string]int{}}
	p := newStylePython(file, source)
	scope, bodyIndent, depth := "", -1, 0

	for p.kind != scanner.EOF {
		if depth == 0 && p.indent == 0 {
			scope, bodyIndent = "", -1

			if p.text == "class" {
				p.next()
				scope = p.ident()

				continue
			}
		}

		if depth == 0 && scope != "" && bodyIndent == -1 && p.indent > 0 {
			bodyIndent = p.indent
		}

		if depth == 0 && p.kind == scanner.Ident && (p.indent == 0 || bodyIndent > 0 && p.indent == bodyIndent) {
			name := p.ident()

			if p.text == "=" {
				p.next()
				d.values[[2]string{scope, name}] = p.offset
			}

			continue
		}

		switch p.text {
		case "(", "[", "{":
			depth++
		case ")", "]", "}":
			depth--
		}

		p.next()
	}

	return d
}

func (d stylePythonDecls) declaration(scope, name string) *stylePython {
	offset, ok := d.values[[2]string{scope, name}]

	if !ok {
		throwFmt("%s: missing Python declaration %s", d.file, name)
	}

	return newStylePython(d.file, d.source[offset:])
}

func (d stylePythonDecls) value(p *stylePython) string {
	for remaining := len(d.values); p.kind != scanner.String; remaining-- {
		if remaining == 0 {
			throwFmt("%s: circular Python declaration", d.file)
		}

		scope, name := "", p.ident()

		if p.text == "." {
			p.next()
			scope, name = name, p.ident()
		}

		p = d.declaration(scope, name)
	}

	return p.literal()
}
