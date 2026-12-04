package main

import (
	"path/filepath"
	"slices"
	"strings"
)

var (
	pbDescriptorImporterDirectives = quotedDirectives(pbDescriptorImporterHeaders)
	pbRuntimeBaseVFS               = source(strings.TrimSuffix(pbRuntimeBase, "/"))
	pbKV                           = KV{P: pkPB, PC: pcYellow}
	cppProtoSpec                   = &ProtoSpec{kv: &pbKV, options: envCppProtoOpts, outputs: envCppProtoOuts}
	protoFileParam                 = internStr("File")
)

var pbDescriptorImporterHeaders = []VFS{
	source(pbRuntimeBase, "google/protobuf/generated_message_bases.h"),
	source(pbRuntimeBase, "google/protobuf/map_entry.h"),
	source(pbRuntimeBase, "google/protobuf/map_entry_lite.h"),
	source(pbRuntimeBase, "google/protobuf/map_field.h"),
	source(pbRuntimeBase, "google/protobuf/map_field_inl.h"),
	source(pbRuntimeBase, "google/protobuf/map_field_lite.h"),
	source(pbRuntimeBase, "google/protobuf/reflection_ops.h"),
}

const (
	pbRuntimeBase      = "contrib/libs/protobuf/src/"
	protoPathCacheSize = 64
	pbIncludesChunk    = 3
)

func protoPbHIncludes(pm *IncludeParserManager, srcRel, outputRoot string, bucket ParsedIncludeBucket, dst []IncludeDirective) []IncludeDirective {
	hcpp := pm.sourceParsedBuckets(source(srcRel), nil).bucket(bucket)

	return protoMappedPbHIncludes(hcpp, outputRoot, dst)
}

func protoMappedPbHIncludes(hcpp []IncludeDirective, outputRoot string, dst []IncludeDirective) []IncludeDirective {
	if len(hcpp) == 0 {
		return dst
	}

	start := len(dst)

	for _, d := range hcpp {
		target := d.target.string()

		if strings.HasPrefix(target, "google/protobuf/") && extIsPbH(target) {
			target = pbRuntimeBase + target
		} else if outputRoot == "" {
			dst = append(dst, d)

			continue
		} else {
			target = protoOutputRel(outputRoot, target)
		}

		dst = append(dst, IncludeDirective{kind: d.kind, target: includeTarget(internStr(target).any())})
	}

	slices.SortFunc(dst[start:], func(a, b IncludeDirective) int { return strings.Compare(a.target.string(), b.target.string()) })

	return dst
}

func protoDirectPbHIncludes(pm *IncludeParserManager, srcRel, outputRoot string, dst []IncludeDirective) []IncludeDirective {
	return protoPbHIncludes(pm, srcRel, outputRoot, parsedIncludesHeader, dst)
}

func protoInducedPbH(pm *IncludeParserManager, local, dst []IncludeDirective) []IncludeDirective {
	start := len(dst)

	for _, d := range local {
		name := d.target.string()
		nameID := d.target.str()

		if nameID == 0 || name == "" || !pathIsClean(name) {
			name = filepath.ToSlash(filepath.Clean(name))
			nameID = internStr(name)
		}

		dst = append(dst, IncludeDirective{kind: d.kind, target: includeTarget(pm.protoParser().inducedHeader(nameID).any())})
	}

	slices.SortFunc(dst[start:], func(a, b IncludeDirective) int { return strings.Compare(a.target.string(), b.target.string()) })

	return dst
}

func protoOutputRel(outputRoot, rel string) string {
	if pathIsClean(outputRoot) && pathIsClean(rel) {
		return internV(outputRoot, "/", rel).string()
	}

	return filepath.ToSlash(filepath.Clean(outputRoot + "/" + rel))
}

type ProtoSpec struct {
	kv         *KV
	options    ENV
	outputs    ENV
	optsTail   []ANY
	toolLDRef  NodeRef
	toolBinary VFS
	genHParsed []IncludeDirective
}

