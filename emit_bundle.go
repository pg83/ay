package main

import "path"

var bundleKV = KV{P: pkBN, PC: pcLightCyan}

func (e *EmitContext) emitBundle(b BundleEntry) {
	ctx, instance, d := e.ctx, e.instance, e.d
	reg := e.codegen
	dst := copyFileOutputVFS(instance.Path.relString(), b.Name)

	if reg.lookup(dst) != nil {
		e.collectScriptOutput(dst)

		return
	}

	src, srcRef, resolved := e.resolveBundleSource(b.Target)
	ref := ctx.emit.reserve()

	if b.Output != "" {
		script := buildScriptsBundleOutputPy
		args := ctx.na.anyList(d.tc.Python3, script.any(), argResult.any(), src.any(), argName.any(), internStr(b.Output).any(), strOutput.any(), dst.any())

		e.emitReservedNode(NodeSpec{Node: Node{Platform: instance.Platform, Cmds: ctx.na.cmdList(Cmd{CmdArgs: ctx.na.chunkList(args), Env: envVarsVCS}), Env: envVarsVCS, Inputs: ctx.na.rootInputList(ctx.na.vfsList(src, script)), Outputs: ctx.na.vfsList(dst), DepRefs: ctx.na.refList(srcRef), KV: &bundleKV, Resources: usesPython3}, input: InputSpec{roots: ctx.na.inputList(ctx.na.vfsList(script))}}, ref)
	} else {
		e.emitBundleNode(d.tc.Python3, src, dst, b.Suffix, srcRef, resolved, ref)
	}

	e.register(GeneratedFileSpec{
		OutputPath:    dst,
		ProducerRef:   ref,
		GeneratorRefs: nil,
	})

	// The output of the bundle goes through TModuleBuilder::AddSource as the output of any
	// other action of the module: one with an extension of the module inputs (the .a of
	// BUNDLE_OUTPUT(... RENAME cached.a) in a program) is an input of its link.
	e.addOutputSource(ref, dst, false, false, b.DeclSeq)
}

func (e *EmitContext) resolveBundleSource(target string) (VFS, NodeRef, bool) {
	ctx := e.ctx
	dirError := ctx.reportToolDir(internArg(target))

	if !peerYaMakeExists(ctx.fs, dirKey(target).source()) {
		return 0, 0, false
	}

	// ${result:TARGET} is a directory dep resolved as a tool dep is (TGeneralParser,
	// devtools/ymake/general_parser.cpp), on the platform of the module that takes it.
	if isJavaModuleType(ctx.moduleNameVFS(dirKey(target).source())) {
		res := ctx.javaFinalResult(target, e.instance.Platform)

		return *res.LDPath, res.LDRef, true
	}

	bundleInstance := ctx.rootInstance(target, demandNone)

	bundleInstance.Platform = e.instance.Platform

	if e.instance.Demand != demandNone {
		bundleInstance.Demand = demandLinked
	}

	res := genModule(ctx, bundleInstance)

	if where := makeFileWhere(ctx.whereModule.relString()); dirError == "" {
		switch {
		case res.LDPath != nil && res.FinalTarget:
		case res.LDPath == nil && res.ModuleStmtName == 0:
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: ctx.toolWithoutModules(internStr(target))})
		default:
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "No suitable [[alt1]]TOOL[[rst]] module found in $S/" + target})
		}
	}

	if res.LDPath != nil {
		return *res.LDPath, res.LDRef, true
	}

	return 0, 0, false
}

func (e *EmitContext) emitBundleNode(python3 ANY, src, dst VFS, suffix string, srcRef NodeRef, resolved bool, id NodeRef) {
	ctx, instance := e.ctx, e.instance
	na := ctx.na
	fsTools := copyFsToolsVFS
	cmdArgs := na.anys.alloc(5)[:0]

	cmdArgs = append(cmdArgs, python3, fsTools.any(), argRename.any())

	if resolved {
		cmdArgs = append(cmdArgs, internV(src.prefix(), src.relString(), suffix).any())
	}

	cmdArgs = append(cmdArgs, dst.any())
	na.anys.commit(len(cmdArgs))

	cmdArgs = cmdArgs[:len(cmdArgs):len(cmdArgs)]

	env := envVarsVCS

	var inputHead []VFS
	var depRefs []NodeRef

	if resolved {
		inputHead = na.vfsList(src)
		depRefs = na.refList(srcRef)
	}

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(cmdArgs), Env: env}),
		Env:  env, Inputs: na.rootInputList(inputHead, ctx.scripts[fsTools.rel()]), KV: &bundleKV,
		Outputs:   na.vfsList(dst),
		DepRefs:   depRefs,
		Resources: usesPython3}, input: InputSpec{roots: na.inputList(ctx.scripts[fsTools.rel()])},
	}

	e.emitReservedNode(node, id)
}

func parseBundleEntries(v UnknownStmt) []BundleEntry {
	var entries []BundleEntry

	switch v.Name {
	case tokBundleOutput:
		if len(v.Args) < 2 {
			throwFmt("BUNDLE_OUTPUT expects a target and an output name")
		}

		name := v.Args[1].string()

		if len(v.Args) >= 4 && v.Args[2] == kwRENAME.any() {
			name = v.Args[3].string()
		}

		entries = append(entries, BundleEntry{Target: v.Args[0].string(), Name: name, Output: v.Args[1].string()})
	case tokBundle:

		i := 0

		for i < len(v.Args) {
			target := v.Args[i].string()

			i++

			suffix := ""

			if i+1 < len(v.Args) && v.Args[i] == kwSUFFIX.any() {
				suffix = v.Args[i+1].string()
				i += 2
			}

			name := path.Base(target) + suffix

			if i+1 < len(v.Args) && v.Args[i] == kwNAME.any() {
				name = v.Args[i+1].string()
				i += 2
			}

			entries = append(entries, BundleEntry{Target: target, Name: name, Suffix: suffix})
		}
	}

	return entries
}
