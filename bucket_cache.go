package main

import (
	"slices"
	"unsafe"
)

const (
	buildClosureBucket = iota
	sourceClosureBucket
	closureRoots
)

func closureBucketIndex(v VFS) int {
	if v.isBuild() {
		return buildClosureBucket
	}

	return sourceClosureBucket
}

func sourceChunkEnd(v VFS) bool {
	// End a chunk at every 64th path ID. A run keeps its boundaries when
	// other inputs are inserted or removed before it.
	const sourceChunkMask = (1<<6 - 1) << 1

	return uint32(v)&sourceChunkMask == 0
}

func bucketListHash(buckets [][]VFS) (uint64, uint64) {
	h1 := uint64(0x9e3779b97f4a7c15) ^ uint64(len(buckets))
	h2 := uint64(0xd1b54a32d192ed03) + uint64(len(buckets))

	for _, bucket := range buckets {
		p := uint64(uintptr(unsafe.Pointer(unsafe.SliceData(bucket))))
		x := p ^ uint64(len(bucket))*0x94d049bb133111eb

		h1 = mix64(h1 ^ x)
		h2 = mix64(h2 + x + 0x9e3779b97f4a7c15)
	}

	h1, h2 = chaosBucketListHash(h1, h2)

	if h1 == 0 {
		h1 = 1
	}

	if h2 == 0 {
		h2 = 1
	}

	return h1, h2
}

type BucketVal struct {
	verify uint64
	span   BumpSpan
}

type BucketListVal struct {
	verify uint64
	list   *BucketList
}

type BucketCache struct {
	chunks         *BumpAllocator[[]VFS]
	lists          *BumpAllocator[BucketList]
	pool           *IndexedBumpAllocator[VFS]
	intern         *bucketCells[BucketVal]
	overflow       *bucketCells[BucketVal]
	listIntern     *bucketCells[BucketListVal]
	listOverflow   *bucketCells[BucketListVal]
	h1Mismatches   int
	overflowed     int
	scratch        [closureRoots][]VFS
	inheritedBuild []VFS
	sourceChunks   [][]VFS
	bucketEpoch    uint32
	selfBuild      bool
}

func newBucketCache() *BucketCache {
	c := &BucketCache{
		chunks:       newBumpAllocator[[]VFS](),
		lists:        newBumpAllocator[BucketList](),
		pool:         newIndexedBumpAllocator[VFS](),
		intern:       newBucketCells[BucketVal](1 << 17),
		overflow:     newBucketCells[BucketVal](1 << 4),
		listIntern:   newBucketCells[BucketListVal](1 << 16),
		listOverflow: newBucketCells[BucketListVal](1 << 4),
		bucketEpoch:  uint32(chaosFirstEpoch(1)),
	}

	return c
}

func (c *BucketCache) internBucketList(buckets [][]VFS) *BucketList {
	if len(buckets) == 0 {
		return nil
	}

	h1, h2 := bucketListHash(buckets)
	cell, found := c.listIntern.cell(h1)

	if found {
		if cell.verify == h2 {
			return cell.list
		}

		cell2, found2 := c.listOverflow.cell(h2)

		if found2 {
			if cell2.verify != h1 {
				throwFmt("BucketCache: bucket-list hash pair collision (h1=%#x h2=%#x, %d buckets)", h1, h2, len(buckets))
			}

			return cell2.list
		}

		list := c.commitBucketList(buckets)

		*cell2 = BucketListVal{verify: h1, list: list}

		return list
	}

	list := c.commitBucketList(buckets)

	*cell = BucketListVal{verify: h2, list: list}

	return list
}

func (c *BucketCache) commitBucketList(buckets [][]VFS) *BucketList {
	c.chunks.commit(len(buckets))

	list := c.lists.one()

	*list = BucketList(buckets[:len(buckets):len(buckets)])

	return list
}

