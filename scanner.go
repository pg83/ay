package main

import (
	"slices"
	"strings"
	"sync"
)

const (
	closureAllocHint  = 1 << 13
	resolveNoRank     = int(^uint(0) >> 1)
	searchTierHotMask = 1<<15 - 1
)

const (
	includeSystem IncludeKind = iota
	includeRos
	includeQuoted

	includeCythonOptional

	includeCythonModule

	includeCythonName

	includeCythonFallback

	includeCythonSibling
	includeCythonImportEnd
	includeTypeScript
	includeMacro
	includeGoImport
)

const (
	scanDomainCC ScanDomain = iota
	scanDomainAsm
	scanDomainCython
	scanDomainProto
	scanDomainAux
	scanDomainFlatc
	scanDomainRos
	scanDomainGoAsm
	scanDomainSwig
	scanDomainSc
	scanDomainCount
)

type IncludeKind uint8

type IncludeDirective struct {
	kind          IncludeKind
	outputInclude bool
	target        ANY
}

func includeTarget(s ANY) ANY {
	if s.vfs() != 0 {
		return s
	}

	t := pathAny(s.str())

	// An include of a known root names its file itself: TModuleResolver::ResolveSingleInclude
	// (devtools/ymake/module_resolver.cpp) checks NPath::IsKnownRoot, and the path resolver takes
	// such a name as it is, a file of the source or of the build tree.
	if t.vfs() == 0 && strHasDollar(t) {
		if rel, ok := strings.CutPrefix(t.string(), "$S/"); ok {
			return source(rel).any()
		}

		if rel, ok := strings.CutPrefix(t.string(), "$B/"); ok {
			return build(rel).any()
		}
	}

	return t
}

func (d IncludeDirective) quotedLike() bool {
	return d.kind == includeQuoted || d.cythonProbe()
}

func cythonRequiredImport(d IncludeDirective) IncludeDirective {
	if d.kind == includeCythonImportEnd {
		d.kind = includeQuoted
	}

	return d
}

func (d IncludeDirective) cythonProbe() bool {
	return d.kind == includeCythonOptional || d.kind == includeCythonModule || d.kind == includeCythonName || d.kind == includeCythonFallback || d.kind == includeCythonSibling || d.kind == includeCythonImportEnd
}

type IncludeScanner struct {
	fixer          *IncludeFixer
	fixVisited     BitSet
	sysincl        *SysinclCtx
	parsers        *IncludeParserManager
	buckets        *BucketCache
	closureScratch []VFS
	searchTierFlat *IntMap[VFS]
	searchTierSeen BitSet
	searchTierHot  [searchTierHotMask + 1]searchTierHotEntry
	childArena     *BumpAllocator[VFS]
	dfsActive      BitSet
	scanCtxPool    sync.Pool
	onWarn         func(Warn)
	codegen        *CodegenRegistry
	moduleByRef    *DenseMap[NodeRef, *ModuleEmitResult]
	scanned        func(file VFS, children []VFS)
}

type searchTierHotEntry struct {
	key uint64
	val VFS
}

type IncludeDiagnostic struct {
	Directive  IncludeDirective
	Includer   VFS
	Unresolved bool
	reported   bool
	message    string
}

func (d IncludeDiagnostic) warn() Warn {
	message := d.message

	if message == "" && d.Directive.kind == includeMacro {
		message = "Can't resolve macro target " + d.Directive.target.string() + " from " + ymakeVFS(d.Includer)
	}

	if message == "" && d.Directive.kind == includeRos {
		message = d.Directive.target.string()
	}

	return Warn{
		Kind:        WarnMissingInclude,
		includer:    d.Includer,
		target:      d.Directive.target,
		quoted:      d.Directive.kind == includeQuoted || d.Directive.kind == includeMacro,
		ts:          d.Directive.kind == includeTypeScript,
		includeText: message,
	}
}

type IncludeDiagnostics struct {
	Entries []IncludeDiagnostic
}

type ScannedChildren struct {
	Deferred    bool
	Paths       []VFS
	Diagnostics *IncludeDiagnostics
}

type ScanCtx struct {
	diagnostics []IncludeDiagnostic
	scanner     *IncludeScanner
	cfg         *ScanConfig
	context     *ScanContext
	parser      IncludeDirectiveParser
	tjc         *TarjanCtx
	domain      ScanDomain
	tsImports   bool
	noResolve   bool
	initialOnly bool
	readOnly    bool
}

func (s *IncludeScanner) closure(v VFS) (Closure, bool) {
	return s.codegen.files.get2(v)
}

func (s *IncludeScanner) putClosure(v VFS, cl Closure) {
	s.codegen.files.put2(v, cl)
}

func (s *IncludeScanner) cachedChildren(v VFS) ([]VFS, bool) {
	return s.codegen.files.DenseMap2.get1(v)
}

func (s *IncludeScanner) putChildren(v VFS, children []VFS, diagnostics []IncludeDiagnostic) ScannedChildren {
	entry := ScannedChildren{Paths: children}

	if len(diagnostics) > 0 {
		entry.Diagnostics = &IncludeDiagnostics{Entries: diagnostics}
	}

	s.codegen.files.put1(v, entry)

	if s.scanned != nil {
		s.scanned(v, children)
	}

	return entry
}

