package main

import (
	"slices"
	"strings"
)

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

var (
	nativeLinkCommandVars   = [...]string{"LINK_EXE", "LINK_EXEC_DYN_LIB", "LINK_DYN_LIB"}
	linkerPluginInput       = internStr("\x00plugin-input").any()
	linkerPluginInputRel    = internStr("\x00plugin-input-rootrel").any()
	linkerPython            = internStr("\x00link-python").any()
	linkerTarget            = internStr("\x00link-target").any()
	msvcLinkTool            = internStr("\x00msvc-link").any()
	linkerStartPluginInputs = internStr("--start-plugin-inputs").any()
	linkerEndPluginInputs   = internStr("--end-plugin-inputs").any()
)

const linkerEnvPrefix = "\x00link-env:"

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
	PluginInputs                                  [linkCommandCount]LinkPluginArgs
}

type LinkPluginArgs struct {
	args  []ANY
	slots int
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

func (c *Conf) nativeLinkCommands(name string, visit func([]ANY)) bool {
	// Expand the platform portion once. The existing emitters supply the
	// module-specific arguments represented by the placeholders.
	policy := substPolicy{command: true, emptyUnknown: true, reserved: keepDeferredVar, rewrite: c.nativeLinkRef}
	text := substMacroDeeply(c.platformEnv.string(internEnv(name)), nil, c.platformEnv, nil, &policy)
	var args []ANY

	valid := eachShellToken(text, 1, true, func(word STR) {
		if word == 0 {
			visit(args)
			args = args[:0]
		} else {
			args = append(args, pathAny(word))
		}
	})

	if valid {
		visit(args)
	}

	return valid
}

func (p *Platform) loadNativeLinkCommands() {
	for kind, name := range nativeLinkCommandVars {
		var pluginArgs LinkPluginArgs
		var msvc msvcLinkCommand
		valid := p.conf.nativeLinkCommands(name, func(args []ANY) {
			if p.MSVC {
				msvc.vfs = msvc.vfs || slices.Contains(args, buildScriptsGenerateWinVfsPy.any())

				if tool := slices.Index(args, msvcLinkTool); tool >= 0 {
					msvc.read(args, tool, p.MSVCTools.Link)
					pluginArgs = linkPluginArgs(args)
				}
			} else if pluginArgs.args == nil && slices.Contains(args, argEndPlugins.any()) {
				pluginArgs = linkPluginArgs(args)
			}
		})

		if !valid {
			msvc = msvcLinkCommand{invalid: true}
		} else {
			p.Linker.PluginInputs[kind] = pluginArgs
		}

		if p.MSVC {
			p.MSVCTools.Commands[kind] = msvc
		}
	}
}

func (c *Conf) nativeLinkRef(text string, ref macroRef) (string, int) {
	if ref.flags&(modHide|modKeyValue|modRequirements|modCwd|modStdout) != 0 {
		return "", ref.end
	}

	if ref.raw {
		switch {
		case ref.flags&modEnv != 0:
			return "\"" + linkerEnvPrefix + ref.name + "\"", ref.end
		case ref.flags&modInput != 0:
			return "\"$(S)/" + ref.name + "\"", ref.end
		default:
			return "\"" + strings.ReplaceAll(ref.name, "$", "\\$") + "\"", ref.end
		}
	}

	switch ref.name {
	case "SRCS_GLOBAL":
		if ref.ext == ".pyres" {
			if ref.flags&modRootRel != 0 {
				return linkerPluginInputRel.string(), ref.end
			}

			return linkerPluginInput.string(), ref.end
		}

		return "", ref.end
	case "YMAKE_PYTHON3":
		return linkerPython.string(), ref.end
	case "TARGET":
		if ref.flags == 0 {
			return linkerTarget.string(), ref.end
		}
	case "_MSVC_LINK":
		return msvcLinkTool.string(), ref.end
	case "LDFLAGS", "LDFLAGS_GLOBAL", "WHOLE_ARCHIVE_PEERS":
		// These are supplied by each module and are outside the plugin-input block.
		return "", ref.end
	}

	// The native link macros pass a whole-archive list to their .CMD. Its
	// arguments are rendered by the link emitter along with the other module values.
	if ref.flags == 0 && ref.end < len(text) && text[ref.end] == '(' {
		if command := c.program.commands[ref.name]; command != nil {
			if end := strings.IndexByte(text[ref.end+1:], ')'); end >= 0 {
				return command.cmd, ref.end + 2 + end
			}
		}
	}

	return "", 0
}

func linkPluginArgs(argv []ANY) LinkPluginArgs {
	start, end := slices.Index(argv, linkerStartPluginInputs), slices.Index(argv, linkerEndPluginInputs)

	if start < 0 || end <= start {
		return LinkPluginArgs{}
	}

	args := slices.Clone(argv[start : end+1])
	slots := 0

	for _, arg := range args {
		if arg == linkerPluginInput || arg == linkerPluginInputRel {
			slots++
		}
	}

	return LinkPluginArgs{args: args, slots: slots}
}

func (t LinkPluginArgs) append(args []ANY, inputs []VFS) []ANY {
	for _, arg := range t.args {
		switch arg {
		case linkerPluginInput:
			for _, input := range inputs {
				args = append(args, input.any())
			}
		case linkerPluginInputRel:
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
		registerOwnedSlice(args.args)
	}
}
