package main

import (
	"path/filepath"
	"slices"
	"strings"
)

var (
	protobufRuntimeDirectives                         = quotedDirectives(protobufRuntimeHeaders)
	pbDescriptorImporterDirectives                    = quotedDirectives(pbDescriptorImporterHeaders)
	pbRuntimeBaseVFS                                  = source(strings.TrimSuffix(pbRuntimeBase, "/"))
	pbKV                                              = KV{P: pkPB, PC: pcYellow}
	cppProtoSpec                                      = &ProtoSpec{kv: &pbKV, modulePlugins: true}
	strContribLibsProtobufSrcGoogleProtobufPortDefInc = internV(pbRuntimeBase, "google/protobuf/port_def.inc")
)

var protobufRuntimeHeaders = []VFS{
	source(pbRuntimeBase, "google/protobuf/arena.h"),
	source(pbRuntimeBase, "google/protobuf/arenastring.h"),
	source(pbRuntimeBase, "google/protobuf/extension_set.h"),
	source(pbRuntimeBase, "google/protobuf/generated_message_reflection.h"),
	source(pbRuntimeBase, "google/protobuf/generated_message_util.h"),
	source(pbRuntimeBase, "google/protobuf/io/coded_stream.h"),
	source(pbRuntimeBase, "google/protobuf/message.h"),
	source(pbRuntimeBase, "google/protobuf/metadata_lite.h"),
	source(pbRuntimeBase, "google/protobuf/port_def.inc"),
	source(pbRuntimeBase, "google/protobuf/port_undef.inc"),
	source(pbRuntimeBase, "google/protobuf/repeated_field.h"),
	source(pbRuntimeBase, "google/protobuf/unknown_field_set.h"),
}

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

func protoPluginHeaderOutput(out VFS) bool {
	switch filepath.Ext(out.relString()) {
	case ".h", ".hh", ".hpp", ".cuh", ".H", ".hxx", ".xh", ".ipp", ".ixx":
		return true
	}

	return false
}

func protoPluginImportedIncludes(na *NodeArenas, out VFS, imports []IncludeDirective) ParsedIncludeSet {
	if protoPluginHeaderOutput(out) {
		return ParsedIncludeSet{parsedIncludesLocal: na.dirList(imports...)}
	}

	switch filepath.Ext(out.relString()) {
	case ".cpp", ".cc", ".cxx", ".c", ".C", ".auxcpp":
		return ParsedIncludeSet{parsedIncludesLocal: na.dirList(imports...)}
	}

	return ParsedIncludeSet{}
}

func protoOutputRel(outputRoot, rel string) string {
	if pathIsClean(outputRoot) && pathIsClean(rel) {
		return internV(outputRoot, "/", rel).string()
	}

	return filepath.ToSlash(filepath.Clean(outputRoot + "/" + rel))
}

func protoTransitiveHeadersEnabled(d *ModuleData) bool {
	if d.setVars.has(strProtocTransitiveHeaders) {
		return d.setVars.get(strProtocTransitiveHeaders) != strNo
	}

	if d.defaultVars != nil {
		if v, ok := d.defaultVars[strProtocTransitiveHeaders]; ok {
			return v != strNo
		}
	}

	return true
}

type ProtoSpec struct {
	kv            *KV
	modulePlugins bool
	eventPlugins  bool
	ccFirstOuts   bool
	optsTail      []ANY
	toolLDRef     NodeRef
	toolBinary    VFS
	genRefs       []NodeRef
	genHParsed    []IncludeDirective
	genCCExtras   []IncludeDirective
}

type ProtoPBConfig struct {
	grpc       bool
	cppOutRoot string
}

type PbModuleEmission struct {
	protocLDRef           NodeRef
	cppStyleguideLDRef    NodeRef
	grpcCppLDRef          NodeRef
	protocBinary          VFS
	cppStyleguideBinary   VFS
	grpcCppBinary         VFS
	liteHeaders           bool
	grpcOutputIndex       int
	grpcOutputsBeforeBase bool
	grpcGmock             bool
	extraPlugins          []ResolvedCPPProtoPlugin
	pbGenRefs             []NodeRef
	grpcHRefs             []NodeRef
	blocks                PbArgBlocks
	pendingCommon         *protoPBCommon
}

type protoPBCommon struct {
	emit                *EmitContext
	cppStyleguideLDRef  NodeRef
	protocLDRef         NodeRef
	grpcCppLDRef        NodeRef
	cppStyleguideBinary VFS
	protocBinary        VFS
	grpcCppBinary       VFS
	grpc                bool
	extraPlugins        []ResolvedCPPProtoPlugin
	blocks              PbArgBlocks
}