func (s *IncludeScanner) bindGeneratedIncludes(file VFS) ScannedChildren {
	entry, bound := s.codegen.files.get1(file)

	if bound && !entry.Deferred {
		return entry
	}

	own, extra, info, bucket := s.parsedIncludes(file, nil)

	if info == nil {
		return entry
	}

	seen := dedupers.get()
	paths := vfsScratches.get()

	for _, path := range entry.Paths {
		seen.addStable(path.strID())
		paths = append(paths, path)
	}

	appendPath := func(path VFS) {
		if path != 0 && seen.addStable(path.strID()) {
			paths = append(paths, path)
		}
	}

	appendDirective := func(d IncludeDirective) {
		if d.kind != includeQuoted && d.kind != includeSystem {
			return
		}

		if target := d.target.vfs(); target != 0 {
			appendPath(target)
		} else if target := s.codegen.lookupSTR(d.target.str()); target != nil {
			appendPath(target.OutputPath)
		}
	}

	for _, entries := range [][]IncludeDirective{own, extra} {
		for _, directive := range entries {
			appendDirective(directive)
		}
	}

	for _, include := range info.inducedIncludes() {
		if s.parsers.usesInducedType(file, include.Type) {
			appendDirective(include.Include)
		}
	}

	for _, path := range info.closureLeaves() {
		appendPath(path)
	}

	// A generated file takes the INDUCED_DEPS of the tools of its command of the types its
	// include processor uses (TDGIterAddable::UseProps, devtools/ymake/add_iter.cpp): a C
	// file the bucket of its kind, any other file the typed entries its processor takes.
	for _, ref := range info.GeneratorRefs {
		tool, _ := s.moduleByRef.get(ref)

		if tool == nil {
			continue
		}

		if bucket != parsedIncludesLocal {
			for _, directive := range tool.InducedDeps.bucket(bucket) {
				appendDirective(directive)
			}

			continue
		}

		for _, include := range tool.InducedTyped {
			if s.parsers.usesInducedType(file, include.Type) {
				appendDirective(include.Include)
			}
		}
	}

	if len(paths) != len(entry.Paths) {
		entry.Paths = s.childArena.list(paths...)
		entry.Deferred = true
		s.codegen.files.put1(file, entry)
	}

	vfsScratches.put(paths)
	dedupers.put(seen)

	return entry
}

func (s *IncludeScanner) hasOwnDiagnostics(v VFS) bool {
	entry, _ := s.codegen.files.get1(v)

	return entry.Diagnostics != nil
}

func (s *IncludeScanner) reportDiagnostics(diagnostics *IncludeDiagnostics) {
	if diagnostics != nil {
		for i := range diagnostics.Entries {
			diagnostic := &diagnostics.Entries[i]

			if diagnostic.Unresolved && !diagnostic.reported {
				diagnostic.reported = true
				s.onWarn(diagnostic.warn())
			}
		}
	}
}

func (s *IncludeScanner) reportClosureDiagnostics(input VFS, cl Closure) {
	if !cl.hasDiagnostics {
		return
	}

	info := s.codegen.lookup(input)

	cl.each(func(v VFS) {
		entry, _ := s.codegen.files.get1(v)

		if entry.Diagnostics == nil || entry.Deferred {
			return
		}

		for i := range entry.Diagnostics.Entries {
			diagnostic := &entry.Diagnostics.Entries[i]

			if !diagnostic.Unresolved || diagnostic.reported || info.providesSourceInclude(v, diagnostic.Directive) {
				continue
			}

			diagnostic.reported = true
			s.onWarn(diagnostic.warn())
		}
	})
}

func newIncludeScannerWith(parsers *IncludeParserManager, sysincl *SysinclCtx, onWarn func(Warn), buckets *BucketCache) *IncludeScanner {
	s := &IncludeScanner{
		sysincl: sysincl,
		parsers: parsers,
		onWarn:  onWarn,

		buckets:        buckets,
		closureScratch: make([]VFS, closureAllocHint),
		childArena:     newBumpAllocator[VFS](),
		searchTierFlat: newIntMap[VFS](1 << 16),
	}

	s.scanCtxPool.New = func() any {
		return &ScanCtx{}
	}

	return s
}

type ScanDomain uint8

type ScanContext struct {
	configs  [scanDomainCount]*ScanConfig
	base     []VFS
	ccOwn    []VFS
	ccPeer   []VFS
	fullPeer []VFS
	parsers  *IncludeParserManager

	asmAddIncl          []VFS
	cythonAddIncl       []VFS
	cythonPeerIncl      []VFS
	protoInclude        []VFS
	rosInclude          []VFS
	swigInclude         []VFS
	scInclude           []VFS
	flatcInclude        []VFS
	goAsmIncl           []VFS
	protoOutRoot        VFS
	dontResolveIncludes bool
}

type ScanConfig struct {
	num             uint32
	ownAddIncl      []VFS
	peerAddInclSet  []VFS
	baseSearchPaths []VFS
	ri              *CfgResolveIndex
}

func newScanContext(na *NodeArenas, pm *IncludeParserManager, ccOwn, ccPeer, fullPeer, base []VFS) *ScanContext {
	ctx := na.scanContext()

	*ctx = ScanContext{base: base, ccOwn: ccOwn, ccPeer: ccPeer, fullPeer: fullPeer, parsers: pm}

	return ctx
}

func (ctx *ScanContext) modulePaths(domain ScanDomain) (own, peer []VFS) {
	switch domain {
	case scanDomainAsm:
		return ctx.asmAddIncl, nil
	case scanDomainCython:
		return ctx.cythonAddIncl, ctx.cythonPeerIncl
	case scanDomainProto:
		return ctx.parsers.protoScanOwnPaths(ctx.protoOutRoot, ctx.protoInclude), nil
	case scanDomainAux:
		return ctx.ccOwn, ctx.fullPeer
	case scanDomainRos:
		return ctx.rosInclude, nil
	case scanDomainFlatc:
		if len(ctx.flatcInclude) != 0 {
			return dedup(ctx.flatcInclude, ctx.ccOwn), ctx.ccPeer
		}

		return ctx.ccOwn, ctx.ccPeer
	case scanDomainGoAsm:
		return ctx.goAsmIncl, nil
	case scanDomainSwig:
		return ctx.swigInclude, nil
	case scanDomainSc:
		return ctx.scInclude, nil
	default:
		return ctx.ccOwn, ctx.ccPeer
	}
}

