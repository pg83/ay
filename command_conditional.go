package main

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Structured commands distinguish an argument list from the terms of one
// argument. An IF can stand for either, depending on where the call appears.
type structuredCommand []commandArgument

type commandArgument struct {
	terms   []commandTerm
	keyword string
}

type commandTerm struct {
	literal string
	ref     *macroRef
	call    *commandCall
	choice  *commandIf
	test    commandBool
}

type commandCall struct {
	name string
	args structuredCommand
}

type commandIf struct {
	condition commandTerm
	then      structuredCommand
	otherwise structuredCommand
}

type commandBool struct {
	op     string
	invert bool
}

type structuredCommandParser struct {
	text  string
	pos   int
	depth int
}

func parseStructuredCommand(text string) structuredCommand {
	p := structuredCommandParser{text: text}

	return p.arguments(false)
}

func (s *ConfState) structuredCommand(command *confCommand) structuredCommand {
	return cachedStructuredCommand(&s.structuredCommands, command, command.cmd)
}

func (s *ConfState) structuredMacroBody(command *confCommand) structuredCommand {
	if parsed, ok := s.structuredMacroBodies[command]; ok {
		return parsed
	}

	// A command macro's body is substituted before it enters the caller's
	// command expression. This makes escaped command modifiers active.
	text := substMacroDeeply(command.cmd, nil, Environment{}, nil, &substPolicy{makefile: true})

	return cachedStructuredCommand(&s.structuredMacroBodies, command, text)
}

func cachedStructuredCommand(cache *map[*confCommand]structuredCommand, command *confCommand, text string) structuredCommand {
	if parsed, ok := (*cache)[command]; ok {
		return parsed
	}

	parsed := parseStructuredCommand(text)

	if *cache == nil {
		*cache = make(map[*confCommand]structuredCommand)
	}

	(*cache)[command] = parsed

	return parsed
}

func (p *structuredCommandParser) arguments(inCall bool) structuredCommand {
	var args structuredCommand

	for p.pos < len(p.text) {
		text := p.text[p.pos:]
		r, n := utf8.DecodeRuneInString(text)

		switch {
		case unicode.IsSpace(r):
			p.pos += n
		case inCall && r == ')':
			p.pos++

			return args
		case strings.HasPrefix(text, "&&"):
			throwFmt("expected a single structured command: %s", p.text)
		default:
			args = append(args, p.argument(inCall))
		}
	}

	if inCall {
		throwFmt("unclosed call in structured command: %s", p.text)
	}

	return args
}

func (p *structuredCommandParser) argument(inCall bool) commandArgument {
	var arg commandArgument
	var quoted bool

	for !p.argumentEnd(inCall) {
		switch ch := p.text[p.pos]; ch {
		case '\'', '"':
			quoted = true
			p.pos++
			first := len(arg.terms)

			for p.pos < len(p.text) && p.text[p.pos] != ch {
				arg.terms = append(arg.terms, p.term(ch, inCall))
			}

			if p.pos == len(p.text) {
				throwFmt("unclosed quote in structured command: %s", p.text)
			}

			p.pos++

			// A quoted variable is a term of one argument, even on its own.
			if len(arg.terms) == first || len(arg.terms) == 1 && arg.terms[0].ref != nil {
				arg.terms = append(arg.terms, commandTerm{})
			}
		default:
			arg.terms = append(arg.terms, p.term(0, inCall))
		}
	}

	if inCall && !quoted && len(arg.terms) == 1 {
		switch arg.terms[0].literal {
		case "THEN", "ELSE":
			arg.keyword = arg.terms[0].literal
		}
	}

	return arg
}

func (p *structuredCommandParser) argumentEnd(inCall bool) bool {
	text := p.text[p.pos:]
	r, _ := utf8.DecodeRuneInString(text)

	return text == "" || unicode.IsSpace(r) || inCall && r == ')' || strings.HasPrefix(text, "&&")
}

func (p *structuredCommandParser) term(quote byte, inCall bool) commandTerm {
	start := p.pos

	if p.text[start] == '$' {
		if ref, ok := scanMacroRef(p.text, start, true); ok {
			p.pos = ref.end

			if quote == 0 && p.text[start+1] != '{' && p.pos < len(p.text) && p.text[p.pos] == '(' {
				args := p.callArgs()

				if ref.name == "IF" {
					return commandTerm{choice: commandConditional(args)}
				}

				return commandTerm{call: &commandCall{name: ref.name, args: args}}
			}

			return commandTerm{ref: &ref, test: parseCommandBool(p.text[start:ref.end])}
		}
	}

	for p.pos < len(p.text) {
		ch := p.text[p.pos]

		if quote == 0 {
			if p.argumentEnd(inCall) || ch == '\'' || ch == '"' {
				break
			}

			if inCall && ch == '(' {
				throwFmt("unexpected '(' in structured command call: %s", p.text)
			}
		} else if ch == quote {
			break
		}

		switch {
		case ch == '\\' && p.pos+1 < len(p.text):
			p.pos += 2
		case ch == '$' && strings.HasPrefix(p.text[p.pos:], "$("):
			p.pos = cmdNoopEnd(p.text, p.pos)
		case ch == '$' && p.pos != start:
			// The next term can be a variable, transformation or call.
			return commandLiteral(p.text[start:p.pos], quote != 0)
		default:
			p.pos++
		}
	}

	return commandLiteral(p.text[start:p.pos], quote != 0)
}

