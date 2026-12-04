package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"sort"
	"strings"
)

const (
	yaConfJSONName     = "ya.conf.json"
	yaToolsFormulaTmpl = "build/external_resources/%s/resources.json"
	yaToolSuffix       = ".tool.json"
	yaToolchainSuffix  = ".toolchain.json"
)

var yaToolsConfTools = internStr("TOOLS")

func expandResourceFileArgs(args []ANY, env Environment) []string {
	return anyStrs(expandRootDeferredTokens(args, env, tokenExpandLazy))
}

func expandRootDeferredTokens(args []ANY, env Environment, phase TokenExpansion) []ANY {
	if !slices.ContainsFunc(args, func(arg ANY) bool { return strHasDollar(arg.str().any()) }) {
		return args
	}

	bindir, curdir := env.unbind(envBINDIR), env.unbind(envCURDIR)
	arcadia, build := env.unbind(envARCADIA_ROOT), env.unbind(envARCADIA_BUILD_ROOT)
	expanded := expandTokens(args, env, false, phase)

	env.rebind(envBINDIR, bindir)
	env.rebind(envCURDIR, curdir)
	env.rebind(envARCADIA_ROOT, arcadia)
	env.rebind(envARCADIA_BUILD_ROOT, build)

	return expanded
}

func expandResourceWords(args []ANY, env Environment) []string {
	var expanded []string

	for _, arg := range args {
		value := arg.string()

		if strings.ContainsRune(value, '$') {
			value = expandResourceArgument(value, env)

			for _, word := range strings.Split(value, " ") {
				if word != "" {
					expanded = append(expanded, word)
				}
			}
		} else {
			expanded = append(expanded, value)
		}
	}

	return expanded
}

func resourceWordsAfterFlags(expanded []string) ([]string, bool, bool) {
	dontParse, dontCompress := false, false

	for _, arg := range expanded[:min(2, len(expanded))] {
		dontParse = dontParse || arg == "DONT_PARSE"
		dontCompress = dontCompress || arg == "DONT_COMPRESS"
	}

	start := 0

	if dontParse {
		start++
	}

	if dontCompress {
		start++
	}

	return expanded[start:], dontParse, dontCompress
}

func resourceWordPath(word string) string {
	return strings.ReplaceAll(strings.ReplaceAll(word, "$(S)", "${ARCADIA_ROOT}"), "$(B)", "${ARCADIA_BUILD_ROOT}")
}

func expandResourcePairs(args []ANY, line int, env Environment) ([]ResourcePair, bool, bool) {
	rest, dontParse, dontCompress := resourceWordsAfterFlags(expandResourceWords(args, env))

	if len(rest)%2 != 0 {
		throwFmt("RESOURCE at line %d: argument count after DONT_PARSE/DONT_COMPRESS strip must be even (got %d)", line, len(rest))
	}

	pairs := make([]ResourcePair, 0, len(rest)/2)

	for i := 0; i < len(rest); i += 2 {
		pairs = append(pairs, ResourcePair{Path: resourceWordPath(rest[i]), Key: resourceWordPath(rest[i+1])})
	}

	return pairs, dontParse, dontCompress
}

func expandResourceArgument(value string, env Environment) string {
	return substMacroDeeply(value, nil, env, nil, &substPolicy{emptyUnknown: true, keepModifiers: true, literal: keepDeferredVar})
}

func expandMakeExpression(value string, env Environment, reserved func(string) bool) string {
	return expandMakeExpressionTracked(value, env, reserved, nil)
}

func expandMakeExpressionView(value string, env Environment, reserved func(string) bool, track *SourceTextTracker) string {
	return substMacroDeeplyInto(value, nil, env, nil, &substPolicy{makefile: true, emptyUnknown: true, literal: reserved, track: track}, &makeExprSubstBufs)
}

func expandMakeExpressionTracked(value string, env Environment, reserved func(string) bool, track *SourceTextTracker) string {
	return substMacroDeeply(value, nil, env, nil, &substPolicy{makefile: true, emptyUnknown: true, literal: reserved, track: track})
}

