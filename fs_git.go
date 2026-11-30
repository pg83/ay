//go:build linux || darwin

package main

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"os"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/zeebo/xxh3"
)

const (
	gitRacySeconds = 2
	gitStatIDTag   = 0x74617473
	gitTreeIDTag   = 0x65657274
)

type GitStat struct {
	ino, size           uint64
	mtimeSec, mtimeNsec int64
	ctimeSec, ctimeNsec int64
}

func gitStat(st *syscall.Stat_t) GitStat {
	mtime, ctime := statTimes(st)

	return GitStat{
		ino: uint64(st.Ino), size: uint64(st.Size),
		mtimeSec: int64(mtime.Sec), mtimeNsec: int64(mtime.Nsec), ctimeSec: int64(ctime.Sec), ctimeNsec: int64(ctime.Nsec),
	}
}

func (s *GitStat) id(tag uint32) ObjectID {
	var raw [48]byte
	var id ObjectID

	binary.LittleEndian.PutUint64(raw[0:], s.ino)
	binary.LittleEndian.PutUint64(raw[8:], s.size)
	binary.LittleEndian.PutUint64(raw[16:], uint64(s.mtimeSec))
	binary.LittleEndian.PutUint64(raw[24:], uint64(s.mtimeNsec))
	binary.LittleEndian.PutUint64(raw[32:], uint64(s.ctimeSec))
	binary.LittleEndian.PutUint64(raw[40:], uint64(s.ctimeNsec))

	h := xxh3.Hash128(raw[:])

	binary.LittleEndian.PutUint64(id[0:], h.Hi)
	binary.LittleEndian.PutUint64(id[8:], h.Lo)
	binary.LittleEndian.PutUint32(id[16:], tag)

	return id
}

func (s *GitStat) matches(e *GitEntry) bool {
	return uint32(s.mtimeSec) == e.mtimeSec && uint32(s.ctimeSec) == e.ctimeSec && uint32(s.ino) == e.ino && uint32(s.size) == e.size &&
		(e.mtimeNsec == 0 || uint32(s.mtimeNsec) == e.mtimeNsec) && (e.ctimeNsec == 0 || uint32(s.ctimeNsec) == e.ctimeNsec)
}

type GitHashed struct {
	stat GitStat
	id   ObjectID
}

type GitBackend struct {
	*DirBackend
	loaded sync.Once
	index  *GitIndex
	now    int64
	mu     sync.Mutex
	hashed map[string]GitHashed
	loose  map[string]struct{}
	trees  map[string]ObjectID
}

func gitBackendFor(b *DirBackend) Backend {
	var st syscall.Stat_t
	var buf []byte

	if !b.lstat(&buf, gitDirName, &st) {
		return nil
	}

	return &GitBackend{DirBackend: b, hashed: map[string]GitHashed{}, loose: map[string]struct{}{}, trees: map[string]ObjectID{}}
}

func (b *GitBackend) hasIDs() bool {
	b.loaded.Do(func() {
		b.index = openGitIndex(b.fs.srcRoot)
		b.now = time.Now().Unix()
	})

	return b.index != nil
}

func (b *GitBackend) treeIDs() bool {
	return false
}

func (b *GitBackend) fresh(stat *GitStat) bool {
	return stat.mtimeSec >= b.now-gitRacySeconds
}

func (b *GitBackend) tracked(rel string, st *syscall.Stat_t, stat *GitStat) (ObjectID, bool) {
	e, ok := b.index.entry(rel)

	if !ok || e.racy || !stat.matches(&e) || (uint32(st.Mode)&gitModeExecutable != 0) != (e.mode&gitModeExecutable != 0) {
		return ObjectID{}, false
	}

	return e.id, e.id.known()
}

func (b *GitBackend) readDir(dir STR, rel string) DirView {
	links := b.links
	v := b.DirBackend.readDir(dir, rel)

	if b.links != links {
		b.mu.Lock()
		b.loose[rel] = struct{}{}
		b.mu.Unlock()
	}

	return v
}

