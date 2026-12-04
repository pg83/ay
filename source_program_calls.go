package main

import (
	"crypto/md5"
	"encoding/base32"
	"iter"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type sourceBoundMethod struct {
	owner any
	name  STR
}

type sourceNativeFunction struct {
	call func(*sourceFrame, []any) any
}

func sourceMember(owner any, name STR) any {
	switch owner := owner.(type) {
	case *sourceModule:
		if value, ok := owner.globals[name]; ok {
			return value
		}
		return unavailableSourceValue{}
	case unavailableSourceValue:
		return owner
	case sourceOpaqueValue:
		return unavailableSourceValue{}
	case *sourceNamespace:
		return owner.member(name.string())
	}

	return sourceBoundMethod{owner: owner, name: name}
}

func (f *sourceFrame) invoke(callable any, values []sourceOp) any {
	if fn, ok := callable.(sourceFunctionRef); ok {
		callee := *f
		callee.module = fn.module

		return callee.call(fn.index, f.arguments(f.runtime.slots(len(values))[:0], values), nil)
	}

	pool := &f.runtime.operands
	scratch := pool.get()
	defer func() {
		clear(scratch[:cap(scratch)])
		pool.put(scratch)
	}()
	args := f.arguments(scratch, values)

	switch callable := callable.(type) {
	case sourceBuiltinValue:
		return f.builtin(STR(callable).string(), args)
	case *sourceNativeFunction:
		return callable.call(f, args)
	case sourceBoundMethod:
		return f.method(callable.owner, callable.name.string(), args)
	case sourceOpaqueValue:
		callable.unsupported("calling")
	}

	raiseSource("TypeError", "unavailable source callable")

	return nil
}

func sourceArity(name string, args []any, min, max int) {
	if len(args) < min || len(args) > max {
		raiseSource("TypeError", "wrong number of arguments to "+name)
	}
}

func (f *sourceFrame) builtin(name string, args []any) any {
	switch name {
	case "open":
		sourceArity(name, args, 1, 2)
		if len(args) == 2 && !sourceEqual(args[1], "r") && !sourceEqual(args[1], "rt") {
			raiseSource("ValueError", "source streams are read-only text")
		}
		if files, ok := f.host.(sourceDocumentHost); ok {
			return files.openSource(sourceText(args[0]))
		}

		raiseSource("TypeError", "source streams are unavailable to this callback")
	case "any":
		sourceArity(name, args, 1, 1)

		for value := range sourceValues(args[0]) {
			if sourceTruth(value) {
				return true
			}
		}

		return false
	case "bool":
		sourceArity(name, args, 0, 1)
		return len(args) != 0 && sourceTruth(args[0])
	case "int":
		sourceArity(name, args, 1, 1)
		if intValue, ok := args[0].(int); ok {
			return intValue
		}

		value, err := strconv.Atoi(sourceText(args[0]))
		if err != nil {
			raiseSource("ValueError", "invalid integer literal")
		}

		return value
	case "str":
		sourceArity(name, args, 1, 1)
		if _, ok := sourceStringValue(args[0]); ok {
			return args[0]
		}

		return sourceRepr(args[0])
	case "range":
		sourceArity(name, args, 1, 1)
		count := sourceInt(args[0])

		return sourceIterator(func(yield func(any) bool) {
			for i := range count {
				if !yield(i) {
					return
				}
			}
		})
	case "len":
		sourceArity(name, args, 1, 1)
		return sourceLen(args[0])
	case "list", "tuple", "sorted":
		sourceArity(name, args, 0, 1)
		var values []any

		if len(args) != 0 {
			if _, ok := args[0].(*sourceTuple); ok && name == "tuple" {
				return args[0]
			}

			values = appendSourceValues(nil, args[0])
		}

		if name == "tuple" {
			return f.runtime.tuple(values)
		}
		if name == "sorted" {
			slices.SortStableFunc(values, sourceOrder)
		}
		return f.runtime.list(values)
	case "reversed":
		sourceArity(name, args, 1, 1)
		value := args[0]
		n := sourceLen(value)

		return sourceIterator(func(yield func(any) bool) {
			for i := n - 1; i >= 0; i-- {
				if !yield(sourceIndex(value, i)) {
					return
				}
			}
		})
	case "zip":
		// A zip may be consumed after invoke returns its argument buffer.
		values := f.runtime.slots(len(args))
		copy(values, args)
		return f.runtime.zip(values)
	case "dict":
		sourceArity(name, args, 0, 0)
		return f.runtime.dicts.one()
	}

	throwFmt("unknown source builtin %s", name)

	return nil
}

func (r *sourceRuntime) zip(args []any) sourceIterator {
	return func(yield func(any) bool) {
		if len(args) == 0 {
			return
		}

		next := make([]func() (any, bool), len(args))
		for i, arg := range args {
			var stop func()
			next[i], stop = iter.Pull(sourceValues(arg))
			defer stop()
		}

		for {
			row := r.slots(len(next))
			for i, get := range next {
				value, ok := get()
				if !ok {
					return
				}
				row[i] = value
			}
			if !yield(r.tuple(row)) {
				return
			}
		}
	}
}

type sourceMD5 [md5.Size]byte

func sourceBytesValue(arg any) sourceByteString {
	if value, ok := arg.(sourceByteString); ok {
		return value
	}

	raiseSource("TypeError", "expected source bytes")

	return ""
}

func sourceUTF8(args []any) {
	if len(args) != 0 && sourceText(args[0]) != "utf-8" {
		raiseSource("ValueError", "expected UTF-8 encoding")
	}
}

func (f *sourceFrame) jsonLoad(args []any) any {
	sourceArity("load", args, 1, 1)
	if files, ok := f.host.(sourceDocumentHost); ok {
		if stream, ok := args[0].(sourceStream); ok {
			load := sourceJSONLoad{document: files.loadJSON(stream), runtime: f.runtime}
			return load.value(0)
		}
	}

	raiseSource("TypeError", "json.load requires a source stream")

	return nil
}

func (*sourceFrame) regexFullmatch(args []any) any {
	sourceArity("fullmatch", args, 2, 2)
	matched, err := regexp.MatchString(`\A(?:`+sourceText(args[0])+`)\z`, sourceText(args[1]))
	if err != nil {
		raiseSource("ValueError", "invalid fullmatch pattern")
	}

	return matched
}

func (*sourceFrame) normalizePosixPath(args []any) any {
	sourceArity("normpath", args, 1, 1)
	if value, ok := args[0].(sourceByteString); ok {
		return sourceByteString(cleanPosixPath(string(value)))
	}
	return cleanPosixPath(sourceText(args[0]))
}

func cleanPosixPath(value string) string {
	cleaned := path.Clean(value)
	// POSIX reserves paths that begin with exactly two slashes.
	if strings.HasPrefix(value, "//") && !strings.HasPrefix(value, "///") {
		return "/" + cleaned
	}
	return cleaned
}

func (*sourceFrame) hashMD5(args []any) any {
	sourceArity("md5", args, 1, 1)
	return sourceMD5(md5.Sum([]byte(sourceBytesValue(args[0]))))
}

func (*sourceFrame) encodeBase32(args []any) any {
	sourceArity("b32encode", args, 1, 1)
	return sourceByteString(base32.StdEncoding.EncodeToString([]byte(sourceBytesValue(args[0]))))
}

func (f *sourceFrame) reportConfigureError(args []any) any {
	sourceArity("report_configure_error", args, 1, 1)
	f.host.report(sourceText(args[0]))
	return nil
}

func (f *sourceFrame) method(owner any, name string, args []any) any {
	switch owner := owner.(type) {
	case sourceUnit:
		switch name {
		case "path":
			sourceArity(name, args, 0, 0)
			return f.host.unitPath()
		case "resolve_arc_path":
			sourceArity(name, args, 1, 1)
			return f.host.resolveArcPath(sourceText(args[0]))
		case "resolve":
			sourceArity(name, args, 1, 1)
			return f.host.resolvePath(sourceText(args[0]))
		case "get", "set":
			vars, ok := f.host.(sourceVariableHost)
			if !ok {
				raiseSource("AttributeError", "unit variables are unavailable to this callback")
			}

			sourceArity(name, args, 1, 1)
			if name == "get" {
				return vars.getVariable(sourceText(args[0]))
			}

			values := appendSourceValues(nil, args[0])
			sourceArity(name, values, 2, 2)
			vars.setVariable(sourceText(values[0]), sourceText(values[1]))

			return nil
		}
		if macro, ok := strings.CutPrefix(name, "on"); ok {
			f.host.submit(strings.ToUpper(macro), args)
			return nil
		}
	case sourceBuiltinValue:
		if STR(owner).string() == "dict" && name == "fromkeys" {
			sourceArity(name, args, 1, 2)
			result := f.runtime.dicts.one()
			var value any
			if len(args) == 2 {
				value = args[1]
			}
			for key := range sourceValues(args[0]) {
				result.set(key, value)
			}
			return result
		}
	case sourceMD5:
		if name == "digest" {
			sourceArity(name, args, 0, 0)
			return sourceByteString(owner[:])
		}
	case sourceByteString:
		switch name {
		case "lower":
			sourceArity(name, args, 0, 0)
			data := []byte(owner)
			for i, b := range data {
				if b >= 'A' && b <= 'Z' {
					data[i] = b + ('a' - 'A')
				}
			}
			return sourceByteString(data)
		case "strip":
			sourceArity(name, args, 1, 1)
			cutset := sourceBytesValue(args[0])
			lo, hi := 0, len(owner)
			for lo < hi && strings.IndexByte(string(cutset), owner[lo]) >= 0 {
				lo++
			}
			for hi > lo && strings.IndexByte(string(cutset), owner[hi-1]) >= 0 {
				hi--
			}
			return owner[lo:hi]
		case "decode":
			sourceArity(name, args, 0, 1)
			sourceUTF8(args)
			return string(owner)
		}
	case *sourceList:
		switch name {
		case "append", "extend":
			sourceArity(name, args, 1, 1)
			items := owner.writable()
			if name == "append" {
				owner.items = append(items, args[0])
			} else {
				owner.items = appendSourceValues(items, args[0])
			}
			return nil
		case "index":
			return sourceSequenceIndex(owner, args)
		}
	case *sourceTuple:
		if name == "index" {
			return sourceSequenceIndex(owner, args)
		}
	case *sourceDict:
		switch name {
		case "get", "pop", "setdefault":
			sourceArity(name, args, 1, 2)
			if value, ok := owner.lookup(args[0]); ok {
				if name == "pop" {
					owner.remove(args[0])
				}

				return value
			}
			if name == "pop" && len(args) == 1 {
				raiseSource("KeyError", sourceRepr(args[0]))
			}
			var value any
			if len(args) == 2 {
				value = args[1]
			}
			if name == "setdefault" {
				owner.set(args[0], value)
			}
			return value
		case "items":
			sourceArity(name, args, 0, 0)
			runtime := f.runtime
			return sourceIterator(func(yield func(any) bool) {
				for i := range owner.len() {
					pair := runtime.slots(2)
					pair[0], pair[1] = owner.keyAt(i), owner.valueAt(i)
					if !yield(runtime.tuple(pair)) {
						return
					}
				}
			})
		}
	case string, *STR, *ANY:
		text := sourceText(owner)
		switch name {
		case "encode":
			sourceArity(name, args, 0, 1)
			sourceUTF8(args)
			return sourceByteString(text)
		case "format":
			return sourceFormat(text, args)
		case "startswith", "endswith":
			sourceArity(name, args, 1, 1)
			match := strings.HasSuffix
			if name == "startswith" {
				match = strings.HasPrefix
			}
			if options, ok := args[0].(*sourceTuple); ok {
				for _, candidate := range *options {
					if match(text, sourceText(candidate)) {
						return true
					}
				}
				return false
			}
			return match(text, sourceText(args[0]))
		}
	case sourceFault:
		if name == "__repr__" {
			sourceArity(name, args, 0, 0)
			return owner.repr
		}
	}

	raiseSource("AttributeError", "unsupported source method "+name)

	return nil
}

func sourceSequenceIndex(owner any, args []any) int {
	sourceArity("index", args, 1, 1)
	needle := args[0]
	i := 0
	for item := range sourceValues(owner) {
		if sourceEqual(item, needle) {
			return i
		}
		i++
	}

	raiseSource("ValueError", sourceRepr(needle)+" is not in list")

	return 0
}