func (c *BucketCache) internBucket(elems []VFS) []VFS {
	h1, h2 := bucketHash(elems)
	cell, found := c.intern.cell(h1)

	if found {
		if cell.verify == h2 {
			return c.pool.slice(cell.span)[1:]
		}

		c.h1Mismatches++

		cell2, found2 := c.overflow.cell(h2)

		if found2 {
			if cell2.verify != h1 {
				throwFmt("BucketCache: bucket hash pair collision (h1=%#x h2=%#x, %d elems)", h1, h2, len(elems))
			}

			return c.pool.slice(cell2.span)[1:]
		}

		c.overflowed++

		span := c.storeBucket(elems)

		*cell2 = BucketVal{verify: h1, span: span}

		return c.pool.slice(span)[1:]
	}

	span := c.storeBucket(elems)

	*cell = BucketVal{verify: h2, span: span}

	return c.pool.slice(span)[1:]
}

func (c *BucketCache) storeBucket(elems []VFS) BumpSpan {
	n := len(elems) + 1
	block := c.pool.alloc(n)[:n]

	block[0] = 0
	copy(block[1:], elems)

	return c.pool.commitSpan(n)
}

func bucketEpochCell(bucket []VFS) *uint32 {
	return (*uint32)(unsafe.Add(unsafe.Pointer(unsafe.SliceData(bucket)), -int(unsafe.Sizeof(VFS(0)))))
}

func (c *BucketCache) firstBucketVisit(bucket []VFS) bool {
	epoch := bucketEpochCell(bucket)

	if *epoch == c.bucketEpoch {
		return false
	}

	*epoch = c.bucketEpoch

	return true
}

func (c *BucketCache) clearBucketEpochs() {
	for i := range c.intern.vals.s {
		*bucketEpochCell(c.pool.slice(c.intern.vals.s[i].span)[1:]) = 0
	}

	for i := range c.overflow.vals.s {
		*bucketEpochCell(c.pool.slice(c.overflow.vals.s[i].span)[1:]) = 0
	}
}

func (c *BucketCache) resetScratch(self VFS) {
	c.inheritedBuild = nil
	c.sourceChunks = c.sourceChunks[:0]

	for r := range c.scratch {
		c.scratch[r] = c.scratch[r][:0]
	}

	c.selfBuild = self.isBuild()
	c.bucketEpoch++

	if c.bucketEpoch == 0 {
		c.clearBucketEpochs()
		c.bucketEpoch = 1
	}
}

func (c *BucketCache) spliceOne(seen *IdSet, v VFS) {
	id := v.strID()

	if idSetCells.gen.s[id] == seen.epoch {
		return
	}

	idSetCells.gen.s[id] = seen.epoch

	r := closureBucketIndex(v)

	c.scratch[r] = append(c.scratch[r], v)

	if r == sourceClosureBucket && sourceChunkEnd(v) {
		c.finishSourceChunk(c.internBucket(c.scratch[r]))
	}
}

func (c *BucketCache) finishSourceChunk(chunk []VFS) {
	c.sourceChunks = append(c.sourceChunks, chunk)
	c.scratch[sourceClosureBucket] = c.scratch[sourceClosureBucket][:0]
}

//go:noinline
func spliceBucketDistinct(epoch uint16, dst, bucket []VFS) []VFS {
	gen := unsafe.SliceData(idSetCells.gen.s)

	// Share the loop overhead across entries, most of which are already visited.
	const groupSize = 8
	end := len(bucket) &^ (groupSize - 1)
	data := unsafe.Pointer(unsafe.SliceData(bucket))

	for i := 0; i < end; i += groupSize {
		group := (*[groupSize]VFS)(unsafe.Add(data, uintptr(i)*unsafe.Sizeof(VFS(0))))
		dst = spliceBucketVFS(gen, epoch, dst, group[0])
		dst = spliceBucketVFS(gen, epoch, dst, group[1])
		dst = spliceBucketVFS(gen, epoch, dst, group[2])
		dst = spliceBucketVFS(gen, epoch, dst, group[3])
		dst = spliceBucketVFS(gen, epoch, dst, group[4])
		dst = spliceBucketVFS(gen, epoch, dst, group[5])
		dst = spliceBucketVFS(gen, epoch, dst, group[6])
		dst = spliceBucketVFS(gen, epoch, dst, group[7])
	}

	for _, v := range bucket[end:] {
		dst = spliceBucketVFS(gen, epoch, dst, v)
	}

	return dst
}

