package main

import "fmt"

func macroLimit(d *ModuleData, name STR) (ignored, restricted bool) {
	if d.moduleStmt == nil || d.confModule == nil {
		return false, false
	}

	verdict := d.confModule.verdicts[name]

	return verdict&confMacroIgnored != 0, verdict&confMacroRestricted != 0
}

// A statement of a flattened body whose name the module ignores is not added, and its own body
// is not run (AddStatement and ProcessConfigMacroCalls, devtools/ymake/module_loader.h). The
// name is the one TYmakeConfig::GetSpecMacroName (devtools/ymake/config/config.cpp) gives the
// call: a call that selects a member of a family bears the name of the member, not the generic
// one.
func (d *ModuleData) ignoresCall(platform *Platform, name STR, args []ANY) bool {
	if platform.conf.member(name, args) != nil {
		return false
	}

	ignored, _ := macroLimit(d, name)

	return ignored
}

// The statements of a flattened call that selects a member of a family keep that it does
// (UnknownStmt.Member).
func markMemberCall(platform *Platform, name STR, args []ANY, stmts []Stmt) {
	if platform.conf.member(name, args) == nil {
		return
	}

	for _, s := range stmts {
		if v, ok := s.(*UnknownStmt); ok {
			v.Member = true
		}
	}
}

func policyDrops(d *ModuleData, name STR) bool {
	ignored, restricted := macroLimit(d, name)

	return ignored || restricted
}

func dropsMacro(d *ModuleData, modulePath string, name STR, onWarn func(Warn)) bool {
	ignored, restricted := macroLimit(d, name)

	if !ignored && restricted {
		onWarn(Warn{Kind: WarnMisconfiguration, Message: fmt.Sprintf("%s: %s is not allowed for %s modules", modulePath, name.string(), d.moduleStmt.Name.string())})

		d.restrictedMacros = append(d.restrictedMacros, name)
	}

	return ignored || restricted
}

func (v *UnknownStmt) macroName() STR {
	if v.Name != tokInvalid {
		return v.Name.str()
	}

	return v.Raw
}
