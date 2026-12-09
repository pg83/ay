package main

import (
	"path"
	"slices"
	"strings"
)

// One _USRV_UNPACK_TAR call: the files one unpack action of the module extracts from its
// archive.
type UsrvFile struct {
	DeclSeq  int
	Tar      ANY
	Files    []string
	DepsFile ANY
	Auto     bool
}

// _PROCESS_USRV_FILES (build/internal/plugins/uservices.py) hands the files of a USRV_BUILD
// to _USRV_UNPACK_TAR, whose OUT and OUT_NOAUTO are lists: a file of its own keeps an action
// of its own, while the sources of a small configuration variable (at most five documented
// files under taxi/uservices/gen/taxi_config/variables) and the headers of a client with the
// same documented dependencies share one, the induced dependencies of a shared action being
// the union of theirs -- ymake has no per-output induced_deps for a command with several
// outputs.
func (d *ModuleData) collectUsrvFiles(fs *Tree, modulePath string, args []ANY) {
	noDeps := strNoDeps.any()
	tar, deps := ANY(0), noDeps

	var files, noauto []string

	dst := &files

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case kwFROM.any(), strDepsFile.any():
			key := args[i]

			i++

			if i == len(args) {
				throwFmt("USRV_BUILD: missing %s argument", key.string())
			}

			if key == kwFROM.any() {
				tar = args[i]
			} else {
				deps = args[i]
			}
		case kwOUT_NOAUTO.any():
			dst = &noauto
		default:
			*dst = append(*dst, args[i].string())
		}
	}

	if tar == 0 || tar == strEmpty.any() {
		throwFmt("USRV_BUILD: FROM is required")
	}

	add := func(group []string, auto bool) {
		d.usrvFiles = append(d.usrvFiles, UsrvFile{DeclSeq: d.nextDeclSeq(), Tar: tar, Files: group, DepsFile: deps, Auto: auto})
	}

	if deps == noDeps {
		for _, f := range files {
			add([]string{f}, strings.HasSuffix(f, ".cpp"))
		}

		for _, f := range noauto {
			add([]string{f}, false)
		}

		d.peerdirs = append(d.peerdirs, strTaxiUservicesArcGenUnpackTarUsrvBuildLib.any())

		return
	}

	document := fact(fs, usrvFact, copyFileInputVFSOf(fs, parseModulePathVFS(modulePath), deps).rel())
	dir := modulePath + "/"
	small := document.err == "" && len(document.entries) <= 5 && strings.HasPrefix(dir, "taxi/uservices/gen/taxi_config/variables/")
	client := strings.HasPrefix(dir, "taxi/uservices/gen/clients/")

	type usrvGroup struct {
		key   string
		files []string
		auto  bool
	}

	var groups []usrvGroup

	collect := func(key string, f string, auto bool) {
		for i := range groups {
			if groups[i].key == key {
				groups[i].files = append(groups[i].files, f)

				return
			}
		}

		groups = append(groups, usrvGroup{key: key, files: []string{f}, auto: auto})
	}

	for _, section := range [...]struct {
		files []string
		auto  bool
	}{{files, true}, {noauto, false}} {
		for _, f := range section.files {
			shared := small && strings.HasSuffix(f, ".cpp") || small && strings.HasSuffix(f, ".hpp") || small && strings.HasSuffix(f, ".ipp")

			switch {
			case shared:
				collect(boolKey(section.auto)+"|", f, section.auto)
			case client && strings.HasSuffix(f, ".hpp"):
				// The key of a client header is the sorted document entry it shares with
				// the headers of its action.
				var entry []IncludeDirective

				// A malformed entry is reported when the action is emitted; here it only
				// means the header keeps an action of its own.
				try(func() { entry, _ = document.deps(f) })

				keys := make([]string, 0, len(entry))

				for _, include := range entry {
					keys = append(keys, include.target.string())
				}

				slices.Sort(keys)
				collect(boolKey(section.auto)+"|"+strings.Join(keys, "\x00"), f, section.auto)
			default:
				add([]string{f}, section.auto)
			}
		}
	}

	for _, group := range groups {
		add(group.files, group.auto)
	}

	d.peerdirs = append(d.peerdirs, strTaxiUservicesArcGenUnpackTarUsrvBuildLib.any())
}

func (e *EmitContext) usrvFileDeclared(file UsrvFile) bool {
	if file.DepsFile == strNoDeps.any() {
		return true
	}

	index, malformed := e.ctx.parsers.usrvDepsChecked(copyFileInputVFSOf(e.ctx.fs, e.instance.Path, file.DepsFile))

	if malformed != "" {
		e.reportUsrvDeps("Malformed dependencies JSON `" + pluginArgLiteral(file.DepsFile) + "`: " + malformed)

		return false
	}

	for _, name := range file.Files {
		if index != nil && !index.has(name) {
			e.reportUsrvDeps("Dependencies for " + name + " not found in " + pluginArgLiteral(file.DepsFile))

			return false
		}
	}

	return true
}

func (e *EmitContext) reportUsrvDeps(msg string) {
	e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: msg})
}

