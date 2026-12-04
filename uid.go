package main

import (
	"github.com/zeebo/xxh3"
)

// Successful sandboxed actions cached with symlinked regular inputs must rerun.
var sandboxSourceSalt = xxh3.HashString("sandbox-source-files-v1")

func (c *CanonBuf) calcUID(n *Node, inputs InputChunks) UID {
	c.buf = c.buf[:0]
	c.writeNode(n, inputs)

	sum := xxh3.Hash128(c.buf)

	return UID{Hi: sum.Hi, Lo: sum.Lo}
}

func resourceFetchUID(uri, output string) *UID {
	sum := xxh3.Hash128([]byte(uri + "\x00" + output))

	return &UID{Hi: sum.Hi, Lo: sum.Lo}
}

type ChunkAccum struct {
	sum, xor, sq, cb uint64
}

type ChunkKey struct {
	p *VFS
	n int
}

type CanonBuf struct {
	buf        []byte
	scratch    []uint64
	eVals      []uint64
	eSeen      []bool
	chunkMemo  map[ChunkKey]ChunkAccum
	hash       func(VFS) uint64
	sourceSalt uint64
	fsHashes   *ContentHashes
	futs       *PageVec[*NodeFuture]
	fetchRefs  *DenseMap[STR, NodeRef]
}

func (c *CanonBuf) inputVal(v VFS) uint64 {
	id := v.strID()

	if int(id) >= len(c.eSeen) {
		n := int(id) + 1 + len(c.eSeen)
		eVals := make([]uint64, n)
		eSeen := make([]bool, n)

		copy(eVals, c.eVals)
		copy(eSeen, c.eSeen)
		c.eVals = eVals
		c.eSeen = eSeen
	}

	if !c.eSeen[id] {
		e := internShared(id>>1).lo ^ uint64(id&1)

		if v.isSource() {
			e ^= c.sourceHash(v) ^ c.sourceSalt
		}

		c.eVals[id] = e
		c.eSeen[id] = true
	}

	return c.eVals[id]
}

func (c *CanonBuf) sourceHash(v VFS) uint64 {
	if c.fsHashes != nil {
		if h := c.fsHashes.load(v.rel()); h != 0 {
			return h
		}
	}

	return c.hash(v)
}

func (c *CanonBuf) writeByte(b byte) {
	c.buf = append(c.buf, b)
}

func (c *CanonBuf) writeUint32(n uint32) {
	c.buf = append(c.buf, byte(n), byte(n>>8), byte(n>>16), byte(n>>24))
}

func (c *CanonBuf) writeUint64(n uint64) {
	c.buf = append(c.buf,
		byte(n), byte(n>>8), byte(n>>16), byte(n>>24),
		byte(n>>32), byte(n>>40), byte(n>>48), byte(n>>56))
}

func (c *CanonBuf) writeBytes(s string) {
	c.writeUint32(uint32(len(s)))
	c.buf = append(c.buf, s...)
}

func (c *CanonBuf) writeSTR(s STR) {
	c.writeUint64(internShared(uint32(s)).lo)
}

func (c *CanonBuf) writeRefUIDs(refs []NodeRef) {
	c.writeUint32(uint32(len(refs)))

	for _, r := range refs {
		u := c.futs.get(uint32(r)).uid

		c.writeUint64(u.Hi)
		c.writeUint64(u.Lo)
	}
}

func (c *CanonBuf) writeDepRefUIDs(n *Node) {
	count := len(n.DepRefs)

	for _, pat := range n.Resources {
		if _, ok := n.resourceRef(pat, c.fetchRefs); ok {
			count++
		}
	}

	c.writeUint32(uint32(count))

	for _, r := range n.DepRefs {
		u := c.futs.get(uint32(r)).uid

		c.writeUint64(u.Hi)
		c.writeUint64(u.Lo)
	}

	for _, pat := range n.Resources {
		if ref, ok := n.resourceRef(pat, c.fetchRefs); ok {
			u := c.futs.get(uint32(ref)).uid

			c.writeUint64(u.Hi)
			c.writeUint64(u.Lo)
		}
	}
}

