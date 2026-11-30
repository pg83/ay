package main

import (
	"bufio"
	"cmp"
	"encoding/binary"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/zeebo/xxh3"
)

const (
	treeIndexMagic  = "AYTREE\x00\x03"
	treeIndexSuffix = ".ayt"
	treeHeaderSize  = 128
	treeFanoutLoad  = 3
	treeFanoutMax   = 28
	treeMergeFiles  = 8
	treeMergeRatio  = 4
)

const (
	treeSlotSize = 1 + iota
	treeSlotStrings
	treeSlotStrOff
	treeSlotTextOff
	treeSlotTextSize
	treeSlotKeys
	treeSlotKeysOff
	treeSlotFanoutBits
	treeSlotFanoutOff
	treeSlotWordsOff
	treeSlotWords
	treeSlotCheck
)

type ObjectID [20]byte

func (id *ObjectID) known() bool {
	return *id != ObjectID{}
}

func (id *ObjectID) hash64() uint64 {
	return binary.LittleEndian.Uint64(id[:8]) | 1<<63
}

type FactKey struct {
	hi, lo uint64
}

type TreeStrRec struct {
	hi, lo uint64
}

type TreeKeyRec struct {
	hi, lo uint64
	off, n uint32
}

type TreeIndexFile struct {
	path   string
	raw    []byte
	strs   []TreeStrRec
	offs   []uint32
	text   []byte
	keys   []TreeKeyRec
	fanout []uint32
	shift  uint
	words  []uint32
	memo   []STR
}

func treeSection[T any](raw []byte, off, n uint64) ([]T, bool) {
	size := uint64(unsafe.Sizeof(*new(T)))

	if off%8 != 0 || off > uint64(len(raw)) || n > (uint64(len(raw))-off)/size {
		return nil, false
	}

	if n == 0 {
		return nil, true
	}

	return unsafe.Slice((*T)(unsafe.Pointer(&raw[off])), n), true
}

func parseTreeIndex(raw []byte) *TreeIndexFile {
	if len(raw) < treeHeaderSize || string(raw[:len(treeIndexMagic)]) != treeIndexMagic {
		return nil
	}

	slot := func(i int) uint64 {
		return binary.LittleEndian.Uint64(raw[8*i:])
	}

	if slot(treeSlotSize) != uint64(len(raw)) || slot(treeSlotCheck) != xxh3.Hash(raw[:8*treeSlotCheck]) || slot(treeSlotFanoutBits) > treeFanoutMax {
		return nil
	}

	t := &TreeIndexFile{raw: raw, shift: uint(64 - slot(treeSlotFanoutBits))}
	ok := [5]bool{}

	t.strs, ok[0] = treeSection[TreeStrRec](raw, slot(treeSlotStrOff), slot(treeSlotStrings))
	t.offs, _ = treeSection[uint32](raw, slot(treeSlotStrOff)+uint64(len(t.strs))*uint64(unsafe.Sizeof(TreeStrRec{})), slot(treeSlotStrings))
	t.text, ok[1] = treeSection[byte](raw, slot(treeSlotTextOff), slot(treeSlotTextSize))
	t.keys, ok[2] = treeSection[TreeKeyRec](raw, slot(treeSlotKeysOff), slot(treeSlotKeys))
	t.fanout, ok[3] = treeSection[uint32](raw, slot(treeSlotFanoutOff), uint64(1)<<slot(treeSlotFanoutBits)+1)
	t.words, ok[4] = treeSection[uint32](raw, slot(treeSlotWordsOff), slot(treeSlotWords))

	if ok != [5]bool{true, true, true, true, true} || len(t.strs) == 0 || len(t.offs) != len(t.strs) || uint64(t.fanout[len(t.fanout)-1]) != uint64(len(t.keys)) {
		return nil
	}

	t.memo = make([]STR, len(t.strs))

	return t
}

func openTreeIndexFile(path string) *TreeIndexFile {
	f, err := os.Open(path)

	if err != nil {
		return nil
	}

	defer f.Close()

	st, err := f.Stat()

	if err != nil || st.Size() < treeHeaderSize {
		return nil
	}

	raw, err := syscall.Mmap(int(f.Fd()), 0, int(st.Size()), syscall.PROT_READ, syscall.MAP_SHARED)

	if err != nil {
		return nil
	}

	t := parseTreeIndex(raw)

	if t == nil {
		syscall.Munmap(raw)

		return nil
	}

	t.path = path

	return t
}

