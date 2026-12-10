package main

import (
	"slices"
	"strings"
)

// CPP_COW_PROTO is the submodule build/internal/conf/project_specific/apphost.conf adds to
// PROTO_LIBRARY: a consumer that calls USE_COW_PROTO() peers it through PEERDIR_TAGS, and
// it compiles the COW wrappers (.cow.pb.h, .cow.pb.cpp) of the proto files of the
// library into an archive of its own. Its makefile statements are those of the library;
// what differs is spelled by the submodule in the configuration:
//
//	.ALIASES=SRCS=_APPHOST_COW_PROTO_SRCS  SRCS only collects the .proto files
//	.EPILOGUE=_APPHOST_COW_PROTO_EPILOGUE  _APPHOST_COW_PROTO_GENERATE($_APPHOST_COW_PROTO_ENABLED)
//	_PROTO_CMDLINE=$_APPHOST_COW_PROTO_CMD($SRC)
//
// ay ports the module logic here and renders the commands from the configuration.
type CowProtoStmt struct {
	Source  ANY
	DeclSeq int
}

var strCppCowProto = internStr("CPP_COW_PROTO")

func (d *ModuleData) cowProtoModule() bool {
	return d.confModule != nil && d.confModule.sub == strCppCowProto
}

// TDirParser (devtools/ymake/makefile_loader.cpp) reads the makefile of a multimodule once
// for every submodule its tags allow, so whichever submodule a PEERDIR asks for, the
// directory gets all of them; CPP_COW_PROTO is the last one of PROTO_LIBRARY (apphost.conf
// extends the multimodule after proto.conf). It does DISABLE(START_TARGET), so its archive
// is not a result and its own nodes reach the graph only through a consumer that peers it;
// what it changes for CPP_PROTO are the outputs both add, whose command the last module
// assembles (TNodeAddCtx::AddOutput, SetReassemble).
//
// Configured that way, nothing of its own is linked, so its .cow wrappers are left out:
// rendering their commands for every PROTO_LIBRARY costs about a tenth of the generation
// time. The result is marked partial, and a consumer that peers the submodule configures
// it in full. Known gap: ymake has the wrappers of every such submodule, so a source that
// includes a .cow.pb.h without peering the submodule resolves it there and not in ay.
func (ctx *GenCtx) genCowProtoSibling(cpp ModuleInstance) {
	instance := cpp

	instance.Alt, instance.Peer, instance.PeerFrom, instance.PeerTags = 1, 0, 0, 0

	outer := ctx.cowSibling

	ctx.cowSibling = instance
	ctx.emit.deferPublication++

	genModule(ctx, instance)

	ctx.emit.deferPublication--
	ctx.cowSibling = outer
}

func (ctx *GenCtx) cowSiblingOnly(path STR, platform *Platform) bool {
	return ctx.cowSibling.Alt == 1 && ctx.cowSibling.Path.rel() == path && ctx.cowSibling.Platform == platform
}

// What CPP_PROTO gives the objects that CPP_COW_PROTO adds after it. The command of a node
// is assembled by the last module that adds its output (TNodeAddCtx::AddOutput with
// SetReassemble, devtools/ymake/add_node_context_inline.h), so the local variables of the
// compile -- CFLAGS, CLANG_WARNINGS, the wrapper -- are those of CPP_COW_PROTO; the include
// directories and the global variables are substituted when the graph is rendered, from the
// module of the walk (TJSONVisitor::AddAddincls and AddGlobalVars,
// devtools/ymake/json_visitor.cpp), which is CPP_PROTO, the start target that reaches them.
type SharedCompileScope struct {
	addIncl, peerAddInclGlobal                                   []VFS
	pchFlagsGlobal                                               []ANY
	peerCFlagsGlobal, ownCFlagsGlobal, peerCXXFlagsGlobal        []ANY
	ownCXXFlagsGlobal, peerCOnlyFlagsGlobal, ownCOnlyFlagsGlobal []ANY
	objects                                                      map[VFS]NodeRef
}

var strCppProtoSub = internStr("CPP_PROTO")

func (d *ModuleData) cppProtoModule() bool {
	return d.confModule != nil && d.confModule.sub == strCppProtoSub && d.moduleStmt != nil && d.moduleStmt.Name == tokProtoLibrary
}

