package main

import (
	"slices"
	"strings"
	"unicode"
)

type SourceTextRange struct{ Start, End int }
type SourceTextTracker struct{ ranges []SourceTextRange }

func (e Environment) setTextInputs(id ENV, ranges []SourceTextRange) {
	if len(ranges) == 0 {
		return
	}

	if e.s.textInputs == nil {
		e.s.textInputs = make(map[ENV][]SourceTextRange)
	}

	e.s.textInputs[id] = ranges
}

func (t *SourceTextTracker) replace(start, end, size int, inserted []SourceTextRange) {
	var next []SourceTextRange

	delta := size - (end - start)

	for _, r := range t.ranges {
		if r.Start < start {
			next = append(next, SourceTextRange{r.Start, min(r.End, start)})
		}

		if r.End > end {
			next = append(next, SourceTextRange{max(r.Start, end) + delta, r.End + delta})
		}
	}

	for _, r := range inserted {
		next = append(next, SourceTextRange{start + r.Start, start + r.End})
	}

	t.ranges = next
}

func (t *SourceTextTracker) contains(start, end int) bool {
	for _, r := range t.ranges {
		if r.Start < end && r.End > start {
			return true
		}
	}

	return false
}

func (t *SourceTextTracker) literal(pos int) bool {
	return t != nil && t.contains(pos, pos+1)
}

func expandSourceScalarInputSTR(value string, env Environment) (STR, []SourceTextRange) {
	if len(env.s.textInputs) == 0 {
		return expandSourceScalarVarRefSTR(value, env), nil
	}

	value, ranges := expandSourceScalarInputValue(value, env)

	return internStr(value), ranges
}

func expandSourceScalarInputValue(value string, env Environment) (string, []SourceTextRange) {
	if len(env.s.textInputs) == 0 {
		return expandSourceScalarVarRef(value, env), nil
	}

	var track SourceTextTracker

	value = expandMakeExpressionTracked(value, env, pathArgumentsReservedVar, &track)

	return value, track.ranges
}

func runProgramSourceInputArguments(args []ANY, env Environment) []ANY {
	if len(env.s.textInputs) == 0 {
		return runProgramSourceArguments(args, env)
	}

	words, text := runProgramSourceArgumentValues(args, env, true)

	var out []ANY

	section := kwARGS.any()

	for i, word := range words {
		if runProgramKeywords.has(uint32(word.str())) {
			section = word
		}

		if text[i] && (section == kwIN.any() || section == kwIN_DEPS.any()) {
			out = append(out, kwIN_NOPARSE.any(), word, section)
		} else {
			out = append(out, word)
		}
	}

	return out
}

func prepareRunProgramInputArguments(args []ANY, env Environment) ([]ANY, []ANY) {
	if len(env.s.textInputs) == 0 {
		return prepareRunProgramArguments(args, env), nil
	}

	var parsed, text []ANY

	var spanBuf [16]SourceTextRange

	for _, arg := range args {
		var track SourceTextTracker

		argText := arg.string()
		value := continueConfigMacroBodyTracked(argText, env, nil, &track)
		whole := value == argText && (arg.vfs() != 0 || !vfsHasPrefix(argText))

		for _, span := range appendTrackedWordSpans(spanBuf[:0], value, func(r rune) bool { return r == ' ' || r == ',' }, &track) {
			word := arg

			if !whole || span.Start != 0 || span.End != len(value) {
				word = internAny(value[span.Start:span.End])
			}

			if track.contains(span.Start, span.End) {
				text = append(text, word)
			} else {
				parsed = append(parsed, word)
			}
		}
	}

	return parsed, text
}

func expandSourceInputTokens(args []ANY, env Environment, phase TokenExpansion) ([]ANY, []ANY) {
	if len(env.s.textInputs) == 0 {
		return expandTokens(args, env, false, phase), nil
	}

	var parsed, text []ANY

	var spanBuf [16]SourceTextRange

	for _, arg := range args {
		if !strHasDollar(arg.str().any()) {
			parsed = append(parsed, arg)

			continue
		}

		var track SourceTextTracker

		value := expandTokenTrackedView(arg.string(), env, phase, &track)

		for _, span := range appendTrackedWordSpans(spanBuf[:0], value, unicode.IsSpace, &track) {
			word := internAny(value[span.Start:span.End])

			if track.contains(span.Start, span.End) {
				text = append(text, word)
			} else {
				parsed = append(parsed, word)
			}
		}
	}

	return parsed, text
}

type sourceTextAppend struct {
	id ENV
	// The ranges of the value before the statement, and the ones of the files it appends.
	kept, added []SourceTextRange
}

// The ranges the variable holds after the statement. The ranges a store holds are shared
// with the stores cloned from it and never change in place, so the ones kept are copied
// only when the statement appends files of its own.
func (a *sourceTextAppend) ranges() []SourceTextRange {
	if len(a.added) == 0 {
		return a.kept
	}

	return slices.Concat(a.kept, a.added)
}

