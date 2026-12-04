package main

import "strings"

var protoDocsKV = KV{P: pkPD, PC: pcYellow}

func (e *EmitContext) emitDocsProtoSubmodule() *ModuleEmitResult {
	ctx, d, instance := e.ctx, e.d, e.instance

	var includes, peers []VFS
	var closures [][]ResourceDecl

	for _, peer := range d.peerdirs {
		if res := e.resolveDocsPeer(peer); res != nil {
			includes = append(includes, res.ProtoInclude...)
			peers = append(peers, res.DocsClosure...)
			closures = append(closures, res.ResourceGlobalClosure)
		}
	}

	globalIncludes := dedup(d.protoAddInclGlobal, includes)
	globals := e.scriptModuleResources(closures)
	d.scanCtx = newModuleScanContext(ctx, instance, d, nil, nil, nil, dedup(d.protoAddInclGlobal, d.protoAddIncl, includes))
	d.docs = &DocsData{dirs: []string{"__dummy_dir__"}}
	e.emitDeclaredProducers(nil)

	out := e.docsOutput()
	ref := e.docsLibrary(out, dedup(e.outs), false)

	return &ModuleEmitResult{
		ARRef: ref, ARPath: ptr(out), LDRef: ref, LDPath: ptr(out),
		ProtoInclude: globalIncludes, DocsClosure: append(dedup(peers), out), ModuleStmtName: tokProtoLibrary,
		ResourceGlobalClosure: globals,
	}
}

func protoDocsOutput(rel string) VFS {
	return build(strings.TrimSuffix(rel, ".proto"), ".md")
}

func (e *EmitContext) emitProtoDoc(src VFS) {
	d, instance, na := e.d, e.instance, e.ctx.na
	rel := src.relString()
	out := protoDocsOutput(rel)

	if !e.checkActionOutputs("_SRC:proto", []VFS{out}, true) {
		return
	}

	protocRef, protoc := e.tool(argContribToolsProtoc)
	docRef, docTool := e.tool(argVendorGithubComPseudomutoProtocGenDocCmdProtocGenDoc)
	wrapper := buildScriptsDocsProtoWrapperPy
	template := buildScriptsDocsProtoMarkdownTmpl
	namespace := protoCPPOutRoot(d)
	cwd := srcRootDirVFS

	if src.isBuild() {
		e.requireProducedInput("SRCS", "", src)
		cwd = bldRootDirVFS
	}

	args := []ANY{
		d.tc.Python3, wrapper.any(), strDocsOutput.any(), out.any(),
		strTemplate.any(), template.any(), arg2.any(), protoc.any(),
		internV("-I=./", namespace).any(), internV("-I=$(S)/", namespace).any(), argIB2.any(), argIS3.any(),
	}

	for _, inc := range d.scanCtx.protoInclude {
		args = append(args, internV("-I=", inc.string()).any())
	}

	args = append(args, argIB2.any(), argISContribLibsProtobufSrc.any())
	args = append(args, d.protocFlags...)
	args = append(args, internV("--plugin=protoc-gen-doc=", docTool.string()).any(), src.rel().any())

	view := e.scanner.walkClosure(src, d.scanCtx, scanDomainProto)
	inputs := view.bucketList()

	ref := e.emitNode(NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Cwd: cwd.cwd(), Env: envVarsVCS}),
		Env:  envVarsVCS, Inputs: na.rootInputList(na.vfsList(src, wrapper, template, protoc, docTool), inputs...), Outputs: na.vfsList(out), KV: &protoDocsKV, ForeignDepRefs: na.refList(protocRef, docRef), Resources: usesPython3}, input: InputSpec{roots: na.rootInputList(na.vfsList(src, wrapper, template), inputs...)},
	})

	e.registerActionOutput(GeneratedFileSpec{OutputPath: out, ProducerRef: ref})
}
