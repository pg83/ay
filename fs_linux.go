package main

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"
	"syscall"
)

var (
	arcAttrFast = []byte("user.arc.get.hash.fast\x00")
	arcAttrSlow = []byte("user.arc.get.hash.slow\x00")
	arcAttrFuse = []byte("user.arc.is.fuse\x00")
)

const direntBlock = 1 << 16

func arcGetxattr(buf *[]byte, root, rel string, attr *byte, dst []byte) int {
	p := append(append(append((*buf)[:0], root...), rel...), 0)

	*buf = p

	for {
		n, errno := chaosGetxattr(&p[0], attr, dst)

		if errno == syscall.EINTR {
			continue
		}

		if errno != 0 {
			return 0
		}

		return n
	}
}

func arcObjectID(buf *[]byte, root, rel string, slow bool) ObjectID {
	attr := &arcAttrFast[0]

	if slow {
		attr = &arcAttrSlow[0]
	}

	var id ObjectID

	if arcGetxattr(buf, root, rel, attr, id[:]) != len(id) {
		return ObjectID{}
	}

	return id
}

type ArcBackend struct {
	*DirBackend
}

func (b *ArcBackend) hasIDs() bool {
	return true
}

func (b *ArcBackend) objectID(buf *[]byte, rel string, slow bool) ObjectID {
	return arcObjectID(buf, b.fs.rootSlash, rel, slow)
}

func (b *ArcBackend) treeIDs() bool {
	return true
}

func (b *ArcBackend) subtreeID(rel string) ObjectID {
	return arcObjectID(&b.fs.idPath, b.fs.rootSlash, rel, false)
}

func openDirBackend(fs *Tree) Backend {
	for {
		fd, err := chaosOpen(fs.srcRoot, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_DIRECTORY, 0)

		if err == syscall.EINTR {
			continue
		}

		if err == syscall.ENOTDIR {
			return nil
		}

		if err != nil {
			throwFmt("open source root %s: %v", fs.srcRoot, err)
		}

		b := newDirBackend(fs)

		b.rootFD = fd

		var flag [8]byte

		if arcGetxattr(&fs.idPath, fs.srcRoot, "", &arcAttrFuse[0], flag[:]) > 0 && flag[0] == 'y' {
			return &ArcBackend{b}
		}

		if git := gitBackendFor(b); git != nil {
			return git
		}

		return b
	}
}

func (b *DirBackend) openatRel(dirFD int, rel string, flags int) (int, syscall.Errno) {
	if rel == "" {
		rel = "."
	}

	p := append(b.pathBuf[:0], rel...)

	p = append(p, 0)
	b.pathBuf = p

	for {
		fd, errno := chaosOpenat(dirFD, &p[0], flags)

		if errno == syscall.EINTR {
			continue
		}

		return fd, errno
	}
}

func (b *DirBackend) readFile(rel string) [][]byte {
	if b.mmapCur != nil {
		throw(syscall.Munmap(b.mmapCur))

		b.mmapCur = nil
	}

	dir, name := splitDirName(rel)
	dirFD, openRel := b.rootFD, rel

	if dir == b.dirFDRel && b.dirFD >= 0 {
		dirFD, openRel = b.dirFD, name
	} else if cached, ok := b.dirFDs[dir]; ok {
		dirFD, openRel = cached, name
	}

	fd, errno := b.openatRel(dirFD, openRel, syscall.O_RDONLY|syscall.O_CLOEXEC)

	if errno != 0 && errno != syscall.ENOENT && b.fs.onReadError != nil {
		b.fs.onReadError(rel, errno)
		b.fs.readResult[0] = nil

		return b.fs.readResult[:1]
	}

	if errno != 0 {
		throwFmt("open %s: %v", rel, errno)
	}

	defer b.closeFile(fd)

	n := readEINTR(fd, b.readBuf)

	b.fs.readResult[0] = b.readBuf[:n]

	if n < len(b.readBuf) {
		return b.fs.readResult[:1]
	}

	var st syscall.Stat_t

	throw(syscall.Fstat(fd, &st))

	tailSize := int(st.Size) - n

	if tailSize <= 0 {
		return b.fs.readResult[:1]
	}

	b.mmapCur = throw2(syscall.Mmap(fd, int64(n), tailSize, syscall.PROT_READ, syscall.MAP_PRIVATE|syscall.MAP_POPULATE))
	b.fs.readResult[1] = b.mmapCur

	return b.fs.readResult[:2]
}

