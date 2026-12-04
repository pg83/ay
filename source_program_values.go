package main

import (
	"cmp"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type sourceFault struct{ kind, repr string }

func raiseSource(kind, message string) {
	panic(sourceFault{kind: kind, repr: kind + "(" + pyRepr(message) + ")"})
}

// Evaluator limitations escape the callback's Python exception handlers.
type sourceUnsupportedOperation string

type sourceOpaqueEquality uint8

const (
	sourceOpaqueIdentity sourceOpaqueEquality = iota
	sourceOpaqueInteger
	sourceOpaqueUnmodeled
)

// The qualified name identifies the exported object, including its import aliases.
type sourceOpaqueValue struct {
	name     string
	equality sourceOpaqueEquality
	integer  int
	truth    bool
}

func (v sourceOpaqueValue) unsupported(operation string) {
	panic(sourceUnsupportedOperation(operation + " " + v.name))
}

type sourceTuple []any
type sourceIterator = iter.Seq[any]

type sourceList struct {
	items []any
	json  sourceJSONRef
}

func (l *sourceList) len() int {
	if l.json.load != nil {
		return int(l.json.node().size)
	}

	return len(l.items)
}

func (l *sourceList) at(i int) any {
	if l.json.load != nil {
		return l.json.listItem(i)
	}

	return l.items[i]
}

func (l *sourceList) writable() []any {
	if l.json.load != nil {
		l.items = appendSourceValues(nil, l)
		l.json = sourceJSONRef{}
	}

	return l.items
}

type sourcePair struct{ key, value any }
type sourceTupleKey string
type sourceSet map[any]struct{}

type sourceDict struct {
	pairs   []sourcePair
	strings map[string]int
	index   map[any]int
	json    sourceJSONRef
}

func sourceKey(value any) any {
	switch value := value.(type) {
	case *sourceTuple:
		var scratch [64]byte

		return sourceTupleKey(appendSourceTupleKey(scratch[:0], value))
	case bool:
		if value {
			return 1
		}

		return 0
	case nil, int, float64:
		return value
	case string, *STR, *ANY:
		return sourceText(value)
	default:
		raiseSource("TypeError", "unhashable dictionary key")
	}

	return nil
}

// Tags distinguish scalar types and length prefixes protect embedded delimiters.
func appendSourceTupleKey(dst []byte, tuple *sourceTuple) []byte {
	dst = append(dst, '(')

	for _, item := range *tuple {
		switch item := item.(type) {
		case *sourceTuple:
			dst = appendSourceTupleKey(dst, item)
		case string, *STR, *ANY:
			text := sourceText(item)
			dst = strconv.AppendInt(append(dst, 's'), int64(len(text)), 10)
			dst = append(append(dst, ':'), text...)
		case int:
			dst = strconv.AppendInt(append(dst, 'i'), int64(item), 10)
			dst = append(dst, ';')
		case bool:
			dst = append(dst, 'i', byte('0'+btoi(item)), ';')
		case float64:
			dst = strconv.AppendFloat(append(dst, 'f'), item, 'g', -1, 64)
			dst = append(dst, ';')
		case nil:
			dst = append(dst, 'n')
		default:
			raiseSource("TypeError", "unhashable dictionary key")
		}
	}

	return append(dst, ')')
}

func (d *sourceDict) lookup(key any) (any, bool) {
	if d.json.load != nil {
		return d.json.lookup(key)
	}

	var i int
	var ok bool

	if text, isString := sourceStringValue(key); isString {
		i, ok = d.strings[text]
	} else {
		i, ok = d.index[sourceKey(key)]
	}

	if !ok {
		return nil, false
	}

	return d.pairs[i].value, true
}

func (d *sourceDict) len() int {
	if d.json.load != nil {
		return int(d.json.node().size)
	}

	return len(d.pairs)
}

func (d *sourceDict) keyAt(i int) any {
	if d.json.load != nil {
		pos := d.json.node().start + uint32(i)

		return &d.json.load.document.nodes[pos].key
	}

	return d.pairs[i].key
}

func (d *sourceDict) valueAt(i int) any {
	if d.json.load != nil {
		return d.json.load.value(d.json.node().start + uint32(i))
	}

	return d.pairs[i].value
}

func (d *sourceDict) set(key, value any) {
	if text, ok := sourceStringValue(key); ok {
		d.writable()
		setSourceDictKey(d, &d.strings, text, key, value)

		return
	}

	hash := sourceKey(key)
	d.writable()
	setSourceDictKey(d, &d.index, hash, key, value)
}

func (d *sourceDict) writable() {
	if d.json.load != nil {
		n := d.len()
		d.pairs = make([]sourcePair, n, n+1)
		d.strings = make(map[string]int, n+1)

		for i := range n {
			k := d.keyAt(i)
			d.pairs[i] = sourcePair{k, d.valueAt(i)}
			d.strings[sourceText(k)] = i
		}

		d.json = sourceJSONRef{}
	}
}

func setSourceDictKey[K comparable](d *sourceDict, index *map[K]int, hash K, key, value any) {
	if i, ok := (*index)[hash]; ok {
		d.pairs[i].value = value

		return
	}

	if *index == nil {
		*index = make(map[K]int)
	}

	(*index)[hash] = len(d.pairs)
	d.pairs = append(d.pairs, sourcePair{key, value})
}

func (d *sourceDict) remove(key any) {
	d.writable()

	var i int

	if text, ok := sourceStringValue(key); ok {
		i = d.strings[text]
		delete(d.strings, text)
	} else {
		hash := sourceKey(key)
		i = d.index[hash]
		delete(d.index, hash)
	}

	d.pairs = slices.Delete(d.pairs, i, i+1)

	for j := i; j < len(d.pairs); j++ {
		key := d.pairs[j].key

		if text, ok := sourceStringValue(key); ok {
			d.strings[text] = j
		} else {
			d.index[sourceKey(key)] = j
		}
	}
}

// Facts and callback arguments carry interned IDs through the interpreter
// without allocating a boxed string for each use.
func sourceStringValue(value any) (string, bool) {
	switch value := value.(type) {
	case string:
		return value, true
	case *STR:
		return value.string(), true
	case *ANY:
		return value.string(), true
	}

	return "", false
}

func sourceText(value any) string {
	if text, ok := sourceStringValue(value); ok {
		return text
	}

	raiseSource("TypeError", "expected a string")

	return ""
}

func sourceInt(value any) int {
	if n, ok := value.(int); ok {
		return n
	}

	raiseSource("TypeError", "expected an integer")

	return 0
}

func sourceTruth(value any) bool {
	switch value := value.(type) {
	case nil:
		return false
	case bool:
		return value
	case int:
		return value != 0
	case float64:
		return value != 0
	case string:
		return value != ""
	case *STR:
		return value.string() != ""
	case *ANY:
		return value.string() != ""
	case *sourceTuple:
		return len(*value) != 0
	case *sourceList:
		return value.len() != 0
	case sourceSet:
		return len(value) != 0
	case *sourceDict:
		return value.len() != 0
	case sourceOpaqueValue:
		return value.truth
	}

	return true
}

func sourceLen(value any) int {
	switch value := value.(type) {
	case string, *STR, *ANY:
		return utf8.RuneCountInString(sourceText(value))
	case *sourceTuple:
		return len(*value)
	case *sourceList:
		return value.len()
	case sourceSet:
		return len(value)
	case *sourceDict:
		return value.len()
	}

	raiseSource("TypeError", "object has no len()")

	return 0
}

func sourceValues(value any) sourceIterator {
	if items, ok := sourceSequence(value); ok {
		return slices.Values(items)
	}

	switch value := value.(type) {
	case *sourceList:
		return func(yield func(any) bool) {
			for i := 0; i < value.len(); i++ {
				if !yield(value.at(i)) {
					return
				}
			}
		}
	case *sourceDict:
		return func(yield func(any) bool) {
			for i := range value.len() {
				if !yield(value.keyAt(i)) {
					return
				}
			}
		}
	case string, *STR, *ANY:
		text := sourceText(value)
		return func(yield func(any) bool) {
			for _, c := range text {
				if !yield(string(c)) {
					return
				}
			}
		}
	case sourceIterator:
		return value
	}

	raiseSource("TypeError", "object is not iterable")

	return nil
}

func sourceSequence(value any) ([]any, bool) {
	switch value := value.(type) {
	case *sourceTuple:
		return *value, true
	case *sourceList:
		if value.json.load == nil {
			return value.items, true
		}
	}

	return nil, false
}

func appendSourceValues(dst []any, value any) []any {
	if items, ok := sourceSequence(value); ok {
		return append(dst, items...)
	}

	if list, ok := value.(*sourceList); ok {
		n, count := len(dst), list.len()
		dst = slices.Grow(dst, count)[:n+count]

		for i := range count {
			dst[n+i] = list.at(i)
		}

		return dst
	}

	return slices.AppendSeq(dst, sourceValues(value))
}

func pyRelativeIndex(index, length int) int {
	if index < 0 {
		index += length
	}

	return index
}

func sourceIndex(value, key any) any {
	if dict, ok := value.(*sourceDict); ok {
		if item, found := dict.lookup(key); found {
			return item
		}

		panic(sourceFault{kind: "KeyError", repr: "KeyError(" + sourceRepr(key) + ")"})
	}

	i, n := sourceInt(key), sourceLen(value)
	i = pyRelativeIndex(i, n)

	if i < 0 || i >= n {
		raiseSource("IndexError", "index out of range")
	}

	switch value := value.(type) {
	case *sourceTuple:
		return (*value)[i]
	case *sourceList:
		return value.at(i)
	case string, *STR, *ANY:
		return string([]rune(sourceText(value))[i])
	}

	raiseSource("TypeError", "object is not subscriptable")

	return nil
}

func (r *sourceRuntime) slice(value, start, stop, stride any) any {
	n, step := sourceLen(value), 1
	if stride != nil {
		step = sourceInt(stride)
	}

	if step == 0 {
		raiseSource("ValueError", "slice step cannot be zero")
	}

	lo, hi, minIndex, maxIndex := 0, n, 0, n
	if step < 0 {
		lo, hi, minIndex, maxIndex = n-1, -1, -1, n-1
	}

	bound := func(value any, fallback int) int {
		if value == nil {
			return fallback
		}

		i := pyRelativeIndex(sourceInt(value), n)

		return min(max(i, minIndex), maxIndex)
	}
	lo, hi = bound(start, lo), bound(stop, hi)

	if tuple, ok := value.(*sourceTuple); ok && step == 1 {
		return r.tuple((*tuple)[lo:max(lo, hi)])
	}

	if list, ok := value.(*sourceList); ok && step == 1 && list.json.load == nil {
		items := r.slots(max(0, hi-lo))
		copy(items, list.items[lo:max(lo, hi)])
		return r.list(items)
	}

	var result []any
	for i := lo; step > 0 && i < hi || step < 0 && i > hi; i += step {
		result = append(result, sourceIndex(value, i))
	}

	switch value.(type) {
	case string, *STR, *ANY:
		var text strings.Builder
		for _, item := range result {
			text.WriteString(item.(string))
		}
		return text.String()
	case *sourceTuple:
		return r.tuple(result)
	}

	return r.list(result)
}

func sourceEqual(a, b any) bool {
	if opaque, ok := a.(sourceOpaqueValue); ok {
		return opaque.equal(b)
	}
	if opaque, ok := b.(sourceOpaqueValue); ok {
		return opaque.equal(a)
	}

	switch a := a.(type) {
	case *sourceTuple:
		tuple, ok := b.(*sourceTuple)
		return ok && slices.EqualFunc(*a, *tuple, sourceEqual)
	case string, *STR, *ANY:
		value, ok := sourceStringValue(b)
		return ok && sourceText(a) == value
	case int:
		value, ok := b.(int)
		return ok && a == value
	case bool:
		value, ok := b.(bool)
		return ok && a == value
	case float64:
		value, ok := b.(float64)
		return ok && a == value
	case *sourceNativeFunction:
		return a == b
	case nil:
		return b == nil
	}

	return false
}

func (v sourceOpaqueValue) equal(other any) bool {
	if opaque, ok := other.(sourceOpaqueValue); ok {
		if v.name == opaque.name {
			return true
		}
		if opaque.equality == sourceOpaqueUnmodeled {
			opaque.unsupported("comparing")
		}
		if opaque.equality == sourceOpaqueInteger {
			other = opaque.integer
		}
	}
	if v.equality == sourceOpaqueUnmodeled {
		v.unsupported("comparing")
	}
	if v.equality == sourceOpaqueInteger {
		switch other := other.(type) {
		case int:
			return v.integer == other
		case float64:
			return float64(v.integer) == other
		case bool:
			return v.integer == 0 && !other || v.integer == 1 && other
		}
	}
	return false
}

func sourceOrder(a, b any) int {
	switch a := a.(type) {
	case string, *STR, *ANY:
		return strings.Compare(sourceText(a), sourceText(b))
	case int:
		return cmp.Compare(a, sourceInt(b))
	case *sourceTuple:
		if tuple, ok := b.(*sourceTuple); ok {
			return slices.CompareFunc(*a, *tuple, sourceOrder)
		}
	}

	raiseSource("TypeError", "unsupported ordered comparison")

	return 0
}

func sourceContains(container, item any) bool {
	switch value := container.(type) {
	case *sourceDict:
		_, ok := value.lookup(item)
		return ok
	case sourceSet:
		_, ok := value[sourceKey(item)]
		return ok
	case string, *STR, *ANY:
		return strings.Contains(sourceText(value), sourceText(item))
	}

	for value := range sourceValues(container) {
		if sourceEqual(value, item) {
			return true
		}
	}

	return false
}

func sourceCompare(op sourceOpcode, a, b any) bool {
	switch op {
	case sourceEq:
		return sourceEqual(a, b)
	case sourceNe:
		return !sourceEqual(a, b)
	case sourceIn:
		return sourceContains(b, a)
	case sourceNotIn:
		return !sourceContains(b, a)
	case sourceLt:
		return sourceOrder(a, b) < 0
	case sourceLe:
		return sourceOrder(a, b) <= 0
	case sourceGt:
		return sourceOrder(a, b) > 0
	case sourceGe:
		return sourceOrder(a, b) >= 0
	}

	throwFmt("unknown source comparison %d", op)

	return false
}

func (r *sourceRuntime) add(a, b any) any {
	switch a := a.(type) {
	case string, *STR, *ANY:
		return sourceText(a) + sourceText(b)
	case int:
		return a + sourceInt(b)
	case *sourceTuple:
		if right, ok := b.(*sourceTuple); ok {
			items := r.slots(len(*a) + len(*right))
			n := copy(items, *a)
			copy(items[n:], *right)
			return r.tuple(items)
		}
	case *sourceList:
		if b, ok := b.(*sourceList); ok {
			items := r.slots(a.len() + b.len())[:0]
			return r.list(appendSourceValues(appendSourceValues(items, a), b))
		}
	}

	raiseSource("TypeError", "unsupported operands for addition")

	return nil
}

func sourceRepr(value any) string {
	switch value := value.(type) {
	case nil:
		return "None"
	case bool:
		if value {
			return "True"
		}
		return "False"
	case string, *STR, *ANY:
		return pyRepr(sourceText(value))
	case *sourceTuple:
		return fmt.Sprint(*value)
	case sourceFault:
		return value.repr
	case sourceOpaqueValue:
		value.unsupported("formatting")
		return ""
	default:
		return fmt.Sprint(value)
	}
}

func sourceFormat(pattern string, args []any) string {
	var result strings.Builder
	next := 0

	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		if c != '{' && c != '}' {
			result.WriteByte(c)
			continue
		}

		if i+1 < len(pattern) && pattern[i+1] == c {
			result.WriteByte(c)
			i++
			continue
		}

		end := strings.IndexByte(pattern[i+1:], '}') + i + 1
		if c != '{' || end <= i {
			raiseSource("ValueError", "invalid format string")
		}

		field := pattern[i+1 : end]
		index := next
		if field == "" {
			next++
		} else {
			index = throw2(strconv.Atoi(field))
		}

		if index < 0 || index >= len(args) {
			raiseSource("IndexError", "format argument index out of range")
		}

		if s, ok := sourceStringValue(args[index]); ok {
			result.WriteString(s)
		} else {
			result.WriteString(sourceRepr(args[index]))
		}
		i = end
	}

	return result.String()
}
