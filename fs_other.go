//go:build !linux

package main

import (
	"io"
	"os"
)

func openDirBackend(fs *Tree) Backend {
	if info, err := os.Stat(fs.srcRoot); err == nil && !info.IsDir() {
		return nil
	}

	b := newDirBackend(fs)

	if git := gitBackendFor(b); git != nil {
		return git
	}

	return b
}

func (b *DirBackend) readFile(rel string) [][]byte {
	f := throw2(os.Open(b.fs.rootSlash + rel))

	defer f.Close()

	n, err := io.ReadFull(f, b.readBuf)

	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		throw(err)
	}

	b.fs.readResult[0] = b.readBuf[:n]

	if n < len(b.readBuf) {
		return b.fs.readResult[:1]
	}

	info := throw2(f.Stat())
	tailSize := int(info.Size()) - n

	if tailSize <= 0 {
		return b.fs.readResult[:1]
	}

	tail := make([]byte, tailSize)

	_, err = io.ReadFull(f, tail)
	throw(err)
	b.fs.readResult[1] = tail

	return b.fs.readResult[:2]
}

func (b *DirBackend) readDir(dir STR, rel string) DirView {
	full := b.fs.rootSlash + rel

	if rel == "" {
		full = b.fs.srcRoot
	}

	entries, err := os.ReadDir(full)

	if err != nil {
		return DirView{}
	}

	if len(entries) == 0 {
		return DirView{dir: dir, names: emptyDirNames}
	}

	block := b.fs.dirNames.alloc(len(entries))
	k := 0

	for _, e := range entries {
		isDir := e.IsDir()

		if e.Type()&os.ModeSymlink != 0 {
			b.links++

			if !b.linkLeavesRoot(joinRel(rel, e.Name())) {
				continue
			}

			info, err := os.Stat(full + "/" + e.Name())

			if err != nil {
				continue
			}

			isDir = info.IsDir()
		}

		id := internStr(e.Name())
		packed := uint32(id) << 1

		if isDir {
			packed |= 1
		}

		block[k] = packed
		k++
		b.fs.dirEntries.put(splitMix64(uint32(dir), uint32(id)), isDir)
	}

	b.fs.dirNames.commit(k)

	return DirView{dir: dir, names: block[:k]}
}
