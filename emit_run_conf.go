package main

import (
	"slices"
	"strings"
)

// A command macro called from a makefile (RUN_PYTHON3, RUN_LUA, RUN_PROGRAM ...) as ymake
// processes it: the call is rendered from the .CMD of the macro (TCommandInfo with the
// command engine), an output another action of the module already added rejects the whole
// call ("was already added in this project", TModuleBuilder), and every output then goes
// through TModuleBuilder::AddSource in the order of the command: an input of the module
// is a member of its archive, a noauto output is not used, any other is a source.
func (e *EmitContext) emitRunConf(macro STR, args []ANY, declSeq int) {
	// TActionInputResolver::Resolve (devtools/ymake/model_producer/action_path_resolver.cpp)
	// skips an action with a directory input before its tools are taken.
	if e.skipDirectoryInput(macro.string(), "", e.typedSourceInputs(macro, args)) {
		return
	}

	produced := func() *ConfProduced {
		e.foreignCmdTools = true

		defer func() { e.foreignCmdTools = false }()

		return e.renderConfCall(&ConfCall{macro: macro, args: globWordsVerbatim(args)})
	}()

	// The diagnostics name the command by its id, which is 0 for these (SkipId).
	var outputs, real []VFS

	for _, output := range produced.outputs {
		outputs = append(outputs, output.path)

		if !output.tmp {
			real = append(real, output.path)
		}
	}

	if len(real) == 0 {
		e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: "macro 0 resulted in no outputs, can't add to graph"})

		return
	}

	for _, output := range outputs {
		if info := e.codegen.lookup(output); info != nil && info.OwnerModule == e.instance.Path && info.OwnerSerial == e.frame.serial {
			e.ctx.onWarn(Warn{Kind: WarnDupSrc, Where: makeFileWhere(e.instance.Path.relString()),
				Error: ymakeVFS(output) + " was already added in this project. Skip command: 0"})

			return
		}
	}

	if e.skipCommandOutputs(outputs) {
		return
	}

	node := produced.node
	ref := e.ctx.emit.reserve()
	main := node.Outputs[0]
	pending := e.pendingEmit(func() {
		// The command renders the same in any directories when it reads neither of them.
		if user := e.ctx.currentEmit(); user != nil && user.instance.Path != e.instance.Path && produced.readDirs {
			node = e.renderInDirsOf(user, func() *ConfProduced {
				e.foreignCmdTools = true

				defer func() { e.foreignCmdTools = false }()

				return e.renderConfCall(&ConfCall{macro: macro, args: globWordsVerbatim(args)})
			}).node
		}

		e.emitReservedNode(node, ref)
	})
	generators := e.ctx.na.refList(produced.toolRefs...)

	// The outputs carry the OUTPUT_INCLUDES of the call and inherit the induced
	// dependencies of its parsed inputs and its own INDUCED_DEPS.
	local := make([]IncludeDirective, 0, len(produced.includes))

	for _, include := range produced.includes {
		local = append(local, IncludeDirective{kind: includeQuoted, outputInclude: true, target: includeTarget(include)})
	}

	inducedDeps := e.commandInducedIncludes(produced.induced, produced.parsed)

	for _, output := range produced.outputs {
		spec := GeneratedFileSpec{OutputPath: output.path, ProducerRef: ref, GeneratorRefs: generators, OnUse: pending, BuildInputs: produced.sources,
			ParsedIncludes: e.ctx.parsers.outputIncludes(output.path, ParsedIncludeSet{parsedIncludesLocal: local})}

		if output.path != main {
			spec.ProducerMainOut = main
		}

		e.register(spec)
		e.codegen.setInducedIncludes(output.path, inducedDeps)

		if output.addToOuts {
			e.extraOuts = append(e.extraOuts, output.path)
		}
	}

	// The outputs inherit the induced dependencies of the parsed inputs of the command (a
	// proto input passes its imports on, a swig interface those of its includes), and the
	// consumers of an output ask for them as soon as they use it, so the inputs are
	// scanned and the inheritance recorded as soon as the outputs are registered.
	e.collectSCInputs(produced.parsed)

	for _, input := range produced.parsed {
		if input.isSource() && e.ctx.parsers.registry.scansIncludes(input.relString()) {
			e.scanner.walkClosure(input, e.d.scanCtx, scanDomainCC)
		}
	}

	induced := prInputInducedIncludes(e.ctx, e.codegen, e.scanner, produced.parsed)

	if len(induced[parsedIncludesAll])+len(induced[parsedIncludesHeader])+len(induced[parsedIncludesCpp]) > 0 {
		for _, output := range produced.outputs {
			e.codegen.inheritParsedIncludes(output.path, ref, induced)
		}
	}

	// The induced dependencies of a .proto input are the headers of its imports, which
	// every output but a header of its own inherits.
	if imports := prProtoImportPbH(e.ctx.parsers, produced.parsed, nil); len(imports) > 0 {
		list := e.ctx.na.dirList(imports...)

		for _, output := range produced.outputs {
			if !extIsPbH(output.path.relString()) {
				e.codegen.inheritParsedIncludes(output.path, ref, ParsedIncludeSet{parsedIncludesHeader: list, parsedIncludesCpp: list})
			}
		}
	}

	for _, output := range produced.outputs {
		if !output.tmp {
			e.addOutputSource(ref, output.path, output.noauto, output.global, declSeq)
		}
	}
}