func (t *TreeIndexFile) close() {
	syscall.Munmap(t.raw)
}

func (t *TreeIndexFile) corrupt() {
	throwFmt("tree index %s is corrupt; remove it", t.path)
}

func (t *TreeIndexFile) value(r *TreeKeyRec) []uint32 {
	end := uint64(r.off) + uint64(r.n)

	if r.n == 0 || end > uint64(len(t.words)) || uint64(t.words[r.off]) >= uint64(r.n) {
		t.corrupt()
	}

	return t.words[r.off:end:end]
}

func (t *TreeIndexFile) rec(k FactKey) *TreeKeyRec {
	b := k.hi >> t.shift

	for i, end := t.fanout[b], t.fanout[b+1]; i < end; i++ {
		if r := &t.keys[i]; r.hi == k.hi && r.lo == k.lo {
			return r
		}
	}

	return nil
}

func (t *TreeIndexFile) text0(n uint32) string {
	start, end := t.offs[n], uint32(len(t.text))

	if int(n)+1 < len(t.offs) {
		end = t.offs[n+1]
	}

	if start > end || uint64(end) > uint64(len(t.text)) {
		t.corrupt()
	}

	if start == end {
		return ""
	}

	return unsafe.String(&t.text[start], end-start)
}

func (t *TreeIndexFile) str(n uint32) STR {
	if n == 0 {
		return 0
	}

	if int(n) >= len(t.memo) {
		t.corrupt()
	}

	if id := t.memo[n]; id != 0 {
		return id
	}

	id := internPrehashed(t.text0(n), t.strs[n].hi, t.strs[n].lo)

	t.memo[n] = id

	return id
}

type TreeIndexBuilder struct {
	strs   []TreeStrRec
	offs   []uint32
	text   []byte
	keys   []TreeKeyRec
	words  []uint32
	byHash map[FactKey]uint32
}

func newTreeIndexBuilder() *TreeIndexBuilder {
	return &TreeIndexBuilder{strs: []TreeStrRec{{}}, offs: []uint32{0}, byHash: map[FactKey]uint32{}}
}

func (b *TreeIndexBuilder) addString(s string, hi, lo uint64) uint32 {
	if n, ok := b.byHash[FactKey{hi, lo}]; ok {
		return n
	}

	if uint64(len(b.text))+uint64(len(s)) > math.MaxUint32 {
		throwFmt("tree index: more than 4 GiB of strings in one file")
	}

	n := uint32(len(b.strs))

	b.strs = append(b.strs, TreeStrRec{hi: hi, lo: lo})
	b.offs = append(b.offs, uint32(len(b.text)))
	b.text = append(b.text, s...)
	b.byHash[FactKey{hi, lo}] = n

	return n
}

func (b *TreeIndexBuilder) addValue(key FactKey, words []uint32) []uint32 {
	start := len(b.words)

	b.words = append(b.words, words...)
	b.keys = append(b.keys, TreeKeyRec{hi: key.hi, lo: key.lo, off: uint32(start), n: uint32(len(words))})

	return b.words[start:]
}

func treeBytes[T any](s []T) []byte {
	if len(s) == 0 {
		return nil
	}

	return unsafe.Slice((*byte)(unsafe.Pointer(&s[0])), len(s)*int(unsafe.Sizeof(s[0])))
}

