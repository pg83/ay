package main

import (
	"bytes"
	"encoding/binary"
	hexcode "encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

const (
	gitDirName        = ".git"
	gitDirPointer     = "gitdir:"
	gitIndexName      = "index"
	gitSharedPrefix   = "sharedindex."
	gitIndexMagic     = "DIRC"
	gitIndexHeader    = 12
	gitHashSHA1       = 20
	gitHashSHA256     = 32
	gitEntryStat      = 40
	gitFlagExtended   = 0x4000
	gitFlagStage      = 0x3000
	gitFlagNameMask   = 0x0FFF
	gitExtNotInTree   = 0x6000
	gitModeKind       = 0o170000
	gitModeRegular    = 0o100000
	gitModeExecutable = 0o100
	gitSplitIndex     = "link"
)

type GitRecord struct {
	off     uint32
	path    string
	tracked bool
}

type GitRef struct {
	off    uint32
	shared bool
}

type GitFile struct {
	raw       []byte
	sec, nsec int64
}

type GitIndex struct {
	file    GitFile
	shared  GitFile
	hashLen int
	entries map[string]GitRef
}

type GitEntry struct {
	ctimeSec, ctimeNsec uint32
	mtimeSec, mtimeNsec uint32
	ino, mode, size     uint32
	id                  ObjectID
	racy                bool
}

func gitVarint(buf []byte) (int, int) {
	if len(buf) == 0 {
		return 0, 0
	}

	c := buf[0]
	val, n := int(c&127), 1

	for c&128 != 0 {
		if n == len(buf) || val > 1<<24 {
			return 0, 0
		}

		c = buf[n]
		val = (val+1)<<7 + int(c&127)
		n++
	}

	return val, n
}

func gitRecords(raw []byte, hashLen int) ([]GitRecord, []byte, bool) {
	if len(raw) < gitIndexHeader+hashLen || string(raw[:len(gitIndexMagic)]) != gitIndexMagic {
		return nil, nil, false
	}

	version, count := binary.BigEndian.Uint32(raw[4:]), binary.BigEndian.Uint32(raw[8:])
	fixed, end := gitEntryStat+hashLen+2, len(raw)-hashLen

	if version < 2 || version > 4 || uint64(count)*uint64(fixed) > uint64(end) {
		return nil, nil, false
	}

	records := make([]GitRecord, 0, count)
	pos := gitIndexHeader

	var prev []byte

	for i := uint32(0); i < count; i++ {
		if pos+fixed > end {
			return nil, nil, false
		}

		flags := binary.BigEndian.Uint16(raw[pos+fixed-2:])
		at, tracked := pos+fixed, flags&gitFlagStage == 0

		if flags&gitFlagExtended != 0 {
			if version < 3 || at+2 > end {
				return nil, nil, false
			}

			tracked = tracked && binary.BigEndian.Uint16(raw[at:])&gitExtNotInTree == 0
			at += 2
		}

		var path string

		if version == 4 {
			strip, n := gitVarint(raw[at:end])
			nul := bytes.IndexByte(raw[min(at+n, end):end], 0)
			keep := len(prev) - strip

			if size := int(flags & gitFlagNameMask); size != gitFlagNameMask {
				keep = size - nul
			}

			if n == 0 || nul < 0 || keep < 0 || keep > len(prev) {
				return nil, nil, false
			}

			prev = append(prev[:keep], raw[at+n:at+n+nul]...)
			path = string(prev)
			at += n + nul + 1
		} else {
			nul := bytes.IndexByte(raw[at:end], 0)

			if nul < 0 {
				return nil, nil, false
			}

			path = unsafe.String(&raw[at], nul)
			at = pos + (at+nul-pos+8)/8*8
		}

		tracked = tracked && binary.BigEndian.Uint32(raw[pos+24:])&gitModeKind == gitModeRegular
		records = append(records, GitRecord{off: uint32(pos), path: path, tracked: tracked})
		pos = at
	}

	var link []byte

	for pos+8 <= end {
		size := int(binary.BigEndian.Uint32(raw[pos+4:]))

		if size > end-pos-8 {
			return nil, nil, false
		}

		if string(raw[pos:pos+4]) == gitSplitIndex {
			link = raw[pos+8 : pos+8+size]
		}

		pos += 8 + size
	}

	return records, link, pos == end
}

func gitEwah(buf []byte) ([]uint64, int, bool) {
	if len(buf) < 8 {
		return nil, 0, false
	}

	limit := int(binary.BigEndian.Uint32(buf[0:])/64) + 1
	words := int(binary.BigEndian.Uint32(buf[4:]))
	used := 8 + 8*words + 4

	if words > (len(buf)-12)/8 {
		return nil, 0, false
	}

	var bits []uint64

	for i := 0; i < words; {
		head := binary.BigEndian.Uint64(buf[8+8*i:])
		run, literals := int(head>>1&0xFFFFFFFF), int(head>>33)

		i++

		if len(bits)+run+literals > limit || literals > words-i {
			return nil, 0, false
		}

		for k := 0; k < run; k++ {
			bits = append(bits, -(head & 1))
		}

		for k := 0; k < literals; k++ {
			bits = append(bits, binary.BigEndian.Uint64(buf[8+8*i:]))
			i++
		}
	}

	return bits, used, true
}

func gitBit(bits []uint64, i int) bool {
	return i/64 < len(bits) && bits[i/64]>>(i%64)&1 != 0
}

func gitDir(srcRoot string) string {
	dir := filepath.Join(srcRoot, gitDirName)

	if data, err := os.ReadFile(dir); err == nil {
		target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), gitDirPointer)

		if !ok {
			return ""
		}

		if dir = strings.TrimSpace(target); !filepath.IsAbs(dir) {
			dir = filepath.Join(srcRoot, dir)
		}
	}

	return dir
}

