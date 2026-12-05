package main

import "slices"

var rejectedGlobalAppend = exceptionf("global variable append rejected")

func splitGlobalAppendOperands(args []ANY, allGlobal bool, global, local []ANY) ([]ANY, []ANY) {
	nextGlobal := false

	for _, arg := range args {
		if arg == kwGLOBAL.any() {
			nextGlobal = true

			continue
		}

		if allGlobal || nextGlobal {
			global = append(global, arg)
		} else {
			local = append(local, arg)
		}

		nextGlobal = false
	}

	return global, local
}

func (d *ModuleData) rejectGlobalAppend(ctx *GenCtx, modulePath string, line int, name STR, rejected []ANY, onWarn func(Warn)) {
	file := ctx.statementFile.string()

	if file == "" {
		file = joinRel(modulePath, "ya.make")
	}

	message := "SET_APPEND with GLOBAL for " + name.string() + " is not applied in this kind of module. Skip this options: " + vecDump(rejected)

	// A configured macro reports the location of its enclosing makefile statement.
	warning := fileStatementSyntaxError(ctx.fs, modulePath, file, line, "", message)
	warning.Kind = WarnSyntax
	onWarn(warning)

	// Like ymake, resume at the next makefile statement when a macro body fails.
	if d.confMacroDepth != 0 {
		rejectedGlobalAppend.throw()
	}
}

func stmtSourceFile(stmt Stmt) STR {
	switch v := stmt.(type) {
	case *UnknownStmt:
		return v.file
	case *CFlagsStmt:
		return v.file
	case *CXXFlagsStmt:
		return v.file
	case *CONLYFlagsStmt:
		return v.file
	}

	return 0
}

func (d *ModuleData) setAppendWithGlobal(ctx *GenCtx, conf *Conf, env Environment, modulePath string, call *UnknownStmt, onWarn func(Warn)) {
	if len(call.Args) == 0 {
		return
	}

	name := call.Args[0].str()
	global, local := splitGlobalAppendOperands(call.Args[1:], false, nil, nil)
	nameEnv := internEnvSTR(name)
	compilerKind := slices.Index(compilerFlagVariables[:], name)

	if len(local) != 0 {
		env.appendANYs(nameEnv, local)
		d.setVars.append(name, local)

		if compilerKind >= 0 {
			_, own := d.compilerFlagOperands(CompilerFlagKind(compilerKind))
			*own = append(*own, local...)
		}
	}

	if len(global) != 0 {
		if !conf.allowsGlobalVariable(d.confModule, name) {
			d.rejectGlobalAppend(ctx, modulePath, call.Line, name, global, onWarn)

			return
		}

		globalName := internV(name.string(), "_GLOBAL")
		env.appendANYs(internEnvSTR(globalName), global)
		d.setVars.append(globalName, global)

		if compilerKind >= 0 {
			exported, _ := d.compilerFlagOperands(CompilerFlagKind(compilerKind))
			*exported = append(*exported, global...)
		}
	}

	conf.set(env, nameEnv, &d.setVars)
}
