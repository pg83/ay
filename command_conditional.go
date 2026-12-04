package main

import (
	"slices"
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
	ref     *commandRef
	call    *commandCall
	choice  *commandIf
	word    ANY
	test    commandBool
}

type commandRef struct {
	macroRef
	nameID STR
	envID  ENV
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
	op     commandBoolOp
	invert bool
}

type commandBoolOp uint8

const (
	commandBoolEmpty commandBoolOp = iota + 1
	commandBoolParse
)

type structuredCommandParser struct {
	text  string
	pos   int
	depth int
}

func parseStructuredCommand(text string) structuredCommand {
	p := structuredCommandParser{text: text}

	return p.arguments(false)
}

type structuredTemplateKey struct {
	text      string
	macroBody bool
}

func (s *ConfState) structuredCommand(command *confCommand) structuredCommand {
	return s.parseStructuredTemplate(structuredTemplateKey{text: command.cmd}, true)
}

func (s *ConfState) structuredMacroBody(command *confCommand) structuredCommand {
	return s.parseStructuredTemplate(structuredTemplateKey{command.cmd, strings.ContainsRune(command.cmd, '\\')}, true)
}

func (s *ConfState) structuredTemplate(text string) structuredCommand {
	return s.parseStructuredTemplate(structuredTemplateKey{text: text}, false)
}

func (s *ConfState) parseStructuredTemplate(key structuredTemplateKey, declared bool) structuredCommand {
	if parsed, ok := s.structuredTemplates[key]; ok {
		return parsed
	}
	text := key.text
	if key.macroBody {
		// Macro bodies pass through makefile unescaping before command parsing.
		// Leave all variable references to the binding scope.
		var body strings.Builder
		body.Grow(len(text))
		for i := 0; i < len(text); i++ {
			if text[i] == '\\' && i+1 < len(text) {
				i++
			}
			body.WriteByte(text[i])
		}
		text = body.String()
	}
	parsed := parseStructuredCommand(text)
	// Variables can contain module-specific recipes. Bound the number of
	// their templates retained alongside the configuration declarations.
	if !declared && len(s.structuredTemplates) >= 256 {
		return parsed
	}
	if s.structuredTemplates == nil {
		s.structuredTemplates = make(map[structuredTemplateKey]structuredCommand)
	}
	s.structuredTemplates[key] = parsed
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
			args = append(args, commandArgument{keyword: "&&"})
			p.pos += 2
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
			ref.noUID = !ref.raw && strings.HasSuffix(ref.name, "__NO_UID__")

			if quote == 0 && p.text[start+1] != '{' && p.pos < len(p.text) && p.text[p.pos] == '(' {
				args := p.callArgs()

				if ref.name == "IF" {
					return commandTerm{choice: commandConditional(args)}
				}

				return commandTerm{call: &commandCall{name: ref.name, args: args}}
			}

			if ref.raw {
				ref.name = commandLiteral(ref.name, true)
			}

			return commandTerm{ref: &commandRef{macroRef: ref}, test: parseCommandBool(p.text[start:ref.end])}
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
			return commandTerm{literal: commandLiteral(p.text[start:p.pos], quote != 0)}
		default:
			p.pos++
		}
	}

	return commandTerm{literal: commandLiteral(p.text[start:p.pos], quote != 0)}
}

func commandLiteral(text string, quoted bool) string {
	if strings.ContainsRune(text, '\\') {
		text = string(appendCommandLiteral(nil, text, quoted))
	}
	if strings.Contains(text, "$(") {
		text = strings.ReplaceAll(text, "$(SOURCE_ROOT)", "$(S)")
		text = strings.ReplaceAll(text, "$(BUILD_ROOT)", "$(B)")
	}

	return text
}

func splitCommandArgs(args []ANY) (section, rest []ANY) {
	if end := slices.Index(args, 0); end >= 0 {
		return args[:end], args[end+1:]
	}
	return args, nil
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
	case "empty":
		return commandBool{op: commandBoolEmpty, invert: invert}
	case "parse_bool":
		return commandBool{op: commandBoolParse, invert: invert}
	default:
		return commandBool{}
	}
}