func readEINTR(fd int, p []byte) int {
	for {
		n, err := chaosRead(fd, p)

		if err == syscall.EINTR {
			continue
		}

		throw(err)

		return n
	}
}

func (b *DirBackend) lstat(buf *[]byte, rel string, st *syscall.Stat_t) bool {
	p := append(append((*buf)[:0], rel...), 0)

	*buf = p

	for {
		errno := chaosLstatat(b.rootFD, &p[0], st)

		if errno == syscall.EINTR {
			continue
		}

		return errno == 0
	}
}

func (b *DirBackend) fstatatRel(rel string, st *syscall.Stat_t) bool {
	p := append(b.pathBuf[:0], rel...)

	p = append(p, 0)
	b.pathBuf = p

	for {
		errno := chaosFstatat(b.rootFD, &p[0], st)

		if errno == syscall.EINTR {
			continue
		}

		return errno == 0
	}
}

func (b *DirBackend) readDirAll(rel string, buf *[]byte) (int, bool) {
	fd, errno := b.openatRel(b.rootFD, rel, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_DIRECTORY)

	if errno == syscall.EACCES || errno == syscall.EPERM {
		if b.fs.unreadableDirs == nil {
			b.fs.unreadableDirs = map[string]syscall.Errno{}
		}

		b.fs.unreadableDirs[rel] = errno
	}

	if errno != 0 {
		return 0, false
	}

	total := 0

	for {
		if total+direntBlock > len(*buf) {
			grown := 2 * len(*buf)

			if grown < total+direntBlock {
				grown = total + direntBlock
			}

			next := make([]byte, grown)

			copy(next, (*buf)[:total])
			*buf = next
		}

		n, err := chaosGetdents(fd, (*buf)[total:])

		for err == syscall.EINTR {
			n, err = chaosGetdents(fd, (*buf)[total:])
		}

		if err != nil {
			syscall.Close(fd)

			return 0, false
		}

		if n == 0 {
			slot := &b.dirFDRing[b.dirFDNext]

			if slot.fd > 0 {
				syscall.Close(slot.fd)
				delete(b.dirFDs, slot.rel)
			}

			*slot = dirFDCacheEntry{rel: rel, fd: fd}
			b.dirFDNext++

			if b.dirFDNext == dirFDCacheSize {
				b.dirFDNext = 0
			}

			b.dirFDs[rel] = fd
			b.dirFD = fd
			b.dirFDRel = rel

			return total, true
		}

		total += n
	}
}

func (b *DirBackend) readDir(dir STR, rel string) DirView {
	n, ok := b.readDirAll(rel, &b.direntBuf)

	if !ok {
		return DirView{}
	}

	ents := b.direntBuf[:n]
	block := b.fs.dirNames.alloc(len(ents) / 24)
	k := 0

	for off := 0; off < len(ents); {
		reclen := int(binary.LittleEndian.Uint16(ents[off+16:]))
		typ := chaosDirentType(ents[off+18])
		name := ents[off+19 : off+reclen]

		if i := bytes.IndexByte(name, 0); i >= 0 {
			name = name[:i]
		}

		off += reclen

		if len(name) == 1 && name[0] == '.' || len(name) == 2 && name[0] == '.' && name[1] == '.' {
			continue
		}

		isDir := typ == syscall.DT_DIR

		if typ == syscall.DT_UNKNOWN || typ == syscall.DT_LNK {
			var st syscall.Stat_t

			b.links++

			child := joinRel(rel, string(name))

			if typ == syscall.DT_UNKNOWN && !b.lstat(&b.pathBuf, child, &st) {
				continue
			}

			if (typ == syscall.DT_LNK || st.Mode&syscall.S_IFMT == syscall.S_IFLNK) && !b.linkLeavesRoot(child) {
				continue
			}

			if !b.fstatatRel(child, &st) {
				continue
			}

			isDir = st.Mode&syscall.S_IFMT == syscall.S_IFDIR
		}

		id := internBytes(name)
		packed := uint32(id) << 1

		if isDir {
			packed |= 1
		}

		block[k] = packed
		k++
		b.fs.dirEntries.put(splitMix64(uint32(dir), uint32(id)), isDir)
	}

	if k == 0 {
		return DirView{dir: dir, names: emptyDirNames}
	}

	b.fs.dirNames.commit(k)

	names := block[:k]

	slices.SortFunc(names, func(a, b uint32) int {
		return strings.Compare(STR(a>>1).string(), STR(b>>1).string())
	})

	return DirView{dir: dir, names: names}
}
