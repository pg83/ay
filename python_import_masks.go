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
	raw         string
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

	d.importMask.raw = raw

	sum := md5.Sum([]byte(raw))
	id := strings.ToLower(strings.TrimRight(enc32.StdEncoding.EncodeToString(sum[:]), "="))
	kv := "py/no_check_imports/" + id + "=\"" + raw + "\""

	d.importMask.resource = &ResourceItem{Path: "-", Key: kv}
}

// The import test reads the masks with get_values_list(unit, 'NO_CHECK_IMPORTS_FOR_VALUE')
// of build/plugins/_dart_fields.py, which expands them with unit.get_subst: only the dart
// of the import test does, so a mask that expansion rejects fails that test alone.
func pythonImportMasks(env Environment, d *ModuleData) []ANY {
	if d.importMask.resource == nil {
		return nil
	}

	var scratch EnvStore

	base := runProgramSourceEnv(env, &scratch)

	base.setANY(envImportMaskVariable, d.importMask.base.any())

	var masks []ANY

	for _, mask := range strings.Fields(strings.ReplaceAll(expandConfigMacroBody(d.importMask.raw, base), `${"$"}`, "$")) {
		if mask != `""` && mask != `''` {
			masks = append(masks, internStr(mask).any())
		}
	}

	if len(masks) == 0 {
		masks = append(masks, str5.any())
	}

	return masks
}

// TCommands::TInliner::GetVariableDefinition (devtools/ymake/command_store.cpp) expands a
// variable met again inside its own definition with the definition it shadows (BaseVal):
// the value of the configuration for a variable the module sets. A variable that shadows
// nothing, or a deeper self-reference, is a "self-contradictory variable definition".
func legacyConfigurationCommand(text string, env, inherited Environment, variable, value, base string) CompilerFlagValue {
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
				shadowed, ok := base, name == variable

				if !ok {
					shadowed, ok = inherited.lookup(name)
					ok = ok && shadowed != definition
				}

				if !ok || depths[name] != 1 {
					throwFmt("self-contradictory variable definition (%s)", name)
				}

				definition = shadowed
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
