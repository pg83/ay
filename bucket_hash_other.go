//go:build !amd64

package main

func bucketHashPlatform(elems []VFS) (sum, xr uint64) {
	for i, v := range elems {
		z := mixBucketEntry(v, i)

		sum += z
		xr ^= z
	}

	return sum, xr
}
