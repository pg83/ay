package main

import (
	"crypto/md5"
	enchex "encoding/hex"
	"path/filepath"
	"slices"
	"strings"
)

var (
	protosFromProtocPeer = "contrib/libs/protobuf/builtin_proto/protos_from_protoc"
	protoDescKV          = KV{P: pkPD, PC: pcLightCyan}
)

type DescProtoPeer struct {
	SelfProtodesc VFS
	MergeRef      NodeRef
}

type DescPeerSpan struct {
	peers    []DescProtoPeer
	includes []VFS
	globals  []ResourceDecl
}

func realPrjName(moduleDir string) string {
	return strings.TrimSuffix(archiveNameWithPrefix(moduleDir, ""), ".a")
}

func (e *EmitContext) descriptorName() string {
	if len(e.d.moduleStmt.Args) > 0 {
		return e.d.moduleStmt.Args[0].string()
	}

	return realPrjName(e.instance.Path.relString())
}

func moddirHash(moduleDir string) string {
	sum := md5.Sum([]byte(moduleDir))

	return enchex.EncodeToString(sum[:])
}

func isProtoLibraryPeer(ctx *GenCtx, peerPath string) bool {
	if !peerYaMakeExists(ctx.fs, dirKey(peerPath).source()) {
		return false
	}

	for _, s := range moduleStmts(ctx, peerPath) {
		if m, ok := s.(*ModuleStmt); ok {
			return m.Name == tokProtoLibrary
		}
	}

	return false
}

func descPeerClosure(e *EmitContext, peerdirs []ANY, injectBuiltins, commonGoogle bool) DescPeerSpan {
	ctx, instance := e.ctx, e.instance

	var span DescPeerSpan

	seen := make(map[VFS]struct{})
	includesSeen := make(map[VFS]struct{})

	var closures [][]ResourceDecl

	add := func(peers []DescProtoPeer) {
		for _, p := range peers {
			if _, dup := seen[p.SelfProtodesc]; dup {
				continue
			}

			seen[p.SelfProtodesc] = struct{}{}
			span.peers = append(span.peers, p)
		}
	}

	enter := func(peer VFS) {
		if !peerYaMakeExists(ctx.fs, peer) {
			return
		}

		nameDir := peer

		if !peer.rel().cleanPath() {
			nameDir = source(filepath.Clean(peer.relString()))
		}

		name := ctx.moduleNameVFS(nameDir)

		if name != tokProtoLibrary && name != tokResourcesLibrary {
			return
		}

		peerInstance := ModuleInstance{
			Path:     peer,
			Kind:     KindLib,
			Language: LangDescProto,
			Platform: instance.Platform,
		}

		res := e.genPeerModule(peerInstance)

		closures = append(closures, res.ResourceGlobalClosure)

		add(res.DescClosure)

		for _, g := range res.ProtoInclude {
			if _, dup := includesSeen[g]; dup {
				continue
			}

			includesSeen[g] = struct{}{}
			span.includes = append(span.includes, g)
		}
	}

	if commonGoogle {
		enter(contribLibsGoogleapisCommonProtos)
	}

	if injectBuiltins && instance.Path.relString() != protosFromProtocPeer {
		enter(source(protosFromProtocPeer))
	}

	for _, p := range peerdirs {
		if commonGoogle && p == strContribLibsGoogleapisCommonProtos.any() {
			continue
		}

		if e.declaredPeer(p.peerSource()) {
			enter(p.peerSource())
		}
	}

	dedupers.with(func(deduper *DeDuper) {
		span.globals = dedupSharedWith(deduper, ctx.declSlices, closures...)
	})

	return span
}

func descProtoOutputRel(instancePath, srcRel, resolvedRel string) string {
	_ = srcRel

	return instancePath + "/" + composeSrcDirOutputRel(instancePath, resolvedRel) + ".desc"
}

// The descriptors of the .proto and .ev sources of a DESC_PROTO submodule, which the merge of the
// module takes as its inputs (.EXTS=.desc .rawproto of _DESC_PROTO).
type descProtoState struct {
	mid          []ANY
	hash         string
	protocRef    NodeRef
	protocBinary VFS
	seen         map[VFS]bool
	refs         []NodeRef
	descs, raws  []VFS
}

