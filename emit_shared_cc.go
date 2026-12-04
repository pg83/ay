package main

import (
	"cmp"
	"path"
	"slices"
	"strings"
)

var envObjectSuffix = internEnv("OBJ_SUF")

type sharedCCCandidate struct {
	index         int
	variantOutput bool
}

func (e *EmitContext) emitPendingCC() {
	// FlatBuffers already binds shared objects through its deferred recipes.
	if m := e.d.confModule; m != nil && len(m.compileSiblings) != 0 && len(e.ccPending) != 0 && e.d.multimodule != tokFbsLibrary {
		e.emitSharedGeneratedCC(m)
	}

	for _, cc := range e.ccPending {
		if cc.out != 0 {
			e.emitCCWith(cc.src, cc.out, cc.inputs, cc.ref)
		}
	}

	e.ccPending = scrub(e.ccPending)
}

func (e *EmitContext) emitSharedGeneratedCC(module *confModule) {
	conf := e.instance.Platform.conf
	excluded := strings.Fields(e.instance.Platform.ifEnv.string(envExcludeSubmodules))
	first := conf.peerVariants(module.owner)[0].sub

	if first == module.sub && (e.d.onlyTags || len(e.d.excludeTags) != 0 || len(excluded) != 0) {
		if !slices.ContainsFunc(module.compileSiblings, func(sibling confCompileSibling) bool {
			return configuredVariantEnabled(e.d, sibling.module, excluded)
		}) {
			return
		}
	}

	var scratch [8]sharedCCCandidate
	candidates := scratch[:0]

	for i := range e.ccPending {
		if output := e.codegen.lookup(e.ccPending[i].src); output != nil &&
			output.OwnerModule == e.instance.Path && output.OwnerSerial == e.serial {
			candidates = append(candidates, sharedCCCandidate{index: i})
		}
	}

	if len(candidates) == 0 {
		return
	}

	slices.SortFunc(candidates, func(a, b sharedCCCandidate) int {
		return cmp.Compare(e.ccPending[a.index].src, e.ccPending[b.index].src)
	})

	common := len(candidates)
	for _, producer := range e.prodPos {
		if !producer.variantOutputs {
			continue
		}

		for _, out := range producer.outs {
			at, _ := e.searchSharedCC(candidates, out)
			for i := at; i < len(candidates) && e.ccPending[candidates[i].index].src == out; i++ {
				if !candidates[i].variantOutput {
					candidates[i].variantOutput = true
					common--
				}
			}
		}
	}

	selection := e.d

	if first != module.sub {
		frame := e.ctx.pushFrame()
		defer e.ctx.popFrame()
		selection = e.collectCompileVariant(frame, conf.module(module.owner, first.string())).d
	}

	// Each output retains the last declaration that actually submits its
	// compile command during multimodule configuration.
	for i := len(module.compileSiblings) - 1; i >= 0; i-- {
		sibling := module.compileSiblings[i]
		if common == 0 && !sibling.sameSourceRules || !configuredVariantEnabled(selection, sibling.module, excluded) {
			continue
		}

		common -= e.emitSharedVariantCC(sibling, candidates)
	}
}

func (e *EmitContext) searchSharedCC(candidates []sharedCCCandidate, src VFS) (int, bool) {
	return slices.BinarySearchFunc(candidates, src, func(candidate sharedCCCandidate, src VFS) int {
		return cmp.Compare(e.ccPending[candidate.index].src, src)
	})
}

func (e *EmitContext) collectCompileVariant(frame *ModuleFrame, variant *confModule) *EmitContext {
	ctx, instance := e.ctx, e.instance

	if shape, ok := multimoduleShapes[variant.owner][variant.sub]; ok {
		instance.Kind, instance.Language, instance.YqlCurrent = shape.kind, shape.language, shape.yqlCurrent
	}

	frame.entry = moduleEntry{instance: instance, dir: e.frame.entry.dir, declaration: e.frame.entry.declaration,
		declared: true, compileVariant: variant}
	env := buildIfEnvInto(&frame.ifEnv, instance)

	macroAudit.muted.Add(1)
	defer macroAudit.muted.Add(-1)

	d := collectModuleInto(ctx, instance, moduleStmts(ctx, instance.Path.relString()), env, func(Warn) {}, &frame.d, nil)

	return newEmitContextIn(frame, ctx, instance, d, nil)
}

