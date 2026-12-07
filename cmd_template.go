package main

import "strings"

const cmdCallDepthLimit = 256

const (
	cmdTermText CmdTermKind = iota + 1
	cmdTermVar
	cmdTermXfm
	cmdTermCall
)

type CmdTermKind uint8

type CmdTerm struct {
	kind  CmdTermKind
	idStr bool
	text  ANY
	name  STR
	env   ENV
	xfm   *CmdXfm
	call  *CmdCall
}

type CmdArg []CmdTerm

type CmdCommand []CmdArg

type CmdScript []CmdCommand

type CmdMod struct {
	fn   CmdFunc
	args []CmdArg
}

type CmdXfm struct {
	mods []CmdMod
	body CmdTerm
	slot int32
	cut  int
}

type CmdCall struct {
	name STR
	args CmdCommand
}

type CmdTemplate struct {
	script CmdScript
	slots  int32
}

type CmdParser struct {
	lex   CmdLexer
	tok   CmdTok
	text  string
	has   bool
	depth int
	slots int32
}

func parseCmdTemplate(src string) *CmdTemplate {
	p := CmdParser{lex: CmdLexer{src: src}}
	script := p.script()

	return &CmdTemplate{script: script, slots: p.slots}
}

func (p *CmdParser) peek() CmdTok {
	if !p.has {
		p.tok, p.text = p.lex.next()
		p.has = true
	}

	return p.tok
}

func (p *CmdParser) take() string {
	p.peek()
	p.has = false

	return p.text
}

func (p *CmdParser) accept(kind CmdTok) bool {
	if p.peek() != kind {
		return false
	}

	p.take()

	return true
}

func (p *CmdParser) expect(kind CmdTok) {
	if !p.accept(kind) {
		p.fail("unexpected token")
	}
}

func (p *CmdParser) skipSpaces() bool {
	return p.accept(cmdTokSpace)
}

func (p *CmdParser) fail(message string) {
	throwFmt("could not parse command (%d): %s\n%s", p.lex.pos, message, p.lex.src)
}

func (p *CmdParser) script() CmdScript {
	var script CmdScript

	p.skipSpaces()

	for p.accept(cmdTokCmdSep) {
		p.skipSpaces()
	}

	for p.peek() != cmdTokEnd {
		var command CmdCommand

		for {
			command = append(command, p.argument(false))

			separated := p.skipSpaces()

			if kind := p.peek(); kind == cmdTokEnd || kind == cmdTokCmdSep {
				break
			}

			if !separated {
				p.fail("expected an argument separator")
			}
		}

		script = append(script, command)

		for p.accept(cmdTokCmdSep) {
			p.skipSpaces()
		}
	}

	return script
}

func (p *CmdParser) argument(callArgument bool) CmdArg {
	var arg CmdArg

	for {
		kind := p.peek()

		if kind == cmdTokSpace || kind == cmdTokCmdSep || kind == cmdTokEnd || callArgument && kind == cmdTokRParen {
			break
		}

		if callArgument && kind == cmdTokLParen {
			p.fail("unexpected '(' in a macro argument")
		}

		switch kind {
		case cmdTokRaw, cmdTokNoop, cmdTokLParen, cmdTokRParen:
			var text strings.Builder

			for {
				text.WriteString(p.take())

				next := p.peek()

				if next != cmdTokRaw && next != cmdTokNoop && (callArgument || next != cmdTokLParen && next != cmdTokRParen) {
					break
				}
			}

			arg = append(arg, CmdTerm{kind: cmdTermText, idStr: p.depth > 0, text: internAny(cmdUnescapeRaw(text.String()))})
		case cmdTokVariable:
			name := p.take()[1:]

			if p.peek() == cmdTokLParen && p.callAhead() {
				p.take()

				arg = append(arg, p.call(name))
			} else {
				arg = append(arg, cmdVarTerm(name))
			}
		case cmdTokEvalBegin:
			p.take()

			arg = append(arg, p.transformation())
		case cmdTokSingleQuote, cmdTokDoubleQuote:
			arg = p.quoted(arg, kind)
		default:
			p.fail("expected an argument term")
		}
	}

	if len(arg) == 0 {
		p.fail("expected an argument")
	}

	return arg
}

func cmdVarTerm(name string) CmdTerm {
	id := internStr(name)

	return CmdTerm{kind: cmdTermVar, name: id, env: internEnvSTR(id)}
}