func (ctx *ScanContext) config(domain ScanDomain) *ScanConfig {
	cfg := ctx.configs[domain]

	if cfg == nil {
		own, peer := ctx.modulePaths(domain)
		base := ctx.base

		if domain == scanDomainCython {
			base = cythonBasePaths(base)
		}

		cfg = ctx.parsers.resolveScanConfig(own, peer, base)
		ctx.configs[domain] = cfg
	}

	return cfg
}

func cythonBasePaths(base []VFS) []VFS {
	linuxHeaders := func(v VFS) bool { return v == contribLibsLinuxHeaders || v == contribLibsLinuxHeadersNf }

	if !slices.ContainsFunc(base, linuxHeaders) {
		return base
	}

	return slices.DeleteFunc(slices.Clone(base), linuxHeaders)
}

func (s *IncludeScanner) getScanCtx(ctx *ScanContext, domain ScanDomain, parser IncludeDirectiveParser) *ScanCtx {
	sc := s.scanCtxPool.Get().(*ScanCtx)

	sc.scanner = s
	sc.noResolve = ctx.dontResolveIncludes
	sc.initialOnly = false
	sc.readOnly = false
	sc.cfg = ctx.config(domain)
	sc.context = ctx
	sc.domain = domain
	sc.parser = parser
	sc.tsImports = domain == scanDomainAux
	sc.tjc = tarjans.get()

	return sc
}

func (s *IncludeScanner) putScanCtx(sc *ScanCtx) {
	sc.diagnostics = nil
	tarjans.put(sc.tjc)
	sc.tjc = nil
	s.scanCtxPool.Put(sc)
}

func hashScanConfig(ownAddIncl, peerAddIncl, baseSearchPaths []VFS) uint64 {
	h := uint64(0x9e3779b97f4a7c15)

	mixSlice := func(ss []VFS) {
		h = mix64(h ^ uint64(len(ss)))

		for _, v := range ss {
			h = mix64(h ^ uint64(v))
		}
	}

	mixSlice(ownAddIncl)
	mixSlice(peerAddIncl)
	mixSlice(baseSearchPaths)

	return h
}

func (sc *ScanCtx) setFileParser(file VFS) {
	if sc.context == nil {
		return
	}

	if parser, registered := sc.scanner.parsers.registry.registeredParserFor(file.relString()); registered {
		sc.parser = parser
	} else if file.isSource() {
		if cached, ok := sc.scanner.parsers.cache.parsed.get(file.rel()); ok {
			sc.parser = sc.scanner.parsers.registry.parser(cached.parser)
		}
	}

	sc.cfg = sc.parserConfig()
}

func (sc *ScanCtx) parserConfig() *ScanConfig {
	ctx := sc.context

	switch sc.parser.(type) {
	case YasmIncludeDirectiveParser:
		return ctx.config(scanDomainAsm)
	case CythonIncludeDirectiveParser:
		return ctx.config(scanDomainCython)
	case SwigIncludeDirectiveParser:
		return ctx.config(scanDomainSwig)
	case ScIncludeDirectiveParser:
		return ctx.config(scanDomainSc)
	case FlatbuffersIncludeDirectiveParser:
		return ctx.config(scanDomainFlatc)
	case RosIncludeDirectiveParser, RosTopicIncludeDirectiveParser:
		return ctx.config(scanDomainRos)
	case ProtoIncludeDirectiveParser, CfgProtoIncludeDirectiveParser:
		if sc.domain != scanDomainProto {
			return ctx.parsers.resolveScanConfig(ctx.protoInclude, nil, ctx.base)
		}

		return ctx.config(scanDomainProto)
	case CIncludeDirectiveParser, GoCgoIncludeDirectiveParser, FortranIncludeDirectiveParser, LexIncludeDirectiveParser, SsqlsIncludeDirectiveParser:
		if sc.domain == scanDomainGoAsm || sc.domain == scanDomainAux {
			return ctx.config(sc.domain)
		}

		return ctx.config(scanDomainCC)
	case TSIncludeDirectiveParser:
		if sc.domain == scanDomainAux {
			return ctx.config(scanDomainAux)
		}

		return ctx.parsers.resolveScanConfig(nil, nil, ctx.base)
	case RagelIncludeDirectiveParser, NlgIncludeDirectiveParser:
		return ctx.parsers.resolveScanConfig(nil, nil, ctx.base)
	default:
		return sc.cfg
	}
}

func (s *IncludeScanner) includerDir(vfsPath VFS, info *GeneratedFileInfo) VFS {
	if info == nil && vfsPath.isBuild() {
		info, _ = s.codegen.byRel.get(vfsPath.rel())
	}

	if info != nil {
		if info.dir == 0 {
			info.dir = internDirText(pathDir(vfsPath.relString()))
		}

		return info.dir.source()
	}

	if vfsPath.isSource() {
		if cached, ok := s.parsers.cache.parsed.get(vfsPath.rel()); ok && cached.dir != 0 {
			return cached.dir.source()
		}
	}

	return internDirText(pathDir(vfsPath.relString())).source()
}