type commandBindings struct {
	locals     []confMacroBinding
	moduleVars []confMacroBinding
	env        Environment
	resolve    func(macroFlags, ANY) ANY
	conf       *Conf
	effects    *commandEffects
	depth      int
	// Planning visits inputs or outputs without materializing the command.
	// Nested call arguments still need values to bind the selected command.
	planning    bool
	discardArgs bool
	legacyCalls bool
	noUID       bool
}

// This effect flag records that an environment assignment came from a
// __NO_UID__ variable. It is not a command modifier.
const commandEnvNoUID macroFlags = modOutput << 1

type commandEffects struct {
	attribute      func(flags macroFlags, operand, value ANY) ANY
	attributeFlags macroFlags // zero accepts all command attributes
	inducedInclude func(kind STR, value ANY)
	endCommand     func()
	bindings       *BumpAllocator[confMacroBinding]
	argCache       *commandArgCache
}

func (b *commandBindings) usesAttribute(flags macroFlags) bool {
	return b.effects != nil && b.effects.attribute != nil &&
		(b.effects.attributeFlags == 0 || flags&b.effects.attributeFlags != 0)
}

// Some configured commands repeat a long, immutable list of search paths.
// Keep its rendered arguments available to share the same chunk across nodes.
type commandArgCache struct {
	name   string
	values []ANY
	arena  *BumpAllocator[ANY]
	prefix string
	args   []ANY
}

func (b *commandBindings) value(ref *commandRef) macroValues {
	if ref.raw {
		return macroValues{single: ref.name, one: true}
	}

	// Interned names are stable across bindings. Missing names can be
	// introduced by a later module, so only reuse successful lookups.
	if ref.nameID == 0 {
		ref.nameID = interned(ref.name)
	}

	if values, ok := macroLocalValues(ref.nameID, b.locals); ok {
		return macroValues{list: values}
	}

	if b.env.s == nil {
		return macroValues{}
	}

	if ref.envID == 0 && ref.nameID != 0 {
		id, _ := envTable.ids.get(ref.nameID)
		ref.envID = ENV(id)
	}

	return b.env.lookupValueENV(ref.envID, true)
}

