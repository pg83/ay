package main

import (
	"slices"
	"strings"
)

const notsRecipesVar = "TEST_RECIPES_VALUE"

func (d *ModuleData) configureNotsTool(ctx *GenCtx, dir string, kind ModuleKind, language Language, env Environment, warn func(Warn), platform *Platform) {
	program := fact(ctx.fs, notsDartFact, notsPluginPath)

	if program.functions["_NOTS_TOOL_CONFIGURE"] == nil {
		return
	}

	get := func(name string) string { return env.string(internedEnv(name)) }
	set := func(name, value string) {
		variable := internEnv(name)
		env.setString(variable, value)
		d.setVars.set(variable.str(), env.str(variable))
		platform.conf.set(env, variable, &d.setVars)
	}
	macro := func(name STR, args []ANY) {
		if dirStatement(name) {
			d.bodyDirCall(ctx, dir, kind, language, name, nil, args, env, warn, platform)
		} else {
			d.callConfMacro(ctx, dir, kind, language, UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args}, env, warn, platform)
		}
	}
	eval := notsDartEval{program: program, steps: 5000, host: func(name string, args []any) any {
		if value, handled := notsPluginUnitCall(name, args, env, get, set, macro); handled {
			return value
		}

		if name == "ymake.report_configure_error" {
			throwFmt("%s: %s", dir, notsDartText(args[0]))
		}

		throwFmt("%s: unsupported configure call %s", notsPluginPath.string(), name)

		return nil
	}}

	eval.call("_NOTS_TOOL_CONFIGURE", []any{notsDartSymbol("unit")})
}

func notsPluginUnitCall(name string, args []any, env Environment, get func(string) string, set func(string, string), invoke func(STR, []ANY)) (any, bool) {
	switch name {
	case "unit.get":
		return get(notsDartText(args[0])), true
	case "unit.get_subst":
		return env.expandVariable(get(notsDartText(args[0]))), true
	case "unit.enabled":
		return env.expandVariableView(get(notsDartText(args[0]))) == "yes", true
	case "unit.set":
		assignment := args[0].([]any)
		set(notsDartText(assignment[0]), notsDartText(assignment[1]))

		return nil, true
	}

	if macro, ok := strings.CutPrefix(name, "unit.on"); ok {
		if len(args) == 1 {
			if list, ok := args[0].([]any); ok {
				args = list
			}
		}

		call := make([]ANY, len(args))

		for i, arg := range args {
			call[i] = internStr(notsDartText(arg)).any()
		}

		invoke(internStr(strings.ToUpper(macro)), call)

		return nil, true
	}

	return nil, false
}

type notsDartCheck struct {
	NotsCheck
	meta       TestMeta
	recipeTool NodeRef
}

type notsDartUnit struct {
	*notsDartEval
	emit    *EmitContext
	env     Environment
	target  string
	meta    TestMeta
	checks  []notsDartCheck
	globals []ResourceDecl
	peers   []STR
	depth   int
}

func (e *EmitContext) notsDartChecks(target, node string, head []ANY, globals []ResourceDecl) ([]notsDartCheck, []ResourceDecl) {
	program := fact(e.ctx.fs, notsDartFact, notsPluginPath)
	if program.functions["_TS_CHECK_CONFIGURE"] == nil {
		return nil, globals
	}

	env := Environment{s: &e.frame.ifEnv}.cloneInto(&e.d.sourceEnv)
	u := notsDartUnit{emit: e, env: env, target: target, meta: e.d.test, globals: globals}
	u.meta.data, u.meta.depends = slices.Clone(u.meta.data), slices.Clone(u.meta.depends)
	u.notsDartEval = &notsDartEval{program: program, host: u.callHost, steps: 5000 + 1000*len(e.d.nots.Checks)}
	env.setString(internEnv(notsRecipesVar), testRecipeValue(u.meta.recipes))
	validationMode := "TS_LIBRARY"
	if e.d.nots.Kind == tokTsTestFor {
		validationMode = "TS_TEST_FOR"
		env.setBool(internEnv("TS_FOR"), true)
	}

	// The native NOTS nodes already chose these resources. Bind them for the
	// configured commands, including variables expanded inside macro arguments.
	for _, decl := range globals {
		if decl.Value.string() == node {
			env.setString(envNodejsRoot, "$"+decl.GlobalVar.string())
			env.setStringID(envNodejsRootVarName, decl.GlobalVar)
		}
		if decl.Name.string() == "PNPM" {
			env.setString(envPnpmRoot, "$"+decl.GlobalVar.string())
		}
	}
	for _, binding := range []struct{ flag, variable string }{
		{"--ld-library-path", "_LD_LIBRARY_PATH_ARGS"},
		{"--squashfs-tools-path", "_SQUASHFS_TOOLS_RECIPE_ARG"},
		{"--squashfs-tools-path", "_SQUASHFS_TOOLS_ARG"},
		{"--hermetic-node-modules", "_HERMETIC_NODE_MODULES_ARG"},
		{"--yatool-prebuilder-path", "_YATOOL_PREBUILDER_ARG"},
	} {
		if i := slices.Index(head, internStr(binding.flag).any()); i >= 0 && i+1 < len(head) {
			env.setString(internEnv(binding.variable), binding.flag+" "+notsRecipeArgument(head[i+1].string(), globals))
		}
	}

	u.call("_TS_CHECK_CONFIGURE", []any{notsDartSymbol("unit"), validationMode})
	return u.checks, u.globals
}