func (s *IncludeScanner) parsedIncludes(vfsPath VFS, ctxParser IncludeDirectiveParser) (own, compileExtra []IncludeDirective, info *GeneratedFileInfo, inducedBucket ParsedIncludeBucket) {
	if vfsPath.isBuild() {
		info = s.codegen.lookup(vfsPath)

		if info == nil {
			own, _ = s.codegen.moduleOutputIncludes(vfsPath)

			return own, nil, nil, parsedIncludesLocal
		}

		parser, registered := s.parsers.registry.registeredParserFor(vfsPath.relString())

		if registered && parser == nil {
			return nil, nil, info, parsedIncludesLocal
		}

		set := info.parsedIncludes()

		if _, ok := parser.(CIncludeDirectiveParser); ok {
			inducedBucket = parsedIncludesCpp

			if isHeaderSource(vfsPath.relString()) {
				inducedBucket = parsedIncludesHeader
			}

			compileExtra = set.bucket(inducedBucket)
		}

		return set.bucket(parsedIncludesLocal), compileExtra, info, inducedBucket
	}

	return s.parsers.sourceParsedWalkable(vfsPath, ctxParser), nil, nil, parsedIncludesLocal
}

func (s *IncludeScanner) parsedBucketForInput(vfsPath VFS, sourceBucket ParsedIncludeBucket, ctxParser IncludeDirectiveParser) []IncludeDirective {
	if vfsPath.isBuild() {
		set := s.codegen.buildParsedFor(vfsPath)

		if parser, _ := s.parsers.registry.registeredParserFor(vfsPath.relString()); parser == cythonParser {
			return set.bucket(sourceBucket)
		}

		return set.bucket(parsedIncludesLocal)
	}

	return s.parsers.sourceParsedBuckets(vfsPath, ctxParser).bucket(sourceBucket)
}

func (sc *ScanCtx) appendResolvedChildren(out []VFS, vfsPath VFS, previous ScannedChildren) []VFS {
	s := sc.scanner

	if vfsPath.isBuild() && !sc.initialOnly {
		s.codegen.use(vfsPath)
	}

	own, compileExtra, info, inducedBucket := s.parsedIncludes(vfsPath, sc.parser)

	if vfsPath.isBuild() && !sc.initialOnly {
		previous, _ = s.codegen.files.get1(vfsPath)
	}

	if len(own) == 0 && len(compileExtra) == 0 && !vfsPath.isBuild() {
		return out
	}

	incDir := s.includerDir(vfsPath, info)

	if previous.Deferred && previous.Diagnostics != nil {
		for _, diagnostic := range previous.Diagnostics.Entries {
			out = sc.resolve(out, vfsPath, incDir, cythonRequiredImport(diagnostic.Directive))
		}

		return out
	}

	suppressCimportNames := false
	prevProbeMissed := false
	cimportStart := len(out)
	entries := own

	for pass := 0; pass < 2; pass++ {
		for _, entry := range entries {
			if entry.kind == includeCythonSibling {
				out = sc.resolve(out, vfsPath, incDir, entry)

				continue
			}

			if entry.kind == includeCythonOptional {
				cimportStart = len(out)
			}

			if entry.kind == includeCythonImportEnd {
				if len(out) == cimportStart {
					if sc.initialOnly {
						sc.diagnostics = append(sc.diagnostics, IncludeDiagnostic{Directive: entry})
					} else {
						out = sc.resolve(out, vfsPath, incDir, cythonRequiredImport(entry))
					}
				}

				continue
			}

			isName := entry.kind == includeCythonName
			isFallback := entry.kind == includeCythonFallback

			if !isName && !isFallback {
				suppressCimportNames = false
			}

			if (isName && suppressCimportNames) || (isFallback && !prevProbeMissed) {
				prevProbeMissed = false

				continue
			}

			mark := len(out)

			out = sc.resolve(out, vfsPath, incDir, entry)
			prevProbeMissed = len(out) == mark

			if entry.kind == includeCythonModule && len(out) != mark {
				suppressCimportNames = true
			}
		}

		entries = compileExtra
	}

	return sc.appendResolvedInducedDeps(out, vfsPath, incDir, info, inducedBucket)
}

func (sc *ScanCtx) appendResolvedInducedDeps(out []VFS, vfsPath VFS, incDir VFS, info *GeneratedFileInfo, bucket ParsedIncludeBucket) []VFS {
	s := sc.scanner

	if !vfsPath.isBuild() {
		return out
	}

	if info == nil {
		return out
	}

	out = append(out, info.closureLeaves()...)

	for _, include := range info.inducedIncludes() {
		if !sc.noResolve && s.parsers.usesInducedType(vfsPath, include.Type) {
			out = sc.resolve(out, vfsPath, incDir, include.Include)
		}
	}

	for _, gref := range info.GeneratorRefs {
		tool, _ := s.moduleByRef.get(gref)

		if tool == nil {
			continue
		}

		if bucket != parsedIncludesLocal {
			for _, entry := range tool.InducedDeps.bucket(bucket) {
				out = sc.resolve(out, vfsPath, incDir, entry)
			}

			continue
		}

		for _, include := range tool.InducedTyped {
			if !sc.noResolve && s.parsers.usesInducedType(vfsPath, include.Type) {
				out = sc.resolve(out, vfsPath, incDir, include.Include)
			}
		}
	}

	return out
}

