package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

var includeScannerBasePathsSlice = []VFS{
	v,
	bld,
	contribLibsLinuxHeaders,
	contribLibsLinuxHeadersNf,
}

type DeclaredSource struct {
	Token    ANY
	Argument STR
	Resolved ResolvedSource
}

type ResolvedSource struct {
	GeneratedDirs int
	Path          VFS
	Existing      bool
	Fixed         bool
}

func resolveSourceVFS(ctx *GenCtx, instance ModuleInstance, src string, dirs []VFS) VFS {
	return resolveSource(ctx, instance, src, dirs).Path
}

func resolveSource(ctx *GenCtx, srcInstance ModuleInstance, srcRel string, srcDirs []VFS) ResolvedSource {
	return resolveSourceInDirs(ctx, srcInstance, srcRel, srcDirs, false)
}

func resolveSourceInDirs(ctx *GenCtx, srcInstance ModuleInstance, srcRel string, srcDirs []VFS, deferGenerated bool) ResolvedSource {
	if strings.IndexByte(srcRel, '$') >= 0 {
		if vfs, ok := moduleRootedVFS(srcInstance.Path.relString(), srcRel); ok {
			return ResolvedSource{Path: vfs, Existing: vfs.isSource() && ctx.fs.isFileVFS(vfs), Fixed: true}
		}
	}

	srcRelClean := srcRel != "" && pathIsClean(srcRel)

	if srcRelClean {
		if ctx.fs.isFileClean(srcInstance.Path.rel(), srcRel) {
			path := sourceJoined(cleanRel(srcInstance.Path.relString()), srcRel)

			ctx.fs.noteFile(path)

			return ResolvedSource{Path: path, Existing: true}
		}
	} else if ctx.fs.isFile(srcInstance.Path.rel(), srcRel) {
		return ResolvedSource{Path: source(filepath.ToSlash(filepath.Clean(srcInstance.Path.relString() + "/" + srcRel))), Existing: true}
	}

	generatedDirs := 0

	for i := 1; i < len(srcDirs); i++ {
		if srcDirs[i].isBuild() {
			if !deferGenerated {
				candidate := buildJoinClean(srcDirs[i].relString(), srcRel)

				if ctx.scannerForPlatform(srcInstance.Platform).codegen.lookup(candidate) != nil {
					return ResolvedSource{Path: candidate, GeneratedDirs: generatedDirs}
				}
			}

			generatedDirs = i + 1

			continue
		}

		var present bool

		if srcRelClean {
			present = ctx.fs.isFileClean(srcDirs[i].rel(), srcRel)
		} else {
			present = ctx.fs.isFile(srcDirs[i].rel(), srcRel)
		}

		if present {
			if srcRelClean {
				return ResolvedSource{Path: sourceJoined(cleanRel(srcDirs[i].relString()), srcRel), Existing: true, GeneratedDirs: generatedDirs}
			}

			return ResolvedSource{Path: source(filepath.ToSlash(filepath.Clean(srcDirs[i].relString() + "/" + srcRel))), Existing: true, GeneratedDirs: generatedDirs}
		}
	}

	if srcRelClean && ctx.fs.isFilePathClean(srcRel) {
		return ResolvedSource{Path: source(srcRel), Existing: true, GeneratedDirs: generatedDirs}
	}

	if !srcRelClean && srcRel != "" {
		if rooted := filepath.ToSlash(filepath.Clean(srcRel)); rooted != ".." && !strings.HasPrefix(rooted, "../") && ctx.fs.isFilePathClean(rooted) {
			return ResolvedSource{Path: source(rooted), Existing: true, GeneratedDirs: generatedDirs}
		}
	}

	if srcRelClean {
		return ResolvedSource{Path: sourceJoined(cleanRel(srcInstance.Path.relString()), srcRel), GeneratedDirs: generatedDirs}
	}

	srcRelOnDisk := filepath.ToSlash(filepath.Clean(srcInstance.Path.relString() + "/" + srcRel))

	return ResolvedSource{Path: source(srcRelOnDisk), GeneratedDirs: generatedDirs}
}

func resolveSourceANY(ctx *GenCtx, srcInstance ModuleInstance, src ANY, srcDirs []VFS) ResolvedSource {
	if v := src.vfs(); v != 0 {
		if v.rel().cleanPath() {
			return ResolvedSource{Path: v, Existing: v.isSource() && ctx.fs.isFileVFS(v), Fixed: true}
		}

		return resolveSource(ctx, srcInstance, src.string(), srcDirs)
	}

	return resolveSourceID(ctx, srcInstance, src.str(), srcDirs)
}