type protoPBCommon struct {
	emit           *EmitContext
	blocks         PbArgBlocks
	tools          []VFS
	toolRefs       []NodeRef
	inputs         []VFS
	localIncludes  []IncludeDirective
	outputIncludes []TypedInclude
}

type protoPBPending struct {
	common   *protoPBCommon
	protoRel STR
	protoSrc VFS
	outputs  []VFS
	spec     *ProtoSpec
	pbRef    NodeRef
	scoped   ScopedCommand
}

func (p *protoPBPending) emitPending() {
	s := *p

	*p = protoPBPending{pbRef: s.pbRef, scoped: s.scoped}

	c := s.common
	scope := c.emit.ctx.visitScoped(&p.scoped)

	if scope == nil {
		scope = c.emit.commandScope()
	}

	c.emit.emitPB(c, s.protoRel, s.protoSrc, c.emit.scanner.walkClosure(s.protoSrc, c.emit.d.scanCtx, scanDomainProto),
		scope.protoIncludeArgs(c.emit.ctx.na), s.spec, s.outputs, s.pbRef)

	p.common = c
	p.scoped.rendered = p
}

func (p *protoPBPending) rebindScope(scope *CommandScope) {
	ctx := p.common.emit.ctx

	ctx.emit.nodes.s[p.pbRef].Cmds[0].CmdArgs[pbIncludesChunk] = scope.protoIncludeArgs(ctx.na)
}

func (e *EmitContext) pbModuleEmission(spec *ProtoSpec) *protoPBCommon {
	idx := 0

	switch spec.options {
	case envCppProtoOpts:
		idx = 1
	case envCppEvOpts:
		idx = 2
	}

	if common := e.pbEmission[idx]; common != nil {
		return common
	}

	ctx, d := e.ctx, e.d
	na := ctx.na
	protocRef, protoc := e.tool(argContribToolsProtoc)
	styleguideRef, styleguide := e.tool(argContribToolsProtocPluginsCppStyleguide)
	var toolScratch [8]VFS
	var refScratch [8]NodeRef
	tools := append(toolScratch[:0], styleguide, protoc)
	refs := append(refScratch[:0], styleguideRef, protocRef)

	common := na.protoPBC.one()
	*common = protoPBCommon{emit: e}
	tail := spec.optsTail

	if spec.toolBinary != 0 {
		tools = append(tools, spec.toolBinary)
		refs = append(refs, spec.toolLDRef)
	}

	env := d.cc.CompilerEnv

	if spec.options != 0 {
		if options := env.string(spec.options); options != "" {
			conf := e.instance.Platform.conf
			bind := commandBindings{
				env: env, conf: conf, legacyCalls: true,
				resolve: func(flags macroFlags, operand ANY) ANY {
					if flags&modTool != 0 {
						ref, binary := e.tool(internArgSTR(operand.relOrSelf()))

						if !slices.Contains(tools, binary) {
							tools = append(tools, binary)
							refs = append(refs, ref)
						}

						return binary.any()
					}

					file := e.resolveModuleSourceVFS(operand, d.srcDirs)
					common.inputs = append(common.inputs, file)

					return file.any()
				},
				effects: &commandEffects{
					attribute: func(flags macroFlags, _, value ANY) ANY {
						if flags&modOutputInclude != 0 && value != strEmpty.any() {
							common.localIncludes = append(common.localIncludes, IncludeDirective{
								kind: includeQuoted, outputInclude: true, target: includeTarget(value),
							})
						}
						return value
					},
					inducedInclude: func(kind STR, value ANY) {
						include := IncludeDirective{kind: includeQuoted, target: includeTarget(value)}
						common.outputIncludes = append(common.outputIncludes, TypedInclude{Type: kind, Include: include})
					},
				},
			}

			var scratch [12]ANY
			tail = na.anyList(bind.appendArgs(scratch[:0], conf.state.structuredTemplate(options))...)
		}
	}

	common.tools = na.vfsList(tools...)
	common.toolRefs = na.refList(dedupRefs(refs)...)
	common.inputs = na.vfsList(common.inputs...)
	// The configured protoc command interpolates PROTO_NAMESPACE as text.
	common.blocks = composePBArgBlocks(ctx.emit.nodeArenas(), d.tc, protoc, styleguide,
		env.string(envProtoNamespace), env.is(envProtocTransitiveHeaders, strNo), d.protocFlags, tail)

	e.commandScope()
	e.pbEmission[idx] = common

	return common
}

