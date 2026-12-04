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

func (d *ModuleData) collectCPPStyle(fs *Tree, project string, args []ANY, env Environment, onWarn func(Warn)) {
	env.setBool(envUseAllSrcs, true)
	d.headers(fs, project, []ANY{str4.any()}, onWarn)

	if cppStyleDisabled(env) {
		return
	}

	check := cppStyleCheck(args, env)
	definition := fact(fs, cppStyleDefinitionsFact, lintConstantsFile)[check.Name]

	for _, resource := range definition.resources {
		d.peerdirs = append(d.peerdirs, resource.peer.any())
	}

	d.configurationDepends = append(d.configurationDepends, check.Depends...)
	d.styleChecks = append(d.styleChecks, check)
}

func (d *JavaData) collectCPPStyle(fs *Tree, dir string, args []ANY, env Environment) {
	if d.noLint == "none" || cppStyleDisabled(env) {
		return
	}

	check := cppStyleCheck(args, env)
	definition := fact(fs, cppStyleDefinitionsFact, lintConstantsFile)[check.Name]

	for _, resource := range definition.resources {
		d.peerStmts = append(d.peerStmts, JavaPeerSpec{dir: resource.peer})
	}

	for _, file := range headerFiles(fs, dir, []ANY{str4.any()}) {
		check.Files = append(check.Files, file.source())
	}

	d.styleChecks = append(d.styleChecks, check)
}

func cppStyleCheck(args []ANY, env Environment) StyleCheck {
	_, fields := goMacroArgs(args, []string{"DEPENDS", "EXTRA_PARAMS"}, []string{"NAME", "WRAPPER_SCRIPT", "DEFAULT_CONFIGS", "FILE_PROCESSING_TIME", "CONFIG_TYPE"})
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
		ConfigMap: first("DEFAULT_CONFIGS").relOrSelf(), ConfigType: first("CONFIG_TYPE").string(),
		ExtraParams: anyStrs(fields["EXTRA_PARAMS"])}

	if check.ConfigType != "" {
		check.ConfigDir, _ = env.lookupENV(envModuleCommonConfigsDir)
	}

	if value := first("FILE_PROCESSING_TIME"); value != 0 {
		check.FileProcessingTime = throw2(strconv.ParseFloat(value.string(), 64))
	}

	for _, dependency := range fields["DEPENDS"] {
		check.Depends = append(check.Depends, dependency.relOrSelf())
	}

	return check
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
