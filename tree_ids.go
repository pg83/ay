package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"unsafe"
)

var (
	kindDir       = newFactKind("dir", 1)
	kindYmakeConf = newFactKind("ymake-conf", 1)
)

const (
	confRootDir      = "build"
	arcStoreName     = ".arc"
	treeIndexDefault = "tree"
)

func (fs *Tree) vcsCheckout() bool {
	arc, _ := fs.existsRel(arcStoreName)
	git, _ := fs.existsRel(gitDirName)

	return arc || git
}

func (fs *Tree) objectID(rel string, slow bool) ObjectID {
	return fs.backend.objectID(&fs.idPath, rel, slow)
}

func (fs *Tree) attachStore(dir, shared string, compact bool) {
	if !fs.backend.hasIDs() {
		return
	}

	fs.store = openTreeStore(dir, shared)
	fs.store.compact = compact
	fs.traceReads = os.Getenv("AY_TREE_READS") != ""
	fs.strictReads = os.Getenv("AY_TREE_STRICT") != ""
	fs.stmtEnds = newSparseMap[STR, []StmtEnd](64)

	atExit(func() {
		for _, run := range fs.confRuns {
			run.record()
		}

		fs.store.flush()

		if os.Getenv("AY_TREE_STATS") != "" {
			st := fs.store.stats

			fmt.Fprintf(os.Stderr, "tree: hits=%d misses=%d recorded=%d reads=%d listings=%d files=%d\n", st.hits, st.misses, st.recorded, st.reads, st.listings, len(fs.store.files))
		}
	})
}

func (fs *Tree) dirIDsOf(dir STR) []ObjectID {
	if row := dirRows.rowOf(dir); int(row) < len(fs.dirIDs.s) {
		return fs.dirIDs.s[row]
	}

	return nil
}

func dirViewIndex(v DirView, name string) (int, bool) {
	lo, hi := 0, len(v.names)

	for lo < hi {
		mid := int(uint(lo+hi) >> 1)

		if STR(v.names[mid]>>1).string() < name {
			lo = mid + 1
		} else {
			hi = mid
		}
	}

	return lo, lo < len(v.names) && STR(v.names[lo]>>1).string() == name
}

func (fs *Tree) entryObjectID(rel string, wantDir bool) (ObjectID, bool) {
	parent, name := splitDirName(rel)
	pv := fs.listdir(internDirText(parent))

	if !pv.listable() {
		return ObjectID{}, true
	}

	i, ok := dirViewIndex(pv, name)

	if !ok || (pv.names[i]&1 != 0) != wantDir {
		return ObjectID{}, true
	}

	if ids := fs.dirIDsOf(pv.dir); ids != nil {
		return ids[i], true
	}

	return ObjectID{}, false
}

func (fs *Tree) fileKnown(rel string) bool {
	if fs.store == nil {
		return false
	}

	if id, settled := fs.entryObjectID(rel, false); settled {
		return id.known()
	}

	id := fs.objectID(rel, false)

	return id.known()
}

func (fs *Tree) testDataReadError(rel string) error {
	return fs.backend.testPathReadError(rel)
}

func (fs *Tree) countRead(rel string) {
	if fs.store != nil {
		fs.store.stats.reads++
		fs.traceRead(rel)
	}
}

func (fs *Tree) fileObjectID(file STR) ObjectID {
	rel := file.string()

	if !file.cleanPath() {
		return ObjectID{}
	}

	if id, settled := fs.entryObjectID(rel, false); settled {
		return id
	}

	return fs.directFileObjectID(rel)
}

func (fs *Tree) directFileObjectID(rel string) ObjectID {
	if id := fs.objectID(rel, false); id.known() {
		return id
	}

	return fs.objectID(rel, true)
}

func (fs *Tree) listdirStored(dir STR, rel string, row uint32) (DirView, bool) {
	if rel == "" || !dir.cleanPath() {
		return DirView{}, false
	}

	id, settled := fs.entryObjectID(rel, true)

	if settled && !id.known() {
		return DirView{}, true
	}

	if !settled {
		id = fs.objectID(rel, false)
	}

	if !id.known() {
		return DirView{}, false
	}

	key := kindDir.key(rel, &id)

	if words, file, ok := fs.store.find(key); ok {
		return fs.decodeListing(dir, rel, row, newFactReader(words, file)), true
	}

	v := fs.readDirTraced(dir, rel)

	if v.listable() {
		fs.recordListing(rel, row, v, &id, key)
	}

	return v, true
}

func (fs *Tree) readDirTraced(dir STR, rel string) DirView {
	fs.store.stats.listings++

	if fs.traceReads {
		fmt.Fprintln(os.Stderr, "tree: list", rel)
	}

	return fs.backend.readDir(dir, rel)
}