func resolveSourceID(ctx *GenCtx, srcInstance ModuleInstance, src STR, srcDirs []VFS) ResolvedSource {
	return resolveSourceIDInDirs(ctx, srcInstance, src, srcDirs, false)
}

func resolveSourceIDInDirs(ctx *GenCtx, srcInstance ModuleInstance, src STR, srcDirs []VFS, deferGenerated bool) ResolvedSource {
	if strHasDollar(src.any()) {
		if vfs, ok := rootedPathSTR(srcInstance.Path, src); ok {
			return ResolvedSource{Path: vfs, Existing: vfs.isSource() && ctx.fs.isFileVFS(vfs), Fixed: true}
		}

		return resolveSourceInDirs(ctx, srcInstance, src.string(), srcDirs, deferGenerated)
	}

	if !src.cleanPath() {
		return resolveSourceInDirs(ctx, srcInstance, src.string(), srcDirs, deferGenerated)
	}

	moduleRel := srcInstance.Path.rel()

	if present, isDir := ctx.fs.existsID(moduleRel, src); present && !isDir {
		path := joinedSource(moduleRel, src)

		ctx.fs.noteFile(path)

		return ResolvedSource{Path: path, Existing: true}
	}

	generatedDirs := 0

	for i := 1; i < len(srcDirs); i++ {
		if srcDirs[i].isBuild() {
			if !deferGenerated {
				candidate := buildJoinClean(srcDirs[i].relString(), src.string())

				if ctx.scannerForPlatform(srcInstance.Platform).codegen.lookup(candidate) != nil {
					return ResolvedSource{Path: candidate, GeneratedDirs: generatedDirs}
				}
			}

			generatedDirs = i + 1

			continue
		}

		if present, isDir := ctx.fs.existsID(srcDirs[i].rel(), src); present && !isDir {
			return ResolvedSource{Path: joinedSource(srcDirs[i].rel(), src), Existing: true, GeneratedDirs: generatedDirs}
		}
	}

	if rooted := src.source(); ctx.fs.isFileVFS(rooted) {
		return ResolvedSource{Path: rooted, Existing: true, GeneratedDirs: generatedDirs}
	}

	return ResolvedSource{Path: joinedSource(moduleRel, src), GeneratedDirs: generatedDirs}
}

func joinedSource(dir, rel STR) VFS {
	if dir == srcRootRel {
		return rel.source()
	}

	return internJoined(dir.string(), rel.string()).source()
}

func resolveSourceOrGeneratedID(ctx *GenCtx, instance ModuleInstance, src STR, srcDirs []VFS) VFS {
	return resolveSourceID(ctx, instance, src, srcDirs).withGenerated(ctx.scannerForPlatform(instance.Platform).codegen, src.string(), srcDirs)
}

func resolveSourceOrGeneratedANY(ctx *GenCtx, instance ModuleInstance, src ANY, srcDirs []VFS) VFS {
	if src.vfs() == 0 {
		return resolveSourceOrGeneratedID(ctx, instance, src.str(), srcDirs)
	}

	return resolveSourceOrGeneratedVFS(ctx, instance, src.string(), srcDirs)
}

func resolveSourceOrGeneratedVFS(ctx *GenCtx, instance ModuleInstance, src string, srcDirs []VFS) VFS {
	return resolveSource(ctx, instance, src, srcDirs).withGenerated(ctx.scannerForPlatform(instance.Platform).codegen, src, srcDirs)
}

func (r ResolvedSource) withGeneratedDirs(registry *CodegenRegistry, token string, dirs []VFS) VFS {
	if !r.Fixed && r.GeneratedDirs > 1 {
		for _, dir := range dirs[1:r.GeneratedDirs] {
			if dir.isBuild() {
				candidate := buildJoinClean(dir.relString(), token)

				if registry.lookup(candidate) != nil {
					return candidate
				}
			}
		}
	}

	return r.Path
}

func (r ResolvedSource) withGenerated(registry *CodegenRegistry, token string, dirs []VFS) VFS {
	if path := r.withGeneratedDirs(registry, token, dirs); path != r.Path {
		return path
	}

	if r.Existing || r.Fixed || !r.Path.isSource() {
		return r.Path
	}

	candidate := r.Path.rel().build()

	if registry.lookup(candidate) != nil {
		return candidate
	}

	if pathIsClean(token) {
		candidate = build(token)

		if registry.lookup(candidate) != nil {
			return candidate
		}
	}

	return r.Path
}

