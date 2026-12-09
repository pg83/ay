package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	dirFDCacheSize      = 768
	fdCloseBatchSize    = 32
	fdCloseQueueBatches = 8
)

type dirFDCacheEntry struct {
	rel string
	fd  int
}

type DirBackend struct {
	fs             *Tree
	links          int
	testReadErrors map[string]error
	readBuf        []byte
	fileCloseQueue chan fdCloseBatch
	closePending   fdCloseBatch
	direntBuf      []byte
	mmapCur        []byte
	rootFD         int
	dirFD          int
	dirFDRel       string
	dirFDs         map[string]int
	dirFDRing      [dirFDCacheSize]dirFDCacheEntry
	dirFDNext      int
	pathBuf        []byte
	realRoot       string
}

func newDirBackend(fs *Tree) *DirBackend {
	b := &DirBackend{
		fs:             fs,
		readBuf:        make([]byte, readChunkSize),
		testReadErrors: map[string]error{},
		fileCloseQueue: make(chan fdCloseBatch, fdCloseQueueBatches),
		dirFD:          -1,
		dirFDs:         make(map[string]int, dirFDCacheSize),
	}

	go b.closeFiles()

	return b
}

type fdCloseBatch struct {
	n   int
	fds [fdCloseBatchSize]int32
}

func (b *DirBackend) closeFiles() {
	for batch := range b.fileCloseQueue {
		for i := 0; i < batch.n; i++ {
			syscall.Close(int(batch.fds[i]))
		}
	}
}

func (b *DirBackend) closeFile(fd int) {
	batch := &b.closePending

	batch.fds[batch.n] = int32(fd)
	batch.n++

	if batch.n == len(batch.fds) {
		b.fileCloseQueue <- *batch
		batch.n = 0
	}
}

func (b *DirBackend) pathExists(rel string) bool {
	_, err := os.Stat(filepath.Join(b.fs.srcRoot, rel))

	if err != nil && !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ENOTDIR) &&
		!errors.Is(err, syscall.ENAMETOOLONG) && !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.ELOOP) {
		throw(err)
	}

	return err == nil
}

// TFsPath::RealLocation (util/folder/path.cpp): the real path of an existing file, or the
// real path of its existing directory with the name appended.
func (b *DirBackend) realLocation(rel string) (string, bool) {
	root, err := filepath.EvalSymlinks(b.fs.srcRoot)

	if err != nil {
		return "", false
	}

	path := filepath.Join(b.fs.srcRoot, rel)

	var real string

	if _, err := os.Stat(path); err == nil {
		real, err = filepath.EvalSymlinks(path)

		if err != nil {
			return "", false
		}
	} else if dir, err := filepath.EvalSymlinks(filepath.Dir(path)); err == nil {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return "", false
		}

		real = filepath.Join(dir, filepath.Base(path))
	} else {
		return "", false
	}

	out, err := filepath.Rel(root, real)

	// A link out of the source root is a mount of another tree under it (the symlink farm
	// the e2e suite of ay builds instead of the private overlay ya runs in); ymake sees no
	// such link, so the path is kept as it is named.
	if err != nil || out == ".." || strings.HasPrefix(out, "../") {
		out = rel
	}

	if out == "." {
		out = ""
	}

	return filepath.ToSlash(out), true
}

// TReadDir (devtools/ymake/symbols/readdir.cpp) leaves symbolic links out of a listing.
// A link out of the source root is a directory mounted into the tree -- the symlink farm
// the e2e suite of ay builds in place of the private overlay ya runs in -- which ymake
// sees as a directory of its own, so only such links are listed.
func (b *DirBackend) linkLeavesRoot(rel string) bool {
	if b.realRoot == "" {
		root, err := filepath.EvalSymlinks(b.fs.srcRoot)

		if err != nil {
			root = b.fs.srcRoot
		}

		b.realRoot = root
	}

	real, err := filepath.EvalSymlinks(filepath.Join(b.fs.srcRoot, rel))

	if err != nil {
		return false
	}

	out, err := filepath.Rel(b.realRoot, real)

	return err != nil || out == ".." || strings.HasPrefix(out, "../")
}

func (b *DirBackend) statPath(rel string) (present, isDir bool) {
	info, err := os.Stat(filepath.Join(b.fs.srcRoot, rel))

	return err == nil, err == nil && info.IsDir()
}

func (b *DirBackend) scanDir(rel string) []osDirEntry {
	dir := filepath.Join(b.fs.srcRoot, rel)
	entries, err := os.ReadDir(dir)

	if err != nil {
		return nil
	}

	out := make([]osDirEntry, 0, len(entries))

	for _, entry := range entries {
		e := osDirEntry{name: entry.Name(), isDir: entry.IsDir(), link: entry.Type()&os.ModeSymlink != 0}

		if e.link {
			info, err := os.Stat(filepath.Join(dir, e.name))
			e.isDir = err == nil && info.IsDir()
		}

		out = append(out, e)
	}

	return out
}

func (b *DirBackend) isLink(rel string) bool {
	info, err := os.Lstat(filepath.Join(b.fs.srcRoot, rel))

	return err == nil && info.Mode()&os.ModeSymlink != 0
}

func (b *DirBackend) confRoot() string {
	return b.fs.srcRoot
}

func (b *DirBackend) hasIDs() bool {
	return false
}

func (b *DirBackend) objectID(*[]byte, string, bool) ObjectID {
	return ObjectID{}
}

func (b *DirBackend) dirNode(string) int32 {
	return 0
}

func (b *DirBackend) treeIDs() bool {
	return false
}

func (b *DirBackend) subtreeID(string) ObjectID {
	return ObjectID{}
}