type protoOutput struct {
	path  VFS
	flags macroFlags
}

type protoOutputPlan struct {
	templates []protoOutputTemplate
	command   structuredCommand
	ready     bool
}

type protoOutputTemplate struct {
	suffix string
	flags  macroFlags
}

func (s *ConfState) nativeProtoOutputTemplates(value STR) []protoOutputTemplate {
	if outputs, ok := s.protoOutputTemplates[value]; ok {
		return outputs
	}

	outputs := protoTemplatesFromCommand(s.structuredTemplate(value.string()))
	if s.protoOutputTemplates == nil {
		s.protoOutputTemplates = make(map[STR][]protoOutputTemplate)
	}
	s.protoOutputTemplates[value] = outputs

	return outputs
}

func protoTemplatesFromCommand(command structuredCommand) []protoOutputTemplate {
	const supported = modOutput | modNoRel | modHide | modNoAuto | modMain | modSuffix | modCutPath | modCutExt
	const required = modOutput | modNoRel
	var outputs []protoOutputTemplate
	main := -1

	for _, arg := range command {
		if len(arg.terms) != 1 {
			return nil
		}

		ref := arg.terms[0].ref
		if ref == nil || ref.raw || ref.name != protoFileParam.string() || ref.flags&required != required ||
			ref.flags&^supported != 0 || strings.ContainsAny(ref.suffix, "$\\/") {
			return nil
		}

		if ref.flags&modMain != 0 && main < 0 {
			main = len(outputs)
		}
		outputs = append(outputs, protoOutputTemplate{suffix: ref.suffix, flags: ref.flags})
	}

	if main > 0 {
		output := outputs[main]
		copy(outputs[1:main+1], outputs[:main])
		outputs[0] = output
	}

	return outputs
}

func (e *EmitContext) protoOutputs(dst []protoOutput, rel STR, variable ENV) []protoOutput {
	if variable == 0 {
		return append(dst, protoOutput{path: build(rel.string(), ".pb.cc")}, protoOutput{path: build(rel.string(), ".pb.h")})
	}

	index := 0
	if variable == envCppEvOuts {
		index = 1
	}

	conf := e.instance.Platform.conf
	env := Environment{s: &e.frame.ifEnv}
	plan := &e.protoOutputPlans[index]

	if !plan.ready {
		value := env.str(variable)
		plan.templates = conf.state.nativeProtoOutputTemplates(value)
		if plan.templates == nil {
			plan.command = conf.state.structuredTemplate(value.string())
		}
		plan.ready = true
	}

	if plan.templates == nil {
		return append(dst, e.renderProtoOutputs(rel, env, plan)...)
	}

	path := rel.string()
	stem := strings.TrimSuffix(path, filepath.Ext(path))
	for _, template := range plan.templates {
		base := path
		if template.flags&modCutExt != 0 {
			base = stem
		}
		dst = append(dst, protoOutput{path: build(base, template.suffix), flags: template.flags})
	}

	return dst
}