func commandLiteral(text string, quoted bool) commandTerm {
	if strings.ContainsRune(text, '\\') {
		text = string(appendCommandLiteral(nil, text, quoted))
	}

	return commandTerm{literal: text}
}

func (p *structuredCommandParser) callArgs() structuredCommand {
	p.depth++

	if p.depth > 256 {
		throwFmt("structured command call nesting limit exceeded")
	}

	p.pos++
	args := p.arguments(true)
	p.depth--

	return args
}

func commandConditional(args structuredCommand) *commandIf {
	var call commandIf
	var branch *structuredCommand
	hasCondition := false

	// THEN and ELSE are array keywords. Omitted arrays are empty, and
	// repeated keywords append their arguments in source order.
	for _, arg := range args {
		switch arg.keyword {
		case "THEN":
			branch = &call.then
		case "ELSE":
			branch = &call.otherwise
		default:
			switch {
			case branch != nil:
				*branch = append(*branch, arg)
			case !hasCondition && len(arg.terms) == 1:
				call.condition, hasCondition = arg.terms[0], true
			default:
				throwFmt("IF expects a single condition term")
			}
		}
	}

	if !hasCondition {
		throwFmt("IF expects a condition")
	}

	return &call
}

func parseCommandBool(text string) commandBool {
	body, ok := strings.CutPrefix(text, "${")

	if !ok {
		return commandBool{}
	}

	// These unary modifiers take no arguments. The rightmost modifier
	// produces the boolean, and each enclosing not negates it.
	mods, _, _ := strings.Cut(body, ":")
	invert := false

	for rest, ok := strings.CutPrefix(mods, "not;"); ok; rest, ok = strings.CutPrefix(mods, "not;") {
		mods = rest
		invert = !invert
	}

	switch mods {
	case "empty", "parse_bool":
		return commandBool{op: mods, invert: invert}
	default:
		return commandBool{}
	}
}

type commandBindings struct {
	locals  []confMacroBinding
	env     Environment
	resolve func(macroFlags, ANY) ANY
	output  func(string) VFS
	setEnv  func(string)
	conf    *Conf
	depth   int
}

func (b commandBindings) value(ref *macroRef) macroValues {
	if ref.raw {
		return macroValues{single: commandLiteral(ref.name, true).literal, one: true}
	}

	values, _ := macroLookup(ref.name, b.locals, b.env, nil, substCommand)

	return values
}

func (b commandBindings) lookup(ref *macroRef) macroValues {
	values := b.value(ref)

	if !ref.raw && values.one && values.vfs == 0 {
		value := substMacroDeeply(values.single, b.locals, b.env, nil, substVariables)

		if value == "" {
			return macroValues{}
		}

		if strings.ContainsAny(value, " \t\r\n\\\"'") {
			return macroValues{list: appendQuotedWords(nil, value, 1)}
		}

		values.single = value
	}

	return values
}

func (b commandBindings) operand(values macroValues, i int) ANY {
	if values.vfs != 0 {
		return values.vfs.any()
	}

	if values.one {
		return internAny(values.single)
	}

	arg := values.list[i]

	if arg.vfs() == 0 && strHasDollar(arg) {
		// Makefile operands can carry deferred resource variables. Expand the
		// selected value as a scalar so it retains its argument boundary.
		return internAny(b.env.expandVariable(arg.string()))
	}

	return arg
}

func (b commandBindings) condition(term commandTerm) bool {
	if term.choice != nil {
		branch := b.selected(term.choice)

		if len(branch) == 1 && len(branch[0].terms) == 1 {
			return b.condition(branch[0].terms[0])
		}
	}

	if term.test.op == "" {
		throwFmt("IF expects a boolean condition")
	}

	return b.boolean(term)
}

func (b commandBindings) boolean(term commandTerm) bool {
	values := b.lookup(term.ref)
	n := values.count()

	if term.test.op == "empty" {
		return (n == 0 || n == 1 && b.operand(values, 0) == strEmpty.any()) != term.test.invert
	}

	if n > 1 {
		throwFmt("parse_bool expects a single value")
	}

	return (n == 1 && stringIsTruthy(b.operand(values, 0).string())) != term.test.invert
}

func (b commandBindings) selected(choice *commandIf) structuredCommand {
	if b.condition(choice.condition) {
		return choice.then
	}

	return choice.otherwise
}

// Visit the same selected input operands during scheduling, before their
// producers have registered the resolved paths.
func (b commandBindings) visitInputs(command structuredCommand, visit func(ANY)) {
	for _, arg := range command {
		for _, term := range arg.terms {
			switch {
			case term.choice != nil:
				b.visitInputs(b.selected(term.choice), visit)
			case term.ref != nil && term.ref.flags&modInput != 0:
				values := b.lookup(term.ref)

				for i := 0; i < values.count(); i++ {
					visit(b.operand(values, i))
				}
			}
		}
	}
}

