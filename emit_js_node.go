package main

var jsNodeKV = KV{P: pkJS, PC: pcMagenta}

func (e *EmitContext) emitJSReserved(allName string, sources []string, srcVFSs []VFS, closure []VFS, p *Platform, tc ModuleToolchain, scripts ScriptDeps, id NodeRef) VFS {
	instance := e.instance
	na := e.ctx.na
	joinSrcs := buildScriptsGenJoinSrcsPy
	outVFS := copyFileOutputVFS(instance.Path.relString(), allName)
	statsPlatform := instance.Platform

	if p != nil {
		statsPlatform = p
	}

	cmdArgs := na.anys.alloc(5 + len(sources))[:0]

	cmdArgs = append(cmdArgs,
		tc.Python3,
		joinSrcs.any(),
		outVFS.any(),
		argYaStartCommandFile.any(),
	)

	for _, s := range sources {
		cmdArgs = append(cmdArgs, internV(instance.Path.relString(), "/", s).any())
	}

	cmdArgs = append(cmdArgs, argYaEndCommandFile.any())
	na.anys.commit(len(cmdArgs))

	cmdArgs = cmdArgs[:len(cmdArgs):len(cmdArgs)]

	env := envVarsVCS
	inputs := appendInputChunks(na, na.rootInputList(srcVFSs, scripts[joinSrcs.rel()]), na.rootInputList(closure))

	node := NodeSpec{Node: Node{Platform: statsPlatform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(cmdArgs),
			Env: env}),
		Env: env, Inputs: inputs, KV: &jsNodeKV,
		Outputs:   na.vfsList(outVFS),
		Resources: usesPython3}, input: InputSpec{text: srcVFSs},
	}

	e.emitReservedNode(node, id)

	return outVFS
}

func (e *EmitContext) emitJoinSrcsStmt(js *JoinSrcsStmt) {
	ctx, instance, d := e.ctx, e.instance, e.d
	jsSources := anyStrs(js.Sources)
	srcVFSs := ctx.na.vfs.alloc(len(jsSources))[:len(jsSources):len(jsSources)]

	for i, s := range jsSources {
		srcVFSs[i] = resolveSourceVFS(ctx, instance, s, d.srcDirs)
	}

	ctx.na.vfs.commit(len(jsSources))

	jsRef := ctx.emit.reserve()
	tc := d.tc
	outputName := js.OutputName

	pe := func() {
		e.emitJSReserved(outputName, jsSources, srcVFSs, nil, ctx.target, tc, ctx.scripts, jsRef)
	}

	pending := e.pendingEmit(pe)
	joinOutVFS := copyFileOutputVFS(instance.Path.relString(), js.OutputName)

	info := GeneratedFileSpec{
		OutputPath:  joinOutVFS,
		ProducerRef: jsRef,
		OnUse:       pending,
	}

	includes := ctx.na.dirs.alloc(len(jsSources))

	for i, s := range jsSources {
		e.cppStyleSourceResolved(internStr(s).any(), srcVFSs[i])
		includes[i] = IncludeDirective{kind: includeQuoted, target: includeTarget(srcVFSs[i].any())}
	}

	ctx.na.dirs.commit(len(jsSources))
	info.ParsedIncludes = ParsedIncludeSet{parsedIncludesLocal: includes[:len(jsSources):len(jsSources)]}

	registered := e.register(info)

	// The output of JOIN_SRCS goes through TModuleBuilder::AddSource like any other: an input
	// of the module is a member of its archive where the macro stands, a source is compiled.
	if e.moduleInput(outputName) {
		if !e.producersOnly() {
			e.collectObj(registered.ProducerRef, joinOutVFS, SrcMeta{Prio: stmtPrioDefault})
		}

		return
	}

	e.enqueueSrc(SrcMeta{Source: joinOutVFS.any(), Prio: stmtPrioDefault})
}
