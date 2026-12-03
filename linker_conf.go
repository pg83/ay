package main

import (
	"slices"
	"strconv"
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
	linkerPython            = internStr("\x00link-python").any()
	linkerTarget            = internStr("\x00link-target").any()
	msvcLinkTool            = internStr("\x00msvc-link").any()
	linkerStartPluginInputs = internStr("--start-plugin-inputs").any()
	linkerEndPluginInputs   = internStr("--end-plugin-inputs").any()
)

const (
	linkerEnvPrefix    = "\x00link-env:"
	linkerGlobalPrefix = "\x00link-global:"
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
	PluginInputs                                  [linkCommandCount]LinkPluginArgs
}

type LinkPluginArgs struct {
	args    []ANY
	globals []linkGlobalArg
}

type linkGlobalArg struct {
	index int
	ref   macroRef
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

func (c *Conf) nativeLinkCommands(name string, visit func([]ANY, []macroRef)) bool {
	// Expand the platform portion once. The existing emitters supply the
	// module-specific arguments represented by the placeholders.
	var refs [8]macroRef
	globals := refs[:0]
	policy := substPolicy{command: true, emptyUnknown: true, reserved: keepDeferredVar, rewrite: func(text string, ref macroRef) (string, int) {
		return c.nativeLinkRef(text, ref, &globals)
	}}
	text := substMacroDeeply(c.platformEnv.string(internEnv(name)), nil, c.platformEnv, nil, &policy)
	var args []ANY

	valid := eachShellToken(text, 1, true, func(word STR) {
		if word == 0 {
			visit(args, globals)
			args = args[:0]
		} else {
			args = append(args, pathAny(word))
		}
	})

	if valid {
		visit(args, globals)
	}

	return valid
}

func (p *Platform) loadNativeLinkCommands() {
	for kind, name := range nativeLinkCommandVars {
		var pluginArgs LinkPluginArgs
		var msvc msvcLinkCommand
		valid := p.conf.nativeLinkCommands(name, func(args []ANY, globals []macroRef) {
			if p.MSVC {
				msvc.vfs = msvc.vfs || slices.Contains(args, buildScriptsGenerateWinVfsPy.any())

				if tool := slices.Index(args, msvcLinkTool); tool >= 0 {
					msvc.read(args, tool, p.MSVCTools.Link)
					pluginArgs = linkPluginArgs(args, globals)
				}
			} else if pluginArgs.args == nil && slices.Contains(args, argEndPlugins.any()) {
				pluginArgs = linkPluginArgs(args, globals)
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

func (c *Conf) nativeLinkRef(text string, ref macroRef, globals *[]macroRef) (string, int) {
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
		index := len(*globals)
		*globals = append(*globals, ref)

		return linkerGlobalPrefix + strconv.Itoa(index), ref.end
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
			if end := macroArgsEnd(text[ref.end+1:]); end != 0 {
				return command.cmd, ref.end + 1 + end
			}
		}
	}

	return "", 0
}

func linkPluginArgs(argv []ANY, globals []macroRef) LinkPluginArgs {
	start, end := slices.Index(argv, linkerStartPluginInputs), slices.Index(argv, linkerEndPluginInputs)

	if start < 0 || end <= start {
		return LinkPluginArgs{}
	}

	block := LinkPluginArgs{args: slices.Clone(argv[start : end+1])}

	for i, arg := range block.args {
		if index, ok := strings.CutPrefix(arg.string(), linkerGlobalPrefix); ok {
			if n, err := strconv.Atoi(index); err == nil && n >= 0 && n < len(globals) {
				ref := globals[n]
				// Keep the parsed modifiers without retaining the expanded command text.
				block.globals = append(block.globals, linkGlobalArg{index: i, ref: macroRef{
					flags: ref.flags, prefix: strings.Clone(ref.prefix), suffix: strings.Clone(ref.suffix),
					join: strings.Clone(ref.join), ext: strings.Clone(ref.ext), skipExt: strings.Clone(ref.skipExt),
				}})
			}
		}
	}

	return block
}

func (t LinkPluginArgs) expand(args []ANY, selected []VFS, env Environment, inputs ...[]VFS) ([]ANY, []VFS) {
	if len(t.globals) == 0 {
		return t.args, selected
	}

	start := 0

	for _, global := range t.globals {
		args = append(args, t.args[start:global.index]...)
		args, selected = appendMacroPathArgs(args, selected, &global.ref, env, inputs)
		start = global.index + 1
	}

	return append(args, t.args[start:]...), selected
}

func uniqueLinkPluginInputs(inputs []VFS, existing ...[]VFS) []VFS {
	if len(inputs) == 0 {
		return nil
	}

	out := inputs[:0]

	dedupers.with(func(seen *DeDuper) {
		for _, group := range existing {
			for _, path := range group {
				seen.add(path.strID())
			}
		}

		for _, path := range inputs {
			if seen.add(path.strID()) {
				out = append(out, path)
			}
		}
	})

	return out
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