func (e *EmitContext) emitDescProtoSubmodule() *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d

	applyImplicitPeerdirs(ctx, instance, d, Environment{s: &e.frame.ifEnv})

	span := descPeerClosure(e, d.peerdirs, d.needGoogleProtoPeerdirs, d.useCommonGoogleAPIs)
	protoInclude := dedup(d.protoIncludeLocal, span.includes)

	d.scanCtx = newModuleScanContext(ctx, instance, d, dedup(d.addIncl, d.addInclGlobal), nil, nil, protoInclude)

	cppOutRoot := protoNamespaceText(d)
	mid := descProtocIncludes(ctx.na, concat(dedup(d.protoIncludeLocal), span.includes), cppOutRoot)

	e.desc = &descProtoState{
		mid:  ctx.na.anyList(appendAnyLists(mid, d.protocFlags)...),
		hash: moddirHash(instance.Path.relString()),
		seen: map[VFS]bool{},
	}

	// TModuleBuilder (devtools/ymake/module_builder.cpp) runs the statements of the submodule and
	// gives each source to the _SRC macro of its extension (.ALIASES=SRCS=_SRCS_NO_GLOBAL of
	// _DESC_PROTO, build/conf/proto.conf): a .proto or an .ev to $_PROTO_DESC_CMDLINE, which
	// _PROTO_CMDLINE and _EVLOG_CMDLINE name, any other one to its command, whose outputs come
	// back to the submodule by their extensions.
	e.frame.peerCtx = PeerContext{ResourceGlobals: span.globals, ProtoInclude: span.includes}
	e.peers = &e.frame.peerCtx
	d.cc = e.ownCompileEnv(protoInclude)

	e.emit()

	st := e.desc
	producerRefs, descOutputs, rawprotoOutputs := st.refs, st.descs, st.raws

	prj := e.descriptorName()
	selfProtodesc := build(instance.Path.relString(), "/", prj, ".self.protodesc")
	protosrc := build(instance.Path.relString(), "/", prj, ".protosrc")
	mergeRef := e.emitDescProtoMerge(selfProtodesc, protosrc, descOutputs, rawprotoOutputs, producerRefs)
	closure := append(span.peers, DescProtoPeer{SelfProtodesc: selfProtodesc, MergeRef: mergeRef})
	selfPath := selfProtodesc

	// The peers of _DESC_PROTO (build/conf/proto.conf), the builtin descriptors of
	// NEED_GOOGLE_PROTO_PEERDIRS among them, are real peers of the module: they are in
	// the PEERS of a module that peers it.
	peerRefs := make([]NodeRef, len(span.peers))
	peerPaths := make([]VFS, len(span.peers))

	for i, peer := range span.peers {
		peerRefs[i], peerPaths[i] = peer.MergeRef, peer.SelfProtodesc
	}

	return &ModuleEmitResult{
		ARRef:                   mergeRef,
		ARPath:                  &selfPath,
		PeerArchiveClosureRefs:  ctx.na.refList(peerRefs...),
		PeerArchiveClosurePaths: ctx.na.vfsList(peerPaths...),
		DescClosure:             closure,
		ProtoInclude:            dedup(d.protoAddInclGlobal, span.includes),
		ResourceGlobalClosure:   span.globals,
	}
}

