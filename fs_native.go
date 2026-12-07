package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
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

func evalTargetPath(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)

	// Match the filesystem's existence check for link chains, including its limit.
	if err == nil && resolved != path {
		_, err = os.Stat(path)
	}

	return resolved, err
}

func (b *DirBackend) targetPath(rel string) (string, error) {
	root, err := filepath.Abs(b.fs.srcRoot)

	if err != nil {
		return "", err
	}

	full := filepath.Join(root, rel)
	resolved, err := evalTargetPath(full)

	// A generated target can exist in the graph even when its leaf is absent on disk.
	if err != nil {
		resolved, err = evalTargetPath(filepath.Dir(full))

		if err != nil {
			return "", err
		}

		resolved = filepath.Join(resolved, filepath.Base(full))
	}

	if resolved == full {
		return rel, nil
	}

	root, err = filepath.EvalSymlinks(root)

	if err != nil {
		return "", err
	}

	rel, err = filepath.Rel(root, resolved)

	if err == nil && pathEscapesRoot(rel) {
		return "", errTargetOutsideRoot
	}

	return cleanDir(rel), err
}

func (b *DirBackend) isSymlink(rel string) bool {
	var st syscall.Stat_t

	return b.lstat(&b.pathBuf, rel, &st) && st.Mode&syscall.S_IFMT == syscall.S_IFLNK
}

func statSourcePath(name string) os.FileInfo {
	info, err := os.Stat(name)

	if err != nil && !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ENOTDIR) &&
		!errors.Is(err, syscall.ENAMETOOLONG) && !errors.Is(err, syscall.EACCES) && !errors.Is(err, syscall.EPERM) && !errors.Is(err, syscall.ELOOP) {
		throw(err)
	}

	return info
}

func (b *DirBackend) pathExists(rel string) bool {
	return statSourcePath(filepath.Join(b.fs.srcRoot, rel)) != nil
}

func (b *DirBackend) witnessPath(rel string) (exists, regular bool) {
	info, err := os.Stat(filepath.Join(b.fs.srcRoot, rel))
	return err == nil, err == nil && info.Mode().IsRegular()
}

func (b *DirBackend) witnessEntries(rel string) []witnessEntry {
	dir := filepath.Join(b.fs.srcRoot, rel)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	result := make([]witnessEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		isDir := entry.IsDir()
		link := entry.Type()&os.ModeSymlink != 0
		if link {
			// os.walk classifies an unresolved link as a file entry.
			info, err := os.Stat(filepath.Join(dir, name))
			isDir = err == nil && info.IsDir()
		}
		result = append(result, witnessEntry{name: name, directory: isDir, symlink: link})
	}
	return result
}

func (b *DirBackend) readableFile(rel string) bool {
	name := filepath.Join(b.fs.srcRoot, rel)
	info := statSourcePath(name)

	if info == nil || !info.Mode().IsRegular() {
		return false
	}

	if err := unix.Faccessat(unix.AT_FDCWD, name, unix.R_OK, unix.AT_EACCESS); err != nil {
		throwFmt("open %s: %v", rel, err)
	}

	return true
}

func (b *DirBackend) nonSymlinkExists(rel string) bool {
	var st syscall.Stat_t

	return b.lstat(&b.pathBuf, rel, &st) && st.Mode&syscall.S_IFMT != syscall.S_IFLNK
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
