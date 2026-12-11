package main

// The protoc plugins of a proto library are declared by macros of the configuration whose
// bodies reach a CPP_PROTO_PLUGIN0, CPP_PROTO_PLUGIN, CPP_PROTO_PLUGIN2 or
// CPP_EV_PROTO_PLUGIN call: YAFF goes through _YAFF_CPP and _YAFF_CPP_PLUGIN
// (build/internal/conf/project_specific/yabs.conf), CPP_EVLOG, ALICE_CAPABILITY and
// GENERATE_TOPOLOGY call the plugin macro at once. ymake flattens such a body as the
// statement is read (TModuleDef::ProcessConfigMacroCalls in
// devtools/ymake/module_loader.h) and applies the call it reaches, with the arguments the
// body spells and the specialisation its first argument selects, so the name of the
// plugin, its tool, its output suffixes, its dependencies and its options all come from
// the configuration.
func confProtoPlugins(d *ModuleData, v UnknownStmt, env Environment, onWarn func(Warn), modulePath string) []CppProtoPlugin {
	var plugins []CppProtoPlugin

	conf := d.conf

	if conf == nil {
		return nil
	}

	if onWarn == nil {
		onWarn = func(Warn) {}
	}

	var visit func(name STR, args []ANY)

	visit = func(name STR, args []ANY) {
		tok := internTokMaybeSTR(name)

		switch tok {
		case tokCppProtoPlugin0, tokCppProtoPlugin, tokCppProtoPlugin2, tokCppEvProtoPlugin:
			plugins = append(plugins, parseCPPProtoPlugin(UnknownStmt{Raw: name, Name: tok, Args: args}))

			return
		}

		// A macro of a family keeps its body in the specialisation its first argument
		// selects, and the generic one holds the body of the calls that select none.
		macro := conf.special(name, args)

		if macro == nil {
			macro = conf.alias(name)
		}

		if macro == nil {
			return
		}

		conf.macroCalls(macro, UnknownStmt{Raw: name, Args: args}, env, &d.confMacroDepth, onWarn, modulePath, visit)
	}

	// TMakefileReader::Statement (devtools/ymake/makefile_loader.cpp) reads a statement the
	// module renames (MacroAliases of .ALIASES) as the macro it names.
	name := conf.moduleAlias(d.confModule, v.macroName())

	if conf.alias(name) == nil {
		return nil
	}

	// The signature of the macro in the configuration binds the arguments of the
	// statement, so a keyword it does not know is reported by that binding (macroCalls
	// warns about the failure) instead of by the audit of the handled macros.
	for _, arg := range v.Args {
		markUserArg(arg)
	}

	visit(name, v.Args)

	return plugins
}

// The one plugin of a macro that declares a single C++ plugin, such as CPP_EVLOG; a macro
// whose specialisation declares none (YAFF with JAVA alone) has no plugin at all.
func confProtoPlugin1(d *ModuleData, v UnknownStmt, env Environment, onWarn func(Warn), modulePath string) (CppProtoPlugin, bool) {
	plugins := confProtoPlugins(d, v, env, onWarn, modulePath)

	if len(plugins) == 0 {
		return CppProtoPlugin{}, false
	}

	if len(plugins) > 1 {
		throwFmt("gen: %s declares %d C++ proto plugins", v.Raw.string(), len(plugins))
	}

	return plugins[0], true
}
