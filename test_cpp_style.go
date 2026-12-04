package main

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

func cppStyleDisabled(env Environment) bool {
	noLint := env.string(envNoLintValue)

	return noLint == "none" || noLint == "none_internal" || env.bool(envCppAnalysisMode)
}

func (d *ModuleData) collectCPPStyle(fs *Tree, autoincludes *AutoincludeIndex, project string, args []ANY, env Environment, onWarn func(Warn)) {
	env.setBool(envUseAllSrcs, true)
	d.headers(fs, project, []ANY{str4.any()}, onWarn)

	if cppStyleDisabled(env) {
		return
	}

	check, resources := cppStyleCheck(fs, autoincludes, project, args, env, onWarn)
	for _, resource := range resources {
		d.peerdirs = append(d.peerdirs, resource.peer.any())
	}

	if check.Name != 0 {
		d.configurationDepends = append(d.configurationDepends, check.Depends...)
		d.styleChecks = append(d.styleChecks, check)
	}
}

func (d *JavaData) collectCPPStyle(ctx *GenCtx, dir string, args []ANY, env Environment) {
	if d.noLint == "none" || cppStyleDisabled(env) {
		return
	}

	check, resources := cppStyleCheck(ctx.fs, ctx.autoincludeIdx, dir, args, env, ctx.onWarn)
	for _, resource := range resources {
		d.peerStmts = append(d.peerStmts, JavaPeerSpec{dir: resource.peer})
	}

	if check.Name != 0 {
		for _, file := range headerFiles(ctx.fs, dir, []ANY{str4.any()}) {
			check.Files = append(check.Files, file.source())
		}

		d.styleChecks = append(d.styleChecks, check)
	}
}

func cppStyleCheck(fs *Tree, autoincludes *AutoincludeIndex, project string, args []ANY, env Environment, onWarn func(Warn)) (StyleCheck, []cppStyleResource) {
	fields := lintMacroArgs(args, map[string]int{
		"NAME": 1, "WRAPPER_SCRIPT": 1, "DEFAULT_CONFIGS": 1, "FILE_PROCESSING_TIME": 1, "CONFIG_TYPE": 1,
		"DEPENDS": -1, "EXTRA_PARAMS": -1,
	})
	first := func(key string) ANY {
		if values := fields[key]; len(values) != 0 {
			return values[0]
		}

		return 0
	}

	name, wrapper := first("NAME"), first("WRAPPER_SCRIPT")

	if name == 0 || wrapper == 0 {
		throwFmt("STYLE: NAME and WRAPPER_SCRIPT require one value each")
	}

	check := StyleCheck{Name: name.textSTR(), CPP: true, Wrapper: wrapper.relOrSelf(),
		ConfigMap:   first("DEFAULT_CONFIGS").relOrSelf(),
		ExtraParams: anyStrs(fields["EXTRA_PARAMS"])}
	definition := fact(fs, cppStyleDefinitionsFact, lintConstantsFile)[check.Name]
	if definition.unsupportedResources {
		throwFmt("%s: unsupported LINTER_TO_GLOBAL_RESOURCES declaration for %s", lintConstantsFile.string(), check.Name.string())
	}
	if types := fields["CONFIG_TYPE"]; len(types) != 0 && types[0].string() != "" {
		if message := check.cppConfigPaths(fs, autoincludes, project, env, types, definition); message != "" {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(project), Error: message})

			// The plugin registers the resource peers before creating the dart record.
			return StyleCheck{}, definition.resources
		}
	}

	if value := first("FILE_PROCESSING_TIME"); value != 0 {
		check.FileProcessingTime = throw2(strconv.ParseFloat(value.string(), 64))
	}

	for _, dependency := range fields["DEPENDS"] {
		check.Depends = append(check.Depends, dependency.relOrSelf())
	}

	return check, definition.resources
}