func (sc *ScanCtx) resolvedChildren(abs VFS) ScannedChildren {
	s := sc.scanner
	previous, cached := s.codegen.files.get1(abs)

	if cached && (!previous.Deferred || sc.noResolve && (abs.isSource() || previous.Diagnostics != nil) || sc.initialOnly || sc.readOnly) {
		return previous
	}

	if sc.readOnly {
		return ScannedChildren{}
	}

	if abs.isSource() && sc.noResolve || abs.isBuild() && sc.initialOnly {
		entry := ScannedChildren{Deferred: true}

		if abs.isSource() {
			s.parsers.sourceParsedWalkable(abs, sc.parser)
		}

		s.codegen.files.put1(abs, entry)

		if s.scanned != nil {
			s.scanned(abs, nil)
		}

		return entry
	}

	scratch := vfsScratches.get()

	sc.diagnostics = nil

	if previous.Deferred {
		scratch = append(scratch, previous.Paths...)
	}

	scratch = sc.appendResolvedChildren(scratch, abs, previous)

	diagnostics := sc.diagnostics

	sc.diagnostics = nil

	k := len(scratch)
	block := s.childArena.alloc(k)

	copy(block, scratch)
	s.childArena.commit(k)
	vfsScratches.put(scratch)

	var children []VFS

	if k > 0 {
		children = block[:k]
	}

	entry := s.putChildren(abs, children, diagnostics)

	if (sc.initialOnly || sc.noResolve) && len(diagnostics) > 0 {
		entry.Deferred = true
		s.codegen.files.put1(abs, entry)
	}

	return entry
}

func (sc *ScanCtx) forEachResolvedChildID(abs VFS, fn func(VFS)) {
	previousParser, previousConfig := sc.parser, sc.cfg

	sc.setFileParser(abs)

	defer func() { sc.parser, sc.cfg = previousParser, previousConfig }()

	children := includeEdgeOrder(sc.resolvedChildren(abs).Paths)

	for _, id := range children {
		fn(id)
	}

	vfsScratches.put(children)
}

// TYMake::SortAllEdges (devtools/ymake/ymake.cpp) orders the include edges of a file by the
// names of the files they lead to (TNodeEdgesComparator, TFileView::operator<=>: the build root
// before the source root), and the JSON walk visits them in that order.
func includeEdgeOrder(children []VFS) []VFS {
	sorted := append(vfsScratches.get(), children...)

	if len(sorted) > 1 {
		slices.SortStableFunc(sorted, includeNameCompare)
	}

	return sorted
}

func includeNameCompare(a, b VFS) int {
	if a.isBuild() != b.isBuild() {
		if a.isBuild() {
			return -1
		}

		return 1
	}

	return strings.Compare(a.relString(), b.relString())
}

func (sc *ScanCtx) dfs(abs VFS) {
	s := sc.scanner
	previousParser, previousConfig := sc.parser, sc.cfg

	sc.setFileParser(abs)

	defer func() { sc.parser, sc.cfg = previousParser, previousConfig }()

	if s.dfsActive.has(uint32(abs)) {
		sc.tjc.runSCC(sc, abs)

		return
	}

	s.dfsActive.add(uint32(abs))

	defer s.dfsActive.remove(uint32(abs))

	before, _ := s.closure(abs)
	resolved := sc.resolvedChildren(abs)
	children := includeEdgeOrder(resolved.Paths)
	hasDiagnostics := resolved.Diagnostics != nil
	incomplete := resolved.Deferred && !sc.readOnly

	defer vfsScratches.put(children)

	for _, ch := range children {
		if ch == abs {
			continue
		}

		sc.ensureClosure(ch)
	}

	// The file is in an include loop, which has one list, the one of the file of the loop the
	// walk reached first (TJSONVisitor::GetNodeIncludedInputs, LoopsIncludedInputs).
	if after, _ := s.closure(abs); after != before {
		return
	}

	sc.tjc.closure.reset(vfsBound())
	sc.tjc.closure.add(abs)
	s.buckets.resetScratch()

	for _, input := range sc.opaqueInputs(abs) {
		s.buckets.spliceOne(&sc.tjc.closure, input)
	}

	for _, ch := range children {
		if ch == abs {
			continue
		}

		if sc.tjc.closure.has(ch) {
			continue
		}

		cl, _ := s.closure(ch)

		hasDiagnostics = hasDiagnostics || cl.hasDiagnostics
		incomplete = incomplete || cl.incomplete

		s.buckets.spliceOne(&sc.tjc.closure, cl.self)

		for _, bucket := range cl.bucketList() {
			s.buckets.spliceBucket(&sc.tjc.closure, bucket)
		}

		if main := sc.opaqueMainOut(ch); main != 0 {
			s.buckets.spliceOne(&sc.tjc.closure, main)
		}
	}

	if main := sc.mainOut(abs); main != 0 {
		s.buckets.spliceOne(&sc.tjc.closure, main)
	}

	cl := s.buckets.storeScratch(abs)

	cl.hasDiagnostics = hasDiagnostics
	cl.incomplete = incomplete
	s.putClosure(abs, cl)
}

func (sc *ScanCtx) opaqueMainOut(v VFS) VFS {
	s := sc.scanner

	if !v.isBuild() || s.parsers.registry.scansIncludes(v.relString()) {
		return 0
	}

	if info := s.codegen.lookup(v); info != nil && info.ProducerMainOut != v {
		return info.ProducerMainOut
	}

	return 0
}

func (sc *ScanCtx) mainOut(v VFS) VFS {
	s := sc.scanner

	if !v.isBuild() {
		return 0
	}

	info := s.codegen.lookup(v)

	if info == nil || info.ProducerMainOut == v || !s.parsers.registry.scansIncludes(v.relString()) {
		return 0
	}

	return info.ProducerMainOut
}

func (sc *ScanCtx) ensureClosure(abs VFS) {
	if _, ok := sc.cachedWindow(abs); !ok {
		sc.dfs(abs)
	}
}

func (sc *ScanCtx) closureOf(abs VFS) Closure {
	s := sc.scanner
	cl, ok := sc.cachedWindow(abs)

	if !ok {
		sc.dfs(abs)

		cl, _ = s.closure(abs)
	}

	return cl
}