type protoPBPending struct {
	common   *protoPBCommon
	protoRel STR
	protoSrc VFS
	outputs  []VFS
	spec     *ProtoSpec
	opts     *ProtoOpts
	pbRef    NodeRef
	scoped   ScopedCommand
}

type CppProtoOpt struct {
	text    STR
	plugins int
}

type ProtoOpts struct {
	args    []ANY
	inputs  []VFS
	tools   []VFS
	refs    []NodeRef
	induced []TypedInclude
}

func (e *EmitContext) renderProtoOpts(protoVFS VFS) *ProtoOpts {
	ctx, d := e.ctx, e.d

	if len(d.cppProtoOpts) == 0 {
		return nil
	}

	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings = arena
		ev.locals, ev.auto = nil, false

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, strCppProtoOpts)

	file := [1]ANY{protoVFS.any()}

	ev.auto = true
	ev.locals = []confMacroBinding{{name: strFile2, values: file[:], bound: true}}

	for _, opt := range d.cppProtoOpts {
		ev.render(ctx.cmdFragment(opt.text).script)
	}

	opts := &ProtoOpts{induced: append([]TypedInclude(nil), ev.induced...)}

	for i, cmd := range ev.cmds {
		for _, chunk := range cmd.CmdArgs {
			if len(chunk) > 0 && d.cppProtoOpts[min(i, len(d.cppProtoOpts)-1)].plugins < len(d.cppProtoPlugins) {
				throwFmt("%s: CPP_PROTO_OPTS arguments before a later proto plugin are not supported", e.instance.Path.relString())
			}

			opts.args = append(opts.args, chunk...)
		}
	}

	if len(ev.outputs) > 0 || len(ev.includes) > 0 {
		throwFmt("%s: outputs and output includes in CPP_PROTO_OPTS are not supported", e.instance.Path.relString())
	}

	for _, input := range ev.inputs {
		opts.inputs = append(opts.inputs, input.path)
	}

	for _, tool := range ev.tools {
		opts.tools = append(opts.tools, tool.binary)
		opts.refs = append(opts.refs, tool.ref)
	}

	return opts
}

func (p *protoPBPending) emitPending() {
	s := *p

	*p = protoPBPending{pbRef: s.pbRef, scoped: s.scoped}

	c := s.common
	scope := c.emit.ctx.visitScoped(&p.scoped)

	if scope == nil {
		scope = c.emit.commandScope()
	}

	c.emit.emitPB(
		s.protoRel, s.protoSrc, c.cppStyleguideLDRef, c.protocLDRef,
		c.grpcCppLDRef, c.cppStyleguideBinary, c.protocBinary, c.grpcCppBinary,
		c.grpc, c.extraPlugins, c.emit.scanner.walkClosure(s.protoSrc, c.emit.d.scanCtx, scanDomainProto),
		c.blocks, scope.protoIncludeArgs(c.emit.ctx.na), s.spec, s.opts, s.outputs, s.pbRef,
	)

	p.common = c
	p.scoped.rendered = p
}

func (p *protoPBPending) rebindScope(scope *CommandScope) {
	ctx := p.common.emit.ctx

	ctx.emit.nodes.s[p.pbRef].Cmds[0].CmdArgs[pbIncludesChunk] = scope.protoIncludeArgs(ctx.na)
}

