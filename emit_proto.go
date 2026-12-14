package main

import (
	"path/filepath"
	"slices"
	"strings"
)

var (
	protobufRuntimeDirectives      = quotedDirectives(protobufRuntimeHeaders)
	pbDescriptorImporterDirectives = quotedDirectives(pbDescriptorImporterHeaders)
	pbRuntimeBaseVFS               = source(strings.TrimSuffix(pbRuntimeBase, "/"))
	pbKV                           = KV{P: pkPB, PC: pcYellow}
	cppProtoSpec                   = &ProtoSpec{kv: &pbKV, modulePlugins: true, opts: strCppProtoOpts, outs: strCppProtoOuts}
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
	// The variable the command ends with: $CPP_PROTO_OPTS of _CPP_PROTO_CMD, $CPP_EV_OPTS of
	// _CPP_EVLOG_CMD (build/conf/proto.conf).
	opts STR
	// The variable that names the outputs of the command after --outputs: $CPP_PROTO_OUTS of
	// CPP_PROTO_CMDLINE, $CPP_EV_OUTS of CPP_EV_CMDLINE (_BASE_UNIT, build/ymake.core.conf).
	outs        STR
	optsTail    []ANY
	toolLDRef   NodeRef
	toolBinary  VFS
	genRefs     []NodeRef
	genHParsed  []IncludeDirective
	genCCExtras []IncludeDirective
}

type ProtoPBConfig struct {
	grpc       bool
	cppOutRoot string
}

type PbModuleEmission struct {
	protocLDRef         NodeRef
	cppStyleguideLDRef  NodeRef
	protocBinary        VFS
	cppStyleguideBinary VFS
	liteHeaders         bool
	grpcGmock           bool
	extraPlugins        []ResolvedCPPProtoPlugin
	pbGenRefs           []NodeRef
	blocks              PbArgBlocks
	pendingCommon       *protoPBCommon
}

