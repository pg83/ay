package main

import "math/bits"

const (
	parsedIncludesLocal ParsedIncludeBucket = iota
	parsedIncludesRagelNative

	parsedIncludesHeader
	parsedIncludesCpp

	parsedIncludesProtoConfig
	parsedIncludesAll
	parsedIncludesGoImports
	parsedIncludeBucketCount
)

type ParsedIncludeBucket uint8

type ParsedInclude = IncludeDirective

type ParsedIncludeSet [parsedIncludeBucketCount][]IncludeDirective

func (set ParsedIncludeSet) bucket(bucket ParsedIncludeBucket) []IncludeDirective {
	return set[bucket]
}

func (pm *IncludeParserManager) outputIncludes(output VFS, set ParsedIncludeSet) ParsedIncludeSet {
	if len(set[parsedIncludesLocal]) > 0 {
		switch parser, _ := pm.registry.registeredParserFor(output.relString()); parser.(type) {
		case CythonIncludeDirectiveParser:
			return pm.cythonOutputIncludes(set)
		case ProtoIncludeDirectiveParser:
			return pm.protoOutputIncludes(set)
		}
	}

	return set
}

func (pm *IncludeParserManager) protoOutputIncludes(set ParsedIncludeSet) ParsedIncludeSet {
	local := set[parsedIncludesLocal]
	stored := pm.cache.directives.alloc(len(set[parsedIncludesCpp]) + len(local))
	k := copy(stored, set[parsedIncludesCpp])

	for _, d := range local {
		stored[k] = IncludeDirective{kind: d.kind, target: includeTarget(pm.protoParser().inducedHeader(d.target.str()).any())}
		k++
	}

	pm.cache.directives.commit(k)
	set[parsedIncludesHeader] = stored[:k:k]
	set[parsedIncludesCpp] = stored[:k:k]

	return set
}

type ParsedSource struct {
	local     []IncludeDirective
	extra     uint32
	dir       STR
	parser    IncludeParserKind
	bucket    ParsedIncludeBucket
	extraMask uint8
}

func (p ParsedSource) includes(cache *SharedParseCache) ParsedIncludeSet {
	set := ParsedIncludeSet{parsedIncludesLocal: p.local}
	extra := p.extra

	for mask := p.extraMask; mask != 0; mask &= mask - 1 {
		set[bits.TrailingZeros8(mask)] = cache.parsedExtras.s[extra]
		extra++
	}

	return set
}

func (p ParsedSource) walkable(cache *SharedParseCache) []IncludeDirective {
	if p.bucket == parsedIncludesLocal {
		return p.local
	}

	bit := uint8(1 << p.bucket)
	if p.extraMask&bit != 0 {
		offset := uint32(bits.OnesCount8(p.extraMask & (bit - 1)))
		return cache.parsedExtras.s[p.extra+offset]
	}

	return nil
}

type SharedParseCache struct {
	directives        *BumpAllocator[IncludeDirective]
	parsed            DenseMap[STR, ParsedSource]
	parsedExtras      Vec[[]IncludeDirective] // only non-nil extra buckets, in bucket order
	conf              *ConfState
	confFiles         SparseMap[STR, *ConfFile]
	sysinclYAMLs      SparseMap[STR, []SysIncl]
	peerPolicies      SparseMap[STR, *PeerPolicies]
	localPeerPolicies map[[2]STR]*ModulePeerPolicies
	localPeerPatterns map[string]*PeerPolicyPattern
}

func newSharedParseCache() *SharedParseCache {
	return &SharedParseCache{
		confFiles:    newSparseMap[STR, *ConfFile](64),
		sysinclYAMLs: newSparseMap[STR, []SysIncl](64),
		peerPolicies: newSparseMap[STR, *PeerPolicies](4),
		conf:         newConfState(),
		directives:   newBumpAllocator[IncludeDirective](),
	}
}

type IncludeParserManager struct {
	fs              *Tree
	cache           *SharedParseCache
	notsLegacyURLs  *[notsLegacyURLCacheSize]notsLegacyURL
	scanConfigs     map[uint64]*ScanConfig
	scanConfigCount uint32
	addinclIndex    DenseMap[STR, []VFS]
	addinclDirs     DenseMap[STR, []VFS]
	addinclIndexed  BitSet
	addinclArena    *BumpAllocator[VFS]
	registry        IncludeDirectiveParserRegistry
}

func newIncludeParserManagerFS(fs *Tree, cache *SharedParseCache) *IncludeParserManager {
	return &IncludeParserManager{
		fs:           fs,
		cache:        cache,
		addinclArena: newBumpAllocator[VFS](),
		registry:     newIncludeDirectiveParserRegistry(),
	}
}

func (pm *IncludeParserManager) protoParser() ProtoIncludeDirectiveParser {
	return pm.registry.proto
}

func (pm *IncludeParserManager) protoScanOwnPaths(outRoot VFS, includes []VFS) []VFS {
	n := 1 + len(includes)

	if outRoot != 0 {
		n++
	}

	paths := pm.addinclArena.alloc(n)
	k := 0

	paths[k] = pbRuntimeBaseVFS
	k++

	if outRoot != 0 {
		paths[k] = outRoot
		k++
	}

	copy(paths[k:], includes)
	pm.addinclArena.commit(n)

	return paths[:n:n]
}

