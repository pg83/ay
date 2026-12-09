package main

// AI_PRESETS, AI_ARTIFACTS and AI_SKILL (build/internal/conf/project_specific/ai_artifacts.conf)
// are multimodules of two variants: <NAME>_UNION, an AI_ARTIFACTS_UNION_BASE (a UNION and a
// final target), packs the files of the collection, and <NAME>_TEST, an
// AI_ARTIFACTS_TEST_BASE (an EXECTEST), runs the checker of the collection on them.

func isAiArtifactsModule(name TOK) bool {
	return name == tokAiPresets || name == tokAiArtifacts || name == tokAiSkill
}

func aiArtifactsShapes(name string) map[STR]variantShape {
	return shapeTable(map[string]variantShape{name + "_TEST": shapeBinCPP, name + "_UNION": shapeLibPackage})
}

func aiArtifactsModuleUnit(name TOK, language Language) ModuleUnit {
	if language == LangPackage {
		unit := resolveModuleUnitBare(tokUnion, KindLib, language)

		unit.Tag = internV(name.string(), "_UNION")

		return unit
	}

	unit := resolveModuleUnitBare(tokExectest, KindBin, language)

	unit.Tag = internV(name.string(), "_TEST")

	return unit
}

func setupAiArtifactsModule(stmt *ModuleStmt, d *ModuleData) {
	if !isAiArtifactsModule(stmt.Name) {
		return
	}

	d.multimodule = stmt.Name
	d.moduleVariants = 1<<LangCPP | 1<<LangPackage
}

// The bodies of the variants and of their bases are statements of the module. ay applies the
// variables and the dir statements of a module body generically (the steps of the module
// and moduleBodyDirs); the rest of these bodies - the glob that stages the default sources
// of a UNION variant, the DEPENDS and the RUN of a TEST one - runs as the module reads it.
func (d *ModuleData) aiArtifactsBody(ctx *GenCtx, name TOK, modulePath string, kind ModuleKind, language Language, env Environment, onWarn func(Warn), platform *Platform) {
	if !isAiArtifactsModule(name) || d.confModule == nil {
		return
	}

	// The UNION and the EXECTEST under the bases are modelled by ay itself.
	var chain []*confModule

	for module := d.confModule; module != nil; module = platform.conf.tables.module(module.parent, "") {
		chain = append(chain, module)

		if module.parent == tokUnion.str() || module.parent == tokExectest.str() {
			break
		}
	}

	for i := len(chain) - 1; i >= 0; i-- {
		for _, call := range chain[i].body {
			if baseMacro(call.name) || dirStatement(call.name) || d.confModule.limits.ignored.has(call.name) {
				continue
			}

			d.aiArtifactsCall(ctx, modulePath, kind, language, call.name, platform.conf.state.macroArgs(call.args), env, onWarn, platform)
		}
	}
}

// .EPILOGUE of a UNION variant (_AI_UNION_EPILOGUE) adds the staged default sources to FILES
// once the makefile is read; an explicit AI_*_ALL_SRCS() has emptied them by then.
func (d *ModuleData) aiArtifactsEpilogue(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, onWarn func(Warn), platform *Platform) {
	if !isAiArtifactsModule(d.multimodule) || d.confModule == nil {
		return
	}

	for module := d.confModule; module != nil; module = platform.conf.tables.module(module.parent, "") {
		if module.epilogue != 0 {
			d.aiArtifactsCall(ctx, modulePath, kind, language, module.epilogue, nil, env, onWarn, platform)

			return
		}
	}
}

// A call runs as a statement of the makefile would: ay applies the statements it models
// (RUN, DEPENDS, FILES ...) and expands the other macros of the configuration.
func (d *ModuleData) aiArtifactsCall(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, name STR, args []ANY, env Environment, onWarn func(Warn), platform *Platform) {
	var scratch [1]Stmt

	stmts := appendMacroCallStmts(scratch[:0], name, args, args, 0, func(format string, a ...any) {
		throwFmt("%s: %s: "+format, append([]any{modulePath, name.string()}, a...)...)
	})

	collectStmts(ctx, modulePath, kind, language, stmts, env, d, onWarn, platform)
}