// The render walk renders a node from the module it first reaches the node from (Node2Module,
// TJSONVisitor::PrepareLeaving, devtools/ymake/json_visitor.cpp), and TMakeModuleState
// (devtools/ymake/mkcmd.cpp) takes BINDIR and CURDIR from that module: an output that the
// module of the call does not take and another module uses first gets the directories of that
// one, while the outputs stay where the call declared them.
func (e *EmitContext) renderInDirsOf(user *EmitContext, render func() *ConfProduced) *ConfProduced {
	env := Environment{s: &e.frame.ifEnv}
	ids := [...]ENV{envCURDIR, envBINDIR}

	var kinds [len(ids)]EnvKind

	var values [len(ids)]STR

	for i, id := range ids {
		kinds[i], values[i] = env.s.lookup(id)
	}

	defer func() {
		for i, id := range ids {
			env.s.kind[id], env.s.val[id] = kinds[i], values[i]
		}
	}()

	env.setVFS(envCURDIR, user.instance.Path)
	env.setVFS(envBINDIR, user.instance.Path.rel().build())

	return render()
}

// TModuleBuilder::AddSource (devtools/ymake/module_builder.cpp) for an output of an action
// of the module, in the order of the action's outputs: an input of the module (its .EXTS)
// is a member of its archive even when it is noauto; a GLOBAL one goes to the global
// archive with UseGlobalCmd and an extension of .GLOBAL_EXTS, otherwise TModuleBuilder::
// AddDep builds it in the module unless the module exports SRCS and makes it a global
// source of the linking command; a noauto output is not used; any other output is a source
// whose command is added.
func (e *EmitContext) addOutputSource(ref NodeRef, out VFS, noauto, global bool, seq int) {
	switch rel := out.relString(); {
	case isGoModuleType(e.d.unit.Type) && (strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, ".gosrc")):
		// ay feeds the Go sources of a Go module (inputs by its .EXTS) to its compile
		// command from the Go source path.
		e.codegen.use(out)
		e.collectGoAutoSource(out, seq)
	case isJavaModuleType(e.d.unit.Type):
		// The inputs of a Java module (its .EXTS lists .jar, .java ...) are collected by
		// the Java machinery of ay (javaRegisterProducers), not as archive members.
	case e.collectsScriptOutputs():
	case e.moduleInput(rel):
		archive := global && e.globalArchiveInput(rel)

		if !e.producersOnly() && (archive || !global || !e.exportsSrcs()) {
			e.collectObj(ref, out, SrcMeta{Prio: stmtPrioDefault, Seq: seq, Global: archive})
		}

		if global && !archive {
			e.addGlobalOutput(out)
		}
	case noauto:
	case generatedOutputAutoCompiles(rel) || isCodegenProducingSrc(rel):
		e.enqueueSrc(SrcMeta{Source: out.any(), Prio: stmtPrioDefault, Seq: seq, Auto: true, Global: global})
	}
}

// TModuleBuilder::AddDep (devtools/ymake/module_builder.cpp): a GLOBAL output that the
// global archive does not take is a global source of the linking command (EDT_Search2), the
// record the command engine keeps for its own nodes (CmdEval.emitNode).
func (e *EmitContext) addGlobalOutput(out VFS) {
	e.moduleGlobals = append(e.moduleGlobals, out)
	e.moduleGlobalInputs = append(e.moduleGlobalInputs, out)
}

// The source files the input-typed keywords of a call name (IN{input}[] ...).
func (e *EmitContext) typedSourceInputs(macro STR, args []ANY) []VFS {
	conf := e.instance.Platform.conf.program.macros[macro]

	if conf == nil {
		return nil
	}

	var out []VFS
	var keyword *ConfKeyword

	for _, arg := range args {
		if k := conf.sig.keywordNamed(arg.string()); k != nil {
			keyword = k

			continue
		}

		if keyword == nil || !strings.Contains(keyword.deep.string(), "input") || strHasDollar(arg) {
			continue
		}

		if v := e.cmdInput(arg); v.isSource() {
			out = append(out, v)
		}
	}

	return out
}

// The files a statement took from a variable's declared text inputs come as
// "IN_NOPARSE file IN" (runProgramSourceInputArguments): glob matches, which ymake hands
// to the command as they are, so every byte that ends a raw word of the command syntax
// the inliner parses the arguments with (cmd_lexer.re) is escaped.
const globWordSyntax = " \t\r\n\v\f&'\"\\$()"

func globWordsVerbatim(args []ANY) []ANY {
	var out []ANY

	for i := 0; i+2 < len(args); i++ {
		if args[i] != kwIN_NOPARSE.any() || args[i+2] != kwIN.any() && args[i+2] != kwIN_DEPS.any() {
			continue
		}

		word := args[i+1].string()

		if !strings.ContainsAny(word, globWordSyntax) {
			continue
		}

		if out == nil {
			out = slices.Clone(args)
		}

		var b strings.Builder

		for k := 0; k < len(word); k++ {
			if strings.IndexByte(globWordSyntax, word[k]) >= 0 {
				b.WriteByte('\\')
			}

			b.WriteByte(word[k])
		}

		out[i+1] = internStr(b.String()).any()
	}

	if out == nil {
		return args
	}

	return out
}