func (e *EmitContext) sharedCompileScope(objects ...CollectedObjs) *SharedCompileScope {
	cc := &e.d.cc
	scope := &SharedCompileScope{
		addIncl: cc.AddIncl, peerAddInclGlobal: cc.PeerAddInclGlobal,
		pchFlagsGlobal:   slices.Clone(cc.PchFlagsGlobal),
		peerCFlagsGlobal: slices.Clone(cc.PeerCFlagsGlobal), ownCFlagsGlobal: slices.Clone(cc.OwnCFlagsGlobal),
		peerCXXFlagsGlobal: slices.Clone(cc.PeerCXXFlagsGlobal), ownCXXFlagsGlobal: slices.Clone(cc.OwnCXXFlagsGlobal),
		peerCOnlyFlagsGlobal: slices.Clone(cc.PeerCOnlyFlagsGlobal), ownCOnlyFlagsGlobal: slices.Clone(cc.OwnCOnlyFlagsGlobal),
	}

	for _, collected := range objects {
		for i, out := range collected.outs {
			if scope.objects == nil {
				scope.objects = map[VFS]NodeRef{}
			}

			scope.objects[out] = collected.refs[i]
		}
	}

	return scope
}

// The object CPP_PROTO has already added under the same output: CPP_COW_PROTO assembles
// its command in place, in the scope of CPP_PROTO.
func (e *EmitContext) cowSharedObject(out VFS, in ModuleCCInputs) (NodeRef, ModuleCCInputs, bool) {
	if !e.d.cowProtoModule() {
		return 0, in, false
	}

	if !e.cowSiblingLoaded {
		e.cowSiblingLoaded = true

		sibling := ModuleInstance{Path: e.instance.Path, Kind: e.instance.Kind, Language: e.instance.Language, Platform: e.instance.Platform}

		if result := e.ctx.memoGet(sibling); result != nil {
			e.cowSibling = result.cowShared
		}
	}

	scope := e.cowSibling

	if scope == nil {
		return 0, in, false
	}

	ref, ok := scope.objects[out]

	if !ok {
		return 0, in, false
	}

	env := *in.ModuleCompileEnv

	env.CFlags = in.CFlags
	env.AddIncl, env.PeerAddInclGlobal, env.PchFlagsGlobal = scope.addIncl, scope.peerAddInclGlobal, scope.pchFlagsGlobal
	env.PeerCFlagsGlobal, env.OwnCFlagsGlobal = scope.peerCFlagsGlobal, scope.ownCFlagsGlobal
	env.PeerCXXFlagsGlobal, env.OwnCXXFlagsGlobal = scope.peerCXXFlagsGlobal, scope.ownCXXFlagsGlobal
	env.PeerCOnlyFlagsGlobal, env.OwnCOnlyFlagsGlobal = scope.peerCOnlyFlagsGlobal, scope.ownCOnlyFlagsGlobal
	env.CCBlocks = composeCCModuleArgBlocks(e.ctx.na, e.instance.Platform, &env)

	in.ModuleCompileEnv, in.AddIncl, in.CCBlocks = &env, env.AddIncl, &env.CCBlocks

	return ref, in, true
}

// _APPHOST_COW_PROTO_SRCS(Files...) appends ${ext=.proto:Files} to _APPHOST_COW_PROTO_FILES.
func (d *ModuleData) collectCowProtoSource(src ANY) {
	if strings.HasSuffix(src.string(), ".proto") {
		d.cowProtos = append(d.cowProtos, CowProtoStmt{Source: src, DeclSeq: d.nextDeclSeq()})
	}
}

// _APPHOST_COW_PROTO_EPILOGUE calls the specialisation of _APPHOST_COW_PROTO_GENERATE that
// $_APPHOST_COW_PROTO_ENABLED selects: "yes" resets the proto variables, declares the
// apphost_cow plugin with CPP_PROTO_PLUGIN2 and compiles the collected files, anything else
// generates nothing. The variables the body sets are what the command of the submodule
// reads ($CPP_PROTO_OPTS, $CPP_PROTO_OUTS), so they are set in the module the way the base
// macros of a flattened body set them (TModuleDef::ProcessBaseMacro).
func (d *ModuleData) cowProtoEpilogue(ctx *GenCtx, modulePath string, env Environment, onWarn func(Warn), platform *Platform) {
	enabled := env.string(internEnv("_APPHOST_COW_PROTO_ENABLED"))

	if ctx.cowSiblingOnly(d.pathID, platform) {
		d.cowPartial = true
	}

	if enabled != "yes" {
		d.cowProtos = nil

		return
	}

	d.applyBaseMacros(platform, modulePath, internStr("_APPHOST_COW_PROTO_GENERATE"), []ANY{internStr(enabled).any()}, env, onWarn)
}