func (e *EmitContext) renderProtoOutputs(rel STR, env Environment, plan *protoOutputPlan) []protoOutput {
	file := [1]ANY{rel.any()}
	local := [1]confMacroBinding{{name: protoFileParam, values: file[:], bound: true}}
	var outputs []protoOutput
	main := -1

	bind := commandBindings{
		env: env, locals: local[:], conf: e.instance.Platform.conf,
		legacyCalls: true, planning: true, discardArgs: true,
		effects: &commandEffects{attribute: func(flags macroFlags, operand, value ANY) ANY {
			name := value.string()
			if flags&modOutput != 0 && flags&modTmp == 0 && name != "" {
				var path VFS
				if operand == file[0] && flags&modNoRel != 0 {
					if slash := strings.LastIndexByte(rel.string(), '/'); slash >= 0 && flags&modCutPath != 0 {
						name = rel.string()[:slash+1] + name
					}
					path = buildClean(name)
				} else {
					path = copyFileOutputVFS(e.instance.Path.relString(), name)
				}

				outputs = append(outputs, protoOutput{path: path, flags: flags})
				if flags&modMain != 0 && main < 0 {
					main = len(outputs) - 1
				}
			}
			return value
		}},
	}

	bind.appendArgs(nil, plan.command)

	if main > 0 {
		output := outputs[main]
		copy(outputs[1:main+1], outputs[:main])
		outputs[0] = output
	}

	return outputs
}

func (e *EmitContext) emitProtoPB(protoVFS VFS, spec *ProtoSpec) []VFS {
	ctx := e.ctx
	na := ctx.na
	common := e.pbModuleEmission(spec)
	protoRel := e.protoSourceRel(protoVFS.any())
	var outputScratch [8]protoOutput
	declared := e.protoOutputs(outputScratch[:0], protoRel, spec.outputs)

	if len(declared) == 0 {
		throwFmt("gen: %s: no outputs in the configured protoc command", protoRel.string())
	}

	outputs := na.vfs.alloc(len(declared))[:len(declared):len(declared)]

	for i, out := range declared {
		outputs[i] = out.path
	}

	na.vfs.commit(len(outputs))

	pbRef := ctx.emit.reserve()
	pending := na.protoPB.one()

	*pending = protoPBPending{
		common:   common,
		protoRel: protoRel, protoSrc: protoVFS,
		spec: spec, pbRef: pbRef, outputs: outputs,
	}

	pbPE := e.pendingEmitter(pending)
	pbH := build(strings.TrimSuffix(protoRel.string(), ".proto"), ".pb.h")
	var parsed ParsedIncludeSet

	if spec.genHParsed == nil {
		var protoParsed []IncludeDirective

		if protoVFS.isBuild() {
			if info := e.codegen.use(protoVFS); info != nil {
				protoParsed = info.parsedIncludes().bucket(parsedIncludesLocal)
			}
		} else {
			protoParsed = ctx.parsers.sourceParsedBuckets(protoVFS, nil).bucket(parsedIncludesLocal)
		}

		directImports := protoInducedPbH(ctx.parsers, protoParsed, e.dirScratch[:0])

		if ext := e.d.cc.PbHCompanionExt; ext != "" {
			directImports = appendPbHCompanions(directImports, directImports, ext)
		}

		e.dirScratch = directImports

		// The proto parser publishes imported headers as h+cpp on the whole action.
		imports := na.dirList(directImports...)
		parsed = ParsedIncludeSet{
			parsedIncludesLocal:  common.localIncludes,
			parsedIncludesHeader: imports,
			parsedIncludesCpp:    imports,
		}
	} else {
		parsed = ParsedIncludeSet{parsedIncludesLocal: spec.genHParsed}
	}

	for _, out := range outputs {
		info := GeneratedFileSpec{
			OutputPath:      out,
			ProducerRef:     pbRef,
			ProducerMainOut: outputs[0],
			GeneratorRefs:   common.toolRefs,
			ParsedIncludes:  parsed,
			OnUse:           pbPE,
			Scoped:          &pending.scoped,
		}

		if out == pbH {
			info.PrimaryInput = protoVFS
		}

		e.register(info)
	}

	e.completeProtoFileInputs(protoVFS, outputs, pbRef, common)

	orderedCC := e.orderedCC[:0]

	for _, out := range declared {
		if out.flags&modNoAuto == 0 && isCCSourceExt(out.path.relString()) {
			orderedCC = append(orderedCC, out.path)
		}
	}

	e.orderedCC = orderedCC[:0]

	return orderedCC
}

