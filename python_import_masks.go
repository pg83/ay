package main

import (
	"crypto/md5"
	enc32 "encoding/base32"
	"strings"
)

var (
	importMaskVariableSTR = internStr(importMaskVariable)
	envImportMaskVariable = internEnv(importMaskVariable)
)

const importMaskVariable = "NO_CHECK_IMPORTS_FOR_VALUE"

type pythonImportMask struct {
	base        STR
	local       bool
	original    string
	hasOriginal bool
	resource    *ResourceItem
}

func initPythonImportMask(env Environment, d *ModuleData) {
	key := envImportMaskVariable

	env.setDefaultString(key, "None")
	d.importMask.base = env.str(key)
}

func setupPythonImportMask(env Environment, d *ModuleData) {
	key := envImportMaskVariable

	if isPyProgramType(d.unit.Type) {
		if d.importMask.local {
			if d.importMask.hasOriginal {
				env.setString(key, "$"+importMaskVariable+" "+d.importMask.original)
			} else {
				env.setANY(key, d.importMask.base.any())
				d.importMask.local = false
			}
		}

		if env.bool(envSANITIZER_TYPE) && !env.is(envSANITIZER_TYPE, strNo) {
			env.setString(key, "")
			d.importMask.local = true
		}
	}
}

func setPythonImportMask(value string, d *ModuleData) {
	d.importMask.local = true
	d.importMask.original = value
	d.importMask.hasOriginal = true
}

func appendPythonImportMask(value string, env Environment, d *ModuleData) string {
	previous := env.string(envImportMaskVariable)

	if !d.importMask.local || previous == "" {
		previous = "$" + importMaskVariable
	}

	if d.importMask.original != "" {
		d.importMask.original += " "
	}

	d.importMask.original += value
	d.importMask.hasOriginal = true
	d.importMask.local = true

	return previous + " " + value
}

func finishPythonImportMask(env Environment, d *ModuleData) {
	raw := env.string(envImportMaskVariable)

	d.noCheckImportsDisabled = strings.TrimSpace(raw) == ""

	if raw == "" || raw == "None" {
		return
	}

	base := runProgramSourceEnv(env, &d.sourceEnv)

	base.setANY(envImportMaskVariable, d.importMask.base.any())

	expanded := expandConfigMacroBody(raw, base)

	for _, mask := range strings.Fields(strings.ReplaceAll(expanded, `${"$"}`, "$")) {
		if mask != `""` && mask != `''` {
			d.noCheckImports = append(d.noCheckImports, internStr(mask).any())
		}
	}

	if len(d.noCheckImports) == 0 {
		d.noCheckImports = append(d.noCheckImports, str5.any())
	}

	sum := md5.Sum([]byte(raw))
	id := strings.ToLower(strings.TrimRight(enc32.StdEncoding.EncodeToString(sum[:]), "="))
	kv := "py/no_check_imports/" + id + "=\"" + raw + "\""

	d.importMask.resource = &ResourceItem{Path: "-", Key: kv}
}

func legacyConfigurationCommand(text string, env Environment, variable, value, base string) CompilerFlagValue {
	var resources []STR
	env.resourceUses = &resources

	depths := map[string]int{}

	var compile func(string, bool, int) []ANY
	compile = func(text string, scalar bool, depth int) []ANY {
		if depth > 50 {
			throwFmt("configuration command expansion is too deep")
		}

		args, _ := commandArgumentExpression(text, func(name string, term bool) ([]ANY, string) {
			definition, _ := env.lookup(name)

			if name == variable {
				definition = value
			}

			if depths[name] != 0 {
				if name != variable || depths[name] != 1 {
					throwFmt("self-contradictory variable definition (%s)", name)
				}

				definition = base
			}

			if scalar || term {
				shape, _ := commandArgumentExpression(definition, func(string, bool) ([]ANY, string) { return []ANY{strVariable.any()}, "" })

				if len(shape) > 1 {
					if depths[name] != 0 {
						throwFmt("unexpected multiargument substitution: %s", name)
					}

					outer := depths

					depths = map[string]int{}

					values := compile(definition, false, depth+1)

					depths = outer

					return values, ""
				}
			}

			depths[name]++

			values := compile(definition, scalar || term, depth+1)

			depths[name]--

			return values, ""
		})

		return args
	}

	args := compile(text, false, 0)

	return CompilerFlagValue{Args: args, Resources: resources}
}

// ADD_CHECK_PY_IMPORTS of build/plugins/ytest.py: the module body has to call it, and
// it leaves the import check out under CPP_ANALYSIS_MODE or with an empty mask.
func pyImportCheckRequested(instance ModuleInstance, d *ModuleData, env Environment) bool {
	return instance.Platform.conf.checksPyImports(d.confModule) && !d.noCheckImportsDisabled && !env.bool(envCppAnalysisMode)
}