// The base macros of a flattened macro body, set in the variables of the module as
// TEvalContext::SetStatement sets them (devtools/ymake/lang/eval_context.cpp).
func (d *ModuleData) applyBaseMacros(platform *Platform, modulePath string, name STR, args []ANY, env Environment, onWarn func(Warn)) {
	conf := platform.conf

	var visit func(name STR, args []ANY)

	visit = func(name STR, args []ANY) {
		switch name {
		case kwSET, strSetAppend, kwDEFAULT:
			args = unescapeDollars(args)
		}

		switch name {
		case kwSET:
			if len(args) > 0 {
				env.setString(internEnvSTR(args[0].str()), joinAnysSTR(args[1:], " ").string())
			}

			return
		case strSetAppend:
			if len(args) > 0 {
				env.appendANYs(internEnvSTR(args[0].str()), args[1:])
			}

			return
		case strEnable, strDisable:
			if len(args) > 0 {
				env.setBool(internEnvSTR(args[0].str()), name == strEnable)
			}

			return
		case kwDEFAULT:
			if len(args) > 0 && env.string(internEnvSTR(args[0].str())) == "" {
				env.setString(internEnvSTR(args[0].str()), joinAnysSTR(args[1:], " ").string())
			}

			return
		}

		macro := conf.special(name, args)

		if macro == nil {
			macro = conf.alias(name)
		}

		if macro == nil {
			return
		}

		conf.macroCalls(macro, UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args}, env, &d.confMacroDepth, onWarn, modulePath, visit)
	}

	visit(name, args)
}

// PROTO_CMD(SRC) of build/conf/proto.conf is $_PROTO_CMDLINE, which the submodule sets to
// $_APPHOST_COW_PROTO_CMD($SRC): protoc with the apphost_cow plugin, writing the outputs
// $CPP_PROTO_OUTS names. The command is rendered from the configuration, and the outputs
// that the module compiles go to its sources.
func (e *EmitContext) emitCowProto(stmt CowProtoStmt) {
	src := e.moduleSourceVFS(stmt.Source)

	if e.d.cowPartial {
		e.registerCowProtoWrappers(src)

		return
	}

	produced := e.renderConfCall(&ConfCall{macro: internStr("PROTO_CMD"), args: []ANY{src.any()}, main: src})

	if len(produced.outputs) == 0 {
		return
	}

	na := e.ctx.na
	node := produced.node
	ref := e.ctx.emit.reserve()
	pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })
	refs := na.refList(produced.toolRefs...)
	main := produced.outputs[0].path

	// ${output_include;suf=.pb.h;noext:File}: the wrappers include the header of the
	// message that the CPP_PROTO submodule generates.
	declared := make([]IncludeDirective, 0, len(produced.includes))

	for _, include := range produced.includes {
		// The name is spelled from the proto source (noext:File), and it is resolved as an
		// include from the roots, where the CPP_PROTO submodule generates it.
		if path := include.vfs(); path != 0 {
			include = path.rel().any()
		}

		declared = append(declared, IncludeDirective{kind: includeQuoted, target: includeTarget(include)})
	}

	for _, output := range produced.outputs {
		spec := GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: refs, OnUse: pending,
			ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: declared}}

		if output.path != main {
			spec.ProducerMainOut = main
		}

		e.register(spec)

		if !output.noauto && generatedOutputAutoCompiles(output.path.relString()) {
			e.enqueueSrc(SrcMeta{Source: output.path.any(), Prio: stmtPrioDefault, Seq: stmt.DeclSeq})
		}
	}
}

