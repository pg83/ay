package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"math"
	"slices"

	"github.com/goccy/go-yaml"
)

type JSONFactError struct {
	message string
	python  string
}

func (e JSONFactError) Error() string { return e.message }

var jsonFact = newFact("json", 2, func(_ string, data [][]byte, w *FactWriter) {
	text := concatChunks(data)
	var v any

	if extractFailure(w, func() { throw(json.Unmarshal(text, &v)) }) {
		w.text(pyJSONErrorMessage(text))

		return
	}

	encodeDoc(w, v)
}, func(r *FactReader, _ string) ParsedJSON {
	if r.int() != 0 {
		return ParsedJSON{Error: newException(JSONFactError{message: r.text(), python: r.text()})}
	}

	return ParsedJSON{Value: decodeDoc(r)}
})

var yamlFact = newFact("yaml", 1, func(_ string, data [][]byte, w *FactWriter) {
	v := map[string]any{}

	if !extractFailure(w, func() { throw(yaml.Unmarshal(concatChunks(data), &v)) }) {
		encodeDoc(w, v)
	}
}, func(r *FactReader, _ string) YAMLDoc {
	if r.int() != 0 {
		return YAMLDoc{err: r.text()}
	}

	value, _ := decodeDoc(r).(map[string]any)

	return YAMLDoc{value: value}
})

var bundleFact = newFact("bundle", 1, func(_ string, data [][]byte, w *FactWriter) {
	text := concatChunks(data)
	_, jsonErr := readConfJSON(text)

	w.text(jsonErr)

	var bundle map[string]ResourceBundleEntry

	if extractFailure(w, func() { bundle = parseResourceBundleJSON(text) }) {
		return
	}

	w.int(uint32(len(bundle)))

	for _, key := range slices.Sorted(maps.Keys(bundle)) {
		w.text(key)
		w.text(bundle[key].URI)
		w.int(bundle[key].StripPrefix)
	}
}, func(r *FactReader, _ string) ResourceBundleDoc {
	doc := ResourceBundleDoc{jsonErr: r.text()}

	if r.int() != 0 {
		doc.err = r.text()

		return doc
	}

	n := r.int()

	doc.entries = make(map[string]ResourceBundleEntry, n)

	for ; n != 0; n-- {
		key := r.text()

		doc.entries[key] = ResourceBundleEntry{URI: r.text(), StripPrefix: r.int()}
	}

	return doc
})

var cfgVarsFact = newFact("cfg-vars", 1, func(_ string, data [][]byte, w *FactWriter) {
	for _, name := range cfgVarNames(concatChunks(data)) {
		w.text(name)
	}
}, func(r *FactReader, _ string) []string {
	return r.texts(r.strs())
})

var lockFact = newFact("pnpm-lock", 3, func(_ string, data [][]byte, w *FactWriter) {
	var doc parsedNotsLockfile
	if extractFailure(w, func() { doc = decodeNotsLockfile(concatChunks(data)) }) {
		return
	}

	w.text(doc.header.version)
	w.text(doc.header.invalidImporters)
	w.int(uint32(len(doc.entries)))
	for _, e := range doc.entries {
		w.str(e.name)
		w.str(e.tarball)
		w.str(e.integrity)
		var flags uint32
		if e.directory {
			flags |= 1
		}
		if e.requiresBuild {
			flags |= 2
		}
		if e.hasAddons {
			flags |= 4
		}
		w.int(flags)
	}

	w.int(uint32(len(doc.optional)))
	for _, name := range slices.Sorted(maps.Keys(doc.optional)) {
		restrictions := doc.optional[name]
		w.text(name)
		w.int(uint32(restrictions.invalid))
		for _, values := range restrictions.values {
			if values == nil {
				w.int(0)
			} else {
				w.int(uint32(len(values)) + 1)
				for _, value := range values {
					w.text(value)
				}
			}
		}
	}
}, func(r *FactReader, _ string) LockDoc {
	if r.int() != 0 {
		return LockDoc{err: r.text()}
	}

	doc := LockDoc{
		header:       notsLockHeader{version: r.text(), invalidImporters: r.text()},
		packageCount: int(r.int()),
	}
	if doc.packageCount != 0 {
		doc.packages = *r
		if r.file == nil {
			// A cold fact's words belong to the pooled writer. The index's
			// mapped words can be kept for the life of this configure run.
			doc.packages.words = slices.Clone(r.words)
		}
	}
	return doc
})

var prebuildKeysFact = newFact("nots-prebuild", 1, func(_ string, data [][]byte, w *FactWriter) {
	for _, key := range notsJSONKeys(concatChunks(data), "@yatool/prebuilder", "usePrebuild") {
		w.text(key)
	}
}, func(r *FactReader, _ string) []string {
	return r.texts(r.strs())
})

var largeFileFact = newFact("external", 1, func(_ string, data [][]byte, w *FactWriter) {
	storage, id, err := parseLargeFileDescriptor(concatChunks(data))

	w.text(storage)
	w.text(id)
	w.text(err)
}, func(r *FactReader, _ string) []string {
	return r.texts(3)
})

