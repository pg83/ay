package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	indexedMagic                = "AYIDX\x00\x00\x01"
	indexedMagicUnresolvedLinks = "AYIDX\x00\x00\x02"
	indexedHeaderSize           = 64
	indexedEntrySize            = 32
	indexedKindDir              = 2
	indexedKindUnresolvedLink   = 3
	indexedModeLink             = 1 << 16
	indexedModeLinkText         = 1 << 17
	indexedReleaseBytes         = 256 << 20
)

type indexedEntry struct {
	nameOff uint32
	nameLen uint32
	kind    uint32
	mode    uint32
	a       uint64
	b       uint64
}

type IndexedTree struct {
	raw     []byte
	entries []indexedEntry
	names   []byte
	blob    []byte

	touched    int
	touchedLo  int
	touchedHi  int
	releasable bool
}

func openIndexed(path string) (*IndexedTree, error) {
	f, err := os.Open(path)

	if err != nil {
		return nil, err
	}

	defer f.Close()

	st, err := f.Stat()

	if err != nil {
		return nil, err
	}

	if st.Size() < indexedHeaderSize {
		return nil, fmt.Errorf("%s: not an indexed archive", path)
	}

	raw, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)

	if err != nil {
		return nil, fmt.Errorf("mmap %s: %w", path, err)
	}

	switch string(raw[:len(indexedMagic)]) {
	case indexedMagic, indexedMagicUnresolvedLinks:
	default:
		return nil, fmt.Errorf("%s: not an indexed archive", path)
	}

	u64 := func(off int) uint64 {
		return binary.LittleEndian.Uint64(raw[off:])
	}

	count, namesOff, namesSize, dataOff, dataSize := u64(8), u64(16), u64(24), u64(32), u64(40)

	if count == 0 || indexedHeaderSize+count*indexedEntrySize > namesOff || namesOff+namesSize > dataOff || dataOff+dataSize > uint64(len(raw)) {
		return nil, fmt.Errorf("%s: corrupt indexed archive header", path)
	}

	return &IndexedTree{
		raw:        raw,
		entries:    unsafe.Slice((*indexedEntry)(unsafe.Pointer(&raw[indexedHeaderSize])), count),
		names:      raw[namesOff : namesOff+namesSize],
		blob:       raw[dataOff : dataOff+dataSize],
		touchedLo:  int(dataOff),
		touchedHi:  int(dataOff),
		releasable: true,
	}, nil
}

func (t *IndexedTree) release() {
	lo := t.touchedLo &^ (os.Getpagesize() - 1)
	hi := min(len(t.raw), (t.touchedHi+os.Getpagesize()-1)&^(os.Getpagesize()-1))

	if hi > lo && t.releasable {
		if err := releasePages(t.raw[lo:hi]); err != nil {
			t.releasable = false
		}
	}

	t.touched = 0
	t.touchedLo = len(t.raw)
	t.touchedHi = 0
}

func (t *IndexedTree) name(i int) string {
	e := &t.entries[i]

	return unsafe.String(unsafe.SliceData(t.names[e.nameOff:]), e.nameLen)
}

// New archives store a length-prefixed link destination immediately after the name.
// A resolved link also points to its target's payload for older readers.
func (t *IndexedTree) linkText(i int) string {
	e := &t.entries[i]

	if e.mode&indexedModeLinkText == 0 {
		return ""
	}

	start := int(e.nameOff) + int(e.nameLen)

	if start+4 > len(t.names) {
		return ""
	}

	size := int(binary.LittleEndian.Uint32(t.names[start:]))
	start += 4

	if size > len(t.names)-start {
		return ""
	}

	return bytesString(t.names[start : start+size])
}

func (t *IndexedTree) mode(i int) uint32 {
	return t.entries[i].mode
}

func (t *IndexedTree) isDir(i int) bool {
	return t.entries[i].kind == indexedKindDir
}

func (t *IndexedTree) children(i int) (first, count int) {
	e := &t.entries[i]

	return int(e.a), int(e.b)
}

func (t *IndexedTree) data(i int) []byte {
	e := &t.entries[i]

	if t.touched >= indexedReleaseBytes {
		t.release()
	}

	start := len(t.raw) - len(t.blob) + int(e.a)

	t.touched += int(e.b)
	t.touchedLo = min(t.touchedLo, start)
	t.touchedHi = max(t.touchedHi, start+int(e.b))

	return t.blob[e.a : e.a+e.b : e.a+e.b]
}

// child looks up a path component. Directory iteration uses children to see
// all entries, including symlinks whose targets were unavailable when packed.
func (t *IndexedTree) child(dir int, name string) int {
	first, count := t.children(dir)
	lo, hi := first, first+count

	for lo < hi {
		mid := int(uint(lo+hi) >> 1)

		if t.name(mid) < name {
			lo = mid + 1
		} else {
			hi = mid
		}
	}

	if lo < first+count && t.name(lo) == name && t.entries[lo].kind != indexedKindUnresolvedLink {
		return lo
	}

	return -1
}