// Configured as a sibling only, the submodule still has its wrappers: ymake configures
// CPP_COW_PROTO in every reached PROTO_LIBRARY, so a source that includes a .cow.pb.h
// without peering the submodule resolves it there (apphost/gp/modules/util/legacy_apphost
// reaches profile.cow.pb.h of apphost/lib/proto_answers through debuginfo.h of a module
// that peers it). _ADD_CPP_PROTO_OUT (build/conf/proto.conf) names the outputs of the
// plugin the epilogue declares, ${norel;output;suf=$Suf;nopath;noext:File} for each of
// $CPP_PROTO_SUFFIXES, as the CPP_PROTO port names the outputs of its plugins; the command
// is rendered when one of them is used, and the objects are left to the consumer that
// peers the submodule and configures it in full.
func (e *EmitContext) registerCowProtoWrappers(src VFS) {
	env := Environment{s: &e.frame.ifEnv}
	suffixes := strings.Fields(env.expand(env.string(envCPP_PROTO_SUFFIXES)))

	if len(suffixes) == 0 {
		return
	}

	na := e.ctx.na
	base := strings.TrimSuffix(e.protoSourceRel(src.any()).string(), ".proto")
	outputs := make([]VFS, len(suffixes))

	for i, suffix := range suffixes {
		outputs[i] = build(base, suffix)
	}

	ref := e.ctx.emit.reserve()
	pending := e.pendingEmit(func() {
		produced := e.renderConfCall(&ConfCall{macro: internStr("PROTO_CMD"), args: []ANY{src.any()}, main: src})

		if len(produced.outputs) != len(outputs) {
			throwFmt("CPP_COW_PROTO: %s: the command has %d outputs, the plugin names %d", src.string(), len(produced.outputs), len(outputs))
		}

		for i, output := range produced.outputs {
			if output.path != outputs[i] {
				throwFmt("CPP_COW_PROTO: %s: the command writes %s where the plugin names %s", src.string(), output.path.string(), outputs[i].string())
			}
		}

		// The tools of the command bring their INDUCED_DEPS to the wrappers (the generator
		// induces the headers of apphost/gp/lib/proto/cow); the scanner reads them once the
		// file is used, that is after this rendering.
		refs := na.refList(produced.toolRefs...)

		for _, output := range outputs {
			if info := e.codegen.lookup(output); info != nil && info.ProducerRef == ref {
				info.GeneratorRefs = refs
			}
		}

		e.emitReservedNode(produced.node, ref)
	})

	// ${output_include;suf=.pb.h;noext:File}, the header of the message, spelled from the
	// proto source and resolved from the roots.
	declared := na.dirList(IncludeDirective{kind: includeQuoted, target: includeTarget(internStr(strings.TrimSuffix(src.relString(), ".proto") + ".pb.h").any())})

	for i, output := range outputs {
		spec := GeneratedFileSpec{OutputPath: output, ProducerRef: ref, OnUse: pending, ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: declared}}

		if i > 0 {
			spec.ProducerMainOut = outputs[0]
		}

		e.register(spec)
	}
}

// A value is stored with its escaped dollars unescaped: "\\$" keeps a substitution out of
// the evaluation of the statement and leaves it to the command that reads the variable.
func unescapeDollars(args []ANY) []ANY {
	out := args

	for i, arg := range args {
		text := arg.string()

		if !strings.Contains(text, `\$`) {
			continue
		}

		if &out[0] == &args[0] {
			out = append([]ANY(nil), args...)
		}

		out[i] = internStr(strings.ReplaceAll(text, `\$`, "$")).any()
	}

	return out
}

// MODULE_SUFFIX=.cow$_CPP_PROTO_MODULE_SUFFIX: the archive of the submodule is named as the
// one of the library with .cow before the suffix of the platform.
func (e *EmitContext) cowArchiveName(name string) string {
	_, suffix := e.instance.Platform.archiveNaming("")

	env := Environment{s: &e.frame.ifEnv}

	return strings.TrimSuffix(name, suffix) + env.expand(env.string(envMODULE_SUFFIX))
}

func collectedObjectRefs(objects ...CollectedObjs) map[VFS]NodeRef {
	var refs map[VFS]NodeRef

	for _, collected := range objects {
		for i, out := range collected.outs {
			if refs == nil {
				refs = map[VFS]NodeRef{}
			}

			refs[out] = collected.refs[i]
		}
	}

	return refs
}

// PY3_PROGRAM (build/conf/python.conf) declares PY3_BIN before PY3_BIN_LIB, and both compile
// the SRCS of the makefile. TModule::AddEntry (devtools/ymake/module_state.cpp) puts an
// output of a submodule into the shared entries of the makefile, so an object both add is
// one node, assembled by the submodule that adds it last (TNodeAddCtx::AddOutput,
// SetReassemble), PY3_BIN_LIB, and the program links that node. PY3_BIN_LIB, a peer of
// PY3_BIN (.PEERDIRSELF), is configured first here, so PY3_BIN takes its object as it is.
func (e *EmitContext) binLibObject(out VFS) (NodeRef, bool) {
	if e.d.unit.Tag != unitTagPy3Bin {
		return 0, false
	}

	if !e.binLibLoaded {
		e.binLibLoaded = true

		sibling := ModuleInstance{Path: e.instance.Path, Kind: KindLib, Language: e.instance.Language, Platform: e.instance.Platform}

		if result := e.ctx.memoGet(sibling); result != nil {
			e.binLibObjects = result.binLibObjects
		}
	}

	ref, ok := e.binLibObjects[out]

	return ref, ok
}