func (e *EmitContext) completeProtoFileInputs(input VFS, outputs []VFS, producer NodeRef, common *protoPBCommon) {
	if includes := e.scanner.inheritedInducedIncludes(common.outputIncludes, []VFS{input}); len(includes) != 0 {
		for _, output := range outputs {
			if info := e.codegen.lookup(output); info != nil && info.ProducerRef == producer {
				e.codegen.setInducedIncludes(output, includes)
			}
		}
	}

	e.filePending = append(e.filePending, func() {
		imports := e.scanner.walkClosure(input, e.d.scanCtx, scanDomainProto)
		inherited := e.codegen.generatorRefsFor(imports)
		if len(inherited) == 0 {
			return
		}

		refs := e.ctx.na.uniqueRefs(common.toolRefs, inherited)
		for _, output := range outputs {
			if info := e.codegen.lookup(output); info != nil && info.ProducerRef == producer {
				info.GeneratorRefs = refs
			}
		}
	})
}

func appendPbHCompanions(dst []IncludeDirective, pbhImports []IncludeDirective, ext string) []IncludeDirective {
	for _, dir := range pbhImports {
		base := strings.TrimSuffix(dir.target.string(), ".pb.h")

		dst = append(dst, IncludeDirective{kind: dir.kind, target: includeTarget(internV(base, ext).any())})
	}

	return dst
}

func (e *EmitContext) emitCppProtoFamilySource(meta SrcMeta, spec *ProtoSpec) {
	source := e.sourceForEmission(meta)
	var sources []VFS
	if command := e.configuredProtoCommand(spec); command != 0 {
		sources = e.emitConfiguredProto(source, command)
	} else {
		sources = e.emitProtoPB(source, spec)
	}
	for _, cc := range sources {
		child := meta

		child.Source = cc.any()

		e.enqueueSrc(child)
	}

	e.markProtoPendingAR()
}

var (
	envProtoCommand         = internEnv("_PROTO_CMDLINE")
	envCppProtoCommand      = internEnv("_CPP_PROTO_CMDLINE")
	strProtoCommandIncludes = internStr("_PROTO__INCLUDE")
)

func (e *EmitContext) configuredProtoCommand(spec *ProtoSpec) STR {
	if e.instance.configuredVariant == 0 || spec.options != envCppProtoOpts {
		return 0
	}
	env := e.d.cc.CompilerEnv
	command := env.str(envProtoCommand)
	if command == env.str(envCppProtoCommand) || command == internStr("$_CPP_PROTO_CMDLINE") {
		return 0
	}
	return command
}