// Match the sibling's automatic source outputs to the producers already
// registered for the makefile. An explicit SRCS can also name those outputs.
func (e *EmitContext) configuredSourceAutoOutputs(meta SrcMeta) ([]VFS, bool) {
	conf := e.instance.Platform.conf
	source := e.sourceForEmission(meta).relString()
	name := "_SRC:" + strings.TrimPrefix(path.Ext(source), ".")
	command := conf.program.commands[name]
	if command == nil || command.cmd == "" {
		return nil, false
	}

	var args [12]ANY
	var locals [24]confMacroBinding
	bindings := BumpAllocator[confMacroBinding]{chunk: locals[:]}
	start := len(e.prodVFS)
	module, sourceDir := e.instance.Path.relString(), pathDir(source)
	scope := commandBindings{
		conf: conf, env: Environment{s: &e.frame.ifEnv}, planning: true, discardArgs: true,
		effects: &commandEffects{bindings: &bindings, attribute: func(flags macroFlags, _, value ANY) ANY {
			if flags&modOutput == 0 || flags&(modNoAuto|modTmp) != 0 || value == strEmpty.any() {
				return value
			}
			name := value.string()
			rooted, isRooted := moduleRootedVFS(module, name)
			var rel STR
			switch {
			case flags&modModLocal != 0:
				if isRooted {
					name = rooted.relString()
				}
				rel = interned(cleanRel(joinRel(module+"/_l_", name)))
			case isRooted:
				rel = rooted.rel()
			default:
				dir := module
				switch {
				case flags&modNoRel != 0:
					dir = sourceDir
				case flags&modToBinDir == 0 && sourceDir != module:
					dir = joinRel(module, pathDir(composeSrcDirOutputRel(module, source)))
				}
				if pathIsClean(name) {
					rel = internedPrefixedJoined("", dir, name)
				} else {
					rel = interned(cleanRel(joinRel(dir, name)))
				}
			}
			if rel != 0 && e.codegen.lookup(rel.build()) != nil {
				e.prodVFS = append(e.prodVFS, rel.build())
			}
			return value
		}},
	}
	scope.appendMacroCommand(nil, command, append(append(args[:0], internAny(path.Base(source))), meta.Compile.CFlags...), name)
	return e.prodVFSTake(start), true
}

