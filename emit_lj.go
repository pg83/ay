package main

import "strings"

var (
	ljKV              = KV{P: pkLJ, PC: pcLightCyan}
	srcLuajit21CwdRel = source(luajit21CwdRel)
)

const luajit21CwdRel = "contrib/libs/luajit_21"

type LuaCompileStmt struct {
	DeclSeq  int
	Resolved ResolvedSource
	Source   string
	Runtime  string
	Name     string
}

func (e *EmitContext) emitLuaCompile(stmt LuaCompileStmt) {
	src := stmt.Resolved.withGenerated(e.codegen, stmt.Source, e.d.srcDirs)
	out := copyFileOutputVFS(e.instance.Path.relString(), stmt.Source+".o")
	ref := e.ctx.emit.reserve()
	compilerRef, compiler := e.tool(internArg(stmt.Runtime + "/compiler"))

	pending := e.pendingEmit(func() {
		e.emitLJReserved(src, out, compiler, compilerRef, source(stmt.Runtime), stmt.Name, ref)
	})

	e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, OnUse: pending, OutputFlags: outputGlobal})

	if !e.producersOnly() {
		e.codegen.use(out)
		e.collectObj(ref, out, SrcMeta{Global: true, Prio: stmtPrioDefault})
	}
}

func (e *EmitContext) emitLJReserved(luaSrc, rawOut, compilerBin VFS, compilerLDRef NodeRef, cwd VFS, name string, id NodeRef) {
	na := e.ctx.na
	env := envVarsVCS
	args := []ANY{compilerBin.any(), argB2.any(), argDashG.any(), luaSrc.any()}

	if name != "" {
		args = append(args, argN.any(), internStr(name).any())
	}

	args = append(args, rawOut.any())

	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(Cmd{
			CmdArgs: na.chunkList(na.anyList(args...)),
			Cwd:     cwd.cwd(),
			Env:     env,
		}),
		Env: env, Inputs: na.inputList(na.vfsList(compilerBin), na.vfsList(luaSrc)), KV: &ljKV,
		Outputs:        na.vfsList(rawOut),
		ForeignDepRefs: na.refList(compilerLDRef)}, input: InputSpec{roots: na.inputList(na.vfsList(luaSrc))},
	}

	e.emitReservedNode(node, id)
}

func (e *EmitContext) emitLuaJit21() {
	ctx, instance, d := e.ctx, e.instance, e.d
	compilerLDRef, compilerBin := e.tool(argLuajit21Compiler)
	cwd := srcLuajit21CwdRel

	for _, lua := range d.lj21.Luas {
		luaSrc := resolveSourceVFS(ctx, instance, lua, d.srcDirs)
		rawOut := build(instance.Path.relString(), "/", strings.TrimSuffix(lua, ".lua"), ".raw")
		ref := ctx.emit.reserve()

		pe := func() {
			e.emitLJReserved(luaSrc, rawOut, compilerBin, compilerLDRef, cwd, "", ref)
		}

		pending := e.pendingEmit(pe)

		e.register(GeneratedFileSpec{
			OutputPath:  rawOut,
			ProducerRef: ref,

			OnUse: pending,
		})
	}
}
