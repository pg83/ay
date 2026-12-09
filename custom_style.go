package main

import (
	"path"
	"strconv"
	"strings"
)

// LINTER_TO_GLOBAL_RESOURCES (build/plugins/lib/test_const/__init__.py): the resource a
// linter runs from, by the name of the linter. _ADD_CUSTOM_EXPLICIT_LINTER_CHECK
// (build/plugins/ytest.py) peers its directory and LintGlobalResources
// (build/plugins/_dart_fields.py) lists its variable for the check.
var linterGlobalResources = map[string]struct {
	peer     string
	resource STR
}{
	"black":             {"build/external_resources/black", strBlackResourceGlobal},
	"ruff":              {"build/external_resources/ruff", strRuffResourceGlobal},
	"flake8":            {"build/external_resources/flake8_py3", strFlake8Py3ResourceGlobal},
	"clang_format":      {"build/platform/clang/clang-format", strClangFormatResourceGlobal},
	"strictfmt":         {"build/external_resources/strictfmt", strStrictfmtResourceGlobal},
	"clang_format_json": {"build/platform/clang/clang-format", strClangFormatResourceGlobal},
	"yamlfmt":           {"build/external_resources/yamlfmt", strYamlfmtResourceGlobal},
	"yqlfmt":            {"build/external_resources/yql-lint", strYqlLintResourceGlobal},
	"detekt":            {"build/platform/java/detekt", strDetektResourceGlobal},
}

func styleSourcePath(module, file string) string {
	for _, prefix := range []string{"${ARCADIA_ROOT}/", "$(S)/", "$S/"} {
		if rel, ok := strings.CutPrefix(file, prefix); ok {
			return rel
		}
	}

	return path.Join(module, file)
}

func (d *ModuleData) collectCustomStyle(module string, args []ANY, env Environment) {
	noLint, _ := env.lookupENV(envNoLintValue)

	if noLint == "none" || noLint == "none_internal" || env.is(envTidy, strYes) {
		return
	}

	limits := map[string]int{
		"NAME": 1, "WRAPPER_SCRIPT": 1, "FILES": -1, "DEPENDS": -1, "CONFIG_TYPE": -1,
		"FILE_PROCESSING_TIME": 1, "EXTRA_PARAMS": -1, "DEFAULT_CONFIGS": 1, "GLOBAL_RESOURCES": -1,
	}

	fields := map[string][]string{}
	key, limit := "", -1

	for _, arg := range args {
		value := arg.string()

		if n, ok := limits[value]; ok {
			key, limit = value, n

			continue
		}

		if limit == 0 {
			key, limit = "", -1
		}

		if key != "" {
			fields[key] = append(fields[key], value)
			limit--
		}
	}

	if len(fields["FILES"]) == 0 {
		return
	}

	if len(fields["NAME"]) == 0 || len(fields["WRAPPER_SCRIPT"]) == 0 {
		throwFmt("custom lint: NAME and WRAPPER_SCRIPT require one value each")
	}

	check := StyleCheck{Name: internStr(fields["NAME"][0]), Wrapper: internStr(fields["WRAPPER_SCRIPT"][0]), Depends: internStrs(fields["DEPENDS"]), ExtraParams: fields["EXTRA_PARAMS"]}

	for _, file := range fields["FILES"] {
		if strings.HasSuffix(file, "ya.make") {
			throwFmt("custom lint: can't have ya.make in collected files")
		}

		if strings.HasPrefix(file, "$(B)/") || strings.HasPrefix(file, "$B/") {
			continue
		}

		check.Files = append(check.Files, source(styleSourcePath(module, file)))
	}

	for _, param := range check.ExtraParams {
		if !strings.Contains(param, "=") {
			throwFmt("custom lint: extra param requires key=value: %s", param)
		}
	}

	check.Files = sortedUniqueVFS(check.Files)
	check.ConfigMap = internStr(strings.Join(fields["DEFAULT_CONFIGS"], ""))
	check.ConfigType = strings.Join(fields["CONFIG_TYPE"], "")
	check.ConfigDir, _ = env.lookupENV(envModuleCommonConfigsDir)

	if values := fields["FILE_PROCESSING_TIME"]; len(values) != 0 {
		check.FileProcessingTime = throw2(strconv.ParseFloat(values[0], 64))
	}

	if linter, ok := linterGlobalResources[check.Name.string()]; ok {
		check.Peer, check.Resource = linter.peer, linter.resource
		d.peerdirs = append(d.peerdirs, internStr(linter.peer).any())
	}

	d.configurationDepends = append(d.configurationDepends, check.Depends...)
	d.styleChecks = append(d.styleChecks, check)
}
