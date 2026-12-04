package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
)

var (
	//go:embed ya_tools_conf.py
	yaToolsConfAnalyzer string
	yaToolsConfPlugin   = internStr("build/plugins/res.py")
)

var yaToolsConfFact = newFact("ya-tools-conf", 1, func(rel string, data [][]byte, w *FactWriter) {
	cmd := exec.Command("python3", "-IS", "-c", yaToolsConfAnalyzer)

	cmd.Stdin = bytes.NewReader(concatChunks(data))

	out, err := cmd.Output()

	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, bytes.TrimSpace(exit.Stderr))
	}

	throw(err)
	var contract YaToolsConfContract

	throw(json.Unmarshal(out, &contract))
	w.text(contract.Manifest)
	w.text(contract.ToolsDir)
	w.text(contract.ToolSuffix)
	w.text(contract.ChainsDir)
	w.text(contract.ChainSuffix)
	w.text(contract.ResourcePrefix)
	w.text(contract.FormulaPrefix)
	w.text(contract.FormulaSuffix)
	w.flag(contract.AcceptsTools)
	w.int(uint32(len(contract.SpecialFiles)))

	for _, path := range contract.SpecialFiles {
		w.text(path)
	}
}, func(r *FactReader, _ string) YaToolsConfContract {
	return YaToolsConfContract{
		Manifest:       r.text(),
		ToolsDir:       r.text(),
		ToolSuffix:     r.text(),
		ChainsDir:      r.text(),
		ChainSuffix:    r.text(),
		ResourcePrefix: r.text(),
		FormulaPrefix:  r.text(),
		FormulaSuffix:  r.text(),
		AcceptsTools:   r.int() != 0,
		SpecialFiles:   r.texts(int(r.int())),
	}
})

type YaToolsConfContract struct {
	Manifest       string
	SpecialFiles   []string
	ToolsDir       string
	ToolSuffix     string
	ChainsDir      string
	ChainSuffix    string
	ResourcePrefix string
	FormulaPrefix  string
	FormulaSuffix  string
	AcceptsTools   bool
}

func (d *ModuleData) addYaToolsConf(fs *Tree, modulePath string, stmt UnknownStmt, onWarn func(Warn)) {
	where := makeFileWhere(modulePath)
	contract := fact(fs, yaToolsConfFact, yaToolsConfPlugin)

	report := func(msg string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: msg})
	}

	fail := func(msg string) {
		name := tokYaToolsConfPlugin.string()
		text := name + "(" + joinAnys(stmt.Args, " ") + ") was not processed properly: " + msg + ". Skip " + name

		onWarn(Warn{Kind: WarnSyntax, Where: where, Error: text})
	}

	if len(stmt.Args) == 0 {
		fail("_YA_TOOLS_CONF() missing 1 required positional argument: 'conf_dir'")

		return
	}

	if !contract.AcceptsTools && len(stmt.Args) > 1 {
		fail(fmt.Sprintf("_YA_TOOLS_CONF() takes 2 positional arguments but %d were given", len(stmt.Args)+1))

		return
	}

	contract.resourceFiles(fs, stmt.Args[0].string(), anyStrs(stmt.Args[1:]), report, fail, func(args []string) {
		applyResourceFiles(fs, modulePath, args, stmt.Line, d)
	})
}

