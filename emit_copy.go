package main

func copyFileParsedIncludes(na *NodeArenas, srcVFS, moduleDir VFS, entry CopyFileEntry, includeSource bool) []IncludeDirective {
	out := na.dirs.alloc(1 + len(entry.OutputIncludes))[:0]

	if includeSource {
		out = append(out, IncludeDirective{kind: includeQuoted, target: includeTarget(srcVFS.rel().any())})
	}

	for _, include := range entry.OutputIncludes {
		out = append(out, IncludeDirective{
			kind:   includeQuoted,
			target: includeTarget(internStr(copyFileIncludeTarget(moduleDir.relString(), include)).any()),
		})
	}

	na.dirs.commit(len(out))

	return out[:len(out):len(out)]
}

type CopyEmitState struct {
	srcVFS VFS
	dstVFS VFS
	ref    NodeRef
}

func (e *EmitContext) emitCopyFileStmt(entry CopyFileEntry) {
	if !entry.WithContext && e.skipDirectoryInput("COPY_FILE", "$L/TEXT/", []VFS{entry.Resolved.withGeneratedDirs(e.codegen, entry.Src, e.d.srcDirs)}) {
		return
	}

	if !e.submitOutput(copyFileOutputVFS(e.instance.Path.relString(), entry.Dst)) {
		return
	}

	st, info := e.registerCopyFile(entry)
	demanded := !e.producersOnly()
	input := e.moduleInput(entry.Dst)

	if demanded && input {
		e.collectObj(st.ref, st.dstVFS, SrcMeta{Prio: stmtPrioDefault})
	}

	// TModuleBuilder::AddSource (devtools/ymake/module_builder.cpp): a file the module takes
	// as an input by its .EXTS is an input and nothing more; only a macro call (SRC) runs
	// the command of its extension on it.
	if entry.Auto && !input && isSourceEligibleForCopyAuto(st.dstVFS.relString()) {
		e.enqueueSrc(SrcMeta{Source: st.dstVFS.any(), Prio: stmtPrioDefault, Auto: true})
	}

	pe := func() {
		e.emitCopyFileNodeSnap(entry, st)
	}

	if info != nil {
		info.rareFields().OnUse = e.pendingEmit(pe)
	}
}

func (e *EmitContext) registerCopyFile(entry CopyFileEntry) (CopyEmitState, *GeneratedFileInfo) {
	ctx, instance := e.ctx, e.instance
	reg := e.codegen
	resolved := entry.Resolved
	srcVFS := resolved.withGeneratedDirs(reg, entry.Src, e.d.srcDirs)

	if _, rooted := moduleRootedVFS(instance.Path.relString(), entry.Src); !rooted && srcVFS.isSource() {
		candidate := srcVFS.rel().build()

		if reg.lookup(candidate) == nil {
			candidate = buildClean(entry.Src)
		}

		if reg.lookup(candidate) != nil && !resolved.Existing {
			srcVFS = candidate
		}
	}

	dstVFS := copyFileOutputVFS(instance.Path.relString(), entry.Dst)

	if existing := reg.lookup(dstVFS); existing != nil && existing.SourcePath == srcVFS {
		e.collectScriptOutput(dstVFS)

		return CopyEmitState{srcVFS: srcVFS, dstVFS: dstVFS, ref: existing.ProducerRef}, nil
	}

	if srcVFS != dstVFS {
		e.requireProducedInput("COPY_FILE src", entry.Src, srcVFS)
	}

	// The copy includes its source (${hide;from_input;output_include} of _COPY_FILE_IMPL,
	// build/ymake.core.conf), but an include edge passes the included inputs on from a
	// source file only (IsIncludeFileDep, devtools/ymake/compact_graph/query.h): from the
	// output of a module (TJSONVisitor::PrepareLeaving, devtools/ymake/json_visitor.cpp)
	// a node that builds from the copy takes the output and the included deps of the
	// module, and not the templates the module builds from.
	moduleSource := entry.WithContext && e.isModuleOutput(srcVFS)
	parsed := copyFileParsedIncludes(ctx.na, srcVFS, instance.Path, entry, entry.WithContext && !moduleSource)
	ref := ctx.emit.reserve()

	if existing := reg.lookup(dstVFS); existing != nil {
		existing.attributes.parsedIncludes.put(existing.id, ParsedIncludeSet{parsedIncludesLocal: parsed})
	} else {
		e.collectCPPStyleInputs(srcVFS)

		info := GeneratedFileSpec{
			OutputPath:     dstVFS,
			SourcePath:     srcVFS,
			ProducerRef:    ref,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: parsed},
		}

		if moduleSource {
			info.IncludedBuildInputs = ctx.na.vfsList(append([]VFS{srcVFS}, reg.lookup(srcVFS).includedBuildInputs()...)...)
		} else if entry.WithContext {
			info.IncludedInputs = &IncludedInputPlan{Roots: ctx.na.vfsList(srcVFS)}
		}

		if srcIsTemplate(srcVFS) {
			if srcVFS.isSource() && !entry.WithContext {
				reg.forwardTextTemplates(dstVFS, ctx.na.vfsList(srcVFS))
			} else {
				info.ClosureLeaves = ctx.na.vfsList(srcVFS)
			}
		}

		return CopyEmitState{srcVFS: srcVFS, dstVFS: dstVFS, ref: ref}, e.register(info)
	}

	return CopyEmitState{srcVFS: srcVFS, dstVFS: dstVFS, ref: ref}, nil
}

func (e *EmitContext) emitCopyFileNodeSnap(entry CopyFileEntry, st CopyEmitState) {
	ctx := e.ctx

	var closure []VFS

	if entry.WithContext {
		closure = e.scanner.walkClosureWithDefaultParser(st.srcVFS, e.d.scanCtx, scanDomainCC, nil).collect(ctx.na, func(VFS) bool { return true })
	}

	closure = append(closure, e.copyLoopSources(st.dstVFS)...)

	node := composeCPNode(e.instance, st.srcVFS, st.dstVFS, closure, e.d.tc, ctx.scripts, ctx.na)

	if entry.WithContext {
		node.input.text = node.input.text[1:]
	}

	e.emitReservedNode(node, st.ref)
}

func (e *EmitContext) copyLoopSources(dst VFS) []VFS {
	e.inputClosure(dst)

	return e.codegen.mustInfo(dst).inputLoopSources()
}

func (e *EmitContext) skipDirectoryInput(macro, link string, inputs []VFS) bool {
	for _, v := range inputs {
		if !v.isSource() || e.ctx.fs.isFileVFSAny(v) {
			continue
		}

		if present, isDir := e.ctx.fs.existsID(srcRootRel, v.rel()); present && isDir {
			dir := e.instance.Path.relString()
			where := makeFileWhere(dir)

			e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "$S/" + dir + ": skip processing macro " + macro + " due to unallowed input."})
			e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "input dependency in " + macro + " " + link + ymakeVFS(v) + " points to a directory and cannot be processed. Please provide a file path instead."})

			return true
		}
	}

	return false
}

// The main output of a module (setModuleOutput) is a module node, not a source file.
func (e *EmitContext) isModuleOutput(path VFS) bool {
	info := e.codegen.lookup(path)

	return info != nil && info.ProducerRef != 0 && e.ctx.emit.modules.has(uint32(info.ProducerRef))
}
