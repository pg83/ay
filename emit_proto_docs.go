package main

import (
	"slices"
	"strings"
)

var protoDocsKV = KV{P: pkPD, PC: pcYellow}

func (e *EmitContext) emitDocsProtoSubmodule() *ModuleEmitResult {
	ctx, d, instance := e.ctx, e.d, e.instance
	na := ctx.na

	if d.moduleVariants&(1<<LangDocsProto) == 0 {
		return &ModuleEmitResult{ModuleStmtName: tokProtoLibrary}
	}

	var includes, peers []VFS

	peerDirs := []string{}

	if d.useCommonGoogleAPIs {
		peerDirs = append(peerDirs, "contrib/libs/googleapis-common-protos")
	}

	if d.needGoogleProtoPeerdirs {
		peerDirs = append(peerDirs, protosFromProtocPeer)
	}

	declared := len(peerDirs)

	peerDirs = append(peerDirs, anyStrings(d.peerdirs)...)

	var resourcePeers []string

	for i, peer := range peerDirs {
		if peer == instance.Path.relString() || i >= declared && !e.declaredPeer(source(peer)) {
			continue
		}

		if peerYaMakeExists(ctx.fs, source(peer)) && ctx.moduleName(peer) == tokResourcesLibrary {
			resourcePeers = append(resourcePeers, peer)

			continue
		}

		if !isProtoLibraryPeer(ctx, peer) {
			continue
		}

		res := e.genPeerModule(ModuleInstance{Path: source(peer), Language: LangDocsProto, Kind: KindLib, Platform: instance.Platform})

		// DOCS_PROTO of PROTO_LIBRARY (build/conf/proto.conf) has .INCLUDE_TAG=no: a peer that
		// does not INCLUDE_TAGS it has no such variant, and a PEERDIR of the makefile to it is
		// prohibited by the PEERDIR_TAGS of the module.
		if res == nil || res.excluded {
			if slices.Contains(d.explicitPeers, internStr(peer).any()) {
				e.incompatiblePeer(peer)
			}

			continue
		}

		includes = append(includes, res.ProtoInclude...)
		peers = append(peers, res.DocsClosure...)
	}

	includes = dedup(includes)

	protoIncludes := dedup(d.protoAddInclGlobal, includes)

	e.scriptModuleResources(nil, resourcePeers...)
	d.scanCtx = newModuleScanContext(ctx, instance, d, nil, nil, nil, protoIncludes)

	protocRef, protoc := e.tool(argContribToolsProtoc)
	docRef, docTool := e.tool(argVendorGithubComPseudomutoProtocGenDocCmdProtocGenDoc)
	wrapper := buildScriptsDocsProtoWrapperPy
	template := buildScriptsDocsProtoMarkdownTmpl
	namespace := protoCPPOutRoot(d)

	var generated []VFS

	for _, meta := range d.srcs {
		if srcExtClassOf(meta.Source) != srcExtProto {
			continue
		}

		rel := e.protoSourceRel(meta.Source).string()
		src := source(rel)
		out := build(strings.TrimSuffix(rel, ".proto"), ".md")

		args := []ANY{
			d.tc.Python3, wrapper.any(), strDocsOutput.any(), out.any(),
			strTemplate.any(), template.any(), arg2.any(), protoc.any(),
			internV("-I=./", namespace).any(), internV("-I=$(S)/", namespace).any(), argIB2.any(), argIS3.any(),
		}

		for _, inc := range protoIncludes {
			args = append(args, internV("-I=", inc.string()).any())
		}

		args = append(args, argIB2.any(), argISContribLibsProtobufSrc.any())
		args = append(args, d.protocFlags...)
		args = append(args, internV("--plugin=protoc-gen-doc=", docTool.string()).any(), internStr(rel).any())

		view := e.scanner.walkClosure(src, d.scanCtx, scanDomainProto)
		inputs := view.bucketList()

		ref := e.emitNode(NodeSpec{Node: Node{Platform: instance.Platform,
			Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Cwd: srcRootDirVFS.cwd(), Env: envVarsVCS}),
			Env:  envVarsVCS, Inputs: na.rootInputList(na.vfsList(src, wrapper, template, protoc, docTool), inputs...), Outputs: na.vfsList(out), KV: &protoDocsKV, ForeignDepRefs: na.refList(protocRef, docRef), Resources: usesPython3}, input: InputSpec{roots: na.inputList(na.vfsList(src, wrapper, template), inputs...)},
		})

		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref})
		generated = append(generated, out)
	}

	d.docs = &DocsData{dirs: []string{"__dummy_dir__"}}

	out := build(instance.Path.relString(), "/", realPrjName(instance.Path.relString()), ".docslib")
	ref := e.docsLibrary(out, generated, false)

	return &ModuleEmitResult{
		ARRef: ref, ARPath: ptr(out), LDRef: ref, LDPath: ptr(out),
		ProtoInclude: protoIncludes, DocsClosure: append(peers, out), ModuleStmtName: tokProtoLibrary,
	}
}
