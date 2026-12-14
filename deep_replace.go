package main

import (
	"slices"
	"strings"
)

// FillTypedArgs (devtools/ymake/args_converter.cpp): the values given to a keyword with
// a deep replacement (IN{input}[], OUT{output}[], TOOL{tool}[], ENV{env}[] ...) are looked
// up, longest first, in the arguments that belong to no keyword; the first occurrence in
// such an argument, bounded by characters that cannot continue a path, becomes
// ${<modifiers>"<value>"}, and an argument is replaced at most once. ymake does it for
// every call of a macro with a command (ConvertArgsToPositionalArrays,
// devtools/ymake/module_builder.cpp). Nil when nothing is replaced.
func deepReplaceArgs(sig *ConfMacroSignature, args []string) []string {
	type scriptArg struct {
		value string
		deep  STR
	}

	var scripts []scriptArg
	var orig []int

	var keyword *ConfKeyword
	taken := 0

	for i, arg := range args {
		if k := sig.keywordNamed(arg); k != nil {
			keyword, taken = k, 0

			continue
		}

		if keyword != nil && (keyword.kind == confKeywordFlag || keyword.kind == confKeywordScalar && taken >= 1) {
			keyword = nil
		}

		if keyword == nil {
			orig = append(orig, i)

			continue
		}

		taken++

		// A value that is ignored or must not be replaced replaces nothing.
		if keyword.deep != 0 && !deepReplaceIgnored(arg) && mustDeepReplace(arg) {
			scripts = append(scripts, scriptArg{value: arg, deep: keyword.deep})
		}
	}

	if len(scripts) == 0 || len(orig) == 0 {
		return nil
	}

	slices.SortStableFunc(scripts, func(a, b scriptArg) int { return len(b.value) - len(a.value) })

	var out []string

	// An argument takes the first value, longest first, that occurs in it bounded; a value
	// longer than the argument does not occur in it.
	for _, i := range orig {
		arg := args[i]
		first, _ := slices.BinarySearchFunc(scripts, len(arg), func(script scriptArg, n int) int { return n - len(script.value) })

		for _, script := range scripts[first:] {
			at := strings.Index(arg, script.value)
			end := at + len(script.value)

			if at >= 0 && (at == 0 || deepReplaceBoundary(arg[at-1])) && (end == len(arg) || deepReplaceBoundary(arg[end])) {
				if out == nil {
					out = slices.Clone(args)
				}

				out[i] = arg[:at] + "${" + script.deep.string() + `"` + script.value + `"}` + arg[end:]

				break
			}
		}
	}

	return out
}

// IgnoreArg: an empty value or one rooted at a known root variable.
func deepReplaceIgnored(value string) bool {
	if value == "" {
		return true
	}

	for _, root := range [...]string{"$ARCADIA_BUILD_ROOT/", "${ARCADIA_BUILD_ROOT}/", "$ARCADIA_ROOT/", "${ARCADIA_ROOT}/"} {
		if strings.HasPrefix(value, root) {
			return true
		}
	}

	return false
}

// IsValidSymbol: a character that cannot continue a path.
func deepReplaceBoundary(c byte) bool {
	return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '_' || c == '-' || c == '"' || c == '/')
}

// NPath::MustDeepReplace (devtools/ymake/common/npath.h): not a typed path ($S/, $B/, $U/,
// $L/) and not under ${ARCADIA_ROOT}, ${ARCADIA_BUILD_ROOT}, ${CURDIR} or ${BINDIR}.
func mustDeepReplace(path string) bool {
	if typedPath(path) && path[1] == 'L' {
		return true
	}

	if typedPath(path) && path[1] == 'U' {
		path = path[min(len(path), 3):]
	}

	if rest, ok := strings.CutPrefix(path, "./"); ok && rest != "" {
		path = strings.TrimPrefix(rest, "/")
	}

	if typedPath(path) {
		return false
	}

	for _, prefix := range [...]string{"${ARCADIA_ROOT}", "${ARCADIA_BUILD_ROOT}", "${CURDIR}", "${BINDIR}"} {
		if strings.HasPrefix(path, prefix) {
			return false
		}
	}

	return true
}

// NPath::IsTypedPathEx.
func typedPath(path string) bool {
	return len(path) > 1 && path[0] == '$' && strings.IndexByte("SBUL", path[1]) >= 0 && (len(path) <= 2 || path[2] == '/')
}

func (sig *ConfMacroSignature) keywordNamed(name string) *ConfKeyword {
	for i := range sig.keywords {
		if sig.keywords[i].name.string() == name {
			return &sig.keywords[i]
		}
	}

	return nil
}

// The macro has a keyword with a deep replacement: ymake inlines its arguments
// (TCommandInfo::MacroCall, devtools/ymake/macro_processor.cpp).
func (sig *ConfMacroSignature) deepReplaces() bool {
	return slices.ContainsFunc(sig.keywords, func(k ConfKeyword) bool { return k.deep != 0 })
}
