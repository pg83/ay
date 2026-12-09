package main

func (e *EmitContext) genExecTest() *ModuleEmitResult {
	noRun := e.d.test.commands == ""

	if noRun {
		e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: "EXECTEST must have at least one RUN macro"})
	}

	var closures [][]ResourceDecl

	for _, p := range e.d.peerdirs {
		closures = append(closures, e.genPeerModule(e.derivePeerInstanceVFS(p.peerSource())).ResourceGlobalClosure)
	}

	globals := e.scriptModuleResources(closures)
	name := fullPathTestName(e.instance.Path.relString())

	if len(e.d.moduleStmt.Args) > 0 {
		name = e.d.moduleStmt.Args[0].string()
	}

	// EXECTEST touches $TARGET (.CMD=$TOUCH_UNIT, build/ymake.core.conf), named with the
	// MODULE_SUFFIX its body sets to .pkg.fake and a derived module may change
	// (AI_ARTIFACTS_TEST_BASE of build/internal/conf/project_specific/ai_artifacts.conf sets
	// .test.pkg.fake, as its UNION twin names its output <dirname>.pkg.fake too).
	suffix := Environment{s: &e.frame.ifEnv}.string(envMODULE_SUFFIX)

	if suffix == "" {
		suffix = ".pkg.fake"
	}

	out := build(e.instance.Path.relString(), "/", name, suffix)
	na := e.ctx.na
	node := NodeSpec{Node: Node{Module: true, Platform: e.instance.Platform, KV: &unionKV, Env: envVarsVCS, Outputs: na.vfsList(out), Resources: usesPython3, Inputs: na.inputList(na.vfsList(buildScriptsTouchPy)), Cmds: na.cmdList(e.pythonScriptCmd("touch.py", out.string()))}}
	ref := e.emitLazyModuleNode(node, nil, out)
	result := e.scriptModuleResult(ref, out, nil, globals)

	if e.ctx.testMode && !noRun {
		result.TestSuites = e.testRunSuites(out, ref, globals)
	}

	return result
}