func (e *EmitContext) emitConfiguredProto(source VFS, command STR) []VFS {
	ctx, conf := e.ctx, e.instance.Platform.conf
	na := ctx.na
	var includeScratch [12]ANY
	include := append(includeScratch[:0], bldRootDirVFS.any(), srcRootDirVFS.any())
	for _, dir := range e.commandScope().protoInclude {
		include = append(include, dir.any())
	}
	locals := [...]confMacroBinding{
		nativeCommandLocal("SRC", []ANY{source.any()}),
		{name: strProtoCommandIncludes, values: include, bound: true},
	}
	var outputIncludes []IncludeDirective
	var outputScratch [8]protoOutput
	declared := outputScratch[:0]
	main := -1
	bindings := commandBindings{
		env: e.d.cc.CompilerEnv, locals: locals[:], moduleVars: locals[1:], legacyCalls: true,
		effects: &commandEffects{attribute: func(flags macroFlags, operand, value ANY) ANY {
			if flags&modOutput != 0 {
				out := javaProtoOutputPath(e.instance.Path.relString(), flags, operand, value.string())
				if flags&modTmp == 0 {
					if flags&modMain != 0 && main < 0 {
						main = len(declared)
					}
					declared = append(declared, protoOutput{path: out, flags: flags})
				}
				return out.any()
			}
			if flags&modOutputInclude != 0 {
				output := copyFileOutputVFS(e.instance.Path.relString(), value.string())
				outputIncludes = append(outputIncludes, IncludeDirective{kind: includeQuoted, outputInclude: true, target: includeTarget(output.any())})
			}
			return value
		}},
	}
	bound := e.bindNativeCommand(conf.state.structuredTemplate(command.string()), bindings, KV{})
	if len(declared) == 0 {
		throwFmt("gen: %s: no outputs in the configured protoc command", source.relString())
	}
	if main > 0 {
		first := declared[main]
		copy(declared[1:main+1], declared[:main])
		declared[0] = first
	}
	outputs := na.vfs.alloc(len(declared))[:len(declared):len(declared)]
	for i, out := range declared {
		outputs[i] = out.path
	}
	na.vfs.commit(len(outputs))

	ref := ctx.emit.reserve()
	tools := na.vfsList(bound.tools...)
	toolRefs := na.refList(bound.toolRefs...)
	roots := na.rootInputList(bound.inputs)
	commandEnv := bound.commandEnv(na, envVarsVCS)
	pending := e.pendingEmit(func() {
		imports := e.scanner.walkClosure(source, e.d.scanCtx, scanDomainProto)
		inputs := na.inputList(tools, append(roots, imports.bucketList()...)...)
		node := Node{Platform: e.instance.Platform, Env: commandEnv,
			Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(bound.args), Cwd: bound.cwd, Env: commandEnv}),
			KV:   &bound.kv, Extra: nodeExtraKVExts(bound.extra), Outputs: outputs,
			Inputs: inputs, ForeignDepRefs: toolRefs, Resources: na.strs.list(bound.resources...),
		}
		e.emitReservedNode(NodeSpec{Node: node, input: InputSpec{roots: inputs[1:]}}, ref)
	})
	parsed := ParsedIncludeSet{parsedIncludesLocal: na.dirs.list(outputIncludes...)}
	sources := e.orderedCC[:0]
	for _, out := range declared {
		e.register(GeneratedFileSpec{OutputPath: out.path, ProducerRef: ref, ProducerMainOut: outputs[0],
			GeneratorRefs: toolRefs, ParsedIncludes: parsed, OnUse: pending})
		if out.flags&modNoAuto == 0 && isCCSourceExt(out.path.relString()) {
			sources = append(sources, out.path)
		}
	}
	e.orderedCC = sources[:0]
	return sources
}

func (e *EmitContext) markProtoPendingAR() {
	d := e.d

	if d.moduleStmt.Name != tokProtoLibrary || e.protoRes != nil {
		return
	}

	protoLibName := ""

	if len(d.moduleStmt.Args) > 0 {
		protoLibName = d.moduleStmt.Args[0].string()
	}

	e.protoResVal = ProtoSrcsResult{PendingAR: true, ProtoLibName: protoLibName}
	e.protoRes = &e.protoResVal
}

func (e *EmitContext) preparePyProtoLibraryResources() *ObjcopyEmitResult {
	resources := e.objcopyRes

	e.objcopyRes = nil

	if resources == nil || len(resources.Refs) == 0 {
		return nil
	}

	return resources
}