func (b *TreeIndexBuilder) write(path string) {
	slices.SortFunc(b.keys, func(x, y TreeKeyRec) int {
		return cmp.Or(cmp.Compare(x.hi, y.hi), cmp.Compare(x.lo, y.lo))
	})

	b.keys = slices.CompactFunc(b.keys, func(x, y TreeKeyRec) bool { return x.hi == y.hi && x.lo == y.lo })

	fanoutBits := min(max(bits.Len(uint(len(b.keys)))-treeFanoutLoad, 0), treeFanoutMax)
	shift := uint(64 - fanoutBits)
	fanout := make([]uint32, 1<<fanoutBits+1)
	at := 0

	for bucket := range fanout {
		for at < len(b.keys) && b.keys[at].hi>>shift < uint64(bucket) {
			at++
		}

		fanout[bucket] = uint32(at)
	}

	fanout[len(fanout)-1] = uint32(len(b.keys))

	pad := func(n int) int {
		return (n + 7) &^ 7
	}

	strOff := treeHeaderSize
	offsOff := strOff + len(b.strs)*int(unsafe.Sizeof(TreeStrRec{}))
	textOff := pad(offsOff + len(b.offs)*4)
	keysOff := pad(textOff + len(b.text))
	fanoutOff := keysOff + len(b.keys)*int(unsafe.Sizeof(TreeKeyRec{}))
	wordsOff := pad(fanoutOff + len(fanout)*4)
	size := wordsOff + len(b.words)*4
	header := make([]byte, treeHeaderSize)

	copy(header, treeIndexMagic)

	for i, v := range map[int]int{
		treeSlotSize: size, treeSlotStrings: len(b.strs), treeSlotStrOff: strOff, treeSlotTextOff: textOff, treeSlotTextSize: len(b.text),
		treeSlotKeys: len(b.keys), treeSlotKeysOff: keysOff, treeSlotFanoutBits: fanoutBits, treeSlotFanoutOff: fanoutOff,
		treeSlotWordsOff: wordsOff, treeSlotWords: len(b.words),
	} {
		binary.LittleEndian.PutUint64(header[8*i:], uint64(v))
	}

	binary.LittleEndian.PutUint64(header[8*treeSlotCheck:], xxh3.Hash(header[:8*treeSlotCheck]))

	tmp := path + ".tmp"
	f := throw2(os.Create(tmp))
	w := bufio.NewWriterSize(f, 1<<20)
	written := 0

	section := func(off int, data []byte) {
		for ; written < off; written++ {
			throw(w.WriteByte(0))
		}

		written += throw2(w.Write(data))
	}

	section(0, header)
	section(strOff, treeBytes(b.strs))
	section(offsOff, treeBytes(b.offs))
	section(textOff, b.text)
	section(keysOff, treeBytes(b.keys))
	section(fanoutOff, treeBytes(fanout))
	section(wordsOff, treeBytes(b.words))
	throw(w.Flush())
	throw(f.Close())
	throw(os.Rename(tmp, path))
}

type TreePut struct {
	key    FactKey
	off, n uint32
}

type TreeStats struct {
	hits     uint64
	misses   uint64
	recorded uint64
	reads    uint64
	listings uint64
}

type TreeKept struct {
	f *TreeIndexFile
	r *TreeKeyRec
}

type TreeStore struct {
	dir     string
	files   []*TreeIndexFile
	own     int
	puts    []TreePut
	words   []uint32
	stats   TreeStats
	compact bool
	kept    []TreeKept
}

func treeIndexFiles(dir string) []string {
	entries, err := os.ReadDir(dir)

	if err != nil {
		return nil
	}

	var out []string

	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), treeIndexSuffix) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}

	return out
}

func openTreeStore(dir, shared string) *TreeStore {
	throw(os.MkdirAll(dir, 0o755))

	s := &TreeStore{dir: dir}

	for _, path := range treeIndexFiles(dir) {
		if f := openTreeIndexFile(path); f != nil {
			s.files = append(s.files, f)
		}
	}

	slices.SortStableFunc(s.files, func(a, b *TreeIndexFile) int { return len(b.raw) - len(a.raw) })

	s.own = len(s.files)

	paths := []string{shared}

	if !strings.HasSuffix(shared, treeIndexSuffix) {
		paths = treeIndexFiles(shared)
	}

	for _, path := range paths {
		if f := openTreeIndexFile(path); f != nil {
			s.files = append(s.files, f)
		}
	}

	return s
}

func (s *TreeStore) find(k FactKey) ([]uint32, *TreeIndexFile, bool) {
	for i, f := range s.files {
		if r := f.rec(k); r != nil {
			s.stats.hits++

			if s.compact && i < s.own {
				s.kept = append(s.kept, TreeKept{f, r})
			}

			return f.value(r), f, true
		}
	}

	s.stats.misses++

	return nil, nil, false
}

func (s *TreeStore) put(k FactKey, words []uint32) {
	s.puts = append(s.puts, TreePut{key: k, off: uint32(len(s.words)), n: uint32(len(words))})
	s.words = append(s.words, words...)
	s.stats.recorded++
}

func treeIndexName() string {
	return strconv.FormatInt(time.Now().UnixNano(), 36) + "-" + strconv.Itoa(os.Getpid()) + treeIndexSuffix
}

func (s *TreeStore) flush() {
	if s.compact && s.rewrite() {
		return
	}

	if len(s.puts) == 0 {
		return
	}

	b := newTreeIndexBuilder()

	s.fill(b)
	b.write(filepath.Join(s.dir, treeIndexName()))

	s.puts, s.words = nil, nil

	s.mergeIfNeeded()
}