func (e *EmitContext) emitUsrvFile(file UsrvFile) {
	na := e.ctx.na
	toolValue := resourceGlobalArgumentValue([]ANY{strUsrvUnpackTarResourceGlobalUnpackTar.any()}, e.peers.ResourceGlobals, &e.ctx.resourceEnv)
	toolArgs := toolValue.Args
	src := e.runProgramInputVFSOf(file.Tar)
	outs := make([]VFS, len(file.Files))

	for i, name := range file.Files {
		outs[i] = copyFileOutputVFS(e.instance.Path.relString(), name)
	}

	var parsed []IncludeDirective

	if file.DepsFile != strNoDeps.any() {
		depFile := copyFileInputVFSOf(e.ctx.fs, e.instance.Path, file.DepsFile)
		document := e.ctx.parsers.usrvDepsID(depFile.rel())

		for _, name := range file.Files {
			deps, ok := document.deps(name)

			if !ok {
				throwFmt("USRV_BUILD: dependencies for %s missing in %s", name, file.DepsFile.string())
			}

			for _, include := range deps {
				if !slices.Contains(parsed, include) {
					parsed = append(parsed, include)
				}
			}
		}
	}

	inputs := na.vfsList(src)

	if producer := e.codegen.lookup(src); producer != nil && producer.ProducerMainOut != 0 && producer.ProducerMainOut != src {
		inputs = na.vfsList(src, producer.ProducerMainOut)
	}

	args := na.anys.alloc(5 + len(outs))[:0]
	args = append(args, toolArgs[0], strSourceArg.any(), src.any(), strTarget2.any(), e.instance.Path.rel().build().any())

	for _, output := range outs {
		args = append(args, output.any())
	}

	na.anys.commit(len(args))

	n := NodeSpec{Node: Node{Platform: e.instance.Platform, KV: &KV{P: pkUT, PC: pcLightCyan, ShowOut: true}, Env: envVarsVCS,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(args), Env: envVarsVCS, Resources: toolValue.Resources}), Inputs: na.rootInputList(inputs), Outputs: na.vfsList(outs...)}}

	e.collectCPPStyleInputs(src)
	e.emitLazyModuleNode(n, nil)

	for i, output := range outs {
		e.collectScriptOutput(output)

		info := e.codegen.mustInfo(output)

		if strings.HasSuffix(file.Files[i], ".proto") || strings.HasSuffix(file.Files[i], ".fbs") {
			info.attributes.parsedIncludes.put(info.id, ParsedIncludeSet{parsedIncludesLocal: parsed})
		} else {
			info.attributes.parsedIncludes.put(info.id, ParsedIncludeSet{parsedIncludesCpp: parsed, parsedIncludesHeader: parsed})
		}

		if file.Auto {
			e.enqueueSrc(SrcMeta{Source: output.any(), Prio: stmtPrioDefault})
		}
	}
}

func usrvAllSources(fs *Tree, module string, args []string) []string {
	var dirs, excludes []string

	recursive, suffix := false, ""
	dst := &dirs

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "RECURSIVE":
			recursive = true
		case "EXCLUDE":
			dst = &excludes
		case "SUFFIX":
			i++

			if i == len(args) {
				throwFmt("USRV_ALL_SRCS: missing SUFFIX")
			}

			suffix = args[i]
		default:
			*dst = append(*dst, args[i])
		}
	}

	if len(dirs) == 0 {
		dirs = []string{"."}
	}

	dirs = dedupKeepOrder(dirs)

	var files []string

	for _, dir := range dirs {
		pattern := path.Join(module, dir) + "/*"

		if recursive {
			pattern += "*/*"
		}

		for _, f := range globMatch(fs, pattern) {
			ext := path.Ext(f)

			if !slices.Contains([]string{".c", ".cc", ".cpp", ".h", ".hpp", ".hxx", ".make"}, ext) || !strings.HasSuffix(strings.TrimSuffix(f, ext), suffix) {
				continue
			}

			rel := strings.TrimPrefix(f, module+"/")

			if rel == "ya.make" {
				continue
			}

			excluded := false

			for _, p := range excludes {
				if sourceGlobMatches(p, rel) {
					excluded = true

					break
				}
			}

			if !excluded {
				if path.Base(f) == "ya.make" {
					throwFmt("USRV_ALL_SRCS: nested module %s", f)
				}

				files = append(files, rel)
			}
		}
	}

	return dedupKeepOrder(files)
}

func sourceGlobMatches(pattern, file string) bool {
	return sourceGlobMatchAt(pattern, 0, file, 0)
}

func sourceGlobMatchAt(p string, i int, f string, j int) bool {
	if i > len(p) {
		return j > len(f)
	}

	pe := pathSegmentEnd(p, i)
	seg := p[i:pe]

	if seg == "**" {
		return sourceGlobMatchAt(p, pe+1, f, j) || j <= len(f) && sourceGlobMatchAt(p, i, f, pathSegmentEnd(f, j)+1)
	}

	if j > len(f) {
		return false
	}

	fe := pathSegmentEnd(f, j)

	return globSegMatch(seg, f[j:fe]) && sourceGlobMatchAt(p, pe+1, f, fe+1)
}

func pathSegmentEnd(s string, i int) int {
	if k := strings.IndexByte(s[i:], '/'); k >= 0 {
		return i + k
	}

	return len(s)
}

func boolKey(v bool) string {
	if v {
		return "OUT"
	}

	return "OUT_NOAUTO"
}