func (pm *IncludeParserManager) sourceParsedBuckets(vfsPath VFS, ctxParser IncludeDirectiveParser) ParsedIncludeSet {
	if ctxParser == nil {
		ctxParser = pm.registry.defaultParser
	}

	return pm.sourceParsed(vfsPath, ctxParser).includes(pm.cache)
}

func (pm *IncludeParserManager) sourceParsedWalkable(vfsPath VFS, ctxParser IncludeDirectiveParser) []IncludeDirective {
	return pm.sourceParsed(vfsPath, ctxParser).walkable(pm.cache)
}

func (pm *IncludeParserManager) sourceParsed(vfsPath VFS, ctxParser IncludeDirectiveParser) ParsedSource {
	key := vfsPath.rel()

	if cached, ok := pm.cache.parsed.get(key); ok {
		return cached
	}

	rel := key.string()
	parser, registered := pm.registry.registeredParserFor(rel)
	bucket := parsedIncludesLocal

	if !registered {
		parser = ctxParser
	}

	if _, ok := parser.(RagelIncludeDirectiveParser); ok {
		bucket = parsedIncludesRagelNative
	}

	if parser == nil || !pm.fs.isFileVFS(vfsPath) {
		empty := ParsedSource{parser: includeParserKind(parser), bucket: bucket}

		pm.cache.parsed.put(key, empty)

		return empty
	}

	out := pm.fs.includes(key, parser, pm.cache.directives)
	parsed := ParsedSource{local: out[parsedIncludesLocal], parser: includeParserKind(parser), bucket: bucket}

	if len(parsed.local) > 0 {
		parsed.dir = internDirText(pathDir(rel))
	}

	parsed.extra = uint32(pm.cache.parsedExtras.len())
	for i, entries := range out[1:] {
		if entries != nil {
			pm.cache.parsedExtras.pushBack(entries)
			parsed.extraMask |= 1 << (i + 1)
		}
	}

	if parsed.dir == 0 && parsed.extraMask != 0 {
		parsed.dir = internDirText(pathDir(rel))
	}

	pm.cache.parsed.put(key, parsed)

	return parsed
}

func (pm *IncludeParserManager) indexAddincl(a VFS) {
	if a.isBuild() || a.rel().isEmpty() {
		return
	}

	if pm.addinclIndexed.has(uint32(a)) {
		return
	}

	pm.addinclIndexed.add(uint32(a))

	base := a.relString()
	root := a.rel()

	if !root.cleanPath() {
		// Keep the spelling used by the full-path index for noncanonical roots.
		pm.fs.walkDirID(dirKey(base), func(rel string, _ STR, isDir bool) bool {
			if isDir {
				return true
			}
			pm.appendAddinclRoot(&pm.addinclIndex, internStr(rel[len(base)+1:]), a)
			return false
		})
		return
	}

	// First-component matches narrow the source search without walking every
	// descendant. A qualified include still needs an exact file lookup.
	for _, entry := range pm.fs.listdir(root).names {
		name := STR(entry >> 1)
		if entry&1 == 0 {
			pm.appendAddinclRoot(&pm.addinclIndex, name, a)
		} else {
			pm.appendAddinclRoot(&pm.addinclDirs, name, a)
		}
	}
}

func (pm *IncludeParserManager) appendAddinclRoot(index *DenseMap[STR, []VFS], name STR, root VFS) {
	previous, _ := index.get(name)
	index.put(name, arenaAppend(pm.addinclArena, previous, root))
}

func (pm *IncludeParserManager) resolveScanConfig(ownAddIncl, peerAddIncl, baseSearchPaths []VFS) *ScanConfig {
	h := hashScanConfig(ownAddIncl, peerAddIncl, baseSearchPaths)

	if sc, ok := pm.scanConfigs[h]; ok {
		return sc
	}

	if pm.scanConfigs == nil {
		pm.scanConfigs = make(map[uint64]*ScanConfig, 256)
	}

	sc := &ScanConfig{
		num:             pm.scanConfigCount,
		ownAddIncl:      ownAddIncl,
		peerAddInclSet:  peerAddIncl,
		baseSearchPaths: baseSearchPaths,
	}

	pm.scanConfigCount++
	pm.scanConfigs[h] = sc

	return sc
}

func (pm *IncludeParserManager) includeSearchIndex(sc *ScanConfig) *CfgResolveIndex {
	if sc.ri != nil {
		return sc.ri
	}

	// Local and root hits never consult ADDINCL. Index its directories only
	// when a lookup reaches the configured search paths.
	idx := buildCfgResolveIndex(sc)
	if idx.indexable {
		for _, p := range sc.ownAddIncl {
			pm.indexAddincl(p)
		}

		for _, p := range sc.peerAddInclSet {
			pm.indexAddincl(p)
		}
	}

	sc.ri = idx
	return idx
}