var canonFact = newFact("canon", 1, func(_ string, data [][]byte, w *FactWriter) {
	text := concatChunks(data)
	scan := canonicalResourceScan{data: text}
	bad := false

	if json.Valid(text) {
		w.int(1)

		_, bad = scan.value(0)
	} else {
		w.int(0)
	}

	w.flag(bad)

	for _, resource := range sortedUnique(scan.resources) {
		w.text(resource)
	}
}, func(r *FactReader, _ string) CanonDoc {
	return CanonDoc{valid: r.int() != 0, bad: r.int() != 0, resources: r.texts(r.strs())}
})

var usrvFact = newFact("usrv-deps", 1, func(rel string, data [][]byte, w *FactWriter) {
	text := concatChunks(data)

	if !json.Valid(text) || text[jsonSkipSpace(text, 0)] != '{' {
		var v any

		if extractFailure(w, func() {
			throw(json.Unmarshal(text, &v))

			if _, object := v.(map[string]any); !object {
				throwFmt("expected JSON object in %s", rel)
			}
		}) {
			w.text(pyJSONDecodeError(text))
		} else {
			w.int(0)
		}

		return
	}

	index := newUsrvDepsIndex(text)

	w.int(0)
	w.int(uint32(len(index.spans)))

	for _, key := range slices.Sorted(maps.Keys(index.spans)) {
		var deps []IncludeDirective

		state, listed := uint32(usrvBadItem), false

		if try(func() { deps, listed = index.deps(key) }) == nil {
			state = usrvNotList

			if listed {
				state = usrvList
			}
		}

		w.text(key)
		w.int(state)
		w.int(uint32(len(deps)))

		for _, d := range deps {
			encodeDirective(w, d)
		}
	}
}, func(r *FactReader, _ string) *UsrvDeps {
	if r.int() != 0 {
		return &UsrvDeps{err: r.text(), pyErr: r.text()}
	}

	n := r.int()
	doc := &UsrvDeps{entries: make(map[string]UsrvEntry, n)}

	for ; n != 0; n-- {
		key := r.text()
		e := UsrvEntry{state: r.int()}

		for k := r.int(); k != 0; k-- {
			e.deps = append(e.deps, decodeDirective(r))
		}

		doc.entries[key] = e
	}

	return doc
})

var aliceMessagesFact = newFact("alice-messages", 1, func(_ string, data [][]byte, w *FactWriter) {
	for _, message := range aliceProtoMessages(concatChunks(data)) {
		w.text(message)
	}
}, func(r *FactReader, _ string) []string {
	return r.texts(r.strs())
})

var pyxIncludesFact = newFact("pyx-includes", 1, func(_ string, data [][]byte, w *FactWriter) {
	raw := concatChunks(data)

	for len(raw) > 0 {
		line, rest, newline := bytes.Cut(raw, []byte{'\n'})

		raw = rest

		if !newline {
			break
		}

		target, ok := cutParserKeyword(trimParserSpace(line), "include")

		if !ok || target[0] != '"' && target[0] != '\'' {
			continue
		}

		if include, ok := parseCythonIncludeTarget(target); ok {
			w.text(string(include))
		}
	}
}, func(r *FactReader, _ string) []string {
	return r.texts(r.strs())
})

var fuzzCorpusFact = newFact("fuzz-corpus", 1, func(_ string, data [][]byte, w *FactWriter) {
	var doc FuzzCorpusDoc

	if extractFailure(w, func() { doc.resources, doc.exceeded, doc.ok = parseFuzzCorpus(concatChunks(data)) }) {
		return
	}

	w.int(uint32(doc.exceeded))
	w.flag(doc.ok)

	for _, resource := range doc.resources {
		w.text(resource)
	}
}, func(r *FactReader, _ string) FuzzCorpusDoc {
	if r.int() != 0 {
		return FuzzCorpusDoc{err: r.text()}
	}

	return FuzzCorpusDoc{exceeded: int(r.int()), ok: r.int() != 0, resources: r.texts(r.strs())}
})

var confJSONFact = newFact("conf-json", 1, func(_ string, data [][]byte, w *FactWriter) {
	root, err := readConfJSON(concatChunks(data))

	w.text(err)

	if err == "" {
		encodeConfJSON(w, root)
	}
}, func(r *FactReader, _ string) ConfJSONDoc {
	if err := r.text(); err != "" {
		return ConfJSONDoc{err: err}
	}

	return ConfJSONDoc{root: decodeConfJSON(r)}
})

const (
	docNil = iota
	docFalse
	docTrue
	docFloat
	docString
	docList
	docMap
	docInt
	docInt64
	docUint64
)

const (
	usrvNotList = iota
	usrvList
	usrvBadItem
)

func (w *FactWriter) u64(v uint64) {
	w.int(uint32(v))
	w.int(uint32(v >> 32))
}

func (r *FactReader) u64() uint64 {
	lo := uint64(r.int())

	return lo | uint64(r.int())<<32
}

func (w *FactWriter) flag(v bool) {
	if v {
		w.int(1)
	} else {
		w.int(0)
	}
}

func (r *FactReader) texts(n int) []string {
	out := make([]string, n)

	for i := range out {
		out[i] = r.text()
	}

	return out
}