func expandResourceFiles(d *ModuleData, out []ResourceEntry, args []string) []ResourceEntry {
	prefix := ""
	prefixToStrip := ""
	dest := ""
	dontCompress := false
	i := 0

	for i < len(args) {
		tok := args[i]

		switch tok {
		case "DONT_COMPRESS":
			dontCompress = true
			i++
		case "PREFIX":
			if i+1 >= len(args) {
				throwFmt("RESOURCE_FILES: PREFIX is the last token; expected a prefix value")
			}

			prefix = args[i+1]
			dest = ""
			i += 2
		case "DEST":
			if i+1 >= len(args) {
				throwFmt("RESOURCE_FILES: DEST is the last token; expected a dest value")
			}

			dest = args[i+1]
			prefix = ""
			i += 2
		case "STRIP":
			if i+1 >= len(args) {
				throwFmt("RESOURCE_FILES: STRIP is the last token; expected a prefix-to-strip value")
			}

			prefixToStrip = args[i+1]
			i += 2
		default:
			path := tok

			i++

			keyTail := path

			if prefixToStrip != "" && strings.HasPrefix(keyTail, prefixToStrip) {
				keyTail = keyTail[len(prefixToStrip):]
			}

			var fileKey string

			if dest != "" {
				fileKey = d.resStr2("resfs/file/", dest)
			} else {
				fileKey = d.resStr4("resfs/file/", prefix, keyTail, "")
			}

			out = append(out, ResourceEntry{Path: "-", Key: fileKey, SrcPath: path, DontParse: true, DontCompress: dontCompress})
			out = append(out, ResourceEntry{Path: path, Key: fileKey, DontParse: true, DontCompress: dontCompress})
		}
	}

	return out
}

func expandAllResourceFiles(d *ModuleData, out []ResourceEntry, fs *Tree, modulePath string, env Environment, stmt *AllResourceFilesStmt) []ResourceEntry {
	prefix := ""
	strip := ""

	var ext string
	var dirs []ANY

	i := 0

	if !stmt.FromDirs {
		ext = expandStmtTokenAny(stmt.Args[0], env).string()
		i = 1
	}

	for i < len(stmt.Args) {
		switch stmt.Args[i] {
		case kwPREFIX.any():
			if i+1 < len(stmt.Args) {
				prefix = expandStmtTokenAny(stmt.Args[i+1], env).string()
			}

			i += 2
		case kwSTRIP.any():
			if i+1 < len(stmt.Args) {
				strip = expandStmtTokenAny(stmt.Args[i+1], env).string()
			}

			i += 2
		default:
			dirs = append(dirs, stmt.Args[i])
			i++
		}
	}

	suffix := ""

	if !stmt.FromDirs {
		suffix = "." + ext
	}

	rfArgs := make([]string, 0, len(dirs)*8)

	if prefix != "" {
		rfArgs = append(rfArgs, "PREFIX", prefix)
	}

	rfArgs = append(rfArgs, "STRIP", d.resStr4("${ARCADIA_ROOT}/", modulePath, "/", strip))

	dedupers.with(func(deduper *DeDuper) {
		for _, dir := range dirs {
			rel, ok := allResourceDir(modulePath, expandStmtTokenAny(dir, env).string())

			if !ok {
				continue
			}

			globVisit(fs, rel+"/*"+suffix, func(match string, _ bool) {
				if deduper.add(internStr(match).strID()) {
					rfArgs = append(rfArgs, d.resStr2("${ARCADIA_ROOT}/", match))
				}
			})
		}
	})

	return expandResourceFiles(d, out, rfArgs)
}

func allResourceDir(modulePath, dir string) (rel string, ok bool) {
	switch {
	case strings.HasPrefix(dir, "$(S)/"):
		rel = dir[len("$(S)/"):]
	case strings.HasPrefix(dir, "${ARCADIA_ROOT}/"):
		rel = dir[len("${ARCADIA_ROOT}/"):]
	case strings.HasPrefix(dir, "$") || strings.HasPrefix(dir, "/"):
		return "", false
	default:
		rel = modulePath + "/" + dir
	}

	return path.Clean(rel), true
}

func globMatch(fs *Tree, pattern string) []string {
	var matches []string

	globVisit(fs, pattern, func(file string, view bool) {
		if view {
			file = strings.Clone(file)
		}

		matches = append(matches, file)
	})

	return matches
}

