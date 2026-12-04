package main

import (
	"slices"
	"strings"
)

var (
	envPchFlags       = internEnv("_PCH_FLAGS")
	envPchFlagsGlobal = internEnv("_PCH_FLAGS_GLOBAL")
)

type PchFileStmt struct {
	Header  ANY
	Output  ANY
	DeclSeq int
}

type pchCommand struct {
	emit    *EmitContext
	command structuredCommand
	locals  []confMacroBinding
	out     VFS
	ref     NodeRef
	scoped  ScopedCommand
}

func (e *EmitContext) configuredPch(stmt PchFileStmt) (structuredCommand, []confMacroBinding) {
	conf := e.instance.Platform.conf
	name := tokGenPchFile.str()
	macro, command := conf.alias(name), conf.program.commands[name.string()]

	if macro == nil || command == nil || command.cmd == "" {
		throwFmt("GEN_PCH_FILE: missing configured command")
	}

	binding := conf.state.bind(macro, []ANY{stmt.Header, stmt.Output})

	if binding.failure != "" {
		throwFmt("GEN_PCH_FILE: %s", binding.failure)
	}

	return conf.state.structuredCommand(command), binding.locals
}

func (e *EmitContext) emitPchFile(stmt PchFileStmt) {
	command, locals := e.configuredPch(stmt)
	out := copyFileOutputVFS(e.instance.Path.relString(), stmt.Output.string())
	header := e.moduleSourceVFS(stmt.Header)
	ref := e.ctx.emit.reserve()
	pch := &pchCommand{emit: e, command: command, locals: locals, out: out, ref: ref}
	node := pch.node(nil)

	e.frame.pending++

	pending := e.pendingEmit(func() {
		if scope := e.ctx.visitScoped(&pch.scoped); scope != nil && scope != e.scope {
			node = pch.node(scope)
			pch.updateTools(node.ForeignDepRefs)
		}

		e.emitReservedNode(node, ref)
		pch.scoped.rendered = pch
	})

	e.register(GeneratedFileSpec{OutputPath: out, PrimaryInput: header, ProducerRef: ref, GeneratorRefs: node.ForeignDepRefs, OnUse: pending, Scoped: &pch.scoped})
}

func (p *pchCommand) bindings(scope *CommandScope) commandBindings {
	e := p.emit
	blocks := compilerCommandBlocks(e.pchCCBlocks(scope), true)
	locals := slices.Grow(slices.Clone(p.locals), 5)
	includeDirs := make([]ANY, 0, len(blocks.includes))

	for _, arg := range blocks.includes {
		includeDirs = append(includeDirs, internAny(strings.TrimPrefix(arg.string(), "-I")))
	}

	var llvmRoot []ANY

	if root := e.pchLLVMRoot(); root != strEmpty.any() {
		llvmRoot = []ANY{root}
	}

	vars := []confMacroBinding{
		nativeCommandLocal("LLVM_TOOLS_ROOT", llvmRoot),
		nativeCommandLocal("C_FLAGS_PLATFORM", e.instance.Platform.CCHead),
		nativeCommandLocal("EXTRA_C_FLAGS", blocks.extraCFlags),
		nativeCommandLocal("_C__INCLUDE", includeDirs),
		nativeCommandLocal("CXXFLAGS", slices.Concat(blocks.flags[len(e.d.cc.ClangWarnings):], blocks.cxxTail)),
	}

	return commandBindings{
		env: Environment{s: &e.frame.ifEnv}, conf: e.instance.Platform.conf,
		locals: append(locals, vars...), moduleVars: vars,
	}
}

func (p *pchCommand) node(scope *CommandScope) NodeSpec {
	e, na := p.emit, p.emit.ctx.na
	command := e.bindNativeCommand(p.command, p.bindings(scope), KV{})
	env := command.commandEnv(na, envVarsVCS)
	cmd := Cmd{CmdArgs: na.chunkList(command.args), Env: env, Cwd: command.cwd.cwd()}
	roots := na.rootInputList(na.vfsList(command.inputs...))
	inputs := appendInputChunks(na, roots, na.inputList(na.vfsList(command.tools...)))

	return NodeSpec{Node: Node{Platform: e.instance.Platform, Cmds: na.cmdList(cmd),
		Env: env, Inputs: inputs, Outputs: na.vfsList(p.out), ForeignDepRefs: na.refList(command.toolRefs...),
		Resources: na.strs.list(command.resources...), KV: &command.kv, Extra: nodeExtraKVExts(command.extra),
	}, input: InputSpec{roots: roots},
	}
}

func (p *pchCommand) updateTools(tools []NodeRef) {
	if info := p.emit.codegen.lookup(p.out); info != nil && info.ProducerRef == p.ref {
		info.GeneratorRefs = tools
	}
}

func (p *pchCommand) rebindScope(scope *CommandScope) {
	e := p.emit
	node := p.node(scope)
	e.resolveNodeCodegenDeps(&node)
	node.Ref = p.ref
	*e.ctx.emit.nodes.s[p.ref] = node.Node

	p.updateTools(node.ForeignDepRefs)
}

func (e *EmitContext) pchCCBlocks(scope *CommandScope) *CcModuleArgBlocks {
	if scope == nil || scope == e.scope {
		return &e.d.cc.CCBlocks
	}

	env := e.d.cc

	env.AddIncl, env.PeerAddInclGlobal = scope.addIncl, scope.peerAddInclGlobal
	env.PeerCFlagsGlobal, env.OwnCFlagsGlobal = scope.peerCFlagsGlobal, scope.ownCFlagsGlobal
	env.PeerCXXFlagsGlobal, env.OwnCXXFlagsGlobal = scope.peerCXXFlagsGlobal, scope.ownCXXFlagsGlobal

	blocks := composeCCModuleArgBlocks(e.ctx.na, e.instance.Platform, &env)

	return &blocks
}

func (e *EmitContext) pchLLVMRoot() ANY {
	env := Environment{s: &e.frame.ifEnv}
	name := strLlvmToolsRoot

	if value, ok := e.d.setVars.get(name), e.d.setVars.has(name); ok {
		return internAny(env.expand(value.string()))
	}

	if value := env.string(envLlvmToolsRoot); value != "" {
		return internAny(env.expand(value))
	}

	return internAny(env.string(internEnvSTR(strClang20ResourceGlobal)))
}