// _PROTO_DESC_RAWPROTO_CMD (build/conf/proto.conf) for a .proto or an .ev source of the module:
// its descriptor and its raw source, inputs of the module.
func (e *EmitContext) emitDescProtoSource(meta SrcMeta) {
	instance, d, st := e.instance, e.d, e.desc

	if st.protocBinary == 0 {
		st.protocRef, st.protocBinary = e.tool(argContribToolsProtoc)
	}

	protoVFS := e.sourceForEmission(meta)

	if st.seen[protoVFS] {
		return
	}

	st.seen[protoVFS] = true

	protoRelPath := protoVFS.relString()
	imports := e.scanner.walkClosure(protoVFS, d.scanCtx, scanDomainProto)
	descOut := build(descProtoOutputRel(instance.Path.relString(), meta.Source.string(), protoRelPath))
	rawprotoOut := build(protoRelPath, ".", st.hash, ".rawproto")
	ref := e.emitProtoDescProducer(protoVFS, descOut, rawprotoOut, st.protocRef, st.protocBinary, st.mid, imports)

	st.refs = append(st.refs, ref)
	st.descs = append(st.descs, descOut)
	st.raws = append(st.raws, rawprotoOut)
}

func descProtocIncludes(na *NodeArenas, peerProtoAddIncl []VFS, cppOutRoot string) []ANY {
	out := na.anys.alloc(8 + len(peerProtoAddIncl))[:0]

	out = append(out,
		internV("-I=./", cppOutRoot).any(),
		internV("-I=$(S)/", cppOutRoot).any(),
		argIB2.any(),
		argIS3.any(),
	)

	for _, p := range peerProtoAddIncl {
		out = append(out, internV("-I=", p.prefix(), p.relString()).any())
	}

	out = append(out,
		argIB2.any(),
		argISContribLibsProtobufSrc.any(),
		strIncludeSourceInfo.any(),
	)

	na.anys.commit(len(out))

	return out[:len(out):len(out)]
}

func (e *EmitContext) emitProtoDescProducer(protoVFS VFS,
	descOut, rawprotoOut VFS, protocLDRef NodeRef, protocBinary VFS, mid []ANY, imports Closure) NodeRef {
	na := e.ctx.na

	head := na.anyList(
		wrapccPython3STR.any(),
		descRawprotoWrapperVFS.any(),
		strDescOutput.any(),
		descOut.any(),
		strRawprotoOutput.any(),
		rawprotoOut.any(),
		strProtoFile.any(),
		protoVFS.rel().any(),
		arg2.any(),
		protocBinary.any(),
	)

	cmdArgs := na.chunkList(head, mid)
	env := envVarsVCS
	importBuckets := imports.bucketList()
	inputChunks := na.inputs.alloc(3 + len(importBuckets))[:3+len(importBuckets)]

	inputChunks[0] = na.vfsList(protocBinary)
	inputChunks[1] = na.vfsList(protoVFS)
	inputChunks[2] = na.vfsList(descRawprotoWrapperVFS)
	copy(inputChunks[3:], importBuckets)
	na.inputs.commit(len(inputChunks))

	cwd := srcRootDirVFS

	if protoVFS.isBuild() {
		cwd = bldRootDirVFS
	}

	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: cmdArgs,
			Cwd: cwd.cwd(),
			Env: env}),
		Env: env, Inputs: InputChunks(inputChunks[:len(inputChunks):len(inputChunks)]), KV: &protoDescKV,
		Outputs:        na.vfsList(descOut, rawprotoOut),
		ForeignDepRefs: na.refList(protocLDRef),
		Resources:      usesPython3}, input: InputSpec{roots: InputChunks(inputChunks[1:len(inputChunks):len(inputChunks)])},
	}

	return e.emitNode(node)
}