type protoPBCommon struct {
	emit                *EmitContext
	cppStyleguideLDRef  NodeRef
	protocLDRef         NodeRef
	cppStyleguideBinary VFS
	protocBinary        VFS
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

type ProtoOpts struct {
	args    []ANY
	inputs  []VFS
	tools   []VFS
	refs    []NodeRef
	induced []TypedInclude
}

// The tail of the command, the variable that its macro names, evaluated from the
// variables of the module: the plugin macros (CPP_PROTO_PLUGIN0, CPP_EV_PROTO_PLUGIN of
// build/conf/proto.conf) append their protoc arguments to it as their statements are read,
// in the order of the makefile, with the arguments the makefile appends itself.
func (e *EmitContext) renderProtoOpts(protoVFS VFS, name STR) *ProtoOpts {
	ctx := e.ctx

	if name == 0 {
		return nil
	}

	vars := Environment{s: e.cmdVars()}

	if text := vars.string(internEnvSTR(name)); strings.TrimSpace(text) == "" {
		return nil
	}

	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.locals, ev.auto = nil, false

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, name)

	file := [1]ANY{protoVFS.any()}

	ev.auto = true
	ev.locals = []confMacroBinding{{name: strFile2, values: file[:], bound: true}}

	ev.render(ctx.cmdFragment(internV("$", name.string())).script)

	opts := &ProtoOpts{induced: append([]TypedInclude(nil), ev.induced...)}

	for _, cmd := range ev.cmds {
		for _, chunk := range cmd.CmdArgs {
			opts.args = append(opts.args, chunk...)
		}
	}

	if len(ev.outputs) > 0 {
		throwFmt("%s: outputs in %s are not supported", e.instance.Path.relString(), name.string())
	}

	// The output includes of a command are its induced dependencies of type "*", which every
	// output applies whatever its include processor (TAddDepContext::InduceDeps ->
	// ApplyOutputIncludes, devtools/ymake/add_node_context.cpp).
	for _, include := range ev.includes {
		opts.induced = append(opts.induced, TypedInclude{Type: str5, Include: IncludeDirective{kind: includeQuoted, outputInclude: true, target: includeTarget(include)}})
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

// The outputs of the command, evaluated from the variable that names them: the module
// starts it with the .pb.cc and the main .pb.h (_BASE_UNIT, build/ymake.core.conf), and the
// plugin macros append theirs with _ADD_CPP_PROTO_OUT (build/conf/proto.conf) as their
// statements are read. ${norel;output;...:File} puts an output in the directory of the source
// (TModuleResolver::FormatBuildPath, devtools/ymake/module_resolver.cpp), and the node lists
// the main output first and the others in the order the variable names them
// (TMakeCommand::MineInputsAndOutputs, devtools/ymake/mkcmd.cpp).
func (e *EmitContext) renderProtoOuts(protoVFS VFS, name STR) []VFS {
	ctx := e.ctx
	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.locals, ev.auto = nil, false

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, name)
	ev.setMainInput(protoVFS)

	file := [1]ANY{protoVFS.any()}

	ev.auto = true
	ev.locals = []confMacroBinding{{name: strFile2, values: file[:], bound: true}}

	ev.render(ctx.cmdFragment(internV("$", name.string())).script)

	na := ctx.na
	outputs := na.vfs.alloc(len(ev.outputs))[:0]
	main := slices.IndexFunc(ev.outputs, func(output CmdOutput) bool { return output.main })

	if main >= 0 {
		outputs = append(outputs, ev.outputs[main].path)
	}

	for i, output := range ev.outputs {
		if i != main && !slices.Contains(outputs, output.path) {
			outputs = append(outputs, output.path)
		}
	}

	na.vfs.commit(len(outputs))

	return outputs[:len(outputs):len(outputs)]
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
		c.cppStyleguideBinary, c.protocBinary,
		c.emit.scanner.walkClosure(s.protoSrc, c.emit.d.scanCtx, scanDomainProto),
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
	*pe = PbModuleEmission{
		liteHeaders: !protoTransitiveHeadersEnabled(d),
		grpcGmock:   d.grpcGmock,
	}

	pe.protocLDRef, pe.protocBinary = e.tool(argContribToolsProtoc)
	pe.cppStyleguideLDRef, pe.cppStyleguideBinary = e.tool(argContribToolsProtocPluginsCppStyleguide)

	if spec.modulePlugins || spec.eventPlugins {
		pe.extraPlugins = make([]ResolvedCPPProtoPlugin, 0, len(d.cppProtoPlugins))

		for _, plugin := range d.cppProtoPlugins {
			if spec.eventPlugins && !plugin.ApplyToEvents {
				continue
			}

			ldRef, _ := e.tool(internArg(plugin.ToolPath))

			pe.extraPlugins = append(pe.extraPlugins, ResolvedCPPProtoPlugin{Spec: plugin, LDRef: ldRef})
		}
	}

	na := ctx.na

	// The tools of _CPP_PROTO_CMDLINE_BASE (build/ymake.core.conf): $PROTOC and the
	// cpp_styleguide plugin; the ones of $CPP_PROTO_OPTS follow per source.
	pe.pbGenRefs = na.refList(pe.protocLDRef, pe.cppStyleguideLDRef)

	pe.blocks = composePBArgBlocks(ctx.emit.nodeArenas(), d.tc, pe.protocBinary, pe.cppStyleguideBinary,
		cfg.cppOutRoot, pe.liteHeaders, d.protocFlags)

	e.commandScope()

	pe.pendingCommon = na.protoPBC.one()
	*pe.pendingCommon = protoPBCommon{
		emit:               e,
		cppStyleguideLDRef: pe.cppStyleguideLDRef, protocLDRef: pe.protocLDRef,
		cppStyleguideBinary: pe.cppStyleguideBinary, protocBinary: pe.protocBinary,
		blocks: pe.blocks,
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
		spec: spec, pbRef: pbRef, opts: e.renderProtoOpts(protoVFS, spec.opts),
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

	if spec.outs != 0 {
		pending.outputs = e.renderProtoOuts(protoVFS, spec.outs)
	} else {
		pending.outputs = na.vfsList(pbCC, pbH)
	}

	protoParsed := genProtoParsed

	if !generatedProto {
		protoParsed = ctx.parsers.sourceParsedBuckets(protoVFS, nil).bucket(parsedIncludesLocal)
	}

	directImports := protoInducedPbH(ctx.parsers, protoParsed, e.dirScratch[:0])

	e.dirScratch = directImports

	if spec.genHParsed != nil {
		// Every output takes the induced dependencies of all the tools of the command: the
		// ones of its command line and the ones of the variable it ends with, $CPP_EV_OPTS
		// with event2cpp and the plugins that CPP_EV_PROTO_PLUGIN or the configuration append.
		genRefs := spec.genRefs

		if pending.opts != nil && len(pending.opts.refs) > 0 {
			refs := na.noderefs.alloc(len(spec.genRefs) + len(pending.opts.refs))[:0]
			refs = append(refs, spec.genRefs...)

			for _, ref := range pending.opts.refs {
				if ref != 0 && !slices.Contains(refs, ref) {
					refs = append(refs, ref)
				}
			}

			na.noderefs.commit(len(refs))
			genRefs = refs[:len(refs):len(refs)]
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

		e.registerProtoOuts(pending, pbPE, genRefs, directImports)
		e.codegen.setMainOut(pbRef, pending.outputs)
		e.completeProtoFileInputs(protoVFS, pending.outputs, pending.opts)

		return e.protoCCOutputs(pending.outputs)
	}

	pbHImports := directImports

	if ext := e.d.cc.PbHCompanionExt; ext != "" {
		grown := appendPbHCompanions(directImports, directImports, ext)

		pbHImports = grown
		directImports = grown[:len(directImports):len(directImports)]
		e.dirScratch = grown
	}

	// Every output of the command takes the induced dependencies of all its tools -- protoc,
	// cpp_styleguide and the plugins -- and the headers of the imports, which
	// TProtoIncludeProcessor::ParseProtoIncludes (devtools/ymake/include_processors/
	// proto_processor.cpp) puts on the source as h+cpp; an output applies the types of its own
	// include processor (TDGIterAddable::UseProps, TAddDepContext::InduceDeps,
	// devtools/ymake/add_iter.cpp, add_node_context.cpp), and the outputs of one command share
	// its properties (TUpdIter::RestoreOutputNodeInducedDeps).
	pbHCompile := na.dirList(pbHImports...)
	pbGenRefs := pe.pbGenRefs

	if pending.opts != nil && len(pending.opts.refs) > 0 {
		refs := na.noderefs.alloc(len(pbGenRefs) + len(pending.opts.refs))[:0]
		refs = append(refs, pbGenRefs...)

		for _, ref := range pending.opts.refs {
			if ref != 0 {
				refs = append(refs, ref)
			}
		}

		na.noderefs.commit(len(refs))
		pbGenRefs = refs[:len(refs):len(refs)]
	}

	e.register(GeneratedFileSpec{
		OutputPath:    pbH,
		PrimaryInput:  protoVFS,
		ProducerRef:   pbRef,
		GeneratorRefs: pbGenRefs,
		ParsedIncludes: ParsedIncludeSet{
			parsedIncludesHeader: pbHCompile,
			parsedIncludesCpp:    pbHCompile,
		},
		OnUse:  pbPE,
		Scoped: &pending.scoped,
	})

	for _, plugin := range d.cppProtoPlugins {
		if !plugin.isYaff() || len(plugin.OutputSuffixes) != 2 {
			continue
		}

		yaffH := build(protoBase, plugin.OutputSuffixes[0])
		yaffCC := build(protoBase, plugin.OutputSuffixes[1])
		yaffParsed := ParsedIncludeSet{parsedIncludesLocal: na.dirList(IncludeDirective{kind: includeQuoted, target: includeTarget(pbH.rel().any())})}

		e.register(GeneratedFileSpec{
			OutputPath:     yaffH,
			ProducerRef:    pbRef,
			GeneratorRefs:  pbGenRefs,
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
		GeneratorRefs:  pbGenRefs,
		ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: pbCCParsed},
		OnUse:          pbPE,
		Scoped:         &pending.scoped,
	})

	var grpcCCParsed, grpcHParsed []IncludeDirective

	if needsGRPCParsed {
		grpcCCParsed = pbCCParsed

		grpcHParsed = na.dirs.alloc(1 + len(directImports))[:0]
		grpcHParsed = append(grpcHParsed, IncludeDirective{kind: includeQuoted, target: includeTarget(pbH.rel().any())})
		grpcHParsed = append(grpcHParsed, directImports...)
		na.dirs.commit(len(grpcHParsed))
		grpcHParsed = grpcHParsed[:len(grpcHParsed):len(grpcHParsed)]
	}

	for _, plugin := range pe.extraPlugins {
		if plugin.Spec.isYaff() || len(plugin.Spec.OutputSuffixes) == 0 {
			continue
		}

		for _, suffix := range plugin.Spec.OutputSuffixes {
			out := build(protoBase, suffix)
			parsed := protoPluginImportedIncludes(na, out, directImports)

			switch out {
			case grpcPbCC:
				parsed = ParsedIncludeSet{parsedIncludesLocal: grpcCCParsed}
			case grpcPbH:
				parsed = ParsedIncludeSet{parsedIncludesLocal: grpcHParsed}
			}

			e.register(GeneratedFileSpec{
				OutputPath:     out,
				ProducerRef:    pbRef,
				GeneratorRefs:  pbGenRefs,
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
			GeneratorRefs:  pbGenRefs,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: grpcCCParsed},
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})

		e.register(GeneratedFileSpec{
			OutputPath:     grpcPbH,
			ProducerRef:    pbRef,
			GeneratorRefs:  pbGenRefs,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: grpcHParsed},
			OnUse:          pbPE,
			Scoped:         &pending.scoped,
		})

		// The mock header of GRPC_WITH_GMOCK, written by the grpc_cpp plugin.
		if pe.grpcGmock {
			e.register(GeneratedFileSpec{
				OutputPath:    grpcMockH(protoBase),
				ProducerRef:   pbRef,
				GeneratorRefs: pbGenRefs,
				OnUse:         pbPE,
				Scoped:        &pending.scoped,
			})
		}
	}

	e.registerProtoOuts(pending, pbPE, pbGenRefs, directImports)
	e.codegen.setMainOut(pbRef, pending.outputs)
	e.completeProtoFileInputs(protoVFS, pending.outputs, pending.opts)

	return e.protoCCOutputs(pending.outputs)
}

// An output the variable names past the ones of protoc and of the plugin macros, such as the
// one of an _ADD_CPP_PROTO_OUT (build/conf/proto.conf) that a macro of the configuration
// calls itself, takes the headers of the imports as the outputs of a plugin do.
func (e *EmitContext) registerProtoOuts(pending *protoPBPending, onUse *PendingEmit, refs []NodeRef, imports []IncludeDirective) {
	for _, out := range pending.outputs {
		if info := e.codegen.lookup(out); info != nil && info.ProducerRef == pending.pbRef {
			continue
		}

		e.register(GeneratedFileSpec{
			OutputPath:     out,
			ProducerRef:    pending.pbRef,
			GeneratorRefs:  refs,
			ParsedIncludes: protoPluginImportedIncludes(e.ctx.na, out, imports),
			OnUse:          onUse,
			Scoped:         &pending.scoped,
		})
	}
}

// The outputs take the induced dependencies of the command: its own and the ones its source
// passes on.
func (e *EmitContext) completeProtoFileInputs(input VFS, outputs []VFS, opts *ProtoOpts) {
	var own []TypedInclude

	if opts != nil {
		own = opts.induced
	}

	induced := e.commandInducedIncludes(own, []VFS{input})

	for _, output := range outputs {
		e.codegen.setInducedIncludes(output, induced)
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
	gRef := e.emitARGlobalNamedTagged(instance, globalBaseName, genRefs, genOuts, d.tc, ctx.emit)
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
	Spec  CppProtoPlugin
	LDRef NodeRef
}

func (e *EmitContext) emitPB(
	protoRel STR,
	srcVFS VFS,
	cppStyleguideLDRef NodeRef,
	protocLDRef NodeRef,
	cppStyleguideBinary VFS,
	protocBinary VFS,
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

	inputs := na.vfs.alloc(5 + extra)[:0]

	inputs = append(inputs, cppStyleguideBinary, protocBinary)

	if spec.toolBinary != 0 {
		inputs = append(inputs, spec.toolBinary)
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

	foreignDepRefs := na.noderefs.alloc(3 + extra)[:0]

	for _, r := range [2]NodeRef{cppStyleguideLDRef, protocLDRef} {
		if r != 0 {
			foreignDepRefs = append(foreignDepRefs, r)
		}
	}

	if spec.toolLDRef != 0 {
		foreignDepRefs = append(foreignDepRefs, spec.toolLDRef)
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
}

func composePBArgBlocks(na *NodeArenas, tc ModuleToolchain, protocBinary, cppStyleguideBinary VFS,
	cppOutRoot string, liteHeaders bool, extraProtocFlags []ANY) PbArgBlocks {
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

	return PbArgBlocks{head: head, midHead: midHead, midTail: mid}
}

// _ADD_CPP_PROTO_OUT(_mock$_GRPC_SUF_H) of GRPC_WITH_GMOCK (build/conf/proto.conf).
func grpcMockH(protoBase string) VFS {
	return build(protoBase, "_mock.grpc.pb.h")
}
