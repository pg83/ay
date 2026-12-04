package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os/exec"
	"reflect"
	"slices"
	"strings"
)

//go:embed nots_dart.py
var notsDartLowerer string

var notsPluginPath = internStr("build/plugins/nots.py")

// Cache the program by source. Module bindings and DART records only exist
// while the program runs, after NOTS has resolved the module's resources.
var notsDartFact = newFact("nots-dart", 5, func(rel string, data [][]byte, w *FactWriter) {
	cmd := exec.Command("python3", "-IS", "-c", notsDartLowerer)
	cmd.Stdin = bytes.NewReader(concatChunks(data))
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, exit.Stderr)
	}
	throw(err)
	w.text(bytesString(out))
}, func(r *FactReader, _ string) notsDartProgram {
	var source struct {
		Functions    map[string][]any
		Initializers []any
	}
	throw(json.Unmarshal([]byte(r.text()), &source))
	program := notsDartProgram{functions: source.Functions, globals: make(map[string]any)}
	eval := notsDartEval{program: program, steps: 10000, host: func(name string, _ []any) any {
		throwFmt("%s: unsupported call in DART initializer %s", notsPluginPath.string(), name)
		return nil
	}}
	notsDartScope{&eval, program.globals}.block(source.Initializers)
	for name, value := range program.globals {
		program.globals[name] = eval.freeze(value)
	}
	return program
})

type notsDartProgram struct {
	functions map[string][]any
	globals   map[string]any
}

type notsDartRecord map[string]any
type notsDartSymbol string
type notsDartMethod func([]any) any

type notsDartEval struct {
	program notsDartProgram
	host    func(string, []any) any
	steps   int
}

type notsDartScope struct {
	*notsDartEval
	locals map[string]any
}

// Only dictionaries created during the module's evaluation are writable.
func (e *notsDartEval) freeze(value any) any {
	e.tick()
	switch value := value.(type) {
	case notsDartRecord:
		for key, item := range value {
			value[key] = e.freeze(item)
		}
		return map[string]any(value)
	case []any:
		for i, item := range value {
			value[i] = e.freeze(item)
		}
	}
	return value
}

func (e *notsDartEval) tick() {
	e.steps--
	if e.steps < 0 {
		throwFmt("%s: NOTS DART evaluation exceeded its instruction limit", notsPluginPath.string())
	}
}

func (e *notsDartEval) call(name string, args []any) any {
	if fn := e.program.functions[name]; fn != nil {
		params, defaults := fn[0].([]any), fn[2].([]any)
		required := len(params) - len(defaults)
		if len(args) < required || len(args) > len(params) {
			throwFmt("%s: %s got %d arguments", notsPluginPath.string(), name, len(args))
		}

		scope := notsDartScope{e, make(map[string]any, len(params))}
		for i, param := range params {
			if i < len(args) {
				scope.locals[param.(string)] = args[i]
			} else {
				scope.locals[param.(string)] = notsDartScope{e, nil}.value(defaults[i-required])
			}
		}
		value, _ := scope.block(fn[1].([]any))
		return value
	}
	switch name {
	case "isinstance":
		_, list := args[0].([]any)
		return list && (args[1] == notsDartSymbol("list") || args[1] == notsDartSymbol("tuple"))
	case "list":
		return slices.Clone(args[0].([]any))
	case "str":
		if len(args) == 0 {
			return ""
		}
		return notsDartText(args[0])
	}

	return e.host(name, args)
}

func (s notsDartScope) block(body []any) (any, bool) {
	for _, stmt := range body {
		s.tick()
		if op, ok := stmt.([]any); ok {
			switch op[0] {
			case "set":
				s.set(op[1].([]any), s.value(op[2]))
				continue
			case "if", "block":
				branch := op[1]
				if op[0] == "if" {
					branch = s.choose(op)
				}
				if value, returned := s.block(branch.([]any)); returned {
					return value, true
				}
				continue
			case "for":
				for _, item := range s.value(op[2]).([]any) {
					s.set(op[1].([]any), item)
					if value, returned := s.block(op[3].([]any)); returned {
						return value, true
					}
				}
				continue
			case "return":
				return s.value(op[1]), true
			}
		}

		s.value(stmt)
	}

	return nil, false
}

func (s notsDartScope) set(target []any, value any) {
	switch target[0] {
	case "name":
		s.locals[target[1].(string)] = value
	case "subscript":
		record, writable := s.value(target[1]).(notsDartRecord)
		if !writable {
			throwFmt("%s: DART subscript assignment requires a local dictionary", notsPluginPath.string())
		}
		record[notsDartText(s.value(target[2]))] = value
	case "list":
		items := value.([]any)
		for i, item := range target[1:] {
			s.set(item.([]any), items[i])
		}
	default:
		throwFmt("%s: unsupported DART assignment %v", notsPluginPath.string(), target)
	}
}

func (s notsDartScope) values(ops []any) []any {
	out := make([]any, len(ops))
	for i, op := range ops {
		out[i] = s.value(op)
	}
	return out
}

func (s notsDartScope) choose(op []any) any {
	if notsDartTrue(s.value(op[1])) {
		return op[2]
	}
	return op[3]
}