func (e *EmitContext) pbModuleEmission(cfg ProtoPBConfig, spec *ProtoSpec) *PbModuleEmission {
	idx := 0

	if spec.modulePlugins {
		idx = 1
	} else if spec.eventPlugins {
		idx = 2
	}

	if e.pbEmissionOk[idx] {
		return &e.pbEmission[idx]
	}

	e.pbEmissionOk[idx] = true

	pe := &e.pbEmission[idx]
	ctx, d := e.ctx, e.d
	headerEpilogue := d.moduleStmt.Name == tokProtoLibrary && !d.moduleStmt.Schema && e.instance.Platform.ProtoHeaderEpilogue

	*pe = PbModuleEmission{
		liteHeaders:           !protoTransitiveHeadersEnabled(d),
		grpcCppBinary:         pbGrpcCppVFS,
		grpcOutputIndex:       d.grpcOutputIndex,
		grpcOutputsBeforeBase: d.grpcOutputsBeforeBase || headerEpilogue,
		grpcGmock:             d.grpcGmock,
	}

	pe.protocLDRef, pe.protocBinary = e.tool(argContribToolsProtoc)
	pe.cppStyleguideLDRef, pe.cppStyleguideBinary = e.tool(argContribToolsProtocPluginsCppStyleguide)

	if cfg.grpc {
		pe.grpcCppLDRef, pe.grpcCppBinary = e.tool(argContribToolsProtocPluginsGrpcCpp)
	}

	if spec.modulePlugins || spec.eventPlugins {
		pe.extraPlugins = make([]ResolvedCPPProtoPlugin, 0, len(d.cppProtoPlugins))

		for _, plugin := range d.cppProtoPlugins {
			if spec.eventPlugins && !plugin.ApplyToEvents {
				continue
			}

			ldRef, binary := e.tool(internArg(plugin.ToolPath))

			plugin.OutputsBeforeBase = plugin.OutputsBeforeBase || headerEpilogue

			pe.extraPlugins = append(pe.extraPlugins, ResolvedCPPProtoPlugin{
				Spec:   plugin,
				LDRef:  ldRef,
				Binary: binary,
			})
		}
	}

	na := ctx.na
	refs := na.noderefs.alloc(3 + len(pe.extraPlugins))[:0]

	refs = append(refs, pe.protocLDRef, pe.cppStyleguideLDRef)

	if cfg.grpc {
		refs = append(refs, pe.grpcCppLDRef)
	}

	for _, p := range pe.extraPlugins {
		if len(p.Spec.OutputSuffixes) == 0 && p.LDRef != 0 {
			refs = append(refs, p.LDRef)
		}
	}

	for _, p := range pe.extraPlugins {
		if len(p.Spec.OutputSuffixes) == 0 || p.LDRef == 0 {
			continue
		}

		tool, ok := ctx.moduleByRef.get(p.LDRef)

		if ok && len(tool.InducedDeps.bucket(parsedIncludesCpp)) != 0 {
			refs = append(refs, p.LDRef)
		}
	}

	for _, p := range pe.extraPlugins {
		if len(p.Spec.OutputSuffixes) == 0 || p.LDRef == 0 {
			continue
		}

		tool, ok := ctx.moduleByRef.get(p.LDRef)

		if !ok || len(tool.InducedDeps.bucket(parsedIncludesCpp)) == 0 {
			refs = append(refs, p.LDRef)
		}
	}

	na.noderefs.commit(len(refs))
	pe.pbGenRefs = refs[:len(refs):len(refs)]

	if cfg.grpc {
		pe.grpcHRefs = na.refList(pe.grpcCppLDRef)
	}

	pe.blocks = composePBArgBlocks(ctx.emit.nodeArenas(), d.tc, pe.protocBinary, pe.cppStyleguideBinary, pe.grpcCppBinary,
		cfg.grpc, pe.grpcOutputIndex, pe.grpcGmock, cfg.cppOutRoot, pe.liteHeaders,
		d.protocFlags, pe.extraPlugins)

	e.commandScope()

	pe.pendingCommon = na.protoPBC.one()
	*pe.pendingCommon = protoPBCommon{
		emit:               e,
		cppStyleguideLDRef: pe.cppStyleguideLDRef, protocLDRef: pe.protocLDRef, grpcCppLDRef: pe.grpcCppLDRef,
		cppStyleguideBinary: pe.cppStyleguideBinary, protocBinary: pe.protocBinary, grpcCppBinary: pe.grpcCppBinary,
		grpc:         cfg.grpc,
		extraPlugins: pe.extraPlugins, blocks: pe.blocks,
	}

	return pe
}

