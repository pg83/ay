package main

import "unsafe"

const (
	scannedChildrenPresent uint8 = 1
	// DenseMap2 stores the presence of its two columns in the low bits.
	scannedChildrenDeferred    uint8 = 1 << 2
	scannedChildrenDiagnostics uint8 = 1 << 3
)

type scannedPaths struct {
	first  *VFS
	length int
}

func (p scannedPaths) slice() []VFS {
	return unsafe.Slice(p.first, p.length)
}

type ScannedFileCache struct {
	DenseMap2[VFS, scannedPaths, Closure]
	diagnostics SparseMap[uint32, *IncludeDiagnostics]
}

func (c *ScannedFileCache) cachedPaths(file VFS) ([]VFS, bool) {
	paths, ok := c.DenseMap2.get1(file)
	return paths.slice(), ok
}

func (c *ScannedFileCache) get1(file VFS) (ScannedChildren, bool) {
	slot := c.rowSlot(file)
	if slot == 0 {
		return ScannedChildren{}, false
	}

	state := c.set.s[slot]
	if state&scannedChildrenPresent == 0 {
		return ScannedChildren{}, false
	}

	var diagnostics *IncludeDiagnostics
	if state&scannedChildrenDiagnostics != 0 {
		diagnostics, _ = c.diagnostics.get(slot)
	}

	return ScannedChildren{
		Paths: c.vals1.s[slot].slice(), Deferred: state&scannedChildrenDeferred != 0, Diagnostics: diagnostics,
	}, true
}

func (c *ScannedFileCache) put1(file VFS, entry ScannedChildren) {
	slot := c.ensureRow(file)
	c.vals1.s[slot] = scannedPaths{first: unsafe.SliceData(entry.Paths), length: len(entry.Paths)}
	previous := c.set.s[slot]
	state := previous&^(scannedChildrenDeferred|scannedChildrenDiagnostics) | scannedChildrenPresent

	if entry.Deferred {
		state |= scannedChildrenDeferred
	}

	if entry.Diagnostics != nil {
		c.diagnostics.put(slot, entry.Diagnostics)
		state |= scannedChildrenDiagnostics
	} else if previous&scannedChildrenDiagnostics != 0 {
		c.diagnostics.put(slot, nil)
	}

	c.set.s[slot] = state
}
