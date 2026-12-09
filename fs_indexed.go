package main

import (
	"encoding/binary"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/zeebo/xxh3"
)

const (
	ownerRead = 0o400
	ownerExec = 0o100
)

type ArchiveBackend struct {
	fs             *Tree
	tree           *IndexedTree
	testReadErrors map[string]error
	testWalk       []testWalkItem
	confRootOnce   sync.Once
	confRootDir    string
	seedOnce       sync.Once
	seed           uint64
}

func openArchiveBackend(fs *Tree) Backend {
	return &ArchiveBackend{fs: fs, tree: throw2(openIndexed(fs.srcRoot)), testReadErrors: map[string]error{}}
}

func (b *ArchiveBackend) lookupRel(rel string) int {
	if rel == "" || rel == "." {
		return 0
	}

	if !pathIsClean(rel) {
		rel = path.Clean(rel)
	}

	if rel == ".." || len(rel) > 2 && rel[:3] == "../" || rel[0] == '/' {
		return -1
	}

	i := 0

	for {
		if !b.tree.isDir(i) || b.tree.mode(i)&ownerExec == 0 {
			return -1
		}

		name, rest, more := strings.Cut(rel, "/")

		if i = b.tree.child(i, name); i < 0 || !more {
			return i
		}

		rel = rest
	}
}

func (b *ArchiveBackend) nodeOf(rel string) int {
	if rel == "" || !pathIsClean(rel) {
		return b.lookupRel(rel)
	}

	parent, name := splitDirName(rel)
	p := 0

	if parent != "" {
		row := dirRows.rowOf(interned(parent))

		if int(row) >= len(b.fs.dirs.s) || b.fs.dirs.s[row].dir == 0 {
			return b.lookupRel(rel)
		}

		p = int(b.fs.dirs.s[row].node) - 1
	}

	if p < 0 || !b.tree.isDir(p) || b.tree.mode(p)&ownerExec == 0 {
		return -1
	}

	return b.tree.child(p, name)
}

func (b *ArchiveBackend) readFile(rel string) [][]byte {
	i := b.nodeOf(rel)

	if i < 0 {
		throwFmt("open %s: %v", rel, syscall.ENOENT)
	}

	if b.tree.mode(i)&ownerRead == 0 {
		throwFmt("open %s: %v", rel, syscall.EACCES)
	}

	if b.tree.isDir(i) {
		throwFmt("read %s: %v", rel, syscall.EISDIR)
	}

	data := b.tree.data(i)
	n := min(len(data), readChunkSize)

	b.fs.readResult[0] = data[:n:n]

	if n == len(data) {
		return b.fs.readResult[:1]
	}

	b.fs.readResult[1] = data[n:]

	return b.fs.readResult[:2]
}

func (b *ArchiveBackend) readDir(dir STR, rel string) DirView {
	i := b.nodeOf(rel)

	if i < 0 || !b.tree.isDir(i) || b.tree.mode(i)&ownerRead == 0 {
		return DirView{node: int32(i + 1)}
	}

	first, count := b.tree.children(i)

	if count == 0 {
		return DirView{dir: dir, node: int32(i + 1), names: emptyDirNames}
	}

	block := b.fs.dirNames.alloc(count)
	n := 0

	for k := range count {
		child := first + k

		if b.tree.mode(child)&indexedModeLink != 0 {
			continue
		}

		id := internStr(b.tree.name(child))
		isDir := b.tree.isDir(child)
		packed := uint32(id) << 1

		if isDir {
			packed |= 1
		}

		block[n] = packed
		n++
		b.fs.dirEntries.put(splitMix64(uint32(dir), uint32(id)), isDir)
	}

	b.fs.dirNames.commit(n)

	return DirView{dir: dir, node: int32(i + 1), names: block[:n]}
}

func (b *ArchiveBackend) pathExists(rel string) bool {
	return b.lookupRel(rel) >= 0
}

// TFsPath::RealLocation in the archive: the path with each link on the way replaced by the
// canonical path of its target (recorded by the packer); a path that names no entry is
// taken in the real location of its existing directory.
func (b *ArchiveBackend) realLocation(rel string) (string, bool) {
	if rel == "" {
		return "", true
	}

	if real, i := b.canonical(rel); i >= 0 {
		return real, true
	}

	dir, base := "", rel

	if slash := strings.LastIndexByte(rel, '/'); slash >= 0 {
		dir, base = rel[:slash], rel[slash+1:]
	}

	real, i := b.canonical(dir)

	if i < 0 || !b.tree.isDir(i) {
		return "", false
	}

	if real == "" {
		return base, true
	}

	return real + "/" + base, true
}

// The canonical path of an entry and its index, -1 when the path names no entry.
func (b *ArchiveBackend) canonical(rel string) (string, int) {
	i := 0
	real := ""

	for rel != "" {
		if !b.tree.isDir(i) || b.tree.mode(i)&ownerExec == 0 {
			return "", -1
		}

		name, rest, _ := strings.Cut(rel, "/")

		if i = b.tree.child(i, name); i < 0 {
			return "", -1
		}

		if target, ok := b.tree.linkTarget(i); ok {
			real = target
		} else if real == "" {
			real = name
		} else {
			real += "/" + name
		}

		rel = rest
	}

	return real, i
}

func (b *ArchiveBackend) statPath(rel string) (present, isDir bool) {
	i := b.lookupRel(rel)

	return i >= 0, i >= 0 && b.tree.isDir(i)
}