func (fs *Tree) decodeListing(dir STR, rel string, row uint32, r FactReader) DirView {
	n := r.strs()
	v := DirView{dir: dir, node: fs.backend.dirNode(rel), names: emptyDirNames}

	if n == 0 {
		return v
	}

	rest := r.rest()

	if len(rest) != 6*n && len(rest) != n {
		r.file.corrupt()
	}

	block := fs.dirNames.alloc(n)

	for i := 0; i < n; i++ {
		name := r.str()

		block[i] = uint32(name)<<1 | rest[i]&1
		fs.dirEntries.put(splitMix64(uint32(dir), uint32(name)), rest[i]&1 != 0)
	}

	fs.dirNames.commit(n)

	if len(rest) != n {
		fs.dirIDs.ensureLen(int(row) + 1)
		fs.dirIDs.s[row] = unsafe.Slice((*ObjectID)(unsafe.Pointer(&rest[n])), n)
	}

	v.names = block[:n]

	return v
}

func (fs *Tree) recordListing(rel string, row uint32, v DirView, id *ObjectID, key FactKey) {
	var ids []ObjectID

	if fs.backend.treeIDs() {
		ids = make([]ObjectID, len(v.names))

		for i, packed := range v.names {
			ids[i] = fs.objectID(joinRel(rel, STR(packed>>1).string()), false)

			if !ids[i].known() {
				return
			}
		}
	}

	if fs.objectID(rel, false) != *id {
		return
	}

	w := factWriters.get()

	for _, packed := range v.names {
		w.str(STR(packed >> 1))
	}

	for _, packed := range v.names {
		w.int(packed & 1)
	}

	for i := range ids {
		for k := 0; k < len(ids[i]); k += 4 {
			w.int(binary.LittleEndian.Uint32(ids[i][k:]))
		}
	}

	fs.store.put(key, w.finish())
	factWriters.put(w)

	if ids != nil {
		fs.dirIDs.ensureLen(int(row) + 1)
		fs.dirIDs.s[row] = ids
	}
}

type FactSlot struct {
	rel   string
	id    ObjectID
	key   FactKey
	keyed bool
}

func (fs *Tree) factFind(kind *FactKind, file STR) (FactReader, FactSlot, bool) {
	return fs.factFindParam(kind, file, "")
}

func (fs *Tree) factFindParam(kind *FactKind, file STR, param string) (FactReader, FactSlot, bool) {
	slot := FactSlot{rel: file.string()}

	if fs.store == nil {
		return FactReader{}, slot, false
	}

	if kind.directFile {
		slot.id = fs.directFileObjectID(slot.rel)
	} else {
		slot.id = fs.fileObjectID(file)
	}

	if !slot.id.known() {
		return FactReader{}, slot, false
	}

	text := slot.rel

	if param != "" {
		text += "\x00" + param
	}

	slot.key, slot.keyed = kind.key(text, &slot.id), true

	if words, f, ok := fs.store.find(slot.key); ok {
		fs.contentHashes.store(file, slot.id.hash64())

		return newFactReader(words, f), slot, true
	}

	return FactReader{}, slot, false
}

func (fs *Tree) factRead(file STR, slot *FactSlot) [][]byte {
	if fs.store == nil {
		return fs.readPath(file)
	}

	fs.store.stats.reads++
	fs.traceRead(slot.rel)

	data := fs.backend.readFile(slot.rel)

	if slot.keyed {
		fs.contentHashes.store(file, slot.id.hash64())
	} else {
		fs.contentHashes.store(file, contentHashChunks(data))
	}

	return data
}

func (fs *Tree) factPut(slot *FactSlot, words []uint32) {
	if slot.keyed && fs.objectID(slot.rel, false) == slot.id {
		fs.store.put(slot.key, words)
	}
}

func (fs *Tree) confSlot(input string) FactSlot {
	slot := FactSlot{rel: confRootDir}

	if fs.store == nil {
		return slot
	}

	slot.id = fs.backend.subtreeID(slot.rel)

	if slot.id.known() {
		slot.key, slot.keyed = kindYmakeConf.key(input, &slot.id), true
	}

	return slot
}

func (fs *Tree) confPut(slot *FactSlot, words []uint32) {
	if slot.keyed && fs.backend.subtreeID(slot.rel) == slot.id {
		fs.store.put(slot.key, words)
	}
}

func (fs *Tree) loadFact(kind *FactKind, file STR, w *FactWriter, extract func(rel string, data [][]byte, w *FactWriter)) FactReader {
	return fs.loadFactParam(kind, file, "", w, extract)
}

func (fs *Tree) loadFactParam(kind *FactKind, file STR, param string, w *FactWriter, extract func(rel string, data [][]byte, w *FactWriter)) FactReader {
	r, slot, ok := fs.factFindParam(kind, file, param)

	if ok {
		return r
	}

	extract(slot.rel, fs.factRead(file, &slot), w)

	words := w.finish()

	fs.factPut(&slot, words)

	return newFactReader(words, nil)
}

func (fs *Tree) traceRead(rel string) {
	if fs.traceReads {
		fmt.Fprintln(os.Stderr, "tree: read", rel)
	}

	if fs.strictReads && strings.IndexByte(rel, '/') >= 0 && !strings.HasPrefix(rel, "build/") && !strings.HasPrefix(rel, yaConfOpenSrcDir) {
		throwFmt("tree: strict mode: %s was read from the source tree", rel)
	}
}