func (e *EmitContext) emitProtoPB(protoVFS VFS, cfg ProtoPBConfig, pe *PbModuleEmission, spec *ProtoSpec) []VFS {
	ctx, d := e.ctx, e.d
	na := ctx.na
	protoRel := e.protoSourceRel(protoVFS.any())
	protoRelPath := protoRel.string()
	generatedProto := protoVFS.isBuild()

	var genProtoParsed []IncludeDirective

	if generatedProto {
		if info := e.codegen.use(protoVFS); info != nil {
			genProtoParsed = info.parsedIncludes().bucket(parsedIncludesLocal)
		}
	}

	pbRef := ctx.emit.reserve()
	pending := na.protoPB.one()

	*pending = protoPBPending{
		common:   pe.pendingCommon,
		protoRel: protoRel, protoSrc: protoVFS,
		spec: spec, pbRef: pbRef, opts: e.renderProtoOpts(protoVFS),
	}

	pbPE := e.pendingEmitter(pending)
	protoBase := strings.TrimSuffix(protoRelPath, ".proto")
	pbH := build(protoBase, ".pb.h")
	pbCC := build(protoBase, ".pb.cc")
	pbDepsH := build(protoBase, ".deps.pb.h")
	grpcPbH := build(protoBase, ".grpc.pb.h")
	grpcPbCC := build(protoBase, ".grpc.pb.cc")
	needsGRPCParsed := cfg.grpc

	if !needsGRPCParsed {
		for _, plugin := range d.cppProtoPlugins {
			for _, suffix := range plugin.OutputSuffixes {
				if suffix == ".grpc.pb.h" || suffix == ".grpc.pb.cc" {
					needsGRPCParsed = true

					break
				}
			}

			if needsGRPCParsed {
				break
			}
		}
	}

	if spec.ccFirstOuts {
		pending.outputs = na.vfsList(pbCC, pbH)
	} else {
		pending.outputs = assembleProtoCmdOutputs(na, protoBase, pbH, pbCC, pbDepsH, grpcPbCC, grpcPbH, pe, cfg.grpc)
	}

	protoParsed := genProtoParsed

	if !generatedProto {
		protoParsed = ctx.parsers.sourceParsedBuckets(protoVFS, nil).bucket(parsedIncludesLocal)
	}

	directImports := protoInducedPbH(ctx.parsers, protoParsed, e.dirScratch[:0])

	e.dirScratch = directImports

	if spec.genHParsed != nil {
		genRefs := spec.genRefs

		if len(pe.extraPlugins) != 0 {
			genRefs = na.noderefs.alloc(len(spec.genRefs) + len(pe.extraPlugins))[:0]
			genRefs = append(genRefs, spec.genRefs...)

			for _, plugin := range pe.extraPlugins {
				genRefs = append(genRefs, plugin.LDRef)
			}

			na.noderefs.commit(len(genRefs))
			genRefs = genRefs[:len(genRefs):len(genRefs)]
		}

		e.register(GeneratedFileSpec{
			OutputPath:     pbH,
			PrimaryInput:   protoVFS,
			ProducerRef:    pbRef,
			GeneratorRefs:  genRefs,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: spec.genHParsed},
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})

		ccParsed := na.dirs.alloc(len(spec.genHParsed) + len(spec.genCCExtras))
		cn := copy(ccParsed, spec.genHParsed)

		cn += copy(ccParsed[cn:], spec.genCCExtras)
		na.dirs.commit(cn)
		ccParsed = ccParsed[:cn:cn]

		e.register(GeneratedFileSpec{
			OutputPath:     pbCC,
			ProducerRef:    pbRef,
			GeneratorRefs:  genRefs,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: ccParsed},
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})

		if pending.opts != nil && len(pending.opts.induced) > 0 {
			for _, output := range pending.outputs {
				e.scanner.inheritInducedIncludes(output, pending.opts.induced, nil)
			}
		}

		e.codegen.setMainOut(pbRef, pending.outputs)
		e.completeProtoFileInputs(protoVFS, pending.outputs)

		return e.protoCCOutputs(pending.outputs)
	}

	pbHImports := directImports

	if ext := e.d.cc.PbHCompanionExt; ext != "" {
		grown := appendPbHCompanions(directImports, directImports, ext)

		pbHImports = grown
		directImports = grown[:len(directImports):len(directImports)]
		e.dirScratch = grown
	}

	pbHCompile := na.dirList(append(append([]IncludeDirective{}, pbHImports...), pbDescriptorImporterDirectives...)...)
	pbCCRefCount := len(pe.pbGenRefs)

	for _, plugin := range pe.extraPlugins {
		if len(plugin.Spec.OutputSuffixes) == 0 || plugin.LDRef == 0 {
			continue
		}

		tool, ok := ctx.moduleByRef.get(plugin.LDRef)

		if !ok || len(tool.InducedDeps.bucket(parsedIncludesCpp)) == 0 {
			pbCCRefCount--
		}
	}

	pbGenRefs := pe.pbGenRefs
	pbCCRefs := pe.pbGenRefs[:pbCCRefCount:pbCCRefCount]

	e.register(GeneratedFileSpec{
		OutputPath:    pbH,
		PrimaryInput:  protoVFS,
		ProducerRef:   pbRef,
		GeneratorRefs: pbGenRefs,
		ParsedIncludes: ParsedIncludeSet{
			parsedIncludesHeader: pbHCompile[:len(pbHImports):len(pbHImports)],
			parsedIncludesCpp:    pbHCompile,
		},
		OnUse:  pbPE,
		Scoped: &pending.scoped,
	})

	for pluginIdx, plugin := range d.cppProtoPlugins {
		if !plugin.isYaff() || len(plugin.OutputSuffixes) != 2 {
			continue
		}

		var pluginRefs []NodeRef

		if ref := pe.extraPlugins[pluginIdx].LDRef; ref != 0 {
			pluginRefs = na.refList(ref)
		}

		yaffH := build(protoBase, plugin.OutputSuffixes[0])
		yaffCC := build(protoBase, plugin.OutputSuffixes[1])
		yaffParsed := ParsedIncludeSet{parsedIncludesLocal: na.dirList(IncludeDirective{kind: includeQuoted, target: includeTarget(pbH.rel().any())})}

		e.register(GeneratedFileSpec{
			OutputPath:     yaffH,
			ProducerRef:    pbRef,
			GeneratorRefs:  pluginRefs,
			ParsedIncludes: yaffParsed,
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})

		e.register(GeneratedFileSpec{
			OutputPath:     yaffCC,
			ProducerRef:    pbRef,
			GeneratorRefs:  pbGenRefs,
			ParsedIncludes: yaffParsed,
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})
	}

	if pe.liteHeaders {
		depsParsed := na.dirs.alloc(1 + len(directImports))[:0]

		depsParsed = append(depsParsed, IncludeDirective{kind: includeQuoted, target: includeTarget(pbH.rel().any())})
		depsParsed = append(depsParsed, directImports...)
		na.dirs.commit(len(depsParsed))
		depsParsed = depsParsed[:len(depsParsed):len(depsParsed)]

		e.register(GeneratedFileSpec{
			OutputPath:     pbDepsH,
			ProducerRef:    pbRef,
			GeneratorRefs:  pbGenRefs,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: depsParsed},
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})
	}

	pbCCParsed := pbHCompile

	e.register(GeneratedFileSpec{
		OutputPath:     pbCC,
		ProducerRef:    pbRef,
		GeneratorRefs:  pbCCRefs,
		ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: pbCCParsed},
		OnUse:          pbPE,
		Scoped:         &pending.scoped,
	})

	var grpcCCParsed, grpcHParsed []IncludeDirective

	if needsGRPCParsed {
		grpcCCParsed = pbCCParsed

		grpcHParsed = na.dirs.alloc(2 + len(directImports))[:0]
		grpcHParsed = append(grpcHParsed, IncludeDirective{kind: includeQuoted, target: includeTarget(pbH.rel().any())})
		grpcHParsed = append(grpcHParsed, directImports...)
		grpcHParsed = append(grpcHParsed, IncludeDirective{kind: includeQuoted, target: includeTarget(strContribLibsProtobufSrcGoogleProtobufPortDefInc.any())})
		na.dirs.commit(len(grpcHParsed))
		grpcHParsed = grpcHParsed[:len(grpcHParsed):len(grpcHParsed)]
	}

	for _, plugin := range pe.extraPlugins {
		if plugin.Spec.isYaff() || len(plugin.Spec.OutputSuffixes) == 0 {
			continue
		}

		var pluginRefs []NodeRef

		if plugin.LDRef != 0 {
			pluginRefs = na.refList(plugin.LDRef)
		}

		for _, suffix := range plugin.Spec.OutputSuffixes {
			out := build(protoBase, suffix)
			parsed := protoPluginImportedIncludes(na, out, directImports)
			outputRefs := pluginRefs

			if protoPluginHeaderOutput(out) {
				outputRefs = pbGenRefs
			}

			switch out {
			case grpcPbCC:
				parsed = ParsedIncludeSet{parsedIncludesLocal: grpcCCParsed}
				outputRefs = pbCCRefs
			case grpcPbH:
				parsed = ParsedIncludeSet{parsedIncludesLocal: grpcHParsed}
			}

			e.register(GeneratedFileSpec{
				OutputPath:     out,
				ProducerRef:    pbRef,
				GeneratorRefs:  outputRefs,
				ParsedIncludes: parsed,
				OnUse:          pbPE,
				Scoped:         &pending.scoped,
			})
		}
	}

	if cfg.grpc {
		e.register(GeneratedFileSpec{
			OutputPath:     grpcPbCC,
			ProducerRef:    pbRef,
			GeneratorRefs:  pbCCRefs,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: grpcCCParsed},
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})

		e.register(GeneratedFileSpec{
			OutputPath:     grpcPbH,
			ProducerRef:    pbRef,
			GeneratorRefs:  pe.grpcHRefs,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: grpcHParsed},
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})

		// The mock header of GRPC_WITH_GMOCK, written by the grpc_cpp plugin, whose
		// INDUCED_DEPS reach it through the generator.
		if pe.grpcGmock {
			e.register(GeneratedFileSpec{
				OutputPath:    grpcMockH(protoBase),
				ProducerRef:   pbRef,
				GeneratorRefs: pe.grpcHRefs,
				OnUse:         pbPE,
				Scoped:        &pending.scoped,
			})
		}
	}

	if pending.opts != nil && len(pending.opts.induced) > 0 {
		for _, output := range pending.outputs {
			e.scanner.inheritInducedIncludes(output, pending.opts.induced, nil)
		}
	}

	e.codegen.setMainOut(pbRef, pending.outputs)
	e.completeProtoFileInputs(protoVFS, pending.outputs)

	return e.protoCCOutputs(pending.outputs)
}