func captureSourceTextAppend(v *UnknownStmt, env Environment) *sourceTextAppend {
	if v.Name != tokSetAppend || len(v.Args) == 0 || len(env.s.textInputs) == 0 {
		return nil
	}

	id := internEnvSTR(v.Args[0].str())

	if strHasDollar(v.Args[0].str().any()) {
		id = internEnv(expandStmtToken(v.Args[0].string(), env))
	}

	out := &sourceTextAppend{id: id, kept: env.s.textInputs[id]}

	if !appendTakesSourceText(v.Args[1:], env) {
		return out
	}

	offset := 0

	if n := env.stringLen(id); n != 0 {
		offset = n + 1
	}

	var spanBuf [16]SourceTextRange

	// The ranges index the value the statement stores: its arguments expanded with the
	// directory variables kept and the escaped references unescaped (the SET_APPEND
	// branch of collectStmts).
	withRootsDeferred(env, func() {
		for _, arg := range v.Args[1:] {
			text := arg.string()

			if strings.HasPrefix(text, `\$`) {
				offset += len(text)

				continue
			}

			if !strHasDollar(arg.str().any()) {
				offset += len(text) + 1

				continue
			}

			var track SourceTextTracker

			value := expandTokenTrackedView(text, env, tokenExpandLazy, &track)

			for _, span := range appendTrackedWordSpans(spanBuf[:0], value, unicode.IsSpace, &track) {
				size := span.End - span.Start

				if track.contains(span.Start, span.End) {
					out.added = append(out.added, SourceTextRange{offset, offset + size})
				}

				offset += size + 1
			}
		}
	})

	return out
}

// Whether the arguments of a SET_APPEND take the text of a declared file: their expansion
// substitutes a variable that holds some (substMacroAppend takes the ranges of the
// variables it substitutes only). The statement expands its arguments with expandTokens
// right after (the SET_APPEND branch of collectStmts), memoized with the variables each
// expansion reads, so the check reads those variables instead of expanding again.
func appendTakesSourceText(args []ANY, env Environment) bool {
	const tag = expansionTokens | uint32(tokenExpandLazy)<<4

	takes := false

	withRootsDeferred(env, func() {
		for _, arg := range args {
			if !strHasDollar(arg.str().any()) || strings.HasPrefix(arg.string(), `\$`) || strExpandsToSelf[tokenExpandLazy].has(uint32(arg.str())) {
				continue
			}

			key := expansionKey(uint32(arg.str()), tag)
			reads, ok := expansionMemo.readsOf(key, env)

			if !ok {
				// An expansion that reads no variable is not memoized but marked as one
				// that keeps the text as it is.
				if expandTokens([]ANY{arg}, env, false, tokenExpandLazy); strExpandsToSelf[tokenExpandLazy].has(uint32(arg.str())) {
					continue
				}

				if reads, ok = expansionMemo.readsOf(key, env); !ok {
					takes = true

					return
				}
			}

			for _, read := range reads {
				if len(env.s.textInputs[read.id]) > 0 {
					takes = true

					return
				}
			}
		}
	})

	return takes
}

// A tracked range is one declared file: each match of the late glob of DECLARE_IN_DIRS is an
// element of its own (TModuleBuilder::LateGlobStatement, devtools/ymake/module_builder.cpp),
// so a separator inside the range belongs to the file name.
func appendTrackedWordSpans(spans []SourceTextRange, value string, space func(rune) bool, track *SourceTextTracker) []SourceTextRange {
	var kept map[int]bool

	if track != nil {
		for _, r := range track.ranges {
			start, end := min(r.Start, len(value)), min(r.End, len(value))

			for i, c := range value[start:end] {
				if space(c) {
					if kept == nil {
						kept = map[int]bool{}
					}

					kept[start+i] = true
				}
			}
		}
	}

	if kept == nil {
		return appendSourceWordSpans(spans, value, space)
	}

	start := -1

	for i, r := range value {
		if space(r) && !kept[i] {
			if start >= 0 {
				spans = append(spans, SourceTextRange{start, i})
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}

	if start >= 0 {
		spans = append(spans, SourceTextRange{start, len(value)})
	}

	return spans
}

func sourceWordSpans(value string, space func(rune) bool) []SourceTextRange {
	return appendSourceWordSpans(nil, value, space)
}

func appendSourceWordSpans(spans []SourceTextRange, value string, space func(rune) bool) []SourceTextRange {
	start := -1

	for i, r := range value {
		if space(r) {
			if start >= 0 {
				spans = append(spans, SourceTextRange{start, i})
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}

	if start >= 0 {
		spans = append(spans, SourceTextRange{start, len(value)})
	}

	return spans
}

func sliceSourceTextRanges(ranges []SourceTextRange, start, end int) []SourceTextRange {
	var sliced []SourceTextRange

	for _, r := range ranges {
		lo, hi := max(r.Start, start), min(r.End, end)

		if lo < hi {
			sliced = append(sliced, SourceTextRange{lo - start, hi - start})
		}
	}

	return sliced
}