func globVisit(fs *Tree, pattern string, visit func(file string, view bool)) {
	dirs := []globDir{{id: strEmpty}}

	var joinBuf [256]byte

	for i := 0; i <= len(pattern); {
		segEnd := pathSegmentEnd(pattern, i)
		seg := pattern[i:segEnd]
		last := segEnd == len(pattern)
		wild := strings.ContainsAny(seg, "*?")

		i = segEnd + 1

		var next []globDir

		for _, gd := range dirs {
			d := gd.text

			if seg == "**" {
				if !last {
					root := cleanRel(d)

					if root == d && gd.id != 0 {
						fs.walkDirID(gd.id, func(rel string, id STR, isDir bool) bool {
							if isDir && id != gd.id {
								next = append(next, globDir{rel, id})
							}

							return true
						})
					} else {
						fs.walk(root, func(rel string, isDir bool) bool {
							if isDir && rel != root {
								next = append(next, globDir{text: rel})
							}

							return true
						})
					}

					next = append(next, gd)

					continue
				}

				visitFiles := func(rel string, _ STR, isDir bool) bool {
					if !isDir {
						visit(rel, true)
					}

					return true
				}

				if cleanRel(d) == d && gd.id != 0 {
					fs.walkDirID(gd.id, visitFiles)
				} else {
					fs.walk(d, func(rel string, isDir bool) bool { return visitFiles(rel, 0, isDir) })
				}

				continue
			}

			if !wild {
				child := joinRelInto(joinBuf[:0], d, seg)
				present, isDir := fs.exists(srcRootRel, bytesString(child))

				if !present {
					continue
				}

				if last {
					if !isDir {
						visit(bytesString(child), true)
					}
				} else if isDir {
					id := internBytes(child)

					next = append(next, globDir{id.string(), id})
				}

				continue
			}

			view := fs.listdir(gd.key())

			for _, packed := range view.names {
				name := STR(packed >> 1).string()

				if !globSegMatch(seg, name) {
					continue
				}

				isDir := packed&1 != 0

				if last {
					if !isDir {
						visit(bytesString(joinRelInto(joinBuf[:0], d, name)), true)
					}
				} else if isDir && d == "" {
					next = append(next, globDir{name, STR(packed >> 1)})
				} else if isDir {
					id := internStr(joinRel(d, name))

					next = append(next, globDir{id.string(), id})
				}
			}
		}

		dirs = next
	}
}

func globSegMatch(pat, name string) bool {
	var px, nx, starPx, starNx int
	starPx = -1

	for nx < len(name) {
		if px < len(pat) && (pat[px] == '?' || pat[px] == name[nx]) {
			px++
			nx++
		} else if px < len(pat) && pat[px] == '*' {
			starPx = px
			starNx = nx
			px++
		} else if starPx != -1 {
			px = starPx + 1
			starNx++
			nx = starNx
		} else {
			return false
		}
	}

	for px < len(pat) && pat[px] == '*' {
		px++
	}

	return px == len(pat)
}

func (d *ModuleData) addYaToolsConf(fs *Tree, conf *Conf, modulePath string, stmt UnknownStmt, onWarn func(Warn)) {
	macro := conf.alias(tokYaToolsConf.str())

	if macro == nil || len(macro.sig.positional) != 1 {
		throwFmt("YA_TOOLS_CONF: missing configured directory parameter")
	}

	binding := conf.state.bind(macro, stmt.Args)

	if binding.failure != "" {
		throwFmt("YA_TOOLS_CONF: %s", binding.failure)
	}

	dir := binding.locals[len(macro.sig.keywords)].values[0].string()
	toolsIndex := macro.sig.keyword(yaToolsConfTools.any())

	var tools []string

	if toolsIndex >= 0 {
		tools = anyStrs(binding.locals[toolsIndex].values)
	}

	report := func(msg string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
	}

	// The older one-argument declaration uses the legacy manifest.
	for _, args := range yaToolsConfResourceFiles(fs, dir, tools, toolsIndex < 0, report) {
		applyResourceFiles(fs, modulePath, args, stmt.Line, d)
	}
}