func (e *EmitContext) emitPyProtoLibraryResult(resources *ObjcopyEmitResult) *ProtoSrcsResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	genRefs, genOuts := resources.Refs, resources.Outputs

	var cppSibling *ModuleEmitResult

	if !moduleExcludesTag(d, strCPPProto) && d.optimizePyProtos && !d.ignoreCppProtoSelfPeers {
		cppInstance := instance

		cppInstance.Language = LangCPP

		if cppInstance.Demand != demandNone {
			cppInstance.Demand = demandLinked
		}

		cppSibling = genModule(ctx, cppInstance)
	}

	protoLibName := ""

	if len(d.moduleStmt.Args) > 0 {
		protoLibName = d.moduleStmt.Args[0].string()
	}

	globalBaseName := globalArchiveNameWithPrefixOrName(instance.Platform, instance.Path.relString(), d.unit.ARPrefix, protoLibName)
	gRef := e.emitARGlobalNamedTagged(instance, globalBaseName, d.unit.GlobalARTag, genRefs, genOuts, d.tc, ctx.host, ctx.emit)
	globalPath := buildJoined(instance.Path.relString(), globalBaseName)
	result := &ProtoSrcsResult{GlobalRef: &gRef, GlobalPath: &globalPath}

	if cppSibling != nil && cppSibling.ARPath != nil {
		result.WholeArchiveRefs = append(result.WholeArchiveRefs, cppSibling.ARRef)
		result.WholeArchivePaths = append(result.WholeArchivePaths, *cppSibling.ARPath)
	} else {
		result.WholeArchiveCmdPaths = append(result.WholeArchiveCmdPaths, buildJoined(instance.Path.relString(), e.arName(instance.Path.relString(), "lib", protoLibName)))
	}

	return result
}

func (e *EmitContext) emitPB(
	common *protoPBCommon,
	protoRel STR,
	srcVFS VFS,
	transitiveProtoImports Closure,
	includes []ANY,
	spec *ProtoSpec,
	outputs []VFS,
	id NodeRef,
) {
	instance := e.instance
	na := e.ctx.na
	outsChunk := na.anyChunkVFS(outputs)
	relChunk := na.anyList(protoRel.any())
	blocks := common.blocks
	chunks := na.chunks.alloc(7)[:0]

	chunks = append(chunks, blocks.head, outsChunk, blocks.midHead, includes, blocks.midTail, relChunk)

	if len(blocks.tail) > 0 {
		chunks = append(chunks, blocks.tail)
	}

	na.chunks.commit(len(chunks))

	cmdArgs := ArgChunks(chunks[:len(chunks):len(chunks)])
	env := envVarsVCS

	protocCwd := srcRootDirVFS

	if srcVFS.isBuild() {
		protocCwd = bldRootDirVFS
	}

	transitiveBuckets := transitiveProtoImports.bucketList()
	pbInputChunks := na.inputs.alloc(4 + len(transitiveBuckets))[:0]

	pbInputChunks = append(pbInputChunks, common.tools)

	if srcVFS.isBuild() {
		pbInputChunks = append(pbInputChunks, na.vfsList(pbWrapperVFS), na.vfsList(srcVFS))
	} else {
		pbInputChunks = append(pbInputChunks, na.vfsList(pbWrapperVFS, srcVFS))
	}

	if len(common.inputs) != 0 {
		pbInputChunks = append(pbInputChunks, common.inputs)
	}

	pbInputChunks = append(pbInputChunks, transitiveBuckets...)
	na.inputs.commit(len(pbInputChunks))

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: cmdArgs,
			Cwd: protocCwd.cwd(),
			Env: env}),
		Env: env, Inputs: pbInputChunks, Outputs: outputs,
		KV:             spec.kv,
		ForeignDepRefs: common.toolRefs,
		Resources:      usesPython3}, input: InputSpec{roots: pbInputChunks[1:]},
	}

	e.emitReservedNode(node, id)
}