func encodeDoc(w *FactWriter, v any) {
	switch x := v.(type) {
	case nil:
		w.int(docNil)
	case bool:
		if x {
			w.int(docTrue)
		} else {
			w.int(docFalse)
		}
	case float64:
		w.int(docFloat)
		w.u64(math.Float64bits(x))
	case string:
		w.int(docString)
		w.text(x)
	case []any:
		w.int(docList)
		w.int(uint32(len(x)))

		for _, item := range x {
			encodeDoc(w, item)
		}
	case map[string]any:
		w.int(docMap)
		w.int(uint32(len(x)))

		for _, key := range slices.Sorted(maps.Keys(x)) {
			w.text(key)
			encodeDoc(w, x[key])
		}
	case int:
		w.int(docInt)
		w.u64(uint64(x))
	case int64:
		w.int(docInt64)
		w.u64(uint64(x))
	case uint64:
		w.int(docUint64)
		w.u64(x)
	default:
		throwFmt("tree: unsupported document value %T", v)
	}
}

func decodeDoc(r *FactReader) any {
	switch r.int() {
	case docFalse:
		return false
	case docTrue:
		return true
	case docFloat:
		return math.Float64frombits(r.u64())
	case docString:
		return r.text()
	case docList:
		out := make([]any, r.int())

		for i := range out {
			out[i] = decodeDoc(r)
		}

		return out
	case docMap:
		n := r.int()
		out := make(map[string]any, n)

		for ; n != 0; n-- {
			key := r.text()

			out[key] = decodeDoc(r)
		}

		return out
	case docInt:
		return int(r.u64())
	case docInt64:
		return int64(r.u64())
	case docUint64:
		return r.u64()
	}

	return nil
}

func extractFailure(w *FactWriter, cb func()) bool {
	exc := try(cb)

	if exc == nil {
		w.int(0)

		return false
	}

	w.int(1)
	w.text(exc.error())

	return true
}

type YAMLDoc struct {
	value map[string]any
	err   string
}

type ResourceBundleDoc struct {
	jsonErr string
	err     string
	entries map[string]ResourceBundleEntry
}

type LockDoc struct {
	header       notsLockHeader
	packageCount int
	packages     FactReader
	err          string
}

// Validation only reads the header. Tarball and prebuilder consumers iterate
// the same persisted projection without allocating a decoded package table.
func (doc LockDoc) entries(yield func(notsLockEntry) bool) {
	r := doc.packages
	for range doc.packageCount {
		name, tarball, integrity := r.str(), r.str(), r.str()
		flags := r.int()
		if !yield(notsLockEntry{
			name: name, tarball: tarball, integrity: integrity,
			directory: flags&1 != 0, requiresBuild: flags&2 != 0, hasAddons: flags&4 != 0,
		}) {
			return
		}
	}
}

func (doc LockDoc) optionalConstraints() map[string]notsPlatformConstraints {
	r := doc.packages
	// Each package occupies three string slots and one flag word.
	r.si += 3 * doc.packageCount
	r.ii += doc.packageCount
	count := r.int()
	if count == 0 {
		return nil
	}
	optional := make(map[string]notsPlatformConstraints, count)
	for range count {
		name := r.text()
		restrictions := notsPlatformConstraints{invalid: uint8(r.int())}
		for i := range restrictions.values {
			if count := r.int(); count > 0 {
				restrictions.values[i] = r.texts(int(count - 1))
			}
		}
		optional[name] = restrictions
	}
	return optional
}

type CanonDoc struct {
	valid     bool
	bad       bool
	resources []string
}

type UsrvEntry struct {
	state uint32
	deps  []IncludeDirective
}

type UsrvDeps struct {
	err     string
	pyErr   string
	entries map[string]UsrvEntry
}

func (x *UsrvDeps) has(file string) bool {
	_, ok := x.entries[file]

	return ok
}

func (x *UsrvDeps) deps(file string) ([]IncludeDirective, bool) {
	e, ok := x.entries[file]

	if !ok || e.state == usrvNotList {
		return nil, false
	}

	if e.state == usrvBadItem {
		throwFmt("USRV_BUILD: dependency of %s is not a string", file)
	}

	return slices.Clone(e.deps), true
}

type FuzzCorpusDoc struct {
	resources []string
	exceeded  int
	ok        bool
	err       string
}

type ConfJSONDoc struct {
	root *confJSON
	err  string
}

func encodeConfJSON(w *FactWriter, v *confJSON) {
	w.int(uint32(v.kind))
	w.text(v.str)
	w.int(uint32(len(v.keys)))

	for _, key := range v.keys {
		w.text(key)
	}

	w.int(uint32(len(v.items)))

	for _, item := range v.items {
		encodeConfJSON(w, item)
	}
}

func decodeConfJSON(r *FactReader) *confJSON {
	v := &confJSON{kind: byte(r.int()), str: r.text()}

	if n := int(r.int()); n != 0 {
		v.keys = r.texts(n)
	}

	for n := r.int(); n != 0; n-- {
		v.items = append(v.items, decodeConfJSON(r))
	}

	return v
}