func (c *CanonBuf) writeVFSChunks(chunks InputChunks) {
	total := 0

	for _, ch := range chunks {
		total += len(ch)
	}

	c.writeUint32(uint32(total))

	var sum, xor, sq, cb uint64

	for _, ch := range chunks {
		if len(ch) == 0 {
			continue
		}

		key := ChunkKey{p: &ch[0], n: len(ch)}
		a, ok := c.chunkMemo[key]

		if !ok {
			a = c.chunkAccumOf(ch)
			c.chunkMemo[key] = a
		}

		sum += a.sum
		xor ^= a.xor
		sq += a.sq
		cb += a.cb
	}

	c.writeUint64(sum)
	c.writeUint64(xor)
	c.writeUint64(sq)
	c.writeUint64(cb)
}

func (c *CanonBuf) chunkAccumOf(ch []VFS) ChunkAccum {
	if cap(c.scratch) < len(ch) {
		c.scratch = make([]uint64, len(ch))
	}

	es := c.scratch[:len(ch)]

	for i, v := range ch {
		es[i] = c.inputVal(v)
	}

	sum, xor, sq, cb := uidAccum(es)

	return ChunkAccum{sum: sum, xor: xor, sq: sq, cb: cb}
}

func (c *CanonBuf) writeVFSSlice(vs []VFS) {
	c.writeUint32(uint32(len(vs)))
	c.writeVFSSliceBody(vs)
}

func (c *CanonBuf) writeVFSSliceBody(vs []VFS) {
	for _, v := range vs {
		c.writeVFS(v)
	}
}

func (c *CanonBuf) writeVFS(v VFS) {
	c.writeByte(byte(uint32(v) & 1))
	c.writeUint64(internShared(uint32(v) >> 1).lo)
}

func (c *CanonBuf) writeANY(a ANY) {
	if v := a.vfs(); v != 0 {
		c.writeByte(1 | byte(uint32(v)&1)<<1)
		c.writeUint64(internShared(uint32(v) >> 1).lo)

		return
	}

	c.writeByte(0)
	c.writeUint64(internShared(uint32(a.str())).lo)
}

func (c *CanonBuf) writeAnyChunks(chunks ArgChunks) {
	total := 0

	for _, ch := range chunks {
		total += len(ch)
	}

	c.writeUint32(uint32(total))

	for _, ch := range chunks {
		for _, a := range ch {
			c.writeANY(a)
		}
	}
}

func (c *CanonBuf) writeCmdSlice(cmds []Cmd) {
	c.writeUint32(uint32(len(cmds)))

	for _, cm := range cmds {
		c.writeAnyChunks(cm.CmdArgs)

		if v := cm.Cwd.vfs(); v != 0 || cm.Cwd == 0 {
			c.writeVFS(v)
		} else {
			c.writeANY(cm.Cwd)
		}

		c.writeEnv(cm.Env)
		c.writeVFS(cm.Stdout)
	}
}

func (c *CanonBuf) writeEnv(env EnvVars) {
	env = env.withUID()
	c.writeUint32(uint32(len(env)))

	for _, e := range env {
		c.writeSTR(e.Name.str())
		c.writeANY(e.Value)
	}
}

func (c *CanonBuf) writeNode(n *Node, inputs InputChunks) {
	c.writeCmdSlice(n.Cmds)
	c.writeDepRefUIDs(n)
	c.writeEnv(n.Env)
	c.writeRefUIDs(n.ForeignDepRefs)
	c.writeVFSChunks(inputs)
	c.writeVFSSlice(n.Outputs)
	c.writeBytes(string(n.Platform.Target))

	if salt := n.uidSalt(); salt != 0 {
		c.writeSTR(salt)
	}

	for _, uri := range n.resourceURIs() {
		c.writeSTR(uri)
	}

	for _, name := range n.inputNames() {
		c.writeSTR(name)
	}
}