func (p *CmdParser) quoted(arg CmdArg, quote CmdTok) CmdArg {
	p.take()

	for !p.accept(quote) {
		switch p.peek() {
		case cmdTokRaw, cmdTokNoop:
			arg = append(arg, CmdTerm{kind: cmdTermText, text: internAny(cmdUnescapeQuoted(p.take()))})
		case cmdTokVariable:
			arg = append(arg, cmdVarTerm(p.take()[1:]))
		case cmdTokEvalBegin:
			p.take()

			arg = append(arg, p.transformation())
		default:
			p.fail("expected a quoted term or a closing quote")
		}
	}

	if len(arg) == 0 || len(arg) == 1 && arg[0].kind != cmdTermText {
		arg = append(arg, CmdTerm{kind: cmdTermText, text: strEmpty.any()})
	}

	return arg
}

func (p *CmdParser) transformation() CmdTerm {
	xfm := &CmdXfm{slot: p.slots}

	p.slots++

	if p.peek() == cmdTokIdentifier {
		name := p.take()

		if p.accept(cmdTokEvalEnd) {
			xfm.body = cmdVarTerm(name)

			return CmdTerm{kind: cmdTermXfm, xfm: xfm}
		}

		for {
			fn, ok := cmdFuncByName[name]

			if !ok {
				throwFmt("unknown modifier %s", name)
			}

			mod := CmdMod{fn: fn}

			if p.accept(cmdTokModArg) {
				var arg CmdArg

				for done := false; !done; {
					switch p.peek() {
					case cmdTokModText:
						arg = append(arg, CmdTerm{kind: cmdTermText, text: internAny(cmdUnescapeRaw(p.take()))})
					case cmdTokModVar:
						arg = append(arg, cmdVarTerm(p.take()[1:]))
					case cmdTokModEval:
						text := p.take()

						arg = append(arg, cmdVarTerm(text[2:len(text)-1]))
					default:
						done = true
					}
				}

				mod.args = append(mod.args, arg)
			}

			xfm.mods = append(xfm.mods, mod)

			if !p.accept(cmdTokModSep) {
				break
			}

			if p.peek() != cmdTokIdentifier {
				p.fail("expected a modifier name")
			}

			name = p.take()
		}

		p.expect(cmdTokModEnd)
	}

	xfm.cut = len(xfm.mods)

	for i, mod := range xfm.mods {
		if mod.fn.preevaluated() {
			xfm.cut = i

			break
		}
	}

	switch p.peek() {
	case cmdTokIdentifier:
		xfm.body = cmdVarTerm(p.take())
	case cmdTokString:
		text := p.take()

		xfm.body = CmdTerm{kind: cmdTermText, text: internAny(cmdUnescapeQuoted(text[1 : len(text)-1]))}
	default:
		p.fail("expected a transformation body")
	}

	p.expect(cmdTokEvalEnd)

	return CmdTerm{kind: cmdTermXfm, xfm: xfm}
}

func (p *CmdParser) callAhead() bool {
	scanner := p.lex.clone()
	depth := 1
	previous := cmdTokLParen

	for {
		kind, _ := scanner.next()

		switch {
		case kind == cmdTokEnd || kind == cmdTokCmdSep:
			return false
		case kind == cmdTokLParen:
			if previous != cmdTokVariable {
				return false
			}

			depth++

			if depth > cmdCallDepthLimit {
				p.fail("macro call nesting limit exceeded")
			}
		case kind == cmdTokRParen:
			depth--

			if depth == 0 {
				return true
			}
		}

		previous = kind
	}
}

func (p *CmdParser) call(name string) CmdTerm {
	call := &CmdCall{name: internStr(name)}

	p.depth++

	if p.depth > cmdCallDepthLimit {
		p.fail("macro call nesting limit exceeded")
	}

	p.skipSpaces()

	if !p.accept(cmdTokRParen) {
		for {
			call.args = append(call.args, p.argument(true))

			separated := p.skipSpaces()

			if p.accept(cmdTokRParen) {
				break
			}

			if !separated {
				p.fail("expected a macro argument separator")
			}
		}
	}

	p.depth--

	return CmdTerm{kind: cmdTermCall, call: call}
}

func cmdUnescapeRaw(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}

	var b strings.Builder

	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++

			if i == len(s) {
				throwFmt("incomplete escape sequence in %s", s)
			}
		}

		b.WriteByte(s[i])
	}

	return b.String()
}

func cmdUnescapeQuoted(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}

	var b strings.Builder

	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			i++

			if i == len(s) {
				throwFmt("incomplete escape sequence in %s", s)
			}

			if c := s[i]; c != '\'' && c != '"' && c != '\\' && c != '/' {
				b.WriteByte('\\')
			}
		}

		b.WriteByte(s[i])
	}

	return b.String()
}
