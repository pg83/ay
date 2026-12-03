package main

import "strings"

var linkerConfNames = []string{
	"_START_GROUP", "_END_GROUP", "BEFORE_PEERS", "AFTER_PEERS",
	"_LD_SRCS_GLOBALS", "_ROOT_FLAGS", "_SONAME_OPTION", "_SONAME_FLAG", "_SHARED_FLAG", "_EXEC_SHARED_FLAG",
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

const (
	linkExe NativeLinkCommand = iota
	linkExecDynLib
	linkDynLib
	linkCommandCount
)

type LinkerConf struct {
	*ConfFile
}

type NativeLinkCommand uint8

type LinkerFlags struct {
	StartGroup, EndGroup, BeforePeers, AfterPeers []ANY
	Globals, Roots, Shared, ExecShared            []ANY
	Soname, Exports                               []ANY
	Script                                        []ANY
	SystemLibs, Intercept, Strip, DCE, ICF, NoPie []ANY
	ArgCount                                      int
	PluginInputs                                  [linkCommandCount][]ANY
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

	env.setString(envExportsFile, "${input:EXPORTS_FILE}")
	env.setString(envSoname, "$_SONAME")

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

	var result LinkerFlags

	read := func(name string) []ANY {
		value := expandStmtToken(env.string(internEnv(name)), env)

		value = strings.ReplaceAll(value, "$(BUILD_ROOT)", "$(B)")
		value = strings.ReplaceAll(value, "$(SOURCE_ROOT)", "$(S)")

		args := shellWordANYs(value)

		result.ArgCount += len(args)

		return args
	}

	result.StartGroup = read("_START_GROUP")
	result.EndGroup = read("_END_GROUP")
	result.BeforePeers = read("BEFORE_PEERS")
	result.AfterPeers = read("AFTER_PEERS")
	result.Globals = read("_LD_SRCS_GLOBALS")
	result.Roots = read("_ROOT_FLAGS")
	result.Shared = read("_SHARED_FLAG")
	result.ExecShared = read("_EXEC_SHARED_FLAG")
	result.Soname = read("_SONAME_FLAG")
	result.Exports = read("EXPORTS_VALUE")
	result.Script = read("LINKER_SCRIPT_VALUE")
	result.SystemLibs = read("C_SYSTEM_LIBRARIES")
	result.Intercept = read("C_SYSTEM_LIBRARIES_INTERCEPT")
	result.Strip = read("LD_STRIP_FLAG")
	result.NoPie = read("_LD_NO_PIE_FLAG")

	if !env.bool(envNoLinkerDce) {
		result.DCE = read("LD_DCE_FLAG")
	}

	if env.bool(envBtMinsizerel) || env.bool(envLinkerIcf) {
		result.ICF = read("LD_ICF_FLAG")
	}

	return result
}

func (c *Conf) linkerPluginInputs(name string) []ANY {
	const start, end = "--start-plugin-inputs", "--end-plugin-inputs"

	env := c.platformEnv
	seen := map[string]bool{}

	var args []ANY
	var walk func(string)

	walk = func(text string) {
		if _, tail, found := strings.Cut(text, start); found {
			if body, _, closed := strings.Cut(tail, end); closed {
				args = shellWordANYs(start + env.expandVariable(body) + end)

				return
			}
		}

		scanCommandRefs(text, func(name string, call bool) {
			if args != nil || seen[name] {
				return
			}

			seen[name] = true

			if call {
				if command := c.program.commands[name]; command != nil {
					walk(command.cmd)
				}
			} else {
				walk(env.string(internEnv(name)))
			}
		})
	}

	walk(env.string(internEnv(name)))

	return args
}

func appendLinkPluginInputs(args, template []ANY, inputs []VFS) []ANY {
	for _, arg := range template {
		switch arg {
		case strExtPyresSRCSGLOBAL.any():
			for _, input := range inputs {
				args = append(args, input.any())
			}
		case strQeRootrelExtPyresSRCSGLOBAL.any():
			for _, input := range inputs {
				args = append(args, input.rel().any())
			}
		default:
			args = append(args, arg)
		}
	}

	return args
}

func appendLinkerGlobals(args []ANY, flags LinkerFlags, archives, objects []VFS) []ANY {
	for _, arg := range flags.Globals {
		var paths []VFS

		switch arg {
		case strRootrelExtASRCSGLOBAL.any():
			paths = archives
		case strRootrelExtOSRCSGLOBAL.any():
			paths = objects
		case strRootrelExtSuppSRCSGLOBAL.any():
		default:
			args = append(args, arg)
		}

		for _, path := range paths {
			args = append(args, path.rel().any())
		}
	}

	return args
}

func appendLinkerScripts(args, template []ANY, scripts []VFS) []ANY {
	for _, arg := range template {
		if arg != strExtLdPreTSRCSGLOBAL.any() {
			args = append(args, arg)

			continue
		}

		for _, script := range scripts {
			args = append(args, internV("-T", script.string()).any())
		}
	}

	return args
}

func appendLinkerTemplate(args, template []ANY, variable, value string) []ANY {
	for _, arg := range template {
		if strings.Contains(arg.string(), variable) {
			if value != "" {
				args = append(args, internAny(strings.ReplaceAll(arg.string(), variable, value)))
			}
		} else {
			args = append(args, arg)
		}
	}

	return args
}

func (f LinkerFlags) registerOwned() {
	for _, args := range [][]ANY{f.StartGroup, f.EndGroup, f.BeforePeers, f.AfterPeers, f.Globals, f.Roots, f.Shared, f.ExecShared, f.Soname, f.Exports, f.Script, f.SystemLibs, f.Intercept, f.Strip, f.DCE, f.ICF, f.NoPie} {
		registerOwnedSlice(args)
	}

	for _, args := range f.PluginInputs {
		registerOwnedSlice(args)
	}
}