func (sc *ScanCtx) windowSubsumed(ch VFS) bool {
	return sc.tjc.closure.has(ch)
}

func (sc *ScanCtx) forEachChild(v VFS, fn func(VFS)) {
	sc.forEachResolvedChildID(v, fn)
}

func (sc *ScanCtx) opaqueInputs(v VFS) []VFS {
	inputs, _ := sc.scanner.codegen.textTemplates.get(v)

	return inputs
}

func (sc *ScanCtx) hasOwnDiagnostics(v VFS) bool {
	return sc.scanner.hasOwnDiagnostics(v)
}

func (sc *ScanCtx) cachedWindow(v VFS) (Closure, bool) {
	cl, ok := sc.scanner.closure(v)

	if ok && cl.incomplete && sc.noResolve {
		entry, _ := sc.scanner.codegen.files.get1(v)

		if entry.Deferred && (v.isSource() || entry.Diagnostics != nil) {
			return cl, true
		}
	}

	return cl, ok && (!cl.incomplete || sc.initialOnly)
}

func (sc *ScanCtx) emitClosure(members []VFS, fill func(block []VFS) (int, bool)) {
	s := sc.scanner

	if !sc.readOnly {
		s.codegen.shareInputLoop(members)
	}

	block := s.closureScratch
	k, hasDiagnostics := fill(block)
	cl := s.buckets.storeBuckets(block[0], block[1:k])

	cl.hasDiagnostics = hasDiagnostics

	if !sc.readOnly {
		for _, u := range members {
			entry, _ := s.codegen.files.get1(u)

			cl.incomplete = cl.incomplete || entry.Deferred

			for _, child := range entry.Paths {
				if sc.tjc.scratch.onStackHas(child) {
					continue
				}

				childClosure, _ := s.closure(child)

				cl.incomplete = cl.incomplete || childClosure.incomplete
			}
		}
	}

	for _, u := range members {
		s.putClosure(u, cl)
	}
}

func (sc *ScanCtx) resolve(out []VFS, includerAbs, incDir VFS, d IncludeDirective) []VFS {
	s := sc.scanner
	mark := len(out)

	if sc.noResolve && (includerAbs.isSource() || d.target.vfs() == 0) {
		if includerAbs.isBuild() {
			sc.diagnostics = append(sc.diagnostics, IncludeDiagnostic{Directive: d})
		}

		return out
	}

	if d.kind == includeRos {
		if t := d.target.str(); t == rosTopicTypeWithoutPackage || t == rosTopicWithoutType {
			sc.warnUnresolved(includerAbs, d, false)

			return out
		}

		if resolved := resolveRosInclude(s.parsers.fs, sc.cfg.ownAddIncl, d.target.string()); resolved != 0 {
			return append(out, resolved)
		}

		return out
	}

	if d.kind == includeTypeScript {
		if !sc.tsImports {
			return out
		}

		if strings.HasPrefix(d.target.string(), tsParseErrorPrefix) {
			sc.warnUnresolved(includerAbs, d, false)

			return out
		}

		if file := s.parsers.resolveTSImport(incDir.relString(), d.target.string()); file != 0 {
			return append(out, file)
		}

		sc.warnUnresolved(includerAbs, d, false)

		return out
	}

	if v := d.target.vfs(); v != 0 {
		if d.outputInclude && v.isBuild() && !sc.noResolve && s.codegen.lookup(v) == nil {
			sc.warnUnresolved(includerAbs, d, false)
		}

		return append(out, v)
	}

	if d.kind == includeMacro {
		aliases, _, claimed := s.sysincl.lookup(includerAbs, d.target.str())

		aliases = append([]VFS(nil), aliases...)

		for _, alias := range aliases {
			target := alias.rel()

			if rel := target.string(); len(rel) > 2 && rel[0] == '$' && rel[2] == '/' {
				target = internStr(rel[3:])
			}

			out = sc.resolve(out, includerAbs, incDir, IncludeDirective{kind: includeSystem, target: target.any()})
		}

		if len(aliases) == 0 && !claimed {
			sc.warnUnresolved(includerAbs, d, false)
		}

		return out
	}

	out = sc.resolveSearchPath(out, includerAbs, incDir, d)

	var mappings []VFS
	var hasMultiTarget bool
	var sysinclClaimed bool
	mappings, hasMultiTarget, sysinclClaimed = s.sysincl.lookup(includerAbs, d.target.str())

	if _, cython := sc.parser.(CythonIncludeDirectiveParser); cython && !d.cythonProbe() {
		out = sc.preferPy3CythonIncludes(out, mark, d, len(mappings) != 0 || sysinclClaimed)
	}

	searchOut := out[mark:]

	if d.quotedLike() && len(searchOut) > 0 {
		if len(mappings) == 0 {
			return out
		}

		local := false

		if searchOut[0].isBuild() == includerAbs.isBuild() {
			incDir := pathDir(includerAbs.relString())
			rel := searchOut[0].relString()
			t := d.target.string()

			if incDir != "" {
				local = len(rel) == len(incDir)+1+len(t) &&
					rel[:len(incDir)] == incDir && rel[len(incDir)] == '/' && rel[len(incDir)+1:] == t
			} else {
				local = rel == t
			}
		}

		if !local && len(mappings) != 0 && !slices.Contains(mappings, searchOut[0]) {
			sc.sysinclMismatch(includerAbs, d, searchOut[0], mappings)

			out = sc.sysinclTargets(out, mark, includerAbs, d, mappings)

			return out
		}

		if !hasMultiTarget || local {
			return out
		}
	}

	if len(mappings) == 0 {
		if len(searchOut) == 0 {
			sc.warnUnresolved(includerAbs, d, sysinclClaimed)
		}

		return out
	}

	if len(searchOut) == 0 {
		out = sc.sysinclTargets(out, mark, includerAbs, d, mappings)

		if len(out) == mark {
			sc.warnUnresolved(includerAbs, d, sysinclClaimed)
		}

		return out
	}

	return sc.sysinclTargets(out, mark, includerAbs, d, mappings)
}

