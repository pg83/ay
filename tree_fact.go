package main

import (
	"encoding/binary"

	"github.com/zeebo/xxh3"
)

var (
	factWriters FactWriterPool
	factKinds   []*FactKind
)

type FactKind struct {
	name       string
	seed       uint64
	directFile bool
}

func newFactKind(name string, version uint32) *FactKind {
	k := &FactKind{name: name, seed: xxh3.HashString(name) ^ mix64(uint64(version)+1)}

	factKinds = append(factKinds, k)

	return k
}

func (k *FactKind) key(rel string, id *ObjectID) FactKey {
	var buf [36]byte

	binary.LittleEndian.PutUint64(buf[0:], k.seed)
	binary.LittleEndian.PutUint64(buf[8:], xxh3.HashStringSeed(rel, k.seed))
	copy(buf[16:], id[:])

	h := xxh3.Hash128(buf[:])

	return FactKey{h.Hi, h.Lo}
}

type FactWriter struct {
	strs []uint32
	ints []uint32
	out  []uint32
}

func (w *FactWriter) reset() {
	w.strs, w.ints, w.out = w.strs[:0], w.ints[:0], w.out[:0]
}

func (w *FactWriter) str(s STR) {
	w.strs = append(w.strs, uint32(s))
}

func (w *FactWriter) text(s string) {
	w.strs = append(w.strs, uint32(internStr(s)))
}

func (w *FactWriter) int(v uint32) {
	w.ints = append(w.ints, v)
}

func (w *FactWriter) finish() []uint32 {
	w.out = append(append(append(w.out[:0], uint32(len(w.strs))), w.strs...), w.ints...)

	return w.out
}

type FactReader struct {
	words []uint32
	file  *TreeIndexFile
	si    int
	ii    int
}

func newFactReader(words []uint32, file *TreeIndexFile) FactReader {
	return FactReader{words: words, file: file, si: 1, ii: 1 + int(words[0])}
}

func (r *FactReader) strs() int {
	return int(r.words[0])
}

func (r *FactReader) str() STR {
	if r.si > r.strs() && r.file != nil {
		r.file.corrupt()
	}

	n := r.words[r.si]

	r.si++

	if r.file == nil {
		return STR(n)
	}

	return r.file.str(n)
}

func (r *FactReader) text() string {
	return r.str().string()
}

func (r *FactReader) int() uint32 {
	if r.ii >= len(r.words) && r.file != nil {
		r.file.corrupt()
	}

	v := r.words[r.ii]

	r.ii++

	return v
}

func (r *FactReader) more() bool {
	return r.ii < len(r.words)
}

func (r *FactReader) rest() []uint32 {
	return r.words[r.ii:]
}

type FactWriterPool struct {
	free []*FactWriter
}

func (p *FactWriterPool) get() *FactWriter {
	if n := len(p.free); n != 0 {
		w := p.free[n-1]

		p.free = p.free[:n-1]
		w.reset()

		return w
	}

	return &FactWriter{}
}

func (p *FactWriterPool) put(w *FactWriter) {
	p.free = append(p.free, w)
}

type Fact[T any] struct {
	kind    *FactKind
	extract func(rel string, data [][]byte, w *FactWriter)
	decode  func(r *FactReader, rel string) T
	memo    SparseMap[STR, T]
}

func newFact[T any](name string, version uint32, extract func(rel string, data [][]byte, w *FactWriter), decode func(r *FactReader, rel string) T) *Fact[T] {
	return &Fact[T]{kind: newFactKind(name, version), extract: extract, decode: decode, memo: newSparseMap[STR, T](16)}
}

func (f *Fact[T]) directFile() *Fact[T] {
	f.kind.directFile = true

	return f
}

func fact[T any](fs *Tree, f *Fact[T], file STR) T {
	if v, ok := f.memo.get(file); ok {
		return v
	}

	w := factWriters.get()
	r := fs.loadFact(f.kind, file, w, f.extract)
	v := f.decode(&r, file.string())

	factWriters.put(w)
	f.memo.put(file, v)

	return v
}