// The archive holds a link as an entry of its target; a link that dangled when it was
// packed is not in it.
func (b *ArchiveBackend) scanDir(rel string) []osDirEntry {
	i := b.lookupRel(rel)

	if i < 0 || !b.tree.isDir(i) || b.tree.mode(i)&ownerRead == 0 {
		return nil
	}

	first, count := b.tree.children(i)
	out := make([]osDirEntry, 0, count)

	for child := first; child < first+count; child++ {
		out = append(out, osDirEntry{name: b.tree.name(child), isDir: b.tree.isDir(child), link: b.tree.mode(child)&indexedModeLink != 0})
	}

	return out
}

func (b *ArchiveBackend) isLink(rel string) bool {
	i := b.lookupRel(rel)

	return i >= 0 && b.tree.mode(i)&indexedModeLink != 0
}

func (b *ArchiveBackend) testPathReadError(rel string) error {
	if err, cached := b.testReadErrors[rel]; cached {
		return err
	}

	err := b.testPathReadErrorUncached(rel)

	b.testReadErrors[rel] = err

	return err
}

type testWalkItem struct {
	node   int32
	parent int32
	exec   bool
}

func (b *ArchiveBackend) testPathReadErrorUncached(rel string) error {
	t := b.tree

	if i := b.lookupRel(rel); i >= 0 && t.isDir(i) {
		if t.mode(i)&ownerRead == 0 {
			return nil
		}

		first, count := t.children(i)

		for c := first; c < first+count; c++ {
			if err := b.testTreeReadError(rel, c, t.mode(i)&ownerExec != 0); err != nil {
				return err
			}
		}

		return nil
	}

	name := cleanRel(rel)

	if name == "" {
		return b.testTreeReadError("", 0, true)
	}

	dir, base := splitDirName(name)
	p := b.lookupRel(dir)

	if p < 0 || !t.isDir(p) || t.mode(p)&ownerRead == 0 {
		return nil
	}

	if c := t.child(p, base); c >= 0 {
		return b.testTreeReadError(dir, c, t.mode(p)&ownerExec != 0)
	}

	return nil
}

func (b *ArchiveBackend) testTreeReadError(prefix string, root int, exec bool) error {
	t := b.tree

	if !t.isDir(root) {
		if exec && !strings.HasSuffix(t.name(root), ".pyc") && t.unreadable(root) {
			return b.testTreeError(prefix, nil, root, -1)
		}

		return nil
	}

	if testWalkSkipsDir(t.name(root)) {
		return nil
	}

	queue := append(b.testWalk[:0], testWalkItem{node: int32(root), parent: -1, exec: exec})

	for head := 0; head < len(queue); head++ {
		d := queue[head]

		if !d.exec || t.mode(int(d.node))&ownerRead == 0 {
			continue
		}

		childExec := t.mode(int(d.node))&ownerExec != 0
		first, count := t.children(int(d.node))

		for x := first; x < first+count; x++ {
			if t.isDir(x) {
				if !testWalkSkipsDir(t.name(x)) {
					queue = append(queue, testWalkItem{node: int32(x), parent: int32(head), exec: childExec})
				}

				continue
			}

			if childExec && !strings.HasSuffix(t.name(x), ".pyc") && t.unreadable(x) {
				b.testWalk = queue[:0]

				return b.testTreeError(prefix, queue, x, head)
			}
		}
	}

	b.testWalk = queue[:0]

	return nil
}

func (b *ArchiveBackend) testTreeError(prefix string, queue []testWalkItem, file, dir int) error {
	names := []string{b.tree.name(file)}

	for at := dir; at >= 0; at = int(queue[at].parent) {
		names = append(names, b.tree.name(int(queue[at].node)))
	}

	slices.Reverse(names)

	name := joinRel(cleanRel(joinRel(prefix, names[0])), strings.Join(names[1:], "/"))

	return &os.PathError{Op: "open", Path: b.fs.rootSlash + name, Err: syscall.EACCES}
}

func (t *IndexedTree) unreadable(i int) bool {
	return t.entries[i].mode&(indexedModeLink|ownerRead) == 0
}

func testWalkSkipsDir(name string) bool {
	return name == ".svn" || name == ".cache" || name == ".idea"
}

func (b *ArchiveBackend) confRoot() string {
	b.confRootOnce.Do(func() {
		root := throw2(os.MkdirTemp("", "ay-gate-conf-"))

		atExit(func() { os.RemoveAll(root) })

		for _, rel := range []string{ymakeConfScript, "build/internal"} {
			b.fs.walk(rel, func(name string, isDir bool) bool {
				out := filepath.Join(root, name)

				if isDir {
					throw(os.MkdirAll(out, 0o755))

					return true
				}

				throw(os.MkdirAll(filepath.Dir(out), 0o755))
				throw(os.WriteFile(out, concatChunks(b.fs.read(name)), 0o644))

				return false
			})
		}

		b.confRootDir = root
	})

	return b.confRootDir
}

func (b *ArchiveBackend) hasIDs() bool {
	return true
}

func (b *ArchiveBackend) objectID(_ *[]byte, rel string, _ bool) ObjectID {
	i := b.lookupRel(rel)

	if i < 0 || b.tree.mode(i)&(indexedModeLink|ownerRead) != ownerRead {
		return ObjectID{}
	}

	b.seedOnce.Do(func() {
		b.seed = xxh3.Hash(b.tree.raw[:len(b.tree.raw)-len(b.tree.blob)])
	})

	var id ObjectID

	binary.LittleEndian.PutUint64(id[0:], mix64(b.seed^uint64(i))|1)
	binary.LittleEndian.PutUint64(id[8:], b.seed)
	binary.LittleEndian.PutUint32(id[16:], uint32(i))

	return id
}

func (b *ArchiveBackend) treeIDs() bool {
	return true
}

func (b *ArchiveBackend) subtreeID(rel string) ObjectID {
	return b.objectID(nil, rel, false)
}

func (b *ArchiveBackend) dirNode(rel string) int32 {
	return int32(b.lookupRel(rel) + 1)
}
