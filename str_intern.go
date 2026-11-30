package main

import (
	"sync/atomic"
	"unsafe"

	"github.com/zeebo/xxh3"
)

var internTable = struct {
	ids      *IntMap[STR]
	overflow map[string]STR
	cells    []InternCell
	shared   atomic.Pointer[[]InternCell]
	count    uint32
	bound    uint32
	bytes    *BumpAllocator[byte]

	cleanSeen BitSet
	cleanYes  BitSet
}{
	ids:      newIntMap[STR](1 << 19),
	overflow: make(map[string]STR),
	cells:    make([]InternCell, 1, 1<<20),
	count:    1,
	bytes:    newBumpAllocator[byte](),
}

func init() {
	internPublish()
}

type InternCell struct {
	str string
	lo  uint64
}

func internString(id STR) string {
	return unsafeAt(internTable.cells, uint64(id)).str
}

func internLo(id STR) uint64 {
	return unsafeAt(internTable.cells, uint64(id)).lo
}

func internShared(id uint32) *InternCell {
	return unsafeAt(*internTable.shared.Load(), uint64(id))
}

func internPublish() {
	view := internTable.cells[:cap(internTable.cells)]

	internTable.shared.Store(&view)
}

func internGrow(n int) {
	grown := make([]InternCell, len(internTable.cells), max(n, 2*cap(internTable.cells)))

	copy(grown, internTable.cells)
	internTable.cells = grown

	internPublish()
}

func internOwnedCopy(b []byte) string {
	n := len(b)

	if n == 0 {
		return ""
	}

	block := internTable.bytes.alloc(n)

	copy(block, b)
	internTable.bytes.commit(n)

	return unsafe.String(&block[0], n)
}

type STR uint32

func (s STR) strID() uint32 {
	return uint32(s)
}

func strBound() uint32 {
	if chaosInternShuffle {
		return internTable.bound
	}

	return internTable.count
}

func internPlace(s string, lo uint64) STR {
	id := chaosInternID(internTable.count)

	internTable.count++

	if id >= internTable.bound {
		internTable.bound = id + 1
	}

	if n := int(id) + 1; n > len(internTable.cells) {
		if n > cap(internTable.cells) {
			internGrow(n)
		}

		internTable.cells = internTable.cells[:n]
	}

	internTable.cells[id] = InternCell{str: s, lo: lo}

	return STR(id)
}

func internAppend(s string, lo uint64) STR {
	if chaosInternShuffle {
		return internPlace(s, lo)
	}

	id := STR(internTable.count)

	if len(internTable.cells) == cap(internTable.cells) {
		internGrow(0)
	}

	internTable.cells = append(internTable.cells, InternCell{str: s, lo: lo})
	internTable.count++

	return id
}

func internStr(s string) STR {
	h := chaosInternHash(xxh3.HashString128(s))

	if p := internTable.ids.get(h.Hi); p != nil {
		if internLo(*p) == h.Lo {
			return *p
		}

		if oid, ok := internTable.overflow[s]; ok {
			return oid
		}

		owned := internOwnedCopy(unsafe.Slice(unsafe.StringData(s), len(s)))
		id := internAppend(owned, h.Lo)

		internTable.overflow[owned] = id

		return id
	}

	id := internAppend(internOwnedCopy(unsafe.Slice(unsafe.StringData(s), len(s))), h.Lo)

	internTable.ids.put(h.Hi, id)

	return id
}

func internPrehashed(s string, hi, lo uint64) STR {
	h := chaosInternHash(xxh3.Uint128{Hi: hi, Lo: lo})

	if p := internTable.ids.get(h.Hi); p != nil {
		if internLo(*p) == h.Lo {
			return *p
		}

		if oid, ok := internTable.overflow[s]; ok {
			return oid
		}

		id := internAppend(s, h.Lo)

		internTable.overflow[s] = id

		return id
	}

	id := internAppend(s, h.Lo)

	internTable.ids.put(h.Hi, id)

	return id
}

func internFill(prefix string, parts []string) ([]byte, int) {
	switch len(parts) {
	case 1:
		p0 := parts[0]
		n := len(prefix) + len(p0)
		block := internTable.bytes.alloc(n)
		off := copy(block, prefix)

		copy(block[off:], p0)

		return block, n
	case 2:
		p0, p1 := parts[0], parts[1]
		n := len(prefix) + len(p0) + len(p1)
		block := internTable.bytes.alloc(n)
		off := copy(block, prefix)

		off += copy(block[off:], p0)

		copy(block[off:], p1)

		return block, n
	case 3:
		p0, p1, p2 := parts[0], parts[1], parts[2]
		n := len(prefix) + len(p0) + len(p1) + len(p2)
		block := internTable.bytes.alloc(n)
		off := copy(block, prefix)

		off += copy(block[off:], p0)
		off += copy(block[off:], p1)

		copy(block[off:], p2)

		return block, n
	default:
		n := len(prefix)

		for _, p := range parts {
			n += len(p)
		}

		block := internTable.bytes.alloc(n)
		off := copy(block, prefix)

		for _, p := range parts {
			off += copy(block[off:], p)
		}

		return block, n
	}
}