func (c YaToolsConfContract) resourceFiles(fs *Tree, confDir string, tools []string, report, fail func(string), emit func([]string)) {
	confDir = strings.TrimRight(confDir, "/")

	confAbs := fs.root() + "/" + confDir

	if !fs.isDir(srcRootRel, confDir) {
		report(`Directory "` + confAbs + `" not found`)

		return
	}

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

	if c.Manifest != "" {
		confFile := confDir + "/" + c.Manifest
		confAbsFile := confAbs + "/" + c.Manifest

		if !fs.isFile(srcRootRel, confFile) {
			report(`File "` + confAbsFile + `" not found`)

			return
		}

		emit([]string{"STRIP", confDir + "/", confFile})

		conf, ok := readYaToolsJSONObject(fs, confFile, "items", fail)

		if !ok || !c.addSimpleTools(conf, confAbsFile, addFormula, fail) || !addYaToolsBottles(conf, confAbsFile, addFormula, fail) {
			return
		}
	}

	var resourceFiles []string

	for _, name := range c.SpecialFiles {
		if rel := confDir + "/" + name; fs.isFile(srcRootRel, rel) {
			resourceFiles = append(resourceFiles, rel)
		}
	}

	toolsDir := confDir + "/" + c.ToolsDir

	addTool := func(rel string) bool {
		resourceFiles = append(resourceFiles, rel)

		toolFile, ok := readYaToolsJSONObject(fs, rel, "get", fail)

		if !ok {
			return false
		}

		typ, exists := toolFile["tool"]

		if !exists {
			return true
		}

		tool, ok := typ.(map[string]any)

		if !ok {
			fail(yaToolsAttributeError(typ, "get"))

			return false
		}

		if tool["type"] != "simple" {
			return true
		}

		definition, _ := tool["definition"].(map[string]any)
		formula, explicit := definition["formula"]

		if !explicit {
			name := strings.TrimSuffix(strings.TrimPrefix(rel, toolsDir+"/"), c.ToolSuffix)

			formula = c.FormulaPrefix + name + c.FormulaSuffix
		}

		addFormula(formula, `tool config "`+fs.root()+"/"+rel+`"`)

		return true
	}

	if len(tools) == 0 {
		if !visitYaToolFiles(fs, toolsDir, c.ToolSuffix, addTool) {
			return
		}
	} else {
		var selected []string

		slices.Sort(tools)

		for _, tool := range slices.Compact(tools) {
			if strings.ContainsAny(tool, `/\`) {
				report(`Tool name "` + tool + `" must not contain path separators`)

				continue
			}

			rel := toolsDir + "/" + tool + c.ToolSuffix

			if !fs.isFile(srcRootRel, rel) {
				report(`Tool config "` + fs.root() + "/" + rel + `" is not found`)

				continue
			}

			selected = append(selected, rel)
		}

		for _, rel := range selected {
			if !addTool(rel) {
				return
			}
		}
	}

	chainsDir := confDir + "/" + c.ChainsDir

	for _, packed := range fs.listdir(dirKey(chainsDir)).names {
		name := STR(packed >> 1).string()

		if packed&1 != 0 || !strings.HasSuffix(name, c.ChainSuffix) {
			continue
		}

		rel := chainsDir + "/" + name

		resourceFiles = append(resourceFiles, rel)

		chain, ok := readYaToolsJSONObject(fs, rel, "items", fail)

		if !ok || !addYaToolsBottles(chain, fs.root()+"/"+rel, addFormula, fail) {
			return
		}
	}

	if len(resourceFiles) != 0 {
		slices.Sort(resourceFiles)
		emit(append([]string{"PREFIX", c.ResourcePrefix, "STRIP", confDir}, resourceFiles...))
	}

	for _, formula := range slices.Sorted(maps.Keys(formulas)) {
		emit([]string{formula})
	}
}

func visitYaToolFiles(fs *Tree, dir, suffix string, visit func(string) bool) bool {
	entries := fs.listdir(dirKey(dir)).names

	for _, packed := range entries {
		name := STR(packed >> 1).string()

		if packed&1 == 0 && strings.HasSuffix(name, suffix) && !visit(dir+"/"+name) {
			return false
		}
	}

	for _, packed := range entries {
		if packed&1 != 0 && !visitYaToolFiles(fs, dir+"/"+STR(packed>>1).string(), suffix, visit) {
			return false
		}
	}

	return true
}

func readYaToolsJSONObject(fs *Tree, rel, method string, fail func(string)) (map[string]any, bool) {
	parsed := fact(fs, jsonFact, internStr(rel))

	if parsed.Error != nil {
		err := parsed.Error.asError().(JSONFactError)
		message := err.python

		if message == "" {
			message = err.message
		}

		fail(message)

		return nil, false
	}

	object, ok := parsed.Value.(map[string]any)

	if !ok {
		fail(yaToolsAttributeError(parsed.Value, method))
	}

	return object, ok
}

func (c YaToolsConfContract) addSimpleTools(conf map[string]any, file string, addFormula func(any, string), fail func(string)) bool {
	section, present := conf["simple_tools"]

	if !present {
		return true
	}

	tools, ok := section.(map[string]any)

	if !ok {
		fail(yaToolsAttributeError(section, "items"))

		return false
	}

	for _, name := range slices.Sorted(maps.Keys(tools)) {
		tool, ok := tools[name].(map[string]any)

		if !ok {
			fail(yaToolsAttributeError(tools[name], "get"))

			return false
		}

		alias := name

		if resource, ok := tool["resource"].(string); ok {
			alias = resource
		}

		addFormula(c.FormulaPrefix+alias+c.FormulaSuffix, `simple tool "`+name+`" in "`+file+`"`)
	}

	return true
}

func addYaToolsBottles(conf map[string]any, file string, addFormula func(any, string), fail func(string)) bool {
	section, present := conf["bottles"]

	if !present {
		fail("'bottles'")

		return false
	}

	bottles, ok := section.(map[string]any)

	if !ok {
		fail(yaToolsAttributeError(section, "items"))

		return false
	}

	for _, name := range slices.Sorted(maps.Keys(bottles)) {
		bottle, _ := bottles[name].(map[string]any)
		formula, present := bottle["formula"]

		if !present {
			fail("'formula'")

			return false
		}

		addFormula(formula, `bottle "`+name+`" in "`+file+`"`)
	}

	return true
}

func yaToolsAttributeError(value any, method string) string {
	name := pythonTypeName(value)

	if _, ok := value.(string); ok {
		name = "str"
	}

	return "'" + name + "' object has no attribute '" + method + "'"
}