func (e *EmitContext) resolveDeclaredSource(token ANY) ResolvedSource {
	if v := token.vfs(); v != 0 {
		existing := v.isSource() && e.ctx.fs.isFileVFS(v)

		if v.isSource() && !existing && !slices.Contains(e.unknownSources, v) {
			e.unknownSources = append(e.unknownSources, v)
			e.ctx.onWarn(Warn{Kind: WarnUnknownLocation, Message: fmt.Sprintf("File location still unknown: %s; resolving it in current source dir $(S)/%s", v.string(), e.instance.Path.relString())})
		}

		return ResolvedSource{Path: v, Existing: existing, Fixed: true}
	}

	return resolveSourceID(e.ctx, e.instance, token.str(), e.d.srcDirs)
}

func (e *EmitContext) resolveSrc(meta *SrcMeta) {
	if meta.Resolved.Path == 0 {
		meta.Resolved = e.resolveDeclaredSource(meta.Source)
	}
}

func (e *EmitContext) sourceForEmission(meta SrcMeta) VFS {
	e.resolveSrc(&meta)

	if meta.Resolved.Fixed || meta.Resolved.GeneratedDirs == 0 && (meta.Resolved.Existing || meta.Resolved.Path.isBuild()) {
		return meta.Resolved.Path
	}

	return meta.Resolved.withGenerated(e.codegen, meta.Source.string(), e.d.srcDirs)
}

func (e *EmitContext) schedulingSourceANY(token ANY, resolved ResolvedSource) VFS {
	if resolved.Path.isSource() && !resolved.Existing {
		return moduleInputCandidateVFS(e.instance.Path.relString(), token.string())
	}

	return resolved.Path
}

func (e *EmitContext) schedulingSource(token string, resolved ResolvedSource) VFS {
	if resolved.Path.isSource() && !resolved.Existing {
		return moduleInputCandidateVFS(e.instance.Path.relString(), token)
	}

	return resolved.Path
}

func (scanner *IncludeScanner) walkClosure(vfsPath VFS, ctx *ScanContext, domain ScanDomain) Closure {
	return scanner.walkClosureWithDefaultParser(vfsPath, ctx, domain, scanner.parsers.registry.defaultParser)
}

func (scanner *IncludeScanner) walkClosureWithDefaultParser(vfsPath VFS, ctx *ScanContext, domain ScanDomain, defaultParser IncludeDirectiveParser) Closure {
	cl := scanner.scanClosureWithDefaultParser(vfsPath, ctx, domain, defaultParser)

	scanner.reportClosureDiagnostics(vfsPath, cl)

	return cl
}

func (scanner *IncludeScanner) scanClosure(vfsPath VFS, ctx *ScanContext, domain ScanDomain) Closure {
	return scanner.scanClosureWithDefaultParser(vfsPath, ctx, domain, scanner.parsers.registry.defaultParser)
}

func (scanner *IncludeScanner) scanClosureWithDefaultParser(vfsPath VFS, ctx *ScanContext, domain ScanDomain, defaultParser IncludeDirectiveParser) Closure {
	sc := scanner.getFileScanCtx(vfsPath, ctx, domain, defaultParser)

	defer scanner.putScanCtx(sc)

	return sc.closureOf(vfsPath)
}

func (scanner *IncludeScanner) getFileScanCtx(vfsPath VFS, ctx *ScanContext, domain ScanDomain, defaultParser IncludeDirectiveParser) *ScanCtx {
	parser, registered := scanner.parsers.registry.registeredParserFor(vfsPath.relString())

	if !registered {
		parser = defaultParser
	}

	if domain == scanDomainCC {
		switch parser {
		case IncludeDirectiveParser(swigParser):
			domain = scanDomainSwig
		case IncludeDirectiveParser(yasmParser):
			domain = scanDomainAsm
		case IncludeDirectiveParser(scParser):
			domain = scanDomainSc
		}
	}

	return scanner.getScanCtx(ctx, domain, parser)
}

func includeScannerBasePaths(p *Platform) []VFS {
	if p.OS != OSLinux {
		return includeScannerBasePathsSlice[:2]
	}

	return includeScannerBasePathsSlice
}