func (s *TreeStore) rewrite() bool {
	lock := s.lock()

	if lock == nil {
		return false
	}

	defer lock.Close()

	c := newTreeIndexCopy()

	for _, k := range s.kept {
		c.add(k.f, k.r)
	}

	s.fill(c.b)

	if len(c.b.keys) != 0 {
		c.b.write(filepath.Join(s.dir, treeIndexName()))
	}

	for _, f := range s.files[:s.own] {
		os.Remove(f.path)
	}

	s.puts, s.words, s.kept = nil, nil, nil

	return true
}

func (s *TreeStore) fill(b *TreeIndexBuilder) {
	numbers := newSparseMap[STR, uint32](1 << 10)

	for _, p := range s.puts {
		out := b.addValue(p.key, s.words[p.off:p.off+p.n])

		for i := uint32(1); i <= out[0]; i++ {
			id := STR(out[i])

			if id == 0 {
				continue
			}

			n, ok := numbers.get(id)

			if !ok {
				text := id.string()
				h := xxh3.HashString128(text)

				n = b.addString(text, h.Hi, h.Lo)
				numbers.put(id, n)
			}

			out[i] = n
		}
	}
}

func (s *TreeStore) lock() *os.File {
	lock, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_RDWR, 0o644)

	if err != nil {
		return nil
	}

	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		lock.Close()

		return nil
	}

	return lock
}

func (s *TreeStore) mergeIfNeeded() {
	lock := s.lock()

	if lock == nil {
		return
	}

	defer lock.Close()

	paths := treeIndexFiles(s.dir)

	if len(paths) <= treeMergeFiles {
		return
	}

	mergeTreeIndexFiles(s.dir, treeMergeSources(paths))
}

func treeMergeSources(paths []string) []string {
	sizes := make(map[string]int64, len(paths))

	for _, path := range paths {
		if st, err := os.Stat(path); err == nil {
			sizes[path] = st.Size()
		}
	}

	slices.SortFunc(paths, func(a, b string) int {
		return cmp.Or(cmp.Compare(sizes[b], sizes[a]), strings.Compare(a, b))
	})

	rest := int64(0)

	for _, path := range paths[1:] {
		rest += sizes[path]
	}

	if rest*treeMergeRatio >= sizes[paths[0]] {
		return paths
	}

	return paths[1:]
}

type TreeIndexCopy struct {
	b       *TreeIndexBuilder
	seen    map[FactKey]struct{}
	numbers map[*TreeIndexFile][]uint32
}

func newTreeIndexCopy() *TreeIndexCopy {
	return &TreeIndexCopy{b: newTreeIndexBuilder(), seen: map[FactKey]struct{}{}, numbers: map[*TreeIndexFile][]uint32{}}
}

func (c *TreeIndexCopy) add(f *TreeIndexFile, r *TreeKeyRec) {
	key := FactKey{r.hi, r.lo}

	if _, dup := c.seen[key]; dup {
		return
	}

	c.seen[key] = struct{}{}

	numbers := c.numbers[f]

	if numbers == nil {
		numbers = make([]uint32, len(f.strs))
		c.numbers[f] = numbers
	}

	out := c.b.addValue(key, f.value(r))

	for at := uint32(1); at <= out[0]; at++ {
		n := out[at]

		if n == 0 {
			continue
		}

		if int(n) >= len(numbers) {
			f.corrupt()
		}

		if numbers[n] == 0 {
			numbers[n] = c.b.addString(f.text0(n), f.strs[n].hi, f.strs[n].lo)
		}

		out[at] = numbers[n]
	}
}

func mergeTreeIndexFiles(dir string, paths []string) string {
	c := newTreeIndexCopy()

	var merged []string

	for _, path := range paths {
		f := openTreeIndexFile(path)

		if f == nil {
			continue
		}

		merged = append(merged, path)

		order := make([]uint32, len(f.keys))

		for i := range order {
			order[i] = uint32(i)
		}

		slices.SortFunc(order, func(x, y uint32) int { return int(f.keys[x].off) - int(f.keys[y].off) })

		for _, i := range order {
			c.add(f, &f.keys[i])
		}

		delete(c.numbers, f)
		f.close()
	}

	if len(merged) < 2 {
		return ""
	}

	out := filepath.Join(dir, treeIndexName())

	c.b.write(out)

	for _, path := range merged {
		os.Remove(path)
	}

	return out
}
