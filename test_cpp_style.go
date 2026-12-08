package main

import (
	"path"
	"slices"
	"strconv"
	"strings"
)

func (d *ModuleData) collectCPPStyle(stmt UnknownStmt, env Environment) {
	d.styleChecks = append(d.styleChecks, cppStyleCheck(d.conf, &d.confMacroDepth, stmt, env))
}

func (d *JavaData) collectCPPStyle(fs *Tree, conf *Conf, dir string, stmt UnknownStmt, env Environment) {
	check := cppStyleCheck(conf, &d.confMacroDepth, stmt, env)

	for _, file := range headerFiles(fs, dir, []ANY{str4.any()}) {
		check.Files = append(check.Files, file.source())
	}

	d.styleChecks = append(d.styleChecks, check)
}

func cppStyleCheck(conf *Conf, depth *int, stmt UnknownStmt, env Environment) StyleCheck {
	check := StyleCheck{CPP: true}
	name := stmt.macroName()
	macro := conf.alias(name)

	if macro == nil {
		throwFmt("%s: the configuration has no such style macro", name.string())
	}

	stmt.Raw = name

	var visit func(callee STR, args []ANY)

	visit = func(callee STR, args []ANY) {
		if callee != strAddCppLinterCheck {
			if nested := conf.alias(callee); nested != nil {
				conf.macroCalls(nested, UnknownStmt{Raw: callee, Args: args}, env, depth, func(Warn) {}, "", visit)
			}

			return
		}

		key := ANY(0)

		for _, arg := range args {
			switch arg {
			case kwNAME.any(), strWrapperScript2.any(), kwDEPENDS.any(), strDefaultConfigs.any(), strFileProcessingTime.any(), strExtraParams.any(), kwCONFIG_TYPE.any():
				key = arg

				continue
			}

			switch key {
			case kwNAME.any():
				check.Name, key = arg.str(), 0
			case strWrapperScript2.any():
				check.Wrapper, key = arg.str(), 0
			case kwDEPENDS.any():
				check.Depends = append(check.Depends, arg.str())
			case strDefaultConfigs.any():
				check.ConfigMap, key = arg.str(), 0
			case strFileProcessingTime.any():
				check.FileProcessingTime, key = throw2(strconv.ParseFloat(arg.string(), 64)), 0
			case strExtraParams.any():
				check.ExtraParams = append(check.ExtraParams, arg.string())
			case kwCONFIG_TYPE.any():
				check.ConfigType, key = arg.string(), 0
				check.ConfigDir, _ = env.lookupENV(envModuleCommonConfigsDir)
			}
		}
	}

	conf.macroCalls(macro, stmt, env, depth, func(Warn) {}, "", visit)

	if check.Name == 0 {
		throwFmt("%s: the macro does not declare a C++ linter check", name.string())
	}

	switch check.Name {
	case strClangFormat:
		check.Resource, check.Peer = strClangFormatResourceGlobal, strBuildPlatformClangFormat.string()
	case strStrictfmt:
		check.Resource, check.Peer = strStrictfmtResourceGlobal, "build/external_resources/strictfmt"
	}

	return check
}

func prepareCPPStyle(check *StyleCheck, project string) {
	check.Files = sortedUniqueVFS(check.Files)

	if slices.ContainsFunc(check.ExtraParams, func(param string) bool { return strings.Contains(param, "custom_clang_format") }) && !customClangFormatAllowed(project) {
		throwFmt("STYLE: custom clang-format is not allowed in %s", project)
	}
}

func (ctx *GenCtx) javaCPPStyleSuites(jm *JavaModule) []*TestSuite {
	var suites []*TestSuite

	for _, check := range jm.data.styleChecks {
		if !check.CPP || slices.ContainsFunc(suites, func(suite *TestSuite) bool { return suite.testType == check.Name }) {
			continue
		}

		suites = append(suites, ctx.styleSuite(check, jm.path.rel(), jm.data.testEnv, styleCheckResources(check, ctx.javaResourceGlobals(jm))))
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

func customClangFormatAllowed(project string) bool {
	for _, prefix := range [...]string{"adfox", "ads", "alice/agents/booking", "bigrt", "grut", "quality/antifraud", "quality/circle_metrics", "quality/user_sessions", "quality/webfresh",
		"search/web/configurable_rearrange", "yabs", "maps", "yt"} {
		if strings.HasPrefix(project, prefix) {
			return true
		}
	}

	return false
}