func (e *EmitContext) generatedModuleSourceVFS(srcRel string) *VFS {
	reg := e.codegen
	module := e.instance.Path.relString()

	var id STR

	if srcRel != "" && pathIsClean(srcRel) {
		id = internedPrefixedJoined("", module, srcRel)

		if module == "." && (id == 0 || reg.lookup(id.build()) == nil) {
			id = internedPrefixedJoined("", "", srcRel)
		}
	} else {
		id = internedPrefixed("", filepath.ToSlash(filepath.Clean(module+"/"+srcRel)))
	}

	buildVFS := id.build()

	if reg.lookup(buildVFS) != nil {
		return ptr(buildVFS)
	}

	return nil
}

func (e *EmitContext) resolveModuleSourceVFS(srcAny ANY, srcDirs []VFS) VFS {
	if v := srcAny.vfs(); v != 0 {
		return v
	}

	return resolveSourceOrGeneratedID(e.ctx, e.instance, srcAny.str(), srcDirs)
}

func (e *EmitContext) moduleSourceRel(src ANY) string {
	if v := src.vfs(); v != 0 {
		return trimModulePrefix(v.relString(), e.instance.Path.relString())
	}

	return src.string()
}

func (e *EmitContext) moduleSourceNameANY(src ANY) ANY {
	if v := src.vfs(); v != 0 && v.isBuild() {
		return internStr(e.moduleSourceRel(src)).any()
	}

	return src
}

func (e *EmitContext) moduleSourceName(src ANY) string {
	if v := src.vfs(); v != 0 && v.isBuild() {
		return e.moduleSourceRel(src)
	}

	return src.string()
}

func (scanner *IncludeScanner) discoverInput(input VFS, ctx *ScanContext) {
	if !input.isSource() || !scanner.parsers.registry.scansIncludes(input.relString()) {
		return
	}

	if _, cached := scanner.closure(input); cached {
		return
	}

	sc := scanner.getFileScanCtx(input, ctx, scanDomainCC, scanner.parsers.registry.defaultParser)

	defer scanner.putScanCtx(sc)

	sc.initialOnly = true
	sc.closureOf(input)
}

func (scanner *IncludeScanner) collectSearchIncludes(roots []VFS, ctx *ScanContext, inputs []VFS) []VFS {
	var sc ScanCtx
	if ctx != nil {
		sc = ScanCtx{scanner: scanner, context: ctx, cfg: ctx.config(scanDomainCC),
			parser: scanner.parsers.registry.defaultParser, noResolve: ctx.dontResolveIncludes, readOnly: true}
	}
	var seen IdSet

	seen.reset(vfsBound())

	add := func(file VFS) {
		if info := scanner.codegen.lookup(file); info != nil && info.ProducerRef != 0 {
			inputs = append(inputs, file)
		}
	}

	var visit func(VFS)
	visit = func(file VFS) {
		if seen.has(file) {
			return
		}

		seen.add(file)

		if file.isBuild() {
			add(file)
		}

		// A complete closure stores the build paths in its first bucket.
		if cl, cached := scanner.closure(file); cached && !cl.incomplete {
			if cl.self != file && cl.self.isBuild() {
				add(cl.self)
			}

			if buckets := cl.bucketList(); len(buckets) > 0 && buckets[0][0].isBuild() {
				for _, input := range buckets[0] {
					add(input)
				}
			}

			return
		}

		entry, cached := scanner.codegen.files.get1(file)

		// FindLostIncludes skips Search edges. Reuse the configured paths
		// without retrying misses that have not been reached by a build edge.
		if ctx == nil || cached && (!entry.Deferred || entry.Diagnostics != nil) {
			for _, child := range entry.Paths {
				visit(child)
			}

			return
		}

		if file.isSource() && sc.noResolve {
			return
		}

		// Resolve unsettled include edges in this declaration's scope. Keep
		// these paths local to the traversal so compile scopes can bind them.
		previousParser, previousConfig := sc.parser, sc.cfg

		sc.setFileParser(file)
		paths := append(vfsScratches.get(), entry.Paths...)
		paths = sc.appendResolvedChildren(paths, file, entry)
		sc.diagnostics = nil

		for _, child := range paths {
			visit(child)
		}

		vfsScratches.put(paths)
		sc.parser, sc.cfg = previousParser, previousConfig
	}

	for _, root := range roots {
		visit(root)
	}

	return inputs
}

func (scanner *IncludeScanner) establishedClosure(input VFS) Closure {
	if cl, ok := scanner.closure(input); ok && !cl.incomplete {
		return cl
	}

	sc := scanner.scanCtxPool.Get().(*ScanCtx)

	*sc = ScanCtx{scanner: scanner, readOnly: true, tjc: tarjans.get()}

	defer scanner.putScanCtx(sc)

	return sc.closureOf(input)
}
