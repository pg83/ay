package main

import (
	"fmt"
	"path"
	"strings"
)

var swigJNIKV = KV{P: pkSW, PC: pcYellow}

func swigJNIHead(python3 ANY, swigBin, src VFS, srcRel string) []ANY {
	stem := strings.TrimSuffix(srcRel, path.Ext(srcRel))

	return []ANY{
		python3, swigJNIScriptVFS.any(),
		argSwig.any(), swigBin.any(),
		argDefaultModule.any(), internStr(path.Base(stem)).any(),
		argSrc.any(), src.any(),
	}
}

func swigJNIPackageArgs(src VFS) []ANY {
	return []ANY{argPackageByFile.any(), internV("ru/yandex/", src.relString()).any()}
}

func swigJNIIncludeArgs(include []VFS) []ANY {
	out := make([]ANY, 0, 3+len(include))

	out = append(out, arg2.any(), argIB.any(), argIS.any())

	for _, v := range include {
		out = append(out, internV("-I", v.string()).any())
	}

	return out
}

func (e *EmitContext) emitLibrarySwigSource(meta SrcMeta) {
	ctx, instance, d := e.ctx, e.instance, e.d
	src := meta.Source

	if d.unit.SwigLang == strPerl2 {
		e.emitNativeSwigSource(meta, false)

		return
	}

	if d.unit.SwigLang == strPython2 {
		e.emitNativeSwigSource(meta, true)

		return
	}

	if d.unit.SwigLang != strSwigLangJniCpp {
		ctx.onWarn(Warn{
			Kind:    WarnUnsupportedSource,
			Message: fmt.Sprintf("%s: unsupported source extension in %q", instance.Path.relString(), src.string()),
		})

		return
	}

	na := ctx.na
	srcVFS := e.sourceForEmission(meta)
	include := d.cc.SwigInclude
	dirs := make([]ANY, 0, 2+len(include))

	dirs = append(dirs, bldRootDirVFS.any(), srcRootDirVFS.any())

	for _, dir := range include {
		dirs = append(dirs, dir.any())
	}

	// _SRC("swg") of build/ymake.core.conf runs $_SWIG_CMD, which the JNI_DLL submodule of
	// DLL_JAVA (build/conf/swig.conf) makes $_SWIG_JNI_CPP_CMD: the wrapper header is its
	// main output, and an output without noauto is a source of the module
	// (TModuleBuilder::AddSource, devtools/ymake/module_builder.cpp).
	produced := e.renderConfCall(&ConfCall{macro: strSrcSwg, args: []ANY{strSwgExt.any(), meta.Source}, main: srcVFS}, confMacroBinding{name: strSwigInclude, values: dirs, bound: true})
	node := produced.node
	hdr := node.Outputs[0]
	swRef := ctx.emit.reserve()
	generators := na.refList(produced.toolRefs...)

	for _, output := range produced.outputs {
		if output.noauto || output.path == hdr || !generatedOutputAutoCompiles(output.path.relString()) {
			continue
		}

		source := meta

		source.Source = output.path.any()
		e.enqueueSrc(source)
	}

	infos := make([]*GeneratedFileInfo, len(node.Outputs))

	pe := func() {
		cv := e.scanner.walkClosure(srcVFS, d.scanCtx, scanDomainSwig)
		cvBuckets := cv.bucketList()
		swigClosure := collectBucketVFS(na, cvBuckets, func(VFS) bool { return true })
		induced := collectSwigInducedIncludes(e.scanner, srcVFS, swigClosure)

		infos[0].attributes.parsedIncludes.put(infos[0].id, ParsedIncludeSet{parsedIncludesLocal: induced})

		parsed := make([]IncludeDirective, 0, 1+len(induced))

		parsed = append(parsed, IncludeDirective{kind: includeQuoted, target: includeTarget(hdr.rel().any())})
		parsed = append(parsed, induced...)

		for _, info := range infos[1:] {
			info.attributes.parsedIncludes.put(info.id, ParsedIncludeSet{parsedIncludesLocal: parsed})
		}

		roots := appendInputChunks(na, node.Inputs[1:], cvBuckets)

		node.Inputs = na.inputList(node.Inputs[0], roots...)
		node.input.roots = roots
		node.Resources = usesPython3

		e.emitReservedNode(node, swRef)
	}

	pending := e.pendingEmit(pe)

	for i, output := range node.Outputs {
		spec := GeneratedFileSpec{OutputPath: output, ProducerRef: swRef, GeneratorRefs: generators, OnUse: pending}

		if i > 0 {
			spec.ProducerMainOut = hdr
		}

		infos[i] = e.register(spec)
	}
}