func (b commandBindings) appendArgs(out []ANY, command structuredCommand) []ANY {
	for _, arg := range command {
		if len(arg.terms) == 1 {
			out = b.appendTerm(out, arg.terms[0], false)

			continue
		}

		mark := len(out)

		for _, term := range arg.terms {
			out = b.appendTerm(out, term, true)
		}

		var scratch [128]byte
		word := scratch[:0]

		for _, part := range out[mark:] {
			word = appendANYText(word, part)
		}

		out = append(out[:mark], internAny(bytesString(word)))
	}

	return out
}

func (b commandBindings) appendTerm(out []ANY, term commandTerm, inline bool) []ANY {
	switch {
	case term.choice != nil:
		selected := b.selected(term.choice)

		if !inline {
			return b.appendArgs(out, selected)
		}

		switch len(selected) {
		case 0:
		case 1:
			for _, term := range selected[0].terms {
				out = b.appendTerm(out, term, true)
			}
		default:
			throwFmt("IF in a structured command term must select one argument")
		}

		return out
	case term.call != nil:
		return b.appendCall(out, term.call)
	case term.ref == nil:
		return append(out, internAny(term.literal))
	case term.test.op != "":
		if b.boolean(term) {
			return append(out, strEmpty.any())
		}

		return out
	default:
		return b.appendRef(out, term.ref)
	}
}

func (b commandBindings) nested() commandBindings {
	if b.depth == confMacroCallStackSize {
		throwFmt("recursion in structured command expansion")
	}

	b.depth++

	return b
}

func (b commandBindings) appendCall(out []ANY, call *commandCall) []ANY {
	if b.conf == nil {
		throwFmt("no configuration for command call %s", call.name)
	}

	program := b.conf.program
	var scratch [8]ANY
	args := b.nested().appendArgs(scratch[:0], call.args)
	name := internStr(call.name)
	macro := program.macros[name]
	command := program.commands[call.name]

	if len(args) > 0 && program.specializations[name][args[0]] != 0 {
		command = program.commands[call.name+":"+args[0].string()]
	}

	if macro == nil || command == nil {
		throwFmt("unknown configured command %s", call.name)
	}

	binding := b.conf.state.bind(macro, args)

	if binding.failure != "" {
		throwFmt("%s: %s", call.name, binding.failure)
	}

	b = b.nested()
	b.locals = binding.locals

	return b.appendArgs(out, b.conf.state.structuredMacroBody(command))
}

func (b commandBindings) appendRef(out []ANY, ref *macroRef) []ANY {
	if b.setEnv != nil && ref.flags&modEnv != 0 {
		values := b.value(ref)

		for i := 0; i < values.count(); i++ {
			b.setEnv(substMacroDeeply(values.at(i), b.locals, b.env, nil, substCommand))
		}

		return out
	}

	declaresOutput := b.output != nil && ref.flags&modOutput != 0

	if ref.flags&modHide != 0 && ref.flags&(modInput|modTool) == 0 && !declaresOutput {
		return out
	}

	var values macroValues

	if b.conf != nil && ref.flags == 0 && !ref.raw {
		values = b.value(ref)

		if values.one && values.vfs == 0 {
			text := values.single

			if text == "" {
				return out
			}

			if !strings.ContainsAny(text, "$ \\&\"'") && strings.IndexFunc(text, unicode.IsSpace) < 0 {
				return append(out, internAny(text))
			}

			return b.nested().appendArgs(out, parseStructuredCommand(text))
		}
	} else {
		values = b.lookup(ref)

		if b.conf != nil && ref.raw && ref.flags&(modInput|modTool) != 0 {
			values.single = substMacroDeeply(values.single, b.locals, b.env, nil, substCommand)
		}
	}

	if values.count() == 0 {
		return out
	}

	prefix, suffix := ref.affixes(b.locals, b.env, nil, substCommand)
	head, separate := strings.CutSuffix(prefix, " ")

	if separate {
		prefix = ""
		head = strings.TrimRight(head, " ")
	}

	for i := 0; i < values.count(); i++ {
		value := b.operand(values, i)

		if ref.flags&(modInput|modTool) != 0 {
			value = b.resolve(ref.flags, value)
		}

		if ref.flags&modHide != 0 && !declaresOutput {
			continue
		}

		if file := value.vfs(); file != 0 && ref.flags&modRootRel != 0 {
			value = file.rel().any()
		}

		if ref.flags&^(modInput|modTool) == 0 {
			out = append(out, value)

			continue
		}

		if value, keep := applyMacroMods(ref, value.string(), prefix, suffix); keep {
			var arg ANY

			if declaresOutput {
				arg = b.output(value).any()

				if ref.flags&modHide != 0 {
					continue
				}
			} else {
				arg = internAny(value)
			}

			if separate {
				out = append(out, internAny(head))
			}

			out = append(out, arg)
		}
	}

	return out
}