func (e *EmitContext) completeProtoFileInputs(input VFS, outputs []VFS) {
	for _, output := range outputs {
		e.scanner.inheritInducedIncludes(output, nil, []VFS{input})
	}

	e.filePending = append(e.filePending, func() {
		imports := e.scanner.walkClosure(input, e.d.scanCtx, scanDomainProto)
		inherited := e.codegen.generatorRefsFor(imports)

		for _, output := range outputs {
			if info := e.codegen.lookup(output); info != nil {
				info.GeneratorRefs = e.ctx.na.uniqueRefs(info.GeneratorRefs, inherited)
			}
		}
	})
}

func (e *EmitContext) protoCCOutputs(outputs []VFS) []VFS {
	orderedCC := e.orderedCC[:0]

	for _, out := range outputs {
		if isCCSourceExt(out.relString()) {
			orderedCC = append(orderedCC, out)
		}
	}

	e.orderedCC = orderedCC[:0]

	return orderedCC
}

func (e *EmitContext) cppProtoPB(src VFS, spec *ProtoSpec) []VFS {
	d := e.d

	cfg := ProtoPBConfig{
		cppOutRoot: protoNamespaceText(d),
		grpc:       d.grpc && spec.modulePlugins,
	}

	pe := e.pbModuleEmission(cfg, spec)

	return e.emitProtoPB(src, cfg, pe, spec)
}