func (e *EmitContext) emitDescProtoMerge(selfProtodesc, protosrc VFS,
	descOutputs, rawprotoOutputs []VFS, producerRefs []NodeRef) NodeRef {
	ctx := e.ctx
	na := ctx.na
	env := envVarsVCS
	merge := na.anys.alloc(3 + len(descOutputs))[:0]

	merge = append(merge, wrapccPython3STR.any(), mergeFilesVFS.any(), selfProtodesc.any())

	for _, d := range descOutputs {
		merge = append(merge, d.any())
	}

	na.anys.commit(len(merge))

	merge = merge[:len(merge):len(merge)]

	collect := na.anys.alloc(4 + len(rawprotoOutputs))[:0]

	collect = append(collect, wrapccPython3STR.any(), collectRawprotoVFS.any(), strOutput.any(), protosrc.any())

	for _, r := range rawprotoOutputs {
		collect = append(collect, r.rel().any())
	}

	na.anys.commit(len(collect))

	collect = collect[:len(collect):len(collect)]

	buildInputs := na.vfs.alloc(len(descOutputs) + len(rawprotoOutputs))
	ni := copy(buildInputs, descOutputs)

	ni += copy(buildInputs[ni:], rawprotoOutputs)
	na.vfs.commit(ni)

	buildInputs = buildInputs[:ni:ni]

	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(
			Cmd{CmdArgs: na.chunkList(merge), Env: env},
			Cmd{CmdArgs: na.chunkList(collect), Cwd: bldRootDirVFS.cwd(), Env: env},
		),
		Env: env, Inputs: na.rootInputList(buildInputs, ctx.scripts[mergeFilesVFS.rel()], ctx.scripts[collectRawprotoVFS.rel()]), KV: &protoDescKV,
		Outputs:   na.vfsList(selfProtodesc, protosrc),
		DepRefs:   na.noderefs.list(producerRefs...),
		Resources: usesPython3},
	}

	return e.emitNode(node)
}

func (e *EmitContext) emitProtoDescriptions() *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	peerdirs := d.peerdirs

	if instance.Language == LangProtoDescriptions {
		peerdirs = append(slices.Clip(peerdirs), instance.Path.rel().any())
	}

	closure := descPeerClosure(e, peerdirs, false, false).peers
	na := ctx.emit.nodeArenas()
	env := envVarsVCS
	prj := e.descriptorName()
	protodesc := build(instance.Path.relString(), "/", prj, ".protodesc")
	tar := build(instance.Path.relString(), "/", prj, ".tar")
	merge := na.anys.alloc(3 + len(closure))[:0]

	merge = append(merge, wrapccPython3STR.any(), mergeFilesVFS.any(), protodesc.any())

	for _, p := range closure {
		merge = append(merge, p.SelfProtodesc.any())
	}

	na.anys.commit(len(merge))

	merge = merge[:len(merge):len(merge)]

	collect := na.anys.alloc(4 + len(closure))[:0]

	collect = append(collect, wrapccPython3STR.any(), mergeProtosrcVFS.any(), strOutput.any(), tar.any())

	for _, p := range closure {
		collect = append(collect, p.SelfProtodesc.rel().any())
	}

	na.anys.commit(len(collect))

	collect = collect[:len(collect):len(collect)]

	sbomRef, sbomPath := (*NodeRef)(nil), (*VFS)(nil)

	if sbomActive(ctx, instance) {
		sbomRef, sbomPath = pythonToolchainSbomComponent(ctx, instance.Platform)
	}

	inputs := na.vfs.alloc(len(closure) + 1)[:0]
	deps := na.noderefs.alloc(len(closure) + 1)[:0]

	for _, p := range closure {
		inputs = append(inputs, p.SelfProtodesc)
		deps = append(deps, p.MergeRef)
	}

	if sbomRef != nil {
		inputs = append(inputs, *sbomPath)
		deps = append(deps, *sbomRef)
	}

	na.vfs.commit(len(inputs))
	na.noderefs.commit(len(deps))

	inputs = inputs[:len(inputs):len(inputs)]
	deps = deps[:len(deps):len(deps)]

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(
			Cmd{CmdArgs: na.chunkList(merge), Env: env},
			Cmd{CmdArgs: na.chunkList(collect), Cwd: bldRootDirVFS.cwd(), Env: env},
		),
		Env: env, Inputs: na.rootInputList(inputs, ctx.scripts[mergeFilesVFS.rel()], ctx.scripts[mergeProtosrcVFS.rel()]), KV: &protoDescKV,
		Outputs:   na.vfsList(protodesc, tar),
		DepRefs:   deps,
		Resources: usesPython3},
	}

	mergeRef := e.emitNode(node)
	primary := protodesc

	return &ModuleEmitResult{
		ARRef:       mergeRef,
		ARPath:      &primary,
		LDRef:       mergeRef,
		LDPath:      &primary,
		DescClosure: closure,
	}
}
