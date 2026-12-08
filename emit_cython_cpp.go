package main

import (
	"slices"
	"strings"
)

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
		if !slices.Contains(d.cythonAddIncl, dir) {
			include = append(include, dir.any())
		}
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
		node := produced.node

		node.Inputs = na.rootInputList(na.dedupClosure(node.input.tools, closures))
		node.input.text = nil

		pending := e.pendingEmit(func() { e.emitReservedNode(node, cyRef) })

		for _, output := range outputs {
			e.scanner.inheritInducedIncludes(output, nil, sources)
		}

		e.register(GeneratedFileSpec{
			OutputPath:     main,
			BuildInputs:    buildInputs,
			ProducerRef:    cyRef,
			GeneratorRefs:  na.refList(produced.toolRefs...),
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: parsed},
			OnUse:          pending,
		})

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