func (s notsDartScope) value(node any) any {
	op, ok := node.([]any)
	if !ok {
		return node
	}

	s.tick()
	switch op[0] {
	case "name":
		name := op[1].(string)
		if value, ok := s.locals[name]; ok {
			return value
		}
		if value, ok := s.program.globals[name]; ok {
			return value
		}
		return notsDartSymbol(name)
	case "attr":
		return notsDartAttribute(s.value(op[1]), op[2].(string))
	case "symbol":
		return notsDartSymbol(op[1].(string))
	case "call":
		fn, args := s.value(op[1]), s.values(op[2:])
		switch fn := fn.(type) {
		case notsDartSymbol:
			return s.call(string(fn), args)
		case notsDartMethod:
			return fn(args)
		}
	case "list":
		return s.values(op[1:])
	case "join":
		return notsDartJoin("", s.values(op[1:]))
	case "dict":
		result := make(notsDartRecord, len(op)-1)
		for _, item := range op[1:] {
			pair := item.([]any)
			result[notsDartText(s.value(pair[0]))] = s.value(pair[1])
		}
		return result
	case "subscript":
		value, key := s.value(op[1]), s.value(op[2])
		switch value := value.(type) {
		case notsDartRecord:
			return value[notsDartText(key)]
		case map[string]any:
			return value[notsDartText(key)]
		}
	case "comprehension":
		items := s.value(op[2]).([]any)
		out := make([]any, len(items))
		for i, item := range items {
			s.set(op[1].([]any), item)
			out[i] = s.value(op[3])
		}
		return out
	case "add":
		a, b := s.value(op[1]), s.value(op[2])
		if items, ok := a.([]any); ok {
			return slices.Concat(items, b.([]any))
		}
		return notsDartText(a) + notsDartText(b)
	case "And", "Or":
		var value any
		for _, sub := range op[1:] {
			value = s.value(sub)
			if notsDartTrue(value) == (op[0] == "Or") {
				break
			}
		}
		return value
	case "not":
		return !notsDartTrue(s.value(op[1]))
	case "Eq", "NotEq", "In", "NotIn":
		a, b := s.value(op[1]), s.value(op[2])
		switch op[0] {
		case "Eq", "NotEq":
			return reflect.DeepEqual(a, b) == (op[0] == "Eq")
		default:
			return notsDartIn(a, b) == (op[0] == "In")
		}
	case "choose":
		return s.value(s.choose(op))
	case "unsupported":
		throwFmt("%s:%v: unsupported DART syntax %s", notsPluginPath.string(), op[2], op[1])
	}

	throwFmt("%s: unsupported DART expression %v", notsPluginPath.string(), op)
	return nil
}

func notsDartText(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	throwFmt("%s: expected a string in DART flow, got %T", notsPluginPath.string(), value)
	return ""
}

func notsDartJoin(sep string, items []any) string {
	var out strings.Builder
	for i, item := range items {
		if i > 0 {
			out.WriteString(sep)
		}
		out.WriteString(notsDartText(item))
	}
	return out.String()
}

func notsDartTrue(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case bool:
		return value
	case string:
		return value != ""
	case float64:
		return value != 0
	case []any:
		return len(value) != 0
	case []string:
		return len(value) != 0
	case []STR:
		return len(value) != 0
	case map[string]any:
		return len(value) != 0
	case notsDartRecord:
		return len(value) != 0
	default:
		return true
	}
}

func notsDartIn(item, collection any) bool {
	switch collection := collection.(type) {
	case []any:
		return slices.ContainsFunc(collection, func(other any) bool { return reflect.DeepEqual(item, other) })
	case string:
		return strings.Contains(collection, notsDartText(item))
	case map[string]any:
		_, ok := collection[notsDartText(item)]
		return ok
	case notsDartRecord:
		return notsDartIn(item, map[string]any(collection))
	}
	throwFmt("%s: unsupported DART membership in %T", notsPluginPath.string(), collection)
	return false
}

func notsDartAttribute(value any, name string) any {
	switch value := value.(type) {
	case notsDartSymbol:
		if field, ok := strings.CutPrefix(string(value), "df."); ok && name == "KEY" {
			return notsDartFieldKey(field)
		}
		return notsDartSymbol(string(value) + "." + name)
	case notsDartRecord:
		return notsDartAttribute(map[string]any(value), name)
	case map[string]any:
		if name == "get" {
			return notsDartMethod(func(args []any) any {
				if result, ok := value[notsDartText(args[0])]; ok || len(args) < 2 {
					return result
				}
				return args[1]
			})
		}
		return value[name]
	case string:
		return notsDartMethod(func(args []any) any {
			switch name {
			case "strip":
				return strings.TrimSpace(value)
			case "split":
				var words []string
				if len(args) == 0 {
					words = strings.Fields(value)
				} else {
					words = strings.Split(value, notsDartText(args[0]))
				}
				out := make([]any, len(words))
				for i, word := range words {
					out[i] = word
				}
				return out
			case "join":
				return notsDartJoin(value, args[0].([]any))
			case "startswith":
				return strings.HasPrefix(value, notsDartText(args[0]))
			case "endswith":
				return strings.HasSuffix(value, notsDartText(args[0]))
			}
			throwFmt("%s: unsupported DART string method %s", notsPluginPath.string(), name)
			return nil
		})
	}
	throwFmt("%s: unsupported DART attribute %T.%s", notsPluginPath.string(), value, name)
	return nil
}
