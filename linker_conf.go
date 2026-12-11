package main

import "strings"

var linkerConfNames = []string{
	"_START_GROUP", "_END_GROUP", "BEFORE_PEERS", "AFTER_PEERS",
	"_LD_SRCS_GLOBALS", "_ROOT_FLAGS", "_SONAME_OPTION", "_SONAME_FLAG", "_SHARED_FLAG",
	"LD_STRIP_FLAG", "_LD_DCE_FLAG_GC_SECTIONS", "_LD_DCE_FLAG_PRINT_SECTIONS", "LD_DCE_FLAG",
	"_LD_ICF_FLAG", "_LD_ICF_FLAG_PRINT_SECTIONS", "LD_ICF_FLAG", "_LD_NO_PIE_FLAG",
	"_LD_USE_STDLIB", "_C_SYSTEM_LIBRARIES", "C_SYSTEM_LIBRARIES", "C_SYSTEM_LIBRARIES_INTERCEPT",
	"LD_EXPORT_ALL_DYNAMIC_SYMBOLS_FLAG", "EXPORTS_VALUE", "LINKER_SCRIPT_VALUE",
}

var linkerConfNameSet = func() map[ENV]bool {
	set := make(map[ENV]bool, len(linkerConfNames))

	for _, name := range linkerConfNames {
		set[internEnv(name)] = true
	}

	return set
}()

type LinkerConf struct {
	*ConfFile
}

// The system libraries of the platform, which the external link of a go program takes
// (C_SYSTEM_LIBRARIES of build/conf/linkers/ld.conf); the link of a C++ module renders the
// command of the module.
type LinkerFlags struct {
	SystemLibs []ANY
}

func readLinkerConf(pm *IncludeParserManager) *LinkerConf {
	if !pm.fs.isFile(srcRootRel, ldConfRel) {
		throwFmt("linker conf: %s is missing", ldConfRel)
	}

	return &LinkerConf{pm.confFile(ldConfRel)}
}

func (c *LinkerConf) flags(p *Platform) LinkerFlags {
	env := p.ifEnv.clone()

	for _, name := range linkerConfNames {
		env.setString(internEnv(name), "")
	}

	if !env.hasBindingID(envLinkerId) {
		env.setString(envLinkerId, env.string(envDefaultLinkerId))
	}

	c.activeStatements(env, func(key ENV) bool { return linkerConfNameSet[key] }, func(a ConfStmt) {
		value := a.value

		if a.op == confAppend {
			value = env.string(a.name) + " " + value
		}

		env.setString(a.name, value)
	})

	for _, name := range linkerConfNames {
		key := internEnv(name)

		if value, ok := p.Flags[key]; ok {
			env.setStringID(key, value)
		}
	}

	value := expandStmtToken(env.string(internEnv("C_SYSTEM_LIBRARIES")), env)

	value = strings.ReplaceAll(value, "$(BUILD_ROOT)", "$(B)")
	value = strings.ReplaceAll(value, "$(SOURCE_ROOT)", "$(S)")

	return LinkerFlags{SystemLibs: shellWordANYs(value)}
}

func (f LinkerFlags) registerOwned() {
	registerOwnedSlice(f.SystemLibs)
}
