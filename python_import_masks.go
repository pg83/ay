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

type PythonImportMask struct {
	base     STR
	local    bool
	resource *ResourceItem
}

func initPythonImportMask(env Environment, d *ModuleData) {
	key := envImportMaskVariable

	env.setDefaultString(key, "None")
	d.importMask.base = env.str(key)
}

func appendPythonImportMask(value string, env Environment, d *ModuleData) string {
	previous := env.string(envImportMaskVariable)

	if !d.importMask.local || previous == "" {
		previous = "$" + importMaskVariable
	}

	d.importMask.local = true

	return previous + " " + value
}

func (d *ModuleData) finishPythonImportMask(env, inherited Environment, warn func(Warn)) {
	raw := env.string(envImportMaskVariable)

	if raw == "" || raw == "None" {
		return
	}

	sum := md5.Sum([]byte(raw))
	id := strings.ToLower(strings.TrimRight(enc32.StdEncoding.EncodeToString(sum[:]), "="))
	item := &ResourceItem{Path: "-", Key: "py/no_check_imports/" + id + "=\"" + raw + "\""}

	if strings.ContainsRune(raw, '$') {
		var deferred bool

		if err := try(func() { item.ExpandedCmd = d.compilePythonImportMask(item.Key, env, inherited, &deferred) }); err != nil {
			warn(Warn{Kind: WarnSyntax, Where: makeFileWhere(d.pathID.string()), Error: "_REGISTER_NO_CHECK_IMPORTS(): " + err.Error()})

			return
		}

		if deferred {
			item.ExpandedCmd = CompilerFlagValue{}
		}
	}

	d.importMask.resource = item
}

func (d *ModuleData) expandPythonImportSkips(env Environment) {
	raw := env.string(envImportMaskVariable)

	if raw == "None" {
		return
	}

	expanded := raw

	if strings.ContainsRune(raw, '$') {
		base := runProgramSourceEnv(env, &d.sourceEnv)

		base.setANY(envImportMaskVariable, d.importMask.base.any())
		expanded = expandConfigMacroBody(raw, base)
	}

	for _, mask := range strings.Fields(strings.ReplaceAll(expanded, `${"$"}`, "$")) {
		if mask != `""` && mask != `''` {
			d.noCheckImports = append(d.noCheckImports, internStr(mask).any())
		}
	}

	if len(d.noCheckImports) == 0 {
		d.noCheckImports = append(d.noCheckImports, str5.any())
	}
}

func (d *ModuleData) compilePythonImportMask(text string, env, inherited Environment, deferred *bool) CompilerFlagValue {
	var resources []STR
	env.resourceUses = &resources

	depths := map[string]int{}

	var compile func(string, bool, int) []ANY
	compile = func(text string, scalar bool, depth int) []ANY {
		if depth > 50 {
			throwFmt("configuration command expansion is too deep")
		}

		args, _ := commandArgumentExpression(text, func(name string, term bool) ([]ANY, string) {
			if deferred != nil && runProgramReservedVariable(name) {
				*deferred = true

				return nil, ""
			}

			id := internedEnv(name)
			definition, _ := env.lookupENV(id)

			if depths[name] != 0 {
				base, inheritedBinding := inherited.lookupENV(id)
				local := d.setVars.has(id.str())

				if id == envImportMaskVariable {
					base, inheritedBinding = d.importMask.base.string(), d.importMask.base != 0
					local = d.importMask.local
				}

				if depths[name] != 1 || !inheritedBinding || !local && base == definition {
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
