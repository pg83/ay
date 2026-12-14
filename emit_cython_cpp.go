package main

import "strings"

type CythonStmt struct {
	Lint      bool
	Src       string
	Native    *SrcMeta
	Macro     STR
	Args      []ANY
	Applied   bool
	CMode     bool
	Header    bool
	ApiHeader bool
	Seq       int
}

type CythonStmtPlan struct {
	stmt      *CythonStmt
	produced  *ConfProduced
	generated []VFS
	cyRef     NodeRef
	infos     []*GeneratedFileInfo
}

// The command of a Cython source names its tool by the main output of the tool module
// configured for the platform of the command, a tool dependency of the module there; ya
// builds the tool on the host and moves it to that name when the two differ
// (GetToolMapping, devtools/ya/cpp/graph/graph.cpp). ymake processes the tool module when
// its walk of the module reaches the command, at the turn of the object of the generated
// source (TUpdIter, devtools/ymake/add_iter.cpp, over the order of TModuleBuilder::
// RecursiveAddInputs), so the binding waits for that compile.
type cythonToolBinding struct {
	stmt     *CythonStmt
	node     NodeSpec
	closures [][]VFS
	infos    []*GeneratedFileInfo
	bound    bool
}

func (e *EmitContext) bindCythonTool(b *cythonToolBinding) {
	if b.bound {
		return
	}

	b.bound = true

	if e.instance.Platform == e.ctx.host || e.instance.Platform == e.ctx.host.picVariant {
		return
	}

	produced := func() *ConfProduced {
		e.foreignCmdTools = true

		defer func() { e.foreignCmdTools = false }()

		return e.renderCython(b.stmt)
	}()

	na := e.ctx.na
	node := produced.node

	node.Inputs = na.rootInputList(na.dedupClosure(node.input.tools, b.closures))
	node.input.text = nil
	b.node = node

	refs := na.refList(produced.toolRefs...)

	for _, info := range b.infos {
		info.GeneratorRefs = refs
	}
}

func (p *CythonStmtPlan) outputs() []VFS {
	outs := make([]VFS, len(p.produced.outputs))

	for i, output := range p.produced.outputs {
		outs[i] = output.path
	}

	return outs
}

func (e *EmitContext) renderCython(stmt *CythonStmt) *ConfProduced {
	d := e.d
	include := []ANY{bldRootDirVFS.any(), srcRootDirVFS.any()}

	for _, dir := range d.cythonAddIncl {
		include = append(include, dir.any())
	}

	for _, dir := range e.peers.CythonInclude {
		include = append(include, dir.any())
	}

	produced := e.renderConfCall(&ConfCall{macro: stmt.Macro, args: stmt.Args}, confMacroBinding{name: strCythonInclude, values: include, bound: true})

	if len(produced.outputs) == 0 {
		throwFmt("%s: %s has no outputs", e.instance.Path.relString(), stmt.Macro.string())
	}

	return produced
}

func (e *EmitContext) planCythonCpp() []CythonStmtPlan {
	ctx, d := e.ctx, e.d

	if len(d.cythonCpp) == 0 {
		return nil
	}

	plans := make([]CythonStmtPlan, 0, len(d.cythonCpp))

	for _, stmt := range d.cythonCpp {
		produced := e.renderCython(stmt)
		plan := CythonStmtPlan{stmt: stmt, produced: produced, cyRef: ctx.emit.reserve()}
		main := produced.outputs[0].path

		for _, output := range produced.outputs[1:] {
			plan.infos = append(plan.infos, e.register(GeneratedFileSpec{
				OutputPath:      output.path,
				ProducerRef:     plan.cyRef,
				GeneratorRefs:   ctx.na.refList(produced.toolRefs...),
				ProducerMainOut: main,
			}))
		}

		for _, source := range produced.sources {
			if source.isSource() && !ctx.fs.isFileVFS(source) {
				plan.generated = append(plan.generated, source.rel().build())
			}
		}

		plans = append(plans, plan)
	}

	return plans
}