func protoCPPOutRootID(d *ModuleData) STR {
	if d.protoNamespace == nil {
		return 0
	}

	if ns := d.protoNamespace.textSTR(); ns.cleanPath() {
		if s := ns.string(); s[0] != '/' && s != "." {
			return ns
		}
	}

	if root := protoCPPOutRoot(d); root != "" {
		return internStr(root)
	}

	return 0
}

func protoCPPOutRoot(d *ModuleData) string {
	if d.protoNamespace == nil {
		return ""
	}

	root := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(d.protoNamespace.string())), "/")

	if root == "." {
		return ""
	}

	return root
}

type ProtoSrcsResult struct {
	GlobalRef            *NodeRef
	GlobalPath           *VFS
	WholeArchiveRefs     []NodeRef
	WholeArchivePaths    []VFS
	WholeArchiveCmdPaths []VFS
	PendingAR            bool
	ProtoLibName         string
}

func protoSourceRel(fs *Tree, instance ModuleInstance, d *ModuleData, srcID ANY) STR {
	src := srcID.string()

	if rooted, ok := moduleRootedVFS(instance.Path.relString(), src); ok {
		return rooted.rel()
	}

	srcClean := src != "" && pathIsClean(src)
	resolved := resolvePySrcRelKnown(fs, d.srcDirs, instance.Path, srcID.textSTR(), srcClean)

	if srcClean {
		return resolved
	}

	return internStr(filepath.ToSlash(filepath.Clean(resolved.string())))
}

type protoPathEntry struct {
	src ANY
	rel STR
}

func (e *EmitContext) protoSourceRel(src ANY) STR {
	if v := src.vfs(); v != 0 && v.rel().cleanPath() {
		return v.rel()
	}

	for i := range e.protoPaths {
		if e.protoPaths[i].src == src {
			return e.protoPaths[i].rel
		}
	}

	rel := protoSourceRel(e.ctx.fs, e.instance, e.d, src)
	entry := protoPathEntry{src: src, rel: rel}

	if len(e.protoPaths) < protoPathCacheSize {
		e.protoPaths = append(e.protoPaths, entry)

		return rel
	}

	e.protoPaths[e.protoPathPos] = entry
	e.protoPathPos = (e.protoPathPos + 1) & (protoPathCacheSize - 1)

	return rel
}

type PbArgBlocks struct {
	head    []ANY
	midHead []ANY
	midTail []ANY
	tail    []ANY
}

func composePBArgBlocks(na *NodeArenas, tc ModuleToolchain, protocBinary, cppStyleguideBinary VFS,
	namespace string, liteHeaders bool,
	extraProtocFlags, tail []ANY) PbArgBlocks {
	head := na.anyList(
		tc.Python3,
		pbWrapperVFS.any(),
		argOutputs.any(),
	)

	midHead := na.anyList(
		arg2.any(),
		protocBinary.any(),
		internV("-I=./", namespace).any(),
		internV("-I=$(S)/", namespace).any(),
		argIB2.any(),
		argIS3.any(),
	)

	mid := na.anys.alloc(6 + len(extraProtocFlags))[:0]

	if liteHeaders {
		mid = append(mid,
			argIB2.any(),
			argISContribLibsProtobufSrc.any(),
			internV("--cpp_out=proto_h=true:$(B)/", namespace).any(),
		)
	} else {
		mid = append(mid,
			argIB2.any(),
			argISContribLibsProtobufSrc.any(),
			internV("--cpp_out=:$(B)/", namespace).any(),
		)
	}

	mid = appendAnyLists(mid, extraProtocFlags)

	mid = append(mid,
		internV("--cpp_styleguide_out=:$(B)/", namespace).any(),
		internV("--plugin=protoc-gen-cpp_styleguide=", cppStyleguideBinary.prefix(), cppStyleguideBinary.relString()).any(),
	)

	na.anys.commit(len(mid))

	mid = mid[:len(mid):len(mid)]

	return PbArgBlocks{head: head, midHead: midHead, midTail: mid, tail: tail[:len(tail):len(tail)]}
}
