package main

import (
	"bytes"
	_ "embed"
	"os/exec"
	"strings"
)

//go:embed python_import_checks.py
var pythonImportAnalyzer string

var (
	strAddCheckPyImports = internStr("ADD_CHECK_PY_IMPORTS")
	pythonBuildPlugin    = internStr("build/plugins/pybuild.py")
	pythonTestPlugin     = internStr("build/plugins/ytest.py")
)

type pythonImportCheckState uint8

const (
	pythonImportRequested pythonImportCheckState = iota + 1
	pythonImportSuite
	pythonImportSkipped
)

type pythonImportHooks uint32

const (
	pythonImportFromSources pythonImportHooks = 1 << iota
	pythonImportFromMain
	pythonImportFromProgram
	pythonImportDart
	pythonImportDisablePy2
	pythonImportSkipExternal
)

type pythonImportPlugin struct {
	hooks pythonImportHooks
	peers []ANY
}

var pythonImportPluginFact = newFact("python-import-checks", 1, func(rel string, data [][]byte, w *FactWriter) {
	source := concatChunks(data)
	var hooks pythonImportHooks

	if bytes.Contains(source, []byte("onadd_check_py_imports")) || bytes.Contains(source, []byte("ADD_CHECK_PY_IMPORTS")) {
		cmd := exec.Command("python3", "-IS", "-c", pythonImportAnalyzer)
		cmd.Stdin = bytes.NewReader(source)
		output, err := cmd.Output()
		if exit, ok := err.(*exec.ExitError); ok {
			throwFmt("%s: %s", rel, exit.Stderr)
		}
		throw(err)

		for line := range strings.SplitSeq(string(output), "\n") {
			name, value, _ := strings.Cut(line, " ")

			switch name {
			case "peer":
				w.text(value)
			case "sources":
				hooks |= pythonImportFromSources
			case "main":
				hooks |= pythonImportFromMain
			case "program":
				hooks |= pythonImportFromProgram
			case "dart":
				hooks |= pythonImportDart
			case "disable_py2":
				hooks |= pythonImportDisablePy2
			case "skip_external":
				hooks |= pythonImportSkipExternal
			}
		}
	}

	w.int(uint32(hooks))
}, func(r *FactReader, _ string) pythonImportPlugin {
	plugin := pythonImportPlugin{hooks: pythonImportHooks(r.int())}
	for i := 0; i < r.strs(); i++ {
		plugin.peers = append(plugin.peers, r.str().any())
	}

	return plugin
})

func (d *ModuleData) requestPythonProgramImportCheck(fs *Tree, env Environment, via pythonImportHooks) {
	if d.pythonImportCheck == 0 && env.is(envMODULE_TYPE, kwPROGRAM) && fact(fs, pythonImportPluginFact, pythonBuildPlugin).hooks&via != 0 {
		d.pythonImportCheck = pythonImportRequested
	}
}

func (d *ModuleData) finishPythonImportCheck(fs *Tree, env Environment) {
	if d.pythonImportCheck != pythonImportRequested {
		return
	}

	d.pythonImportCheck = 0
	if env.is(envCppAnalysisMode, strYes) || strings.TrimSpace(env.string(envImportMaskVariable)) == "" {
		return
	}

	plugin := fact(fs, pythonImportPluginFact, pythonTestPlugin)
	d.peerdirs = append(d.peerdirs, plugin.peers...)

	// The older check disables DART for Python 2 after adding the peer.
	if plugin.hooks&pythonImportDart == 0 || plugin.hooks&pythonImportDisablePy2 != 0 &&
		env.is(envMODULE_LANG, moduleLangTokenPy2) && env.is(envDisablePy2Checks, strYes) {
		return
	}

	d.pythonImportCheck = pythonImportSuite
	if plugin.hooks&pythonImportSkipExternal != 0 && env.stringLen(envExternalPyFiles) != 0 {
		d.pythonImportCheck = pythonImportSkipped
	}
}
