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

func swigWrapOutputs(moduleDir, srcRel string) (VFS, VFS) {
	stem := strings.TrimSuffix(srcRel, path.Ext(srcRel))

	return build(moduleDir, "/", stem, "_wrap.swg.h"), build(moduleDir, "/", stem, "_wrap.swg.cpp")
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
	srcRel := e.moduleSourceRel(src)
	srcVFS := e.sourceForEmission(meta)
	hdr, cpp := swigWrapOutputs(instance.Path.relString(), srcRel)
	var hdrFlags, cppFlags actionOutputFlags

	if command := instance.Platform.conf.program.commands["_SRC:swg"]; command != nil && command.cmd != "" {
		cppFlags = outputUndeclared
		source := [...]ANY{internAny(srcRel)}
		locals := [...]confMacroBinding{nativeCommandLocal("SRC", source[:])}

		e.visitConfiguredOutputs(command, locals[:], func(output VFS, declared macroFlags) {
			switch output {
			case hdr:
				hdrFlags |= actionOutputModifiers(declared)
			case cpp:
				cppFlags = cppFlags&^outputUndeclared | actionOutputModifiers(declared)
			}
		})

		// The jar variant also lists the interface in SRCS, but its command
		// produces Java sources. Only a declared wrapper can enter the C++ queue.
		if cppFlags&outputUndeclared != 0 {
			return
		}
	}

	swigRef, swigBin := e.tool(argContribToolsSwig)
	swRef := ctx.emit.reserve()
	include := d.cc.SwigInclude
	python3 := d.tc.Python3

	if cppFlags.queued() && cppFlags&outputNoAuto == 0 {
		meta.Source = cpp.any()
		e.enqueueSrc(meta)
	}

	var hdrInfo, cppInfo *GeneratedFileInfo

	pe := func() {
		cv := e.scanner.walkClosure(srcVFS, d.scanCtx, scanDomainSwig)
		cvBuckets := cv.bucketList()
		swigClosure := collectBucketVFS(na, cvBuckets, func(VFS) bool { return true })
		induced := collectSwigInducedIncludes(e.scanner, srcVFS, swigClosure)

		hdrInfo.attributes.parsedIncludes.put(hdrInfo.id, ParsedIncludeSet{parsedIncludesLocal: induced})

		cppParsed := make([]IncludeDirective, 0, 1+len(induced))

		cppParsed = append(cppParsed, IncludeDirective{kind: includeQuoted, target: includeTarget(hdr.rel().any())})
		cppParsed = append(cppParsed, induced...)

		cppInfo.attributes.parsedIncludes.put(cppInfo.id, ParsedIncludeSet{parsedIncludesLocal: cppParsed})

		args := swigJNIHead(python3, swigBin, srcVFS, srcRel)

		args = append(args, argOutHeader.any(), hdr.any())
		args = append(args, swigJNIPackageArgs(srcVFS)...)
		args = append(args, swigJNIIncludeArgs(include)...)
		args = append(args, argDashO.any(), cpp.any())

		roots := na.inputList(na.vfsList(swigJNIScriptVFS), na.vfsList(srcVFS))

		roots = appendInputChunks(na, roots, cvBuckets)

		inputs := na.inputList(na.vfsList(swigBin), roots...)

		e.emitReservedNode(NodeSpec{Node: Node{Platform: instance.Platform,
			Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: envVarsVCS}),
			Env:  envVarsVCS, Inputs: inputs, Outputs: na.vfsList(hdr, cpp),
			KV:             &swigJNIKV,
			ForeignDepRefs: na.refList(swigRef),
			Resources:      usesPython3}, input: InputSpec{roots: roots},
		}, swRef)
	}

	pending := e.pendingEmit(pe)

	hdrInfo = e.register(GeneratedFileSpec{
		OutputPath:    hdr,
		ProducerRef:   swRef,
		GeneratorRefs: na.refList(swigRef),
		OutputFlags:   hdrFlags,
		OnUse:         pending,
	})

	cppInfo = e.register(GeneratedFileSpec{
		OutputPath:      cpp,
		ProducerRef:     swRef,
		ProducerMainOut: hdr,
		GeneratorRefs:   na.refList(swigRef),
		OutputFlags:     cppFlags,
		OnUse:           pending,
	})
}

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
