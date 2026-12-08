package main

import "strings"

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
func (d *ModuleData) cowProtoEpilogue(modulePath string, env Environment, onWarn func(Warn), platform *Platform) {
	enabled := env.string(internEnv("_APPHOST_COW_PROTO_ENABLED"))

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