func (sc *ScanCtx) preferPy3CythonIncludes(out []VFS, mark int, d IncludeDirective, claimed bool) []VFS {
	fs := sc.scanner.parsers.fs

	py3 := func(rel string) VFS {
		if !fs.isFile(contribToolsCythonCythonIncludes.rel(), rel) {
			return 0
		}

		return sourceJoined(contribToolsCythonCythonIncludes.relString(), rel)
	}

	for i := mark; i < len(out); i++ {
		if rel, ok := strings.CutPrefix(out[i].relString(), contribToolsCythonPy2CythonIncludes.relString()+"/"); ok && out[i].isSource() {
			if path := py3(rel); path != 0 {
				out[i] = path
			}
		}
	}

	if len(out) == mark && !claimed && d.target.vfs() == 0 {
		if path := py3(d.target.string()); path != 0 {
			out = append(out, path)
		}
	}

	return out
}

func (sc *ScanCtx) sysinclTargets(out []VFS, mark int, includerAbs VFS, d IncludeDirective, mappings []VFS) []VFS {
mapLoop:
	for _, abs := range mappings {
		for _, q := range out[mark:] {
			if q == abs {
				continue mapLoop
			}
		}

		if sc.scanner.parsers.fs.resolveSourceUnder(srcRootRel, abs.rel()) == 0 {
			if !d.cythonProbe() {
				sc.diagnostics = append(sc.diagnostics,
					IncludeDiagnostic{Directive: d, Includer: includerAbs, Unresolved: true, message: "can't resolve sysincl target: " + sysinclTargetText(abs)},
					IncludeDiagnostic{Directive: IncludeDirective{kind: includeSystem, target: internStr(ymakeVFS(abs)).any()}, Includer: includerAbs, Unresolved: true})
			}

			continue
		}

		out = append(out, abs)
	}

	return out
}

func sysinclTargetText(v VFS) string {
	if v.isBuild() {
		return "${ARCADIA_BUILD_ROOT}/" + v.relString()
	}

	return "${ARCADIA_ROOT}/" + v.relString()
}

func (sc *ScanCtx) sysinclMismatch(includerAbs VFS, d IncludeDirective, addincl VFS, mappings []VFS) {
	targets := make([]string, len(mappings))

	for i, v := range mappings {
		targets[i] = sysinclTargetText(v)
	}

	sc.diagnostics = append(sc.diagnostics, IncludeDiagnostic{Directive: d, Includer: includerAbs, Unresolved: true,
		message: "sysincl/addincl mismatch for include " + d.target.string() + " from " + ymakeVFS(includerAbs) + " addincl: " + ymakeVFS(addincl) + " sysincls: " + strings.Join(targets, " ")})
}

func (sc *ScanCtx) warnUnresolved(includerAbs VFS, d IncludeDirective, sysinclClaimed bool) {
	if d.cythonProbe() || sysinclClaimed {
		return
	}

	sc.diagnostics = append(sc.diagnostics, IncludeDiagnostic{Directive: d, Includer: includerAbs, Unresolved: true})
}

type CfgResolveIndex struct {
	indexable    bool
	rank         IntMap[int32]
	buildEntries []CfgBuildAddincl
}

type CfgBuildAddincl struct {
	prefix    VFS
	prefixSrc VFS
	rank      int
}

func buildCfgResolveIndex(cfg *ScanConfig) *CfgResolveIndex {
	idx := &CfgResolveIndex{}

	for _, p := range cfg.ownAddIncl {
		if p.isSource() && p.rel().isEmpty() {
			return idx
		}
	}

	for _, p := range cfg.peerAddInclSet {
		if p.isSource() && p.rel().isEmpty() {
			return idx
		}
	}

	idx.indexable = true
	idx.rank.init(2 * (len(cfg.ownAddIncl) + len(cfg.peerAddInclSet)))

	r := int32(0)

	add := func(p VFS) {
		if idx.rank.get(uint64(p)) != nil {
			return
		}

		idx.rank.put(uint64(p), r)

		if p.isBuild() {
			idx.buildEntries = append(idx.buildEntries, CfgBuildAddincl{
				prefix:    p,
				prefixSrc: p.rel().source(),
				rank:      int(r),
			})
		}

		r++
	}

	for _, p := range cfg.ownAddIncl {
		add(p)
	}

	for _, p := range cfg.peerAddInclSet {
		add(p)
	}

	return idx
}

func (sc *ScanCtx) cacheSearchTier(targetID STR, out VFS) VFS {
	if sc.initialOnly && out == 0 {
		return out
	}

	s := sc.scanner
	key := splitMix64(sc.cfg.num, uint32(targetID))

	s.searchTierFlat.put(key, out)
	s.searchTierSeen.add(uint32(targetID))
	s.searchTierHot[key&searchTierHotMask] = searchTierHotEntry{key: key, val: out}

	return out
}

