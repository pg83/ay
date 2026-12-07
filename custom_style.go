package main

import (
	"path"
	"strconv"
	"strings"
)

func styleSourcePath(module, file string) string {
	for _, prefix := range []string{"${ARCADIA_ROOT}/", "$(S)/", "$S/"} {
		if rel, ok := strings.CutPrefix(file, prefix); ok {
			return rel
		}
	}

	return path.Join(module, file)
}

func (d *ModuleData) collectCustomStyle(fs *Tree, module string, args []ANY, env Environment) {
	if styleChecksDisabled(env) {
		return
	}

	limits := map[string]int{
		"NAME": 1, "WRAPPER_SCRIPT": 1, "FILES": -1, "DEPENDS": -1, "CONFIG_TYPE": -1,
		"FILE_PROCESSING_TIME": 1, "EXTRA_PARAMS": -1, "DEFAULT_CONFIGS": 1, "GLOBAL_RESOURCES": -1,
	}

	fields := lintMacroArgs(args, limits)

	var resources []styleResource

	if names := fields["NAME"]; len(names) != 0 {
		resources = lookupStyleDefinition(fs, names[0].textSTR()).resources
		d.addStyleResourcePeers(resources)
	}

	if len(fields["FILES"]) == 0 {
		return
	}

	if len(fields["NAME"]) == 0 || len(fields["WRAPPER_SCRIPT"]) == 0 {
		throwFmt("custom lint: NAME and WRAPPER_SCRIPT require one value each")
	}

	check := StyleCheck{Name: fields["NAME"][0].textSTR(), Wrapper: fields["WRAPPER_SCRIPT"][0].textSTR(),
		Resources: resources, Depends: internStrs(anyStrs(fields["DEPENDS"])), ExtraParams: anyStrs(fields["EXTRA_PARAMS"])}

	for _, fileArg := range fields["FILES"] {
		file := fileArg.string()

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
	check.ConfigMap = internStr(joinAnys(fields["DEFAULT_CONFIGS"], ""))
	check.ConfigType = joinAnys(fields["CONFIG_TYPE"], "")
	check.ConfigDir, _ = env.lookupENV(envModuleCommonConfigsDir)

	if values := fields["FILE_PROCESSING_TIME"]; len(values) != 0 {
		check.FileProcessingTime = throw2(strconv.ParseFloat(values[0].string(), 64))
	}

	d.configurationDepends = append(d.configurationDepends, check.Depends...)
	d.styleChecks = append(d.styleChecks, check)
}

// Each occurrence of a keyword starts a new group in _common.sort_by_keywords.
func lintMacroArgs(args []ANY, limits map[string]int) map[string][]ANY {
	fields := map[string][]ANY{}
	key, limit := "", 0

	for _, arg := range args {
		if name := arg.string(); limits[name] != 0 {
			key, limit = name, limits[name]
		} else if limit != 0 {
			fields[key] = append(fields[key], arg)
			limit--
		}
	}

	return fields
}
