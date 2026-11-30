//go:build !aygate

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

func (fs *Tree) backendHasIDs() bool {
	var flag [8]byte

	return arcGetxattr(&fs.idPath, fs.srcRoot, "", &arcAttrFuse[0], flag[:]) > 0 && flag[0] == 'y'
}

func (fs *Tree) backendID(rel string, slow bool) ObjectID {
	return arcObjectID(&fs.idPath, fs.rootSlash, rel, slow)
}

func (fs *Tree) backendIDShared(buf *[]byte, rel string, slow bool) ObjectID {
	return arcObjectID(buf, fs.rootSlash, rel, slow)
}

func (fs *Tree) backendDirNode(string) int32 {
	return 0
}

func (fs *Tree) platformInit() {
	for {
		fd, err := chaosOpen(fs.srcRoot, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_DIRECTORY, 0)

		if err == syscall.EINTR {
			continue
		}

		if err != nil {
			throwFmt("open source root %s: %v", fs.srcRoot, err)
		}

		fs.rootFD = fd

		return
	}
}

func (fs *Tree) openatRel(dirFD int, rel string, flags int) (int, syscall.Errno) {
	if rel == "" {
		rel = "."
	}

	p := append(fs.pathBuf[:0], rel...)

	p = append(p, 0)
	fs.pathBuf = p

	for {
		fd, errno := chaosOpenat(dirFD, &p[0], flags)

		if errno == syscall.EINTR {
			continue
		}

		return fd, errno
	}
}

func (fs *Tree) readFileRel(rel string) [][]byte {
	if fs.mmapCur != nil {
		throw(syscall.Munmap(fs.mmapCur))

		fs.mmapCur = nil
	}

	dir, name := splitDirName(rel)
	dirFD, openRel := fs.rootFD, rel

	if dir == fs.dirFDRel && fs.dirFD >= 0 {
		dirFD, openRel = fs.dirFD, name
	} else if cached, ok := fs.dirFDs[dir]; ok {
		dirFD, openRel = cached, name
	}

	fd, errno := fs.openatRel(dirFD, openRel, syscall.O_RDONLY|syscall.O_CLOEXEC)

	if errno != 0 && errno != syscall.ENOENT && fs.onReadError != nil {
		fs.onReadError(rel, errno)
		fs.readResult[0] = nil

		return fs.readResult[:1]
	}

	if errno != 0 {
		throwFmt("open %s: %v", rel, errno)
	}

	defer fs.closeFile(fd)

	n := readEINTR(fd, fs.readBuf)

	fs.readResult[0] = fs.readBuf[:n]

	if n < len(fs.readBuf) {
		return fs.readResult[:1]
	}

	var st syscall.Stat_t

	throw(syscall.Fstat(fd, &st))

	tailSize := int(st.Size) - n

	if tailSize <= 0 {
		return fs.readResult[:1]
	}

	fs.mmapCur = throw2(syscall.Mmap(fd, int64(n), tailSize, syscall.PROT_READ, syscall.MAP_PRIVATE|syscall.MAP_POPULATE))
	fs.readResult[1] = fs.mmapCur

	return fs.readResult[:2]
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

func (fs *Tree) fstatatRel(rel string, st *syscall.Stat_t) bool {
	p := append(fs.pathBuf[:0], rel...)

	p = append(p, 0)
	fs.pathBuf = p

	for {
		errno := chaosFstatat(fs.rootFD, &p[0], st)

		if errno == syscall.EINTR {
			continue
		}

		return errno == 0
	}
}

func (fs *Tree) readDirAll(rel string, buf *[]byte) (int, bool) {
	fd, errno := fs.openatRel(fs.rootFD, rel, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_DIRECTORY)

	if errno == syscall.EACCES || errno == syscall.EPERM {
		if fs.unreadableDirs == nil {
			fs.unreadableDirs = map[string]syscall.Errno{}
		}

		fs.unreadableDirs[rel] = errno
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
			slot := &fs.dirFDRing[fs.dirFDNext]

			if slot.fd > 0 {
				syscall.Close(slot.fd)
				delete(fs.dirFDs, slot.rel)
			}

			*slot = dirFDCacheEntry{rel: rel, fd: fd}
			fs.dirFDNext++

			if fs.dirFDNext == dirFDCacheSize {
				fs.dirFDNext = 0
			}

			fs.dirFDs[rel] = fd
			fs.dirFD = fd
			fs.dirFDRel = rel

			return total, true
		}

		total += n
	}
}

func (fs *Tree) dirHas(v DirView, name string) (present bool, isDir bool) {
	return fs.dirHasInterned(v, name)
}

func (fs *Tree) readDirViewRel(dir STR, rel string) DirView {
	n, ok := fs.readDirAll(rel, &fs.direntBuf)

	if !ok {
		return DirView{}
	}

	ents := fs.direntBuf[:n]
	block := fs.dirNames.alloc(len(ents) / 24)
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

			if !fs.fstatatRel(joinRel(rel, string(name)), &st) {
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
		fs.dirEntries.put(splitMix64(uint32(dir), uint32(id)), isDir)
	}

	if k == 0 {
		return DirView{dir: dir, names: emptyDirNames}
	}

	fs.dirNames.commit(k)

	names := block[:k]

	slices.SortFunc(names, func(a, b uint32) int {
		return strings.Compare(STR(a>>1).string(), STR(b>>1).string())
	})

	return DirView{dir: dir, names: names}
}
