package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

const (
	indexedMagic        = "AYIDX\x00\x00\x01"
	indexedHeaderSize   = 64
	indexedEntrySize    = 32
	indexedKindDir      = 2
	indexedKindDangling = 3
	indexedModeLink     = 1 << 16
	indexedReleaseBytes = 256 << 20

	// Flags at offset 48 of the header: the canonical target of each link follows its name.
	indexedLinkTargets = 1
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

	touched     int
	touchedLo   int
	touchedHi   int
	releasable  bool
	linkTargets bool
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

	if string(raw[:len(indexedMagic)]) != indexedMagic {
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
		raw:         raw,
		entries:     unsafe.Slice((*indexedEntry)(unsafe.Pointer(&raw[indexedHeaderSize])), count),
		names:       raw[namesOff : namesOff+namesSize],
		blob:        raw[dataOff : dataOff+dataSize],
		touchedLo:   int(dataOff),
		touchedHi:   int(dataOff),
		releasable:  true,
		linkTargets: u64(48)&indexedLinkTargets != 0,
	}, nil
}

// The canonical path of the target of a link entry, written by the packer after the name
// (dev/index.go); unknown in an archive without link targets or for a target out of the
// tree.
func (t *IndexedTree) linkTarget(i int) (string, bool) {
	e := &t.entries[i]

	if !t.linkTargets || e.mode&indexedModeLink == 0 {
		return "", false
	}

	rest := t.names[e.nameOff+e.nameLen:]

	if len(rest) < 2 || rest[0] != 0 {
		return "", false
	}

	end := bytes.IndexByte(rest[1:], 0)

	if end <= 0 {
		return "", false
	}

	target := unsafe.String(&rest[1], end)

	if target == "." {
		target = ""
	}

	return target, true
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

	// A dangling link is listed by os.scandir only (IndexedTree.dangling); no path resolves
	// through it.
	if lo < first+count && t.name(lo) == name && t.entries[lo].kind != indexedKindDangling {
		return lo
	}

	return -1
}