func (u *notsDartUnit) callHost(name string, args []any) any {
	switch name {
	case "unit.set_property":
		property := args[0].([]any)
		if property[0] == "DART_DATA" {
			u.record(property[1].(notsDartRecord))
		}
	case "_create_pm":
		return notsDartRecord{
			"module_path": u.target, "sources_path": u.target, "sources_root": "",
			"load_package_json_from_dir": notsDartMethod(func(args []any) any {
				dir := notsDartText(args[0])
				return notsDartRecord{"dir": dir, "data": u.emit.ctx.parsers.notsJSON(dir + "/package.json")}
			}),
			"get_local_peers_from_package_json": notsDartMethod(func([]any) any {
				pm := u.emit.ctx.parsers
				return notsDartValues(pm.notsPeers(u.target, pm.notsJSON(u.target+"/package.json")))
			}),
		}
	case "common_config.common_config_inputs":
		pj := args[0].(notsDartRecord)
		dir := notsDartText(pj["dir"])
		var files []VFS
		if info := u.emit.codegen.lookup(build(dir, "/package.json")); info != nil && info.nots() != nil {
			files = info.nots().Config.effectiveFiles()
		} else {
			files = u.emit.ctx.parsers.notsProjectInputs(dir, notsObject(pj["data"]), u.emit.notsPolicyPath(u.env)).effectiveFiles()
		}
		values := make([]any, len(files))
		for i, file := range files {
			values[i] = file.relString()
		}
		return values
	case "_parse_ts_checks":
		checks := make([]any, 0, len(u.emit.d.nots.Checks))
		for _, check := range u.emit.d.nots.Checks {
			kind, medium := "test", "no"
			if check.Lint {
				kind = "lint"
			}
			if check.Medium {
				medium = "yes"
			}
			checks = append(checks, []any{check.Script, kind, medium, check.Command})
		}
		return checks
	case "df.TestFiles.ts_check_srcs":
		return true // The callers have already selected the check's source files.
	case "_create_erm_json", "unit.on_peerdir_ts_resource":
		// Resource selection is handled by the NOTS graph emitter.
	case "df.prepare_env":
		return splitShellWords(notsDartText(args[0]))
	case "df.TestRecipes.value":
		return u.get(notsRecipesVar)
	case "df.TestData.from_unit":
		return u.meta.data
	case "df.TestEnv.value":
		return splitShellWords(expandTestEnvValue(u.env.string(envTestEnvValue), u.env))
	case "df.CustomDependencies.test_depends_only":
		return u.meta.depends
	case "df.Tag.from_unit":
		return u.meta.tags
	case "df.create_dart_record":
		record := notsDartRecord{"spec": args[3]}
		for _, item := range args[0].([]any) {
			method := string(item.(notsDartSymbol))
			field, _, _ := strings.Cut(strings.TrimPrefix(method, "df."), ".")
			if value := u.call(method, args[1:]); notsDartTrue(value) {
				record[notsDartFieldKey(field)] = value
			}
		}
		return record
	case "ytest.dump_test":
		return args[1]
	case "ymake.report_configure_error":
		throwFmt("%s: %s", u.emit.instance.Path.relString(), notsDartText(args[0]))
	default:
		if strings.HasPrefix(name, "df.") {
			return nil // The suite emitter supplies the other DART fields.
		}
		if value, ok := notsPluginUnitCall(name, args, u.env, u.get, u.set, u.macro); ok {
			return value
		}
		throwFmt("%s: unsupported DART call %s", notsPluginPath.string(), name)
	}
	return nil
}

func notsDartValues(values []string) []any {
	items := make([]any, len(values))
	for i, value := range values {
		items[i] = value
	}
	return items
}

func notsDartFieldKey(field string) string {
	switch field {
	case "TestRecipes":
		return "TEST-RECIPES"
	case "TestData":
		return "TEST-DATA"
	case "TestEnv":
		return "TEST-ENV"
	case "CustomDependencies":
		return "CUSTOM-DEPENDENCIES"
	default:
		return field
	}
}