func readGitFile(path string) (GitFile, bool) {
	st, err := os.Stat(path)

	if err != nil {
		return GitFile{}, false
	}

	raw, err := os.ReadFile(path)

	return GitFile{raw: raw, sec: st.ModTime().Unix(), nsec: int64(st.ModTime().Nanosecond())}, err == nil
}

func openGitIndex(srcRoot string) *GitIndex {
	dir := gitDir(srcRoot)
	file, ok := readGitFile(filepath.Join(dir, gitIndexName))

	if !ok {
		return nil
	}

	for _, hashLen := range []int{gitHashSHA1, gitHashSHA256} {
		if g := buildGitIndex(dir, file, hashLen); g != nil {
			return g
		}
	}

	return nil
}

func buildGitIndex(dir string, file GitFile, hashLen int) *GitIndex {
	records, link, ok := gitRecords(file.raw, hashLen)

	if !ok {
		return nil
	}

	g := &GitIndex{file: file, hashLen: hashLen, entries: make(map[string]GitRef, len(records))}
	replaced := 0

	if len(link) >= hashLen && !bytes.Equal(link[:hashLen], make([]byte, hashLen)) {
		var drop, swap []uint64

		shared, ok := readGitFile(filepath.Join(dir, gitSharedPrefix+hexcode.EncodeToString(link[:hashLen])))
		base, nested, parsed := gitRecords(shared.raw, hashLen)

		if !ok || !parsed || nested != nil {
			return nil
		}

		if rest := link[hashLen:]; len(rest) != 0 {
			var n int

			if drop, n, ok = gitEwah(rest); !ok {
				return nil
			}

			if swap, _, ok = gitEwah(rest[n:]); !ok {
				return nil
			}
		}

		g.shared = shared

		for i, r := range base {
			ref := GitRef{off: r.off, shared: true}

			if gitBit(swap, i) {
				if replaced == len(records) {
					return nil
				}

				ref, r.tracked = GitRef{off: records[replaced].off}, records[replaced].tracked
				replaced++
			}

			if r.tracked && !gitBit(drop, i) {
				g.entries[r.path] = ref
			}
		}
	}

	for _, r := range records[replaced:] {
		if r.tracked {
			g.entries[r.path] = GitRef{off: r.off}
		}
	}

	return g
}

func (g *GitIndex) entry(rel string) (GitEntry, bool) {
	ref, ok := g.entries[rel]

	if !ok {
		return GitEntry{}, false
	}

	file := &g.file

	if ref.shared {
		file = &g.shared
	}

	raw := file.raw[ref.off:]

	e := GitEntry{
		ctimeSec: binary.BigEndian.Uint32(raw[0:]), ctimeNsec: binary.BigEndian.Uint32(raw[4:]),
		mtimeSec: binary.BigEndian.Uint32(raw[8:]), mtimeNsec: binary.BigEndian.Uint32(raw[12:]),
		ino: binary.BigEndian.Uint32(raw[20:]), mode: binary.BigEndian.Uint32(raw[24:]), size: binary.BigEndian.Uint32(raw[36:]),
	}

	e.racy = int64(e.mtimeSec) > file.sec || int64(e.mtimeSec) == file.sec && int64(e.mtimeNsec) >= file.nsec

	copy(e.id[:], raw[gitEntryStat:])

	return e, true
}