func (b *commandBindings) lookup(ref *commandRef) macroValues {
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

func (b *commandBindings) operand(values macroValues, i int) ANY {
	if values.vfs != 0 {
		return values.vfs.any()
	}

	if values.one {
		return internAny(values.single)
	}

	return commandOperand(b.env, values.list[i])
}

func commandOperand(env Environment, arg ANY) ANY {
	if arg.vfs() == 0 && strHasDollar(arg) {
		// Makefile operands can carry deferred resource variables. Expand the
		// selected value as a scalar so it retains its argument boundary.
		return internAny(env.expandVariable(arg.string()))
	}

	return arg
}

func (b *commandBindings) condition(term *commandTerm) bool {
	if term.choice != nil {
		branch := b.selected(term.choice)

		if len(branch) == 1 && len(branch[0].terms) == 1 {
			return b.condition(&branch[0].terms[0])
		}
	}

	if term.test.op == 0 {
		throwFmt("IF expects a boolean condition")
	}

	return b.boolean(term)
}

func (b *commandBindings) boolean(term *commandTerm) bool {
	values := b.lookup(term.ref)
	n := values.count()

	if term.test.op == commandBoolEmpty {
		return (n == 0 || n == 1 && b.operand(values, 0) == strEmpty.any()) != term.test.invert
	}

	if n > 1 {
		throwFmt("parse_bool expects a single value")
	}

	return (n == 1 && stringIsTruthy(b.operand(values, 0).string())) != term.test.invert
}

func (b *commandBindings) selected(choice *commandIf) structuredCommand {
	if b.condition(&choice.condition) {
		return choice.then
	}

	return choice.otherwise
}

// Visit the same selected input operands during scheduling, before their
// producers have registered the resolved paths.
func (b commandBindings) visitInputs(command structuredCommand, visit func(ANY)) {
	b.planning, b.discardArgs = true, true
	b.resolve = func(_ macroFlags, operand ANY) ANY {
		visit(operand)
		return operand
	}
	b.appendArgs(nil, command)
}

func (b commandBindings) visitOutputs(command structuredCommand, visit func(macroFlags, ANY)) {
	b.planning, b.discardArgs = true, true
	b.resolve = nil
	b.env.resourceUses = nil
	b.effects = &commandEffects{attribute: func(flags macroFlags, _, value ANY) ANY {
		visit(flags, value)
		return value
	}}
	b.appendArgs(nil, command)
}

func (b *commandBindings) appendArgs(out []ANY, command structuredCommand) []ANY {
	for _, arg := range command {
		switch len(arg.terms) {
		case 0: // &&
			if !b.discardArgs {
				if b.effects == nil || b.effects.endCommand == nil {
					throwFmt("expected a single structured command")
				}
				b.effects.endCommand()
				out = append(out, 0)
			}
			continue
		case 1:
			out = b.appendTerm(out, &arg.terms[0], false)
			continue
		}

		mark := len(out)

		for i := range arg.terms {
			out = b.appendTerm(out, &arg.terms[i], true)
		}
		if b.discardArgs {
			continue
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

func (b *commandBindings) appendTerm(out []ANY, term *commandTerm, inline bool) []ANY {
	switch {
	case term.choice != nil:
		selected := b.selected(term.choice)

		if !inline {
			return b.appendArgs(out, selected)
		}

		switch len(selected) {
		case 0:
		case 1:
			for i := range selected[0].terms {
				out = b.appendTerm(out, &selected[0].terms[i], true)
			}
		default:
			throwFmt("IF in a structured command term must select one argument")
		}

		return out
	case term.call != nil:
		return b.appendCall(out, term.call)
	case term.ref == nil:
		if !b.discardArgs {
			if term.word == 0 {
				term.word = internAny(term.literal)
			}

			return append(out, term.word)
		}
		return out
	case term.test.op != 0:
		if !b.discardArgs && b.boolean(term) {
			return append(out, strEmpty.any())
		}

		return out
	default:
		return b.appendRef(out, term.ref)
	}
}

// A child scope carries changes to flags and bindings for its expansion.
func (b *commandBindings) nested() commandBindings {
	if b.depth == confMacroCallStackSize {
		throwFmt("recursion in structured command expansion")
	}

	scope := *b
	scope.depth++
	return scope
}

func (b *commandBindings) appendCall(out []ANY, call *commandCall) []ANY {
	if b.conf == nil {
		throwFmt("no configuration for command call %s", call.name)
	}

	program := b.conf.program
	var scratch [8]ANY
	argScope := b.nested()
	argScope.discardArgs = false
	args := argScope.appendArgs(scratch[:0], call.args)
	var legacyArgs [8]ANY
	if b.legacyCalls {
		// Legacy macros split the expanded arguments on commas and spaces.
		parts := legacyArgs[:0]
		for _, arg := range args {
			value := arg.string()
			if !strings.ContainsAny(value, ", ") {
				if value != "" {
					parts = append(parts, arg)
				}
				continue
			}
			for part := range strings.FieldsFuncSeq(value, func(r rune) bool { return r == ',' || r == ' ' }) {
				parts = append(parts, internAny(part))
			}
		}
		args = parts
	}

	name := internStr(call.name)
	command := program.commands[call.name]

	if len(args) > 0 && program.specializations[name][args[0]] != 0 {
		command = program.commands[call.name+":"+args[0].string()]
		args = args[1:]
	}

	if command == nil || command.macro == nil {
		throwFmt("unknown configured command %s", call.name)
	}

	return b.appendMacroCommand(out, command, args, call.name)
}

func (b *commandBindings) appendMacroCommand(out []ANY, command *confCommand, args []ANY, name string) []ANY {
	scope := b.nested()
	body := b.conf.state.structuredMacroBody(command)
	macro := command.macro
	if macro == nil {
		return scope.appendArgs(out, body)
	}

	outer := b.moduleVars
	if b.effects != nil && b.effects.bindings != nil {
		// Per-file calls have distinct operands. Keep their bindings only while
		// expanding the body so they do not fill the configuration cache.
		arena := b.effects.bindings
		previous := *arena
		defer func() { *arena = previous }()
		n := len(macro.sig.positional) + len(macro.sig.keywords) + btoi(macro.sig.vararg != 0)
		total := n + len(macro.locals) + len(outer)
		block := arena.alloc(total)[:total:total]
		clear(block[:n])
		_, failure := macro.sig.bind(args, arena)
		if failure != "" {
			throwFmt("%s: %s", name, failure)
		}
		bound := block[:n]
		for _, local := range macro.locals {
			bound = append(bound, confMacroBinding{name: local.name, values: []ANY{local.value}, bound: true})
		}
		scope.locals = append(bound, outer...)
		arena.commit(total - n)
		return scope.appendArgs(out, body)
	}

	binding := b.conf.state.bind(macro, args)
	if binding.failure != "" {
		throwFmt("%s: %s", name, binding.failure)
	}
	scope.locals = binding.locals
	if len(outer) != 0 {
		var scratch [16]confMacroBinding
		scope.locals = append(append(scratch[:0], binding.locals...), outer...)
	}
	return scope.appendArgs(out, body)
}

func (b *commandBindings) appendRef(out []ANY, ref *commandRef) []ANY {
	flags := ref.flags
	attributes := b.usesAttribute(flags)
	induced := !b.planning && flags&modInducedDeps != 0 && b.effects != nil && b.effects.inducedInclude != nil
	expandValue := b.conf != nil && !ref.raw && flags&^modHide == 0
	tracksInput := b.resolve != nil && (flags&modInput != 0 || !b.planning && flags&modTool != 0)
	tracksAttribute := attributes && (flags&(modOutput|modTmp) != 0 ||
		!b.planning && flags&(modCwd|modOutputInclude|modEnv|modKeyValue|modRequirements) != 0)
	if b.discardArgs && flags != 0 && !expandValue && !tracksInput && !tracksAttribute && !induced {
		return out
	}
	noUID := b.noUID || ref.noUID
	if flags&(modEnv|modKeyValue|modRequirements) != 0 {
		if attributes && !b.planning {
			if noUID && flags&modEnv != 0 {
				flags |= commandEnvNoUID
			}
			values := b.value(ref)
			for i := 0; i < values.count(); i++ {
				value := substMacroDeeply(values.at(i), b.locals, b.env, nil, substCommand)
				b.effects.attribute(flags, 0, internAny(value))
			}
		}

		return out
	}

	if flags&modHide != 0 && !expandValue && flags&(modInput|modTool) == 0 && !tracksAttribute && !induced {
		return out
	}

	var values macroValues

	discardArgs := b.discardArgs
	if expandValue {
		discardArgs = discardArgs || flags&modHide != 0
		values = b.value(ref)

		if values.one && values.vfs == 0 {
			text := values.single

			if text == "" {
				return out
			}

			if discardArgs {
				if !strings.ContainsAny(text, "$&") {
					return out
				}
			} else if plainCommandWord(text) {
				return append(out, internAny(text))
			}

			scope := b.nested()
			scope.discardArgs, scope.noUID = discardArgs, noUID
			return scope.appendArgs(out, b.conf.state.structuredTemplate(text))
		}
	} else {
		values = b.lookup(ref)

		if b.conf != nil && ref.raw && (induced || flags&(modInput|modTool|modCwd|modOutput|modOutputInclude|modTmp) != 0) {
			values.single = substMacroDeeply(values.single, b.locals, b.env, nil, substCommand)
		}
	}

	if values.count() == 0 || discardArgs && expandValue {
		return out
	}

	if b.effects != nil && b.effects.argCache != nil {
		cache := b.effects.argCache
		if ref.name == cache.name && flags == modPrefix && !strings.ContainsRune(ref.prefix, '$') &&
			len(values.list) > 0 && len(values.list) == len(cache.values) && &values.list[0] == &cache.values[0] {
			if cache.args == nil {
				mark := len(out)
				out = b.appendRefValues(out, &ref.macroRef, values, attributes, induced)
				cache.args, cache.prefix = cache.arena.list(out[mark:]...), ref.prefix
				return out
			}
			if cache.prefix == ref.prefix {
				return append(out, cache.args...)
			}
		}
	}
	return b.appendRefValues(out, &ref.macroRef, values, attributes, induced)
}

func plainCommandWord(text string) bool {
	return !strings.ContainsAny(text, "$ \\&\"'") && strings.IndexFunc(text, unicode.IsSpace) < 0
}

func (b *commandBindings) appendRefValues(out []ANY, ref *macroRef, values macroValues, attributes, induced bool) []ANY {
	flags := ref.flags
	prefix, suffix := ref.affixes(b.locals, b.env, nil, substCommand)
	var inducedKind STR
	if induced {
		inducedKind = internStr(substMacroDeeply(ref.induced, b.locals, b.env, nil, substCommand))
	}
	head, separate := strings.CutSuffix(prefix, " ")

	if separate {
		prefix = ""
		head = strings.TrimRight(head, " ")
	}

	for i := 0; i < values.count(); i++ {
		value := b.operand(values, i)
		if induced && value.vfs() == 0 && strHasDollar(value) {
			text := value.string()
			switch {
			case strings.HasPrefix(text, "$S/"):
				value = sourceClean(text[len("$S/"):]).any()
			case strings.HasPrefix(text, "$B/"):
				value = buildClean(text[len("$B/"):]).any()
			default:
				// Module assignments defer root bindings until the producing command.
				value = internAny(substMacroDeeply(text, b.locals, b.env, nil, substCommand))
			}
		}

		if (ref.ext != "" || ref.skipExt != "") && !ref.matchesExtension(value.relOrSelf().string()) {
			continue
		}
		if b.resolve != nil && (flags&modInput != 0 || !b.planning && flags&modTool != 0) {
			value = b.resolve(flags, value)
		}
		operand := value
		if prefix != "" || suffix != "" || flags&(modCutExt|modCutAllExt|modLastExt|modCutPath|modDefaultExt|modToUpper|modToLower|modComma) != 0 {
			modified, keep := applyMacroMods(ref, value.string(), prefix, suffix)
			if !keep {
				continue
			}
			value = internAny(modified)
		}
		if flags&modOutput == 0 {
			value = structuredPath(value, flags)
		}
		if attributes && (flags&(modOutput|modTmp) != 0 || !b.planning && flags&(modCwd|modOutputInclude) != 0) {
			value = b.effects.attribute(flags, operand, value)
		}
		if induced && value != strEmpty.any() {
			b.effects.inducedInclude(inducedKind, value)
		}
		if b.discardArgs || flags&(modHide|modCwd) != 0 {
			continue
		}
		if flags&modOutput != 0 {
			value = structuredPath(value, flags)
		}

		if separate {
			out = append(out, internAny(head))
		}
		out = append(out, value)
	}

	return out
}

func structuredPath(value ANY, flags macroFlags) ANY {
	if flags&(modRootRel|modRootDir) == 0 {
		return value
	}
	if file := value.vfs(); file != 0 && flags&modRootRel != 0 {
		return file.rel().any()
	}
	text := value.string()
	if vfsHasPrefix(text) || strings.HasPrefix(text, "$S/") || strings.HasPrefix(text, "$B/") || text == "$(S)" || text == "$(B)" {
		return internAny(bytesString(appendResolvedMacroPath(nil, text, flags, false)))
	}
	return value
}
