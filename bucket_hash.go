package main

func mixBucketEntry(v VFS, pos int) uint64 {
	// A bucket is a sequence. Include the position in the same mix as
	// the path ID so the hash preserves visit order.
	return mix64(uint64(v) | uint64(pos)<<32)
}

func bucketHash(elems []VFS) (uint64, uint64) {
	sum, xr := bucketHashPlatform(elems)
	count := mix64(uint64(len(elems)) + 1)
	h1, h2 := chaosBucketHash(sum+count, xr^count)

	if h1 == 0 {
		h1 = 1
	}

	if h2 == 0 {
		h2 = 1
	}

	return h1, h2
}