func (e *EmitContext) emitCythonCppPlanned(plans []CythonStmtPlan) {
	ctx, d := e.ctx, e.d
	na := ctx.na
	scanCtx := d.scanCtx

	for i := range plans {
		p := &plans[i]
		stmt := p.stmt
		produced := p.produced

		if len(p.generated) > 0 {
			produced = e.renderCython(stmt)
		}

		cyRef := p.cyRef
		outputs := p.outputs()
		main := outputs[0]

		var closures [][]VFS
		var induced []IncludeDirective
		var sources []VFS

		for _, source := range produced.sources {
			closure := e.scanner.cythonPyxLangClosure(source, scanCtx)

			closures = append(closures, closure)

			for _, input := range closure {
				induced = append(induced, e.scanner.parsedBucketForInput(input, parsedIncludesCpp, nil)...)
			}

			if len(sources) == 0 {
				sources = closure
			}
		}

		parsed := na.dirs.alloc(len(induced))[:0]

		parsed = append(parsed, induced...)

		na.dirs.commit(len(parsed))
		parsed = parsed[:len(parsed):len(parsed)]

		buildInputs := na.dedupClosure(nil, closures)
		binding := &cythonToolBinding{stmt: stmt, node: produced.node, closures: closures}

		binding.node.Inputs = na.rootInputList(na.dedupClosure(binding.node.input.tools, closures))
		binding.node.input.text = nil

		pending := e.pendingEmit(func() { e.emitReservedNode(binding.node, cyRef) })

		inducedDeps := e.commandInducedIncludes(nil, sources)

		info := e.register(GeneratedFileSpec{
			OutputPath:     main,
			BuildInputs:    buildInputs,
			ProducerRef:    cyRef,
			GeneratorRefs:  na.refList(produced.toolRefs...),
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: parsed},
			OnUse:          pending,
		})

		for _, output := range outputs {
			e.codegen.setInducedIncludes(output, inducedDeps)
		}

		binding.infos = append([]*GeneratedFileInfo{info}, p.infos...)

		if e.cythonTools == nil {
			e.cythonTools = map[VFS]*cythonToolBinding{}
		}

		e.cythonTools[main] = binding

		for _, info := range p.infos {
			rare := info.rareFields()

			rare.OnUse = pending
			rare.BuildInputs = buildInputs
		}

		meta := SrcMeta{Prio: stmtPrioDefault}

		if stmt.Native != nil {
			meta = *stmt.Native
		}

		meta.Source = main.any()
		meta.Compile = CompileSpec{}

		if !stmt.CMode {
			meta.Compile.ObjSuf = d.unit.ObjSuf
		}

		e.enqueueSrc(meta)
	}
}

func (scanner *IncludeScanner) cythonPyxLangClosure(src VFS, cfg *ScanContext) []VFS {
	sc := scanner.getFileScanCtx(src, cfg, scanDomainCython, scanner.parsers.registry.defaultParser)

	defer scanner.putScanCtx(sc)

	seen := make(map[VFS]struct{})

	var out []VFS

	var visit func(v VFS)

	visit = func(v VFS) {
		if _, ok := seen[v]; ok {
			return
		}

		seen[v] = struct{}{}
		out = append(out, v)

		children := sc.resolvedChildren(v)

		scanner.reportDiagnostics(children.Diagnostics)

		for _, ch := range children.Paths {
			if isCythonLangFile(ch.relString()) {
				visit(ch)

				continue
			}
		}
	}

	visit(src)

	return out
}

func isCythonLangFile(rel string) bool {
	return strings.HasSuffix(rel, ".pyx") || strings.HasSuffix(rel, ".pxd") || strings.HasSuffix(rel, ".pxi") || strings.HasSuffix(rel, ".py")
}

func cythonOutExt(cMode bool) string {
	if cMode {
		return ".c"
	}

	return ".cpp"
}