func (sc *ScanCtx) resolveContextSearchTier(targetID STR) VFS {
	s := sc.scanner
	key := splitMix64(sc.cfg.num, uint32(targetID))
	hot := &s.searchTierHot[key&searchTierHotMask]

	if hot.key == key {
		return hot.val
	}

	if s.searchTierSeen.has(uint32(targetID)) {
		if cached := s.searchTierFlat.get(key); cached != nil {
			hot.key = key
			hot.val = *cached

			return *cached
		}
	}

	target := targetID.string()

	var out VFS

	normTarget := normalisePath(target)
	cleanTarget := normTarget == target

	addSource := func(prefix VFS) bool {
		rel := s.parsers.fs.resolveSourceUnderClean(prefix.rel(), targetID, cleanTarget)

		if rel == 0 {
			return false
		}

		out = rel.source()

		return true
	}

	buildSuffix := targetID

	var buildKey splitKey

	keyed := false

	if !cleanTarget {
		buildSuffix = interned(normTarget)
	}

	addBuild := func(prefix VFS) bool {
		if buildSuffix == 0 {
			return false
		}

		var info *GeneratedFileInfo

		if prefix == bldRootDirVFS {
			info = s.codegen.lookupIncludeSTR(buildSuffix)
		} else {
			if !keyed {
				buildKey, keyed = splitKeyOf(normTarget), true
			}

			info = s.codegen.lookupIncludeSplit(prefix.rel().source(), buildSuffix, buildKey)
		}

		if info == nil {
			return false
		}

		out = info.OutputPath

		return true
	}

	addInclPath := func(prefix VFS) bool {
		if prefix.isBuild() {
			return addBuild(prefix)
		}

		return addSource(prefix)
	}

	if buildSuffix != 0 {
		if info := s.codegen.lookupIncludeSTR(buildSuffix); info != nil {
			return sc.cacheSearchTier(targetID, info.OutputPath)
		}
	}

	if rel := s.parsers.fs.resolveSourceUnderClean(srcRootRel, targetID, cleanTarget); rel != 0 {
		return sc.cacheSearchTier(targetID, rel.source())
	}

	canIndex := cleanTarget

	if !canIndex {
		first, _ := firstComponent(target)

		canIndex = canRelFilter(first, target) && !strings.Contains(target, "/./") && !strings.Contains(target, "//")
	}

	if canIndex {
		idx := sc.cfg.ri

		if idx.indexable {
			bestRank := resolveNoRank

			var bestAddincl VFS

			cands, _ := s.parsers.addinclIndex.get(targetID)

			for _, a := range cands {
				if rp := idx.rank.get(uint64(a)); rp != nil && int(*rp) < bestRank {
					bestRank = int(*rp)
					bestAddincl = a
				}
			}

			bestIsSource := bestRank != resolveNoRank

			var bestBuild *GeneratedFileInfo

			if buildSuffix != 0 {
				for i := range idx.buildEntries {
					b := &idx.buildEntries[i]

					if b.rank >= bestRank {
						continue
					}

					if !keyed {
						buildKey, keyed = splitKeyOf(normTarget), true
					}

					info := s.codegen.lookupIncludeSplit(b.prefixSrc, buildSuffix, buildKey)

					if info == nil {
						continue
					}

					bestRank = b.rank
					bestBuild = info
					bestIsSource = false
				}
			}

			if bestRank != resolveNoRank {
				if bestIsSource {
					out = sourceJoined(bestAddincl.relString(), target)
				} else {
					out = bestBuild.OutputPath
				}

				return sc.cacheSearchTier(targetID, out)
			}

			for _, p := range sc.cfg.baseSearchPaths {
				if addInclPath(p) {
					return sc.cacheSearchTier(targetID, out)
				}
			}

			return sc.cacheSearchTier(targetID, out)
		}
	}

	for _, p := range sc.cfg.ownAddIncl {
		if addInclPath(p) {
			return sc.cacheSearchTier(targetID, out)
		}
	}

	for _, p := range sc.cfg.peerAddInclSet {
		if addInclPath(p) {
			return sc.cacheSearchTier(targetID, out)
		}
	}

	for _, p := range sc.cfg.baseSearchPaths {
		if addInclPath(p) {
			return sc.cacheSearchTier(targetID, out)
		}
	}

	return sc.cacheSearchTier(targetID, out)
}

func (sc *ScanCtx) resolveSearchPath(out []VFS, includerAbs, incDir VFS, d IncludeDirective) []VFS {
	s := sc.scanner
	mark := len(out)
	targetID := d.target.str()
	quoted := d.quotedLike()

	outHas := func(v VFS) bool {
		for _, x := range out[mark:] {
			if x == v {
				return true
			}
		}

		return false
	}

	searchPathFound := false

	if includerAbs.isBuild() {
		if info := s.codegen.lookupIncludeSTR(targetID); info != nil && !outHas(info.OutputPath) {
			out = append(out, info.OutputPath)
			searchPathFound = true
		}
	}

	if quoted {
		sv := STR(0)

		if !d.outputInclude || !includerAbs.isBuild() {
			sv = s.parsers.fs.resolveSourceUnder(incDir.rel(), targetID)
		}

		if sv != 0 {
			out = append(out, sv.source())
			searchPathFound = true
		} else if includerAbs.isBuild() {
			if info := s.codegen.lookupIncludeSplit(incDir, targetID, splitKeyOf(targetID.string())); info != nil {
				if !outHas(info.OutputPath) {
					out = append(out, info.OutputPath)
					searchPathFound = true
				}
			}
		}
	}

	if !searchPathFound {
		tier := sc.resolveContextSearchTier(targetID)

		if tier != 0 {
			out = append(out, tier)
			searchPathFound = true
		}
	}

	return out
}

func canRelFilter(first, target string) bool {
	return first != "" && first != "." && first != ".." && !strings.Contains(target, "/..")
}

func quotedDirectives(headers []VFS) []IncludeDirective {
	out := make([]IncludeDirective, len(headers))

	for i, h := range headers {
		out[i] = IncludeDirective{kind: includeQuoted, target: includeTarget(h.rel().any())}
	}

	return out
}
