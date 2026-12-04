package main

import (
	"bytes"
	"encoding/json"
	"strconv"
)

type usrvDocument struct {
	value sourceJSONDocument
	error string
}

// Store decoded values and object member order. In particular, a repeated key
// keeps its first position and takes its last value, as in json.load.
var usrvDocumentFact = newFact("usrv-deps-values", 1, func(_ string, chunks [][]byte, w *FactWriter) {
	data := concatChunks(chunks)

	if !json.Valid(data) {
		normalized := bytes.ReplaceAll(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), []byte("\r"), []byte("\n"))

		if message := pyJSONErrorMessage(normalized); message != "" {
			w.text("JSONDecodeError(" + pyRepr(message) + ")")

			return
		}
	}

	w.text("")
	writeUsrvJSON(w, data, jsonSkipSpace(data, 0))
}, func(r *FactReader, _ string) *usrvDocument {
	doc := &usrvDocument{error: r.text()}

	if doc.error == "" {
		doc.value.nodes = make([]sourceJSONNode, 1, 8)
		doc.value.read(r, 0, 0)
	}

	return doc
})

func writeUsrvJSON(w *FactWriter, data []byte, i int) int {
	switch tag := data[i]; tag {
	case '{', '[':
		mark := len(w.ints)
		w.int(uint32(tag))
		w.int(0)
		words := tag == '['
		end := byte(']')

		if tag == '{' {
			end = '}'
		}

		for i = jsonSkipSpace(data, i+1); data[i] != end; i = jsonSkipSpace(data, i+1) {
			if tag == '{' {
				keyEnd := jsonStringEnd(data, i)
				w.text(jsonStringView(data[i:keyEnd]))
				i = jsonSkipSpace(data, jsonSkipSpace(data, keyEnd)+1)
			}

			words = words && data[i] == '"'
			i = jsonSkipSpace(data, writeUsrvJSON(w, data, i))
			w.ints[mark+1]++

			if data[i] == end {
				break
			}
		}

		if words {
			w.ints[mark] = 'w'
		}

		return i + 1
	case '"':
		end := jsonStringEnd(data, i)
		w.int('s')
		w.text(jsonStringView(data[i:end]))

		return end
	case 'n', 't', 'f':
		w.int(uint32(tag))

		return jsonValueEnd(data, i)
	default:
		end := jsonValueEnd(data, i)
		w.int('d')
		w.text(bytesString(data[i:end]))

		return end
	}
}

// Store siblings together so a fact needs no runtime containers or boxed
// strings. Large objects also keep a lookup table over their ordered members.
type sourceJSONDocument struct {
	nodes   []sourceJSONNode
	words   []STR
	indexes map[uint32]map[string]uint32
}

type sourceJSONNode struct {
	key, text   STR
	start, size uint32
	kind        byte
}

func (d *sourceJSONDocument) read(r *FactReader, pos uint32, key STR) {
	node := sourceJSONNode{key: key, kind: byte(r.int())}

	switch node.kind {
	case '{', '[':
		node.start, node.size = uint32(len(d.nodes)), r.int()
		d.nodes = append(d.nodes, make([]sourceJSONNode, node.size)...)

		if node.kind == '{' {
			node.size = d.readObject(r, pos, node.start, node.size)
		} else {
			for i := range node.size {
				d.read(r, node.start+i, 0)
			}
		}
	case 'w':
		node.start, node.size = uint32(len(d.words)), r.int()

		if d.words == nil && node.size != 0 {
			d.words = make([]STR, 0, r.strs()-r.si+1)
		}

		for range node.size {
			r.int() // string tag
			d.words = append(d.words, r.str())
		}
	case 's', 'd':
		node.text = r.str()
	case 'n', 't', 'f':
	default:
		throwFmt("invalid source JSON fact")
	}

	d.nodes[pos] = node
}

func (d *sourceJSONDocument) readObject(r *FactReader, pos, start, size uint32) uint32 {
	var index map[string]uint32

	if size > 8 {
		if d.indexes == nil {
			d.indexes = make(map[uint32]map[string]uint32)
		}

		index = make(map[string]uint32, size)
		d.indexes[pos] = index
	}

	next := start

	for range size {
		key := r.str()
		entry := next

		if index != nil {
			name := key.string()

			if before, ok := index[name]; ok {
				entry = before
			} else {
				index[name] = next
			}
		} else {
			for i := start; i < next; i++ {
				if d.nodes[i].key == key {
					entry = i

					break
				}
			}
		}

		if entry == next {
			next++
		} else {
			delete(d.indexes, entry)
		}

		d.read(r, entry, key)
	}

	return next - start
}

// Each json.load owns its views. Resolving a child through a second alias
// returns the same container, even after that container has been modified.
type sourceJSONLoad struct {
	document *sourceJSONDocument
	runtime  *sourceRuntime
	children map[uint32]any
}

type sourceJSONRef struct {
	load *sourceJSONLoad
	pos  uint32
}

func (l *sourceJSONLoad) value(pos uint32) any {
	node := &l.document.nodes[pos]

	switch node.kind {
	case '{', '[', 'w':
		if value, ok := l.children[pos]; ok {
			return value
		}

		ref := sourceJSONRef{l, pos}
		var value any

		if node.kind == '{' {
			dict := l.runtime.dicts.one()
			dict.json = ref
			value = dict
		} else {
			list := l.runtime.list(nil)
			list.json = ref
			value = list
		}

		// Only children can be reached through multiple lookups.
		if pos != 0 {
			if l.children == nil {
				l.children = make(map[uint32]any)
			}

			l.children[pos] = value
		}

		return value
	case 's':
		return &node.text
	case 'n':
		return nil
	case 't':
		return true
	case 'f':
		return false
	case 'd':
		text := node.text.string()

		if n, err := strconv.Atoi(text); err == nil {
			return n
		}

		value, _ := strconv.ParseFloat(text, 64)

		return value
	}

	throwFmt("invalid source JSON value")

	return nil
}

func (r sourceJSONRef) node() *sourceJSONNode {
	return &r.load.document.nodes[r.pos]
}

func (r sourceJSONRef) listItem(i int) any {
	node := r.node()

	if node.kind == 'w' {
		return &r.load.document.words[int(node.start)+i]
	}

	return r.load.value(node.start + uint32(i))
}

func (r sourceJSONRef) lookup(key any) (any, bool) {
	name, ok := sourceStringValue(key)

	if !ok {
		sourceKey(key) // Validate hashability even when the key cannot match a string.

		return nil, false
	}

	doc := r.load.document

	if index := doc.indexes[r.pos]; index != nil {
		if pos, found := index[name]; found {
			return r.load.value(pos), true
		}

		return nil, false
	}

	node := r.node()

	for i := node.start; i < node.start+node.size; i++ {
		if doc.nodes[i].key.string() == name {
			return r.load.value(i), true
		}
	}

	return nil, false
}