func internBuild(prefix string, parts []string) STR {
	block, n := internFill(prefix, parts)

	return internBlock(block, n)
}

func internedBuild(prefix string, parts []string) STR {
	block, n := internFill(prefix, parts)

	return internedBytes(block[:n])
}

func internBlock(block []byte, n int) STR {
	buf := block[:n]
	h := chaosInternHash(xxh3.Hash128(buf))

	if p := internTable.ids.get(h.Hi); p != nil {
		if internLo(*p) == h.Lo {
			return *p
		}

		if oid, ok := internTable.overflow[string(buf)]; ok {
			return oid
		}

		s := internCommitBlock(block, n)
		id := internAppend(s, h.Lo)

		internTable.overflow[s] = id

		return id
	}

	s := internCommitBlock(block, n)
	id := internAppend(s, h.Lo)

	internTable.ids.put(h.Hi, id)

	return id
}

func internCommitBlock(block []byte, n int) string {
	s := unsafe.String(&block[0], n)

	internTable.bytes.commit(n)

	return s
}

func internBytes(b []byte) STR {
	h := chaosInternHash(xxh3.Hash128(b))

	if p := internTable.ids.get(h.Hi); p != nil {
		if internLo(*p) == h.Lo {
			return *p
		}

		if oid, ok := internTable.overflow[string(b)]; ok {
			return oid
		}

		s := internOwnedCopy(b)
		id := internAppend(s, h.Lo)

		internTable.overflow[s] = id

		return id
	}

	id := internAppend(internOwnedCopy(b), h.Lo)

	internTable.ids.put(h.Hi, id)

	return id
}

func internedBytes(b []byte) STR {
	h := chaosInternHash(xxh3.Hash128(b))

	if p := internTable.ids.get(h.Hi); p != nil {
		if internLo(*p) == h.Lo {
			return *p
		}

		if oid, ok := internTable.overflow[string(b)]; ok {
			return oid
		}
	}

	return 0
}

func (id STR) string() string {
	return internString(id)
}

func (id STR) sharedString() string {
	return internShared(uint32(id)).str
}

func interned(s string) STR {
	h := chaosInternHash(xxh3.HashString128(s))

	if p := internTable.ids.get(h.Hi); p != nil {
		if internLo(*p) == h.Lo {
			return *p
		}

		if oid, ok := internTable.overflow[s]; ok {
			return oid
		}
	}

	return 0
}

func (id STR) source() VFS {
	return VFS(uint32(id)<<1 | uint32(VFSRootSource))
}

func (id STR) build() VFS {
	return VFS(uint32(id)<<1 | uint32(VFSRootBuild))
}

func (id STR) vfs() VFS {
	s := internString(id)

	if !vfsHasPrefix(s) {
		return 0
	}

	root := VFSRootSource

	if s[2] == 'B' {
		root = VFSRootBuild
	}

	return VFS(uint32(internStr(s[vfsPrefixLen:]))<<1 | uint32(root))
}

func internVInto(prefix string, parts []string) STR {
	return internBuild(prefix, parts)
}

func internedVInto(prefix string, parts []string) STR {
	return internedBuild(prefix, parts)
}

func internV(parts ...string) STR {
	if len(parts) == 1 {
		return internStr(parts[0])
	}

	return internVInto("", parts)
}

func internedV(parts ...string) STR {
	return internedVInto("", parts)
}

func internedPrefixed(prefix, rel string) STR {
	return internedVInto(prefix, []string{rel})
}

func internedPrefixedJoined(prefix, dir, rel string) STR {
	if dir == "" {
		return internedVInto(prefix, []string{rel})
	}

	return internedVInto(prefix, []string{dir, "/", rel})
}

func internJoined(dir, rel string) STR {
	if dir == "" {
		return internStr(rel)
	}

	return internV(dir, "/", rel)
}

func (s STR) any() ANY {
	return ANY(uint32(s) << 1)
}

func (id STR) isEmpty() bool {
	return id == 0 || id == strEmpty
}

func (id STR) cleanPath() bool {
	t := &internTable

	if t.cleanSeen.has(uint32(id)) {
		return t.cleanYes.has(uint32(id))
	}

	s := id.string()
	clean := s != "" && pathIsClean(s)

	t.cleanSeen.add(uint32(id))

	if clean {
		t.cleanYes.add(uint32(id))
	}

	return clean
}

func (id STR) cleanRel() string {
	if id.cleanPath() {
		return id.string()
	}

	return cleanRel(id.string())
}