func spliceBucketVFS(gen *uint16, epoch uint16, dst []VFS, v VFS) []VFS {
	id := v.strID()
	cell := (*uint16)(unsafe.Add(unsafe.Pointer(gen), uintptr(id)*unsafe.Sizeof(epoch)))

	if *cell != epoch {
		*cell = epoch
		dst = append(dst, v)
	}

	return dst
}

func (c *BucketCache) spliceBucket(seen *IdSet, bucket []VFS) {
	if !c.firstBucketVisit(bucket) {
		return
	}

	r := closureBucketIndex(bucket[0])
	dst := c.scratch[r]

	if r == buildClosureBucket && len(dst) == 0 && !c.selfBuild {
		gen := unsafe.SliceData(idSetCells.gen.s)
		epoch := seen.epoch

		for _, v := range bucket {
			id := v.strID()
			cell := (*uint16)(unsafe.Add(unsafe.Pointer(gen), uintptr(id)*unsafe.Sizeof(epoch)))

			*cell = epoch
		}

		c.scratch[r] = append(dst, bucket...)
		c.inheritedBuild = bucket

		return
	}

	merged := spliceBucketDistinct(seen.epoch, dst, bucket)

	if len(merged) != len(dst) {
		c.scratch[r] = merged

		if r == sourceClosureBucket && sourceChunkEnd(merged[len(merged)-1]) {
			if len(dst) != 0 || len(merged) != len(bucket) {
				bucket = c.internBucket(merged)
			}

			c.finishSourceChunk(bucket)
		}
	}
}

func (c *BucketCache) storeScratch(self VFS) Closure {
	buckets := c.chunks.alloc(closureRoots + len(c.sourceChunks))[:0]
	dst := c.scratch[buildClosureBucket]

	if len(dst) != 0 {
		bucket := c.inheritedBuild
		// Once a partition takes its first bucket, merging can only append
		// entries. Reuse that bucket while its contents are still identical.
		if len(bucket) != len(dst) {
			bucket = c.internBucket(dst)
		}

		buckets = append(buckets, bucket)
	}

	buckets = append(buckets, c.sourceChunks...)

	if tail := c.scratch[sourceClosureBucket]; len(tail) != 0 {
		buckets = append(buckets, c.internBucket(tail))
	}

	list := c.internBucketList(buckets)

	return Closure{self: self, buckets: list}
}

// prependClosureChild builds a source closure from one source child.
func (c *BucketCache) prependClosureChild(self VFS, child Closure) (Closure, bool) {
	buckets := child.bucketList()
	sourceStart := 0

	if len(buckets) > 0 && buckets[0][0].isBuild() {
		sourceStart++
	}

	sourceBuckets := buckets[sourceStart:]

	for _, bucket := range sourceBuckets {
		if slices.Contains(bucket, self) {
			return Closure{}, false
		}
	}

	dst := append(c.scratch[sourceClosureBucket][:0], child.self)

	if len(sourceBuckets) > 0 && !sourceChunkEnd(child.self) {
		dst = append(dst, sourceBuckets[0]...)
		sourceBuckets = sourceBuckets[1:]
	}

	c.scratch[sourceClosureBucket] = dst

	out := c.chunks.alloc(sourceStart + 1 + len(sourceBuckets))[:0]
	out = append(out, buckets[:sourceStart]...)
	out = append(out, c.internBucket(dst))
	out = append(out, sourceBuckets...)

	return Closure{self: self, buckets: c.internBucketList(out)}, true
}

type bucketCells[V any] struct {
	idx  *IntMap[uint32]
	vals Vec[V]
}

func newBucketCells[V any](hint int) *bucketCells[V] {
	return &bucketCells[V]{idx: newIntMap[uint32](hint)}
}

func (m *bucketCells[V]) cell(k uint64) (*V, bool) {
	cell, existed := m.idx.cell(k)

	if existed {
		return unsafeAt(m.vals.s, uint64(*cell)), true
	}

	*cell = uint32(m.vals.len())

	var zero V

	m.vals.pushBack(zero)

	return unsafeAt(m.vals.s, uint64(*cell)), false
}