func (u *notsDartUnit) get(name string) string {
	switch name {
	case "TEST_DATA_VALUE":
		return strings.Join(u.meta.data, " ")
	case "TEST_DEPENDS_VALUE":
		return strings.Join(strStrings(u.meta.depends), " ")
	default:
		return u.env.string(internedEnv(name))
	}
}

func (u *notsDartUnit) set(name, value string) {
	switch name {
	case "TEST_DATA_VALUE":
		u.meta.data = nil
		applyTestMacro(UnknownStmt{Name: tokData, Args: shellWordANYs(value)}, &u.meta, u.env)
	case "TEST_DEPENDS_VALUE":
		u.meta.depends = nil
		applyTestMacro(UnknownStmt{Name: tokDepends, Args: shellWordANYs(value)}, &u.meta, u.env)
	}
	u.env.setString(internEnv(name), value)
}

func (u *notsDartUnit) record(record notsDartRecord) {
	spec := record["spec"].(notsDartRecord)
	check := notsDartCheck{
		NotsCheck: NotsCheck{
			Script:  notsDartText(spec["NAME"].([]any)[0]),
			Command: notsDartText(spec["TS_CHECK_COMMAND"]),
			Lint:    spec["TS_CHECK_TYPE"] == "lint",
			Medium:  spec["SIZE"] == "MEDIUM",
		},
		meta: u.meta,
	}
	check.meta.env, _ = record["TEST-ENV"].([]string)
	check.meta.data, _ = record["TEST-DATA"].([]string)
	check.meta.depends, _ = record["CUSTOM-DEPENDENCIES"].([]STR)
	recipeDir := u.env.expandVariableSTR(u.env.string(envNotsRecipeDepends))
	if recipeDir != strEmpty && slices.Contains(check.meta.depends, recipeDir) {
		recipe := u.env.expandVariableView(u.env.string(envNotsRecipe))
		host := u.emit.ctx.scannerForPlatform(u.emit.ctx.host).codegen
		if output := host.lookup(copyFileOutputVFS("", recipe)); output != nil && output.OwnerModule.rel() == recipeDir {
			// Reuse the host producer if this recipe is an output of the
			// configured build tool already in the graph.
			check.recipeTool = output.ProducerRef
			check.meta.depends = slices.DeleteFunc(slices.Clone(check.meta.depends), func(dir STR) bool { return dir == recipeDir })
		}
	}
	check.meta.tags, _ = record["Tag"].([]string)
	check.meta.recipes = nil
	if value, _ := record["TEST-RECIPES"].(string); value != "" {
		for recipe := range strings.SplitSeq(value, testRecipeDelimiter) {
			if recipe = strings.TrimSpace(recipe); recipe != "" {
				check.meta.recipes = append(check.meta.recipes, recipe)
			}
		}
	}
	u.checks = append(u.checks, check)
}

func (u *notsDartUnit) macro(name STR, args []ANY) {
	env, e := u.env, u.emit
	call := UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args}
	switch name {
	case tokUseRecipe.str():
		recipe := notsRecipeArgument(collectTestRecipe(args, env), u.globals)
		appendMacroEnv(env, notsRecipesVar, recipe+" "+testRecipeDelimiter)
	case kwSET, strSetAppend:
		if len(args) == 0 {
			return
		}
		key, value := args[0].string(), strings.Join(anyStrs(args[1:]), " ")
		if old := u.get(key); name == strSetAppend && old != "" {
			value = old + " " + value
		}
		u.set(key, value)
	case kwPEERDIR:
		for _, arg := range args {
			peer := arg.relOrSelf()
			if slices.Contains(u.peers, peer) {
				continue
			}
			if len(u.peers) == 0 {
				u.globals = slices.Clone(u.globals)
			}
			u.peers = append(u.peers, peer)
			result := e.genPeerModule(e.derivePeerInstance(peer.string()))
			if result != nil {
				for _, decl := range result.ResourceGlobalClosure {
					env.setResource(decl)
				}
				u.globals = append(u.globals, result.ResourceGlobalClosure...)
			}
		}
	default:
		conf := e.instance.Platform.conf
		if macro := conf.alias(name); macro != nil && call.Name != tokData && call.Name != tokDepends {
			conf.macroCalls(macro, call, env, &u.depth, e.ctx.onWarn, e.instance.Path.relString(), u.macro)
			conf.setGuard(env, macro, &e.d.setVars)
			return
		}
		if u.program.functions[name.string()] != nil {
			values := make([]any, 1, len(args)+1)
			values[0] = notsDartSymbol("unit")
			for _, arg := range args {
				values = append(values, arg.string())
			}
			u.call(name.string(), values)
			return
		}
		applyTestMacro(call, &u.meta, env)
	}
}