func (b *GitBackend) objectID(buf *[]byte, rel string, slow bool) ObjectID {
	var st syscall.Stat_t

	if rel == "" || !b.hasIDs() || !b.lstat(buf, rel, &st) {
		return ObjectID{}
	}

	stat := gitStat(&st)

	switch uint32(st.Mode) & syscall.S_IFMT {
	case syscall.S_IFDIR:
		b.mu.Lock()

		_, loose := b.loose[rel]

		b.mu.Unlock()

		if loose || b.fresh(&stat) {
			return ObjectID{}
		}

		return stat.id(gitStatIDTag)
	case syscall.S_IFREG:
		if id, ok := b.tracked(rel, &st, &stat); ok {
			return id
		}

		b.mu.Lock()

		h, ok := b.hashed[rel]

		b.mu.Unlock()

		if ok && h.stat == stat {
			return h.id
		}

		if slow {
			return b.hashBlob(buf, rel, stat)
		}
	}

	return ObjectID{}
}

func (b *GitBackend) hashBlob(buf *[]byte, rel string, stat GitStat) ObjectID {
	data, err := os.ReadFile(b.fs.rootSlash + rel)

	if err != nil {
		return ObjectID{}
	}

	if b.fs.traceReads {
		fmt.Fprintln(os.Stderr, "tree: hash", rel)
	}

	var st syscall.Stat_t
	var id ObjectID

	if !b.lstat(buf, rel, &st) || gitStat(&st) != stat || uint64(len(data)) != stat.size {
		return ObjectID{}
	}

	h := sha1.New()

	if b.index.hashLen == gitHashSHA256 {
		h = sha256.New()
	}

	h.Write([]byte("blob " + strconv.Itoa(len(data)) + "\x00"))
	h.Write(data)
	copy(id[:], h.Sum(nil))

	b.mu.Lock()
	b.hashed[rel] = GitHashed{stat: stat, id: id}
	b.mu.Unlock()

	return id
}

func (b *GitBackend) subtreeID(rel string) ObjectID {
	b.mu.Lock()

	id, ok := b.trees[rel]

	b.mu.Unlock()

	if ok || !b.hasIDs() {
		return id
	}

	var buf []byte

	if h := xxh3.New(); b.hashSubtree(h, &buf, rel) {
		sum := h.Sum128()

		binary.LittleEndian.PutUint64(id[0:], sum.Hi)
		binary.LittleEndian.PutUint64(id[8:], sum.Lo)
		binary.LittleEndian.PutUint32(id[16:], gitTreeIDTag)
	}

	b.mu.Lock()
	b.trees[rel] = id
	b.mu.Unlock()

	return id
}

func (b *GitBackend) hashSubtree(h *xxh3.Hasher, buf *[]byte, rel string) bool {
	entries, err := os.ReadDir(b.fs.rootSlash + rel)

	if err != nil {
		return false
	}

	for _, e := range entries {
		var st syscall.Stat_t

		child := rel + "/" + e.Name()

		if !b.lstat(buf, child, &st) {
			return false
		}

		stat := gitStat(&st)

		h.WriteString(child)
		h.Write([]byte{0, byte(uint32(st.Mode) >> 12)})

		switch uint32(st.Mode) & syscall.S_IFMT {
		case syscall.S_IFDIR:
			if !b.hashSubtree(h, buf, child) {
				return false
			}
		case syscall.S_IFREG:
			if b.fresh(&stat) {
				return false
			}

			id, ok := b.tracked(child, &st, &stat)

			if !ok {
				id = stat.id(gitStatIDTag)
			}

			h.Write(id[:])
		case syscall.S_IFLNK:
			target, _ := os.Readlink(b.fs.rootSlash + child)

			h.WriteString(target)
		}
	}

	return true
}
