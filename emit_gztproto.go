package main

import (
	"path/filepath"
	"strings"
)

var gztprotoKV = KV{P: pkGZ, PC: pcYellow}

type GztProtoProducer struct {
	Instance     ModuleInstance
	ProtoInclude []VFS
}

func (e *EmitContext) emitLibraryGztProtoSource(srcRel string, protoInclude []VFS) (NodeRef, string) {
	gztSource := resolveSourceOrGeneratedVFS(e.ctx, e.instance, srcRel, e.d.srcDirs)
	genProto := e.ctx.gztProtoSource(e.instance, gztSource, e.d.scanCtx, protoInclude)

	e.collectScriptOutput(genProto)

	return e.codegen.mustInfo(genProto).ProducerRef, filepath.Base(genProto.relString())
}

func (ctx *GenCtx) gztProtoSource(instance ModuleInstance, gztSource VFS, scanCtx *ScanContext, protoInclude []VFS) VFS {
	genProto := gztProtoOutput(gztSource)
	scanner := ctx.scannerFor(instance)
	reg := scanner.codegen

	if info := reg.lookup(genProto); info != nil {
		if info.gztProto() == nil || info.SourcePath != gztSource || info.OwnerModule != instance.Path || info.gztProto().Instance == instance {
			throwFmt("CodegenRegistry: duplicate producer for %q (existing source=%q, new source=%q)",
				genProto.string(), info.SourcePath.string(), gztSource.string())
		}

		return genProto
	}

	converterRef, converterBin := ctx.toolRef(instance.Platform, argDictGazetteerConverter)
	na := ctx.emit.nodeArenas()
	env := envVarsVCS
	gzRef := ctx.emit.reserve()
	protoIncludeSnap := na.vfsList(protoInclude...)
	producer := &GztProtoProducer{Instance: instance, ProtoInclude: protoIncludeSnap}

	pe := func() {
		imports := scanner.walkClosure(gztSource, scanCtx, scanDomainProto)
		importBuckets := imports.bucketList()
		inputChunks := na.inputs.alloc(2 + len(importBuckets))[:0]

		inputChunks = append(inputChunks, na.vfsList(converterBin), na.vfsList(gztSource))
		inputChunks = append(inputChunks, importBuckets...)
		na.inputs.commit(len(inputChunks))

		node := NodeSpec{Node: Node{Platform: instance.Platform,
			Cmds: na.cmdList(Cmd{
				CmdArgs: na.chunkList(gztCmdArgs(na, converterBin, producer.ProtoInclude, gztSource, genProto)),
				Env:     env,
			}),
			Env: env, Inputs: InputChunks(inputChunks[:len(inputChunks):len(inputChunks)]), Outputs: na.vfsList(genProto),
			KV:             &gztprotoKV,
			ForeignDepRefs: na.refList(converterRef)}, input: InputSpec{roots: InputChunks(inputChunks[1:len(inputChunks):len(inputChunks)])},
		}

		resolver := EmitContext{ctx: ctx, instance: instance, scanner: scanner, codegen: reg, d: &ModuleData{scanCtx: scanCtx}}

		resolver.emitReservedNode(node, gzRef)
	}

	pending := na.pending.one()

	*pending = PendingEmit{fn: pe, publication: ctx.emit.pendingPublication()}

	// The .proto takes the proto INDUCED_DEPS of the converter as includes, and passes the
	// other types on to the commands that read it (TProtoIncludeProcessor,
	// devtools/ymake/include_processors/proto_processor.cpp).
	reg.register(GeneratedFileSpec{
		OutputPath:     genProto,
		GztProto:       producer,
		SourcePath:     gztSource,
		OwnerModule:    instance.Path,
		OwnerChain:     ctx.ownerChain(instance.Path, instance.Platform),
		ProducerRef:    gzRef,
		GeneratorRefs:  na.refList(converterRef),
		ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: gztGeneratedProtoParse(ctx, scanner, gztSource)},
		OnUse:          pending,
	})

	return genProto
}

func gztProtoOutput(input VFS) VFS {
	return build(strings.TrimSuffix(input.relString(), filepath.Ext(input.relString())), ".proto")
}

func (e *EmitContext) gztGenProto(srcRel string) VFS {
	gztSource := resolveSourceOrGeneratedVFS(e.ctx, e.instance, srcRel, e.d.srcDirs)

	return gztProtoOutput(gztSource)
}

func (e *EmitContext) emitLibraryGztProtoCompile(src ANY) {
	_, _, d := e.ctx, e.instance, e.d

	if isPythonProtoModule(d) {
		return
	}

	e.emitLibraryGztProtoSource(src.string(), d.cc.ProtoInclude)
}

func gztCmdArgs(na *NodeArenas, converterBin VFS, protoInclude []VFS, gztSource, genProto VFS) []ANY {
	args := na.anys.alloc(8 + len(protoInclude))[:0]

	args = append(args, converterBin.any())
	args = append(args, internV("-I", pbRuntimeBaseVFS.prefix(), pbRuntimeBaseVFS.relString()).any())

	seen := make(map[string]struct{}, 2+len(protoInclude))

	emitI := func(path string) {
		if _, ok := seen[path]; ok {
			return
		}

		seen[path] = struct{}{}
		args = append(args, internV("-I", path).any())
	}

	emitI(strB.string())
	emitI(strS.string())

	for _, p := range protoInclude {
		emitI(p.string())
	}

	args = append(args, internV("-I", strS.string()).any())
	args = append(args, gztSource.any(), genProto.any())
	na.anys.commit(len(args))

	return args[:len(args):len(args)]
}

func gztGeneratedProtoParse(ctx *GenCtx, scanner *IncludeScanner, gztSource VFS) []IncludeDirective {
	gztLocal := scanner.parsedBucketForInput(gztSource, parsedIncludesLocal, nil)
	local := ctx.na.dirs.alloc(len(gztLocal))[:0]

	for _, dir := range gztLocal {
		t := dir.target.string()

		if extIsGztproto(t) {
			t = strings.TrimSuffix(t, ".gztproto") + ".proto"
		}

		local = append(local, IncludeDirective{kind: dir.kind, target: includeTarget(internStr(t).any())})
	}

	ctx.na.dirs.commit(len(local))

	return local[:len(local):len(local)]
}