func (check *StyleCheck) cppConfigPaths(fs *Tree, autoincludes *AutoincludeIndex, project string, env Environment, types []ANY, definition cppStyleDefinition) string {
	const field = ", field LINT-CONFIGS"
	dartValueError := func(message string) string {
		return "Invalid dart field value DartValueError(" + pyRepr(message) + ")" + field
	}

	if !slices.ContainsFunc(definition.configTypes, func(group []STR) bool {
		return slices.EqualFunc(group, types, func(config STR, arg ANY) bool { return config == arg.textSTR() })
	}) {
		prefix := "Unexpected error while creating dart record "
		if definition.configTypes == nil {
			return prefix + "KeyError(" + pyRepr(check.Name.string()) + ")" + field
		}
		if definition.configTypeListError != "" {
			return prefix + definition.configTypeListError + field
		}

		quoted := make([]string, len(types))
		for i, arg := range types {
			quoted[i] = pyRepr(arg.string())
		}
		tuple := strings.Join(quoted, ", ")
		if len(quoted) == 1 {
			tuple += ","
		}

		return dartValueError("Unknown " + check.Name.string() + " linter config type: (" + tuple + "). Allowed types: " + definition.configTypeList)
	}

	dir, _ := env.lookupENV(envModuleCommonConfigsDir)
	if dir == "" && autoincludes != nil {
		if inc, ok := autoincludes.lintersMakeIncFor(project); ok {
			dir = path.Dir(inc.relString())
		}
	}
	if dir == "" {
		return dartValueError("Config type specifier is only allowed with autoincludes")
	}

	dir = pathAny(internStr(dir)).relOrSelf().string()
	for i, kind := range types {
		config := path.Join(dir, kind.string())
		if !fs.isFilePathClean(config) {
			return dartValueError("File not found: ")
		}
		if i == 0 {
			check.Config = config
		} else {
			check.ExtraConfigs = append(check.ExtraConfigs, config)
		}
	}

	return ""
}

func prepareCPPStyle(fs *Tree, check *StyleCheck, project string) {
	check.Files = sortedUniqueVFS(check.Files)

	for _, param := range check.ExtraParams {
		if !strings.Contains(param, "=") {
			throwFmt("STYLE: extra param requires key=value: %s", param)
		}

		if strings.Contains(param, "custom_clang_format") {
			prefixes := fact(fs, clangFormatPathsFact, lintDartFieldsFile)

			if !slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(project, prefix) }) {
				throwFmt("STYLE: custom clang-format is not allowed in %s", project)
			}
		}
	}
}

func (ctx *GenCtx) javaCPPStyleSuites(jm *JavaModule) []*TestSuite {
	var suites []*TestSuite

	for _, check := range jm.data.styleChecks {
		if !check.CPP || slices.ContainsFunc(suites, func(suite *TestSuite) bool { return suite.testType == check.Name }) {
			continue
		}

		suites = append(suites, ctx.styleSuite(check, jm.path.rel(), jm.data.testEnv, ctx.styleCheckResources(check, ctx.javaResourceGlobals(jm))))
	}

	return suites
}

func cppLinterSource(name string) bool {
	switch path.Ext(name) {
	case ".cpp", ".cxx", ".cc", ".c", ".C", ".h", ".H", ".hh", ".hpp", ".hxx", ".ipp":
		return true
	}

	return false
}

func (e *EmitContext) collectCPPStyleInputs(inputs ...VFS) {
	if !e.ctx.testMode {
		return
	}

	for i := range e.d.styleChecks {
		check := &e.d.styleChecks[i]

		if !check.CPP {
			continue
		}

		for _, input := range inputs {
			if input != 0 && input.isSource() && cppLinterSource(input.relString()) {
				check.Files = append(check.Files, input)
			}
		}
	}
}

func (e *EmitContext) cppStyleInputFiles(file VFS) []VFS {
	seen := map[VFS]bool{}

	var files []VFS
	var visit func(VFS)

	visit = func(input VFS) {
		if seen[input] {
			return
		}

		seen[input] = true

		if input.isSource() {
			if cppLinterSource(input.relString()) {
				files = append(files, input)
			}

			return
		}

		if info := e.codegen.lookup(input); info != nil {
			if info.SourcePath != 0 {
				visit(info.SourcePath)
			}

			for _, dependency := range info.buildInputs() {
				visit(dependency)
			}
		}
	}

	visit(file)

	return files
}

func (e *EmitContext) cppStyleSource(src ANY) ANY {
	return e.cppStyleSourceResolved(src, 0)
}

func (e *EmitContext) cppStyleSourceResolved(src ANY, input VFS) ANY {
	if !e.ctx.testMode || len(e.d.styleChecks) == 0 || !cppLinterSource(src.relOrSelf().string()) {
		return src
	}

	var resolved VFS
	var files []VFS

	for i := range e.d.styleChecks {
		check := &e.d.styleChecks[i]

		if !check.CPP {
			continue
		}

		if resolved == 0 {
			resolved = input

			if resolved == 0 {
				resolved = e.moduleSourceVFS(src)
			}

			files = e.cppStyleInputFiles(resolved)
		}

		check.Files = append(check.Files, files...)
	}

	if resolved != 0 {
		return resolved.any()
	}

	return src
}