func yaToolsConfResourceFiles(fs *Tree, confDir string, tools []string, manifest bool, report func(string)) [][]string {
	confDir = strings.TrimRight(confDir, "/")

	confAbs := fs.root() + "/" + confDir

	if present, isDir := fs.exists(srcRootRel, confDir); !present || !isDir {
		report(`Directory "` + confAbs + `" not found`)

		return nil
	}

	var calls [][]string
	formulas := map[string]bool{}

	addFormula := func(formula any, referencedFrom string) {
		f, ok := formula.(string)

		if !ok {
			return
		}

		if !strings.HasPrefix(f, "build/") && !strings.HasPrefix(f, confDir+"/") {
			report(`File "` + f + `" (referenced from ` + referencedFrom + `) must be located in "build" or "` + confDir + `" file tree`)

			return
		}

		if present, _ := fs.exists(srcRootRel, f); !present {
			report(`File "` + fs.root() + "/" + f + `" (referenced from ` + referencedFrom + `) is not found`)

			return
		}

		formulas[f] = true
	}

	addBottles := func(conf map[string]any, configFile string) {
		bottles, ok := conf["bottles"].(map[string]any)

		if !ok {
			throwFmt("YA_TOOLS_CONF: bottles must be an object")
		}

		for name, bottle := range bottles {
			b, ok := bottle.(map[string]any)

			if !ok {
				throwFmt("YA_TOOLS_CONF: bottle %s must be an object", name)
			}

			formula, ok := b["formula"]

			if !ok {
				throwFmt("YA_TOOLS_CONF: bottle %s has no formula", name)
			}

			addFormula(formula, `bottle "`+name+`" in "`+configFile+`"`)
		}
	}

	if manifest {
		confFile := confDir + "/" + yaConfJSONName
		confAbsFile := confAbs + "/" + yaConfJSONName

		if !fs.isFile(srcRootRel, confFile) {
			report(`File "` + confAbsFile + `" not found`)

			return nil
		}

		calls = append(calls, []string{"STRIP", confDir + "/", confFile})
		conf := readJSONObject(fs, confFile)
		simpleTools, _ := conf["simple_tools"].(map[string]any)

		for name, info := range simpleTools {
			tool, _ := info.(map[string]any)

			if resource, ok := tool["resource"].(string); ok {
				name = resource
			}

			addFormula(fmt.Sprintf(yaToolsFormulaTmpl, name), `simple tool "`+name+`" in "`+confAbsFile+`"`)
		}

		addBottles(conf, confAbsFile)
	}

	var resourceFiles []string

	if tiers := confDir + "/tools/internal/tiers.json"; fs.isFile(srcRootRel, tiers) {
		resourceFiles = append(resourceFiles, tiers)
	}

	if registry := confDir + "/tools/internal/ya-tool-registry.json"; !manifest && fs.isFile(srcRootRel, registry) {
		resourceFiles = append(resourceFiles, registry)
	}

	toolsDir := confDir + "/tools/tools/"
	var toolFiles []string

	if len(tools) == 0 {
		toolFiles = ymakeGlob(fs, toolsDir+"**/*"+yaToolSuffix)
	} else {
		slices.Sort(tools)

		for _, tool := range slices.Compact(tools) {
			if strings.ContainsAny(tool, `/\`) {
				report(`Tool name "` + tool + `" must not contain path separators`)

				continue
			}

			rel := toolsDir + tool + yaToolSuffix

			if !fs.isFile(srcRootRel, rel) {
				report(`Tool config "` + fs.root() + "/" + rel + `" is not found`)

				continue
			}

			toolFiles = append(toolFiles, rel)
		}
	}

	for _, rel := range toolFiles {
		resourceFiles = append(resourceFiles, rel)

		tool, _ := readJSONObject(fs, rel)["tool"].(map[string]any)

		if tool["type"] != "simple" {
			continue
		}

		definition, _ := tool["definition"].(map[string]any)
		referencedFrom := `tool config "` + fs.root() + "/" + rel + `"`

		if formula, ok := definition["formula"]; ok {
			addFormula(formula, referencedFrom)
		} else {
			addFormula(fmt.Sprintf(yaToolsFormulaTmpl, strings.TrimSuffix(strings.TrimPrefix(rel, toolsDir), yaToolSuffix)), referencedFrom)
		}
	}

	for _, rel := range ymakeGlob(fs, confDir+"/tools/toolchains/*"+yaToolchainSuffix) {
		resourceFiles = append(resourceFiles, rel)
		addBottles(readJSONObject(fs, rel), fs.root()+"/"+rel)
	}

	if len(resourceFiles) > 0 {
		sort.Strings(resourceFiles)
		calls = append(calls, append([]string{"PREFIX", "yatools", "STRIP", confDir}, resourceFiles...))
	}

	for _, formula := range slices.Sorted(maps.Keys(formulas)) {
		calls = append(calls, []string{formula})
	}

	return calls
}

func readJSONObject(fs *Tree, rel string) map[string]any {
	var m map[string]any

	throw(json.Unmarshal(concatChunks(fs.read(rel)), &m))

	return m
}