func appendPbHCompanions(dst []IncludeDirective, pbhImports []IncludeDirective, ext string) []IncludeDirective {
	for _, dir := range pbhImports {
		base := strings.TrimSuffix(dir.target.string(), ".pb.h")

		dst = append(dst, IncludeDirective{kind: dir.kind, target: includeTarget(internV(base, ext).any())})
	}

	return dst
}

func (e *EmitContext) emitCppProtoFamilySource(meta SrcMeta, spec *ProtoSpec) {
	for _, cc := range e.cppProtoPB(e.sourceForEmission(meta), spec) {
		child := meta

		child.Source = cc.any()

		e.enqueueSrc(child)
	}

	e.markProtoPendingAR()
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
	gRef := e.emitARGlobalNamedTagged(instance, globalBaseName, d.unit.GlobalARTag, genRefs, genOuts, e.arPluginRecipe(true), d.tc, ctx.host, ctx.emit)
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

type ResolvedCPPProtoPlugin struct {
	Spec   CppProtoPlugin
	LDRef  NodeRef
	Binary VFS
}

func (e *EmitContext) emitPB(
	protoRel STR,
	srcVFS VFS,
	cppStyleguideLDRef NodeRef,
	protocLDRef NodeRef,
	grpcCppLDRef NodeRef,
	cppStyleguideBinary VFS,
	protocBinary VFS,
	grpcCppBinary VFS,
	grpc bool,
	extraPlugins []ResolvedCPPProtoPlugin,
	transitiveProtoImports Closure,
	blocks PbArgBlocks,
	includes []ANY,
	spec *ProtoSpec,
	opts *ProtoOpts,
	outputs []VFS,
	id NodeRef,
) {
	instance := e.instance
	na := e.ctx.na
	outsChunk := na.anyChunkVFS(outputs)
	relChunk := na.anyList(protoRel.any())
	chunks := na.chunks.alloc(9)[:0]

	chunks = append(chunks, blocks.head, outsChunk, blocks.midHead, includes, blocks.midTail, relChunk)

	if len(spec.optsTail) > 0 {
		chunks = append(chunks, spec.optsTail)
	}

	if len(blocks.tail) > 0 {
		chunks = append(chunks, blocks.tail)
	}

	if opts != nil && len(opts.args) > 0 {
		chunks = append(chunks, opts.args)
	}

	na.chunks.commit(len(chunks))

	cmdArgs := ArgChunks(chunks[:len(chunks):len(chunks)])
	env := envVarsVCS
	extra := 0

	if opts != nil {
		extra = len(opts.tools) + len(opts.inputs)
	}

	inputs := na.vfs.alloc(5 + len(extraPlugins) + extra)[:0]

	inputs = append(inputs, cppStyleguideBinary)

	if grpc {
		inputs = append(inputs, grpcCppBinary)
	}

	inputs = append(inputs, protocBinary)

	if spec.toolBinary != 0 {
		inputs = append(inputs, spec.toolBinary)
	}

	for _, plugin := range extraPlugins {
		inputs = append(inputs, plugin.Binary)
	}

	if opts != nil {
		inputs = append(inputs, opts.tools...)
	}

	toolEnd := len(inputs)

	inputs = append(inputs, pbWrapperVFS)
	inputs = append(inputs, srcVFS)

	if opts != nil {
		inputs = append(inputs, opts.inputs...)
	}

	na.vfs.commit(len(inputs))

	inputs = inputs[:len(inputs):len(inputs)]

	foreignDepRefs := na.noderefs.alloc(4 + len(extraPlugins) + extra)[:0]

	for _, r := range [3]NodeRef{cppStyleguideLDRef, grpcCppLDRef, protocLDRef} {
		if r != 0 {
			foreignDepRefs = append(foreignDepRefs, r)
		}
	}

	if spec.toolLDRef != 0 {
		foreignDepRefs = append(foreignDepRefs, spec.toolLDRef)
	}

	for _, plugin := range extraPlugins {
		if plugin.LDRef != 0 {
			foreignDepRefs = append(foreignDepRefs, plugin.LDRef)
		}
	}

	if opts != nil {
		foreignDepRefs = append(foreignDepRefs, opts.refs...)
	}

	foreignDepRefs = dedupRefs(foreignDepRefs)
	na.noderefs.commit(len(foreignDepRefs))

	foreignDepRefs = foreignDepRefs[:len(foreignDepRefs):len(foreignDepRefs)]

	protocCwd := srcRootDirVFS

	if srcVFS.isBuild() {
		protocCwd = bldRootDirVFS
	}

	transitiveBuckets := transitiveProtoImports.bucketList()
	pbInputChunks := na.inputs.alloc(4 + len(transitiveBuckets))[:0]

	pbInputChunks = append(pbInputChunks, inputs[:toolEnd:toolEnd])

	if srcVFS.isBuild() {
		pbInputChunks = append(pbInputChunks, inputs[toolEnd:toolEnd+1:toolEnd+1], inputs[toolEnd+1:])
	} else {
		pbInputChunks = append(pbInputChunks, inputs[toolEnd:])
	}

	pbInputChunks = append(pbInputChunks, transitiveBuckets...)
	na.inputs.commit(len(pbInputChunks))

	node := NodeSpec{Node: Node{Platform: instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: cmdArgs,
			Cwd: protocCwd.cwd(),
			Env: env}),
		Env: env, Inputs: pbInputChunks, Outputs: outputs,
		KV:             spec.kv,
		ForeignDepRefs: foreignDepRefs,
		Resources:      usesPython3}, input: InputSpec{roots: pbInputChunks[1:]},
	}

	e.emitReservedNode(node, id)
}