var (
	strSrcSwg      = internStr("_SRC:swg")
	strSwgExt      = internStr("swg")
	strSwigInclude = internStr("_SWIG__INCLUDE")
)

func (jm *JavaModule) swigInclude() []VFS {
	var out []VFS

	for _, p := range jm.unmanageable {
		out = javaPushUniq(out, p.res.SwigInclude...)
	}

	return out
}

func (ctx *GenCtx) javaRegisterSwigJsrcs(jm *JavaModule) {
	d := jm.data
	reg := ctx.javaReg(jm)

	for _, src := range d.swigSrcs() {
		srcVFS := resolveSourceVFS(ctx, jm.instance, src, d.srcDirs)
		jsrc := build(jm.dir, "/", src, ".jsrc")
		ref := ctx.emit.reserve()

		reg.register(GeneratedFileSpec{
			OutputPath:      jsrc,
			OwnerModule:     jm.path,
			OwnerChain:      jm.owned,
			ProducerRef:     ref,
			ProducerMainOut: jsrc,
			OnUse:           ctx.javaPendingEmit(func() { ctx.javaEmitSwigJsrc(jm, src, srcVFS, jsrc, ref) }),
		})

		jm.jsrcs = append(jm.jsrcs, jsrc)
	}
}

func (ctx *GenCtx) javaEmitSwigJsrc(jm *JavaModule, src string, srcVFS, jsrc VFS, ref NodeRef) {
	b := ctx.javaBuilder(jm)
	swigRef, swigBin := ctx.toolRef(jm.instance.Platform, argContribToolsSwig)
	scanCtx := newScanContext(ctx.na, ctx.parsers, nil, nil, nil, includeScannerBasePaths(jm.instance.Platform))

	scanCtx.swigInclude = ctx.na.vfsList(jm.swigInclude()...)

	args := swigJNIHead(javaPython3.any(), swigBin, srcVFS, src)

	b.useResource(strYMakePython3Name)
	args = append(args, swigJNIPackageArgs(srcVFS)...)
	args = append(args, argJsrc.any(), jsrc.any())
	args = append(args, swigJNIIncludeArgs(scanCtx.swigInclude)...)
	args = append(args, argDashO.any(), build(jm.dir, "/unused.cpp").any())

	b.cmd(args, 0)
	b.input(swigBin, swigJNIScriptVFS, srcVFS)
	b.deps = append(b.deps, swigRef)

	scanner := ctx.scannerForPlatform(jm.instance.Platform)

	for _, peer := range jm.unmanageable {
		if peer.dir == jm.dir {
			if native := ctx.emit.nodes.s[peer.res.LDRef]; native != nil {
				scanner = ctx.scannerForPlatform(native.Platform)
			}
		}
	}

	view := scanner.walkClosure(srcVFS, scanCtx, scanDomainSwig)

	for _, bucket := range view.bucketList() {
		b.input(bucket...)

		if !bucket[0].isBuild() {
			continue
		}

		for _, v := range bucket {
			if info := scanner.codegen.use(v); info != nil {
				b.deps = append(b.deps, info.ProducerRef)
			}
		}
	}

	b.setKV(pkSW, pcYellow, false)
	b.outputs = []VFS{jsrc}
	b.emitTo(ref)
}