func (e *EmitContext) emitSharedVariantCC(variant confCompileSibling, candidates []sharedCCCandidate) (commonBound int) {
	frame := e.ctx.pushFrame()
	defer e.ctx.popFrame()

	sibling := e.collectCompileVariant(frame, variant.module)
	d := sibling.d
	if d.moduleStmt == nil || d.discarded {
		return 0
	}

	env := Environment{s: &frame.ifEnv}

	// The consuming module supplies include resolution, toolchain resources and
	// exported variables. The command carries the declaring module's local bindings.
	d.cc = e.d.cc
	defer func() { d.cc = ModuleCompileEnv{} }()

	d.tc = e.d.tc
	sibling.bindCompilerFlagResources(e.peers.ResourceGlobals)
	sibling.initCCWrapper()
	d.cc.CompilerEnv = env
	d.cc.SrcDirs = d.srcDirs
	d.cc.ObjSuf = d.unit.ObjSuf
	if suffix, assigned := env.lookupENV(envObjectSuffix); assigned {
		d.cc.ObjSuf = 0
		if suffix = strings.TrimPrefix(env.expand(suffix), "."); suffix != "" {
			d.cc.ObjSuf = internStr(suffix)
		}
	}
	d.cc.BisonGenExt = d.bisonGenExt.string()

	var local *ModuleCompileEnv

	sibling.deferCC = true
	sibling.archiveInputExts, _ = sibling.instance.Platform.conf.moduleInputExts(variant.module)
	cythonPlans := sibling.planCythonCpp(true)
	positions, sources := sibling.producerPositions(cythonPlans)
	positions = sibling.orderedProducerPositions(positions, cythonPlans)

	consider := func(src VFS, compile CompileSpec) {
		if !src.isBuild() {
			return
		}

		at, ok := e.searchSharedCC(candidates, src)
		if !ok {
			return
		}

		shape := ccInputsForSpec(&d.cc, compile)
		srcRel := trimModulePrefix(src.relString(), e.instance.Path.relString())
		out, _ := composeCCPaths(e.instance, srcRel, src, shape, ccObjectSuffix(e.instance, shape))

		for _, candidate := range candidates[at:] {
			cc := &e.ccPending[candidate.index]
			if cc.src != src {
				break
			}
			if cc.out != out || candidate.variantOutput && !variant.sameSourceRules {
				continue
			}

			if local == nil {
				d.bindLocalCompilerFlags(env)
				scope := d.cc
				local = &scope
				local.StaticAnalyzer = sibling.cppStaticAnalyzer(e.peers.ResourceGlobals)
				var flags compilerFlagBlocks
				flags.bind(e.ctx.na, e.instance.Platform, local)
				local.CCBlocks = CcModuleArgBlocks{compilerFlags: &flags, includes: e.d.cc.CCBlocks.includes}
			}

			in := ccInputsForSpec(local, compile)
			if compile.EnvCFlags != nil {
				override := *local
				override.CFlags = compile.EnvCFlags
				var sourceFlags compilerFlagBlocks
				sourceFlags.bind(e.ctx.na, e.instance.Platform, &override)
				blocks := CcModuleArgBlocks{compilerFlags: &sourceFlags, includes: d.cc.CCBlocks.includes}
				in.CFlags, in.CCBlocks = compile.EnvCFlags, &blocks
			}

			e.composeCCNodeAt(src, out, e.ccSourceIncludes(src, in), e.ctx.host, cc.ref, sibling)
			e.register(GeneratedFileSpec{OutputPath: out, SourcePath: src, ProducerRef: cc.ref, SharedCompile: true})
			cc.out = 0
			if !candidate.variantOutput {
				commonBound++
			}
		}
	}

	var considerAuto func(VFS, CompileSpec)
	considerAuto = func(output VFS, compile CompileSpec) {
		if sibling.archiveInputExts.accepts(output) {
			return
		}
		if srcExtClassOf(output.any()) == srcExtCSource {
			consider(output, compile)

			return
		}

		if !isCodegenProducingSrcID(output.any()) || sibling.codegen.lookup(output) == nil {
			return
		}

		meta := SrcMeta{Source: output.any(), Resolved: ResolvedSource{Path: output, Fixed: true}, Auto: true, Compile: compile}
		outputs, _, auto := sibling.srcPosition(meta)
		for _, generated := range outputs[:auto] {
			if generated != output {
				considerAuto(generated, compile)
			}
		}
	}

	for _, i := range sibling.prodOrder {
		pos := positions[i]
		if pos.kind == prodRunPython || pos.kind == prodRunProgram {
			var outputs runOutputPlan
			if pos.kind == prodRunPython {
				outputs = sibling.pyRunOutputs[pos.index].runOutputPlan
			} else {
				outputs = sibling.prOutputs[pos.index]
			}
			for i, output := range outputs.paths {
				if flags := outputs.flags[i]; flags.queued() && flags&outputNoAuto == 0 {
					considerAuto(output, CompileSpec{})
				}
			}
			continue
		}

		var compile CompileSpec

		if pos.kind == prodSrc {
			meta := sources[pos.index]
			compile = meta.Compile

			if srcExtClassOf(meta.Source) == srcExtCSource {
				consider(sibling.sourceForEmission(meta), compile)
			}
		}
		for _, out := range pos.outs[:pos.autoOutputs] {
			considerAuto(out, compile)
		}
	}

	return commonBound
}
