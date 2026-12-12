package main

import (
	"unsafe"
)

// An include closure is the list of the files TJSONVisitor (devtools/ymake/json_visitor.cpp)
// gathers for a file: the file, then the lists of the files it includes, in the order of the
// include edges, each file once. It is kept as chunks other closures share.
const (
	closureMaxChunks   = 16
	closureSharedChunk = 32
)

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
	chunks       *BumpAllocator[[]VFS]
	lists        *BumpAllocator[BucketList]
	pool         *IndexedBumpAllocator[VFS]
	intern       *bucketCells[BucketVal]
	overflow     *bucketCells[BucketVal]
	listIntern   *bucketCells[BucketListVal]
	listOverflow *bucketCells[BucketListVal]
	h1Mismatches int
	overflowed   int
	order        [][]VFS
	fresh        []VFS
	bucketEpoch  uint32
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

func (c *BucketCache) resetScratch() {
	c.order = c.order[:0]
	c.fresh = c.fresh[:0]
	c.bucketEpoch++

	if c.bucketEpoch == 0 {
		c.clearBucketEpochs()
		c.bucketEpoch = 1
	}
}

// A file the closure reaches next, unless it has it already.
func (c *BucketCache) spliceOne(seen *IdSet, v VFS) {
	id := v.strID()

	if idSetCells.gen.s[id] == seen.epoch {
		return
	}

	idSetCells.gen.s[id] = seen.epoch
	c.fresh = append(c.fresh, v)
}

// The files gathered since the last chunk, as chunks of files of one root each: a chunk holds
// either files of the build root or of the source root.
func (c *BucketCache) flushFresh() {
	c.order = c.appendRuns(c.order, c.fresh)
	c.fresh = c.fresh[:0]
}

func (c *BucketCache) appendRuns(order [][]VFS, files []VFS) [][]VFS {
	for len(files) > 0 {
		n := 1

		for n < len(files) && files[n].isBuild() == files[0].isBuild() {
			n++
		}

		order = append(order, c.internBucket(files[:n]))
		files = files[n:]
	}

	return order
}

// The files of a chunk of a closure the closure reaches next, in its order: the chunk itself
// when the closure has none of them yet, the ones it lacks otherwise. A chunk visited before
// holds nothing new.
func (c *BucketCache) spliceBucket(seen *IdSet, bucket []VFS) {
	if !c.firstBucketVisit(bucket) {
		return
	}

	gen := unsafe.SliceData(idSetCells.gen.s)
	epoch := seen.epoch

	for i, v := range bucket {
		cell := (*uint16)(unsafe.Add(unsafe.Pointer(gen), uintptr(v.strID())*unsafe.Sizeof(epoch)))

		if *cell != epoch {
			*cell = epoch

			continue
		}

		c.fresh = append(c.fresh, bucket[:i]...)

		for _, v := range bucket[i+1:] {
			cell := (*uint16)(unsafe.Add(unsafe.Pointer(gen), uintptr(v.strID())*unsafe.Sizeof(epoch)))

			if *cell != epoch {
				*cell = epoch
				c.fresh = append(c.fresh, v)
			}
		}

		return
	}

	c.flushFresh()
	c.order = append(c.order, bucket)
}

func (c *BucketCache) storeScratch(self VFS) Closure {
	c.flushFresh()

	if len(c.order) > closureMaxChunks {
		c.coalesce()
	}

	buckets := c.chunks.alloc(len(c.order))[:0]

	buckets = append(buckets, c.order...)

	list := c.internBucketList(buckets)

	return Closure{self: self, buckets: list}
}

// Runs of small chunks of one root become one chunk, and all the runs of one root when that is
// not enough.
func (c *BucketCache) coalesce() {
	c.order = c.mergeRuns(closureSharedChunk)

	if len(c.order) > closureMaxChunks {
		c.order = c.mergeRuns(0)
	}
}

func (c *BucketCache) mergeRuns(shared int) [][]VFS {
	out := c.order[:0]
	merged := c.fresh[:0]

	for _, b := range c.order {
		if shared > 0 && len(b) >= shared || len(merged) > 0 && merged[0].isBuild() != b[0].isBuild() {
			if len(merged) > 0 {
				out = append(out, c.internBucket(merged))
				merged = merged[:0]
			}

			if shared > 0 && len(b) >= shared {
				out = append(out, b)

				continue
			}
		}

		merged = append(merged, b...)
	}

	if len(merged) > 0 {
		out = append(out, c.internBucket(merged))
	}

	c.fresh = merged[:0]

	return out
}

func (c *BucketCache) storeBuckets(self VFS, rest []VFS) Closure {
	c.resetScratch()
	c.fresh = append(c.fresh, rest...)

	return c.storeScratch(self)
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