func assembleProtoCmdOutputs(na *NodeArenas, protoBase string, pbH, pbCC, pbDepsH, grpcPbCC, grpcPbH VFS, pe *PbModuleEmission, grpc bool) []VFS {
	bound := 6

	for _, plugin := range pe.extraPlugins {
		bound += len(plugin.Spec.OutputSuffixes)
	}

	outputs := na.vfs.alloc(bound)[:0]

	outputs = append(outputs, pbH)

	appendPlugins := func(beforeBase bool) {
		for i := 0; i <= len(pe.extraPlugins); i++ {
			if grpc && i == pe.grpcOutputIndex && pe.grpcOutputsBeforeBase == beforeBase {
				outputs = append(outputs, grpcPbCC, grpcPbH)

				if pe.grpcGmock {
					outputs = append(outputs, grpcMockH(protoBase))
				}
			}

			if i == len(pe.extraPlugins) || pe.extraPlugins[i].Spec.OutputsBeforeBase != beforeBase {
				continue
			}

			for _, suffix := range pe.extraPlugins[i].Spec.OutputSuffixes {
				outputs = append(outputs, build(protoBase, suffix))
			}
		}
	}

	appendPlugins(true)
	outputs = append(outputs, pbCC)

	if pe.liteHeaders {
		outputs = append(outputs, pbDepsH)
	}

	appendPlugins(false)

	na.vfs.commit(len(outputs))

	return outputs[:len(outputs):len(outputs)]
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

// $PROTO_NAMESPACE reaches the protoc command as it was written (build/conf/proto.conf
// composes -I=./$PROTO_NAMESPACE and --cpp_out=...:$ARCADIA_BUILD_ROOT/$PROTO_NAMESPACE
// textually), so a namespace of "." keeps its dot in those arguments.
func protoNamespaceText(d *ModuleData) string {
	if d.protoNamespace == nil {
		return ""
	}

	return d.protoNamespace.textSTR().string()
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

func composePBArgBlocks(na *NodeArenas, tc ModuleToolchain, protocBinary, cppStyleguideBinary, grpcCppBinary VFS,
	grpc bool, grpcIndex int, grpcGmock bool, cppOutRoot string, liteHeaders bool,
	extraProtocFlags []ANY, extraPlugins []ResolvedCPPProtoPlugin) PbArgBlocks {
	head := na.anyList(
		tc.Python3,
		pbWrapperVFS.any(),
		argOutputs.any(),
	)

	includeRoot := ""

	if cppOutRoot != "" {
		includeRoot = cppOutRoot
	}

	midHead := na.anyList(
		arg2.any(),
		protocBinary.any(),
		internV("-I=./", includeRoot).any(),
		internV("-I=$(S)/", includeRoot).any(),
		argIB2.any(),
		argIS3.any(),
	)

	mid := na.anys.alloc(6 + len(extraProtocFlags))[:0]

	if liteHeaders {
		mid = append(mid,
			argIB2.any(),
			argISContribLibsProtobufSrc.any(),
			internV("--cpp_out=proto_h=true:$(B)/", cppOutRoot).any(),
		)
	} else {
		mid = append(mid,
			argIB2.any(),
			argISContribLibsProtobufSrc.any(),
			internV("--cpp_out=:$(B)/", cppOutRoot).any(),
		)
	}

	mid = appendAnyLists(mid, extraProtocFlags)

	mid = append(mid,
		internV("--cpp_styleguide_out=:$(B)/", cppOutRoot).any(),
		internV("--plugin=protoc-gen-cpp_styleguide=", cppStyleguideBinary.prefix(), cppStyleguideBinary.relString()).any(),
	)

	na.anys.commit(len(mid))

	mid = mid[:len(mid):len(mid)]

	tailBound := 3

	for _, plugin := range extraPlugins {
		tailBound += 2 + strings.Count(plugin.Spec.ExtraOutFlag, ",") + 1
	}

	tail := na.anys.alloc(tailBound)[:0]

	// CPP_PROTO_PLUGIN2(grpc_cpp ...) of GRPC() appends to CPP_PROTO_OPTS where the makefile
	// calls it, among the other plugins, with the EXTRA_OUT_FLAG of GRPC_WITH_GMOCK.
	appendGrpc := func() {
		tail = append(tail,
			internV("--plugin=protoc-gen-grpc_cpp=", grpcCppBinary.prefix(), grpcCppBinary.relString()).any(),
			internV("--grpc_cpp_out=$(B)/", cppOutRoot).any(),
		)

		if grpcGmock {
			tail = append(tail, strGrpcCppOptMock.any())
		}
	}

	for i, plugin := range extraPlugins {
		if grpc && i == grpcIndex {
			appendGrpc()
		}

		tail = append(tail,
			internV("--plugin=protoc-gen-", plugin.Spec.Name, "=", plugin.Binary.prefix(), plugin.Binary.relString()).any(),
			internV("--", plugin.Spec.Name, "_out=$(B)/", cppOutRoot).any(),
		)

		for _, piece := range strings.Split(plugin.Spec.ExtraOutFlag, ",") {
			if piece == "" {
				continue
			}

			tail = append(tail, internV("--", plugin.Spec.Name, "_opt=", piece).any())
		}
	}

	if grpc && grpcIndex >= len(extraPlugins) {
		appendGrpc()
	}

	na.anys.commit(len(tail))

	return PbArgBlocks{head: head, midHead: midHead, midTail: mid, tail: tail[:len(tail):len(tail)]}
}

// _ADD_CPP_PROTO_OUT(_mock$_GRPC_SUF_H) of GRPC_WITH_GMOCK (build/conf/proto.conf).
func grpcMockH(protoBase string) VFS {
	return build(protoBase, "_mock.grpc.pb.h")
}
