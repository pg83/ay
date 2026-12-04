package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os/exec"
	"strings"
)

var (
	//go:embed python_import_checks.py
	pythonImportAnalyzer    string
	strAddCheckPyImports    = internStr("ADD_CHECK_PY_IMPORTS")
	pythonBuildPlugin       = internStr("build/plugins/pybuild.py")
	pythonTestPlugin        = internStr("build/plugins/ytest.py")
	pythonImportEffectNames = [...]string{"peer", "record", "skip", "unskip", "dump", "dart"}
)

var pythonImportPluginFact = newFact("python-import-checks", 2, func(rel string, data [][]byte, w *FactWriter) {
	source := concatChunks(data)

	if !bytes.Contains(source, []byte("onadd_check_py_imports")) && !bytes.Contains(source, []byte("ADD_CHECK_PY_IMPORTS")) {
		return
	}

	cmd := exec.Command("python3", "-IS", "-c", pythonImportAnalyzer)

	cmd.Stdin = bytes.NewReader(source)

	output, err := cmd.Output()

	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, exit.Stderr)
	}

	throw(err)

	var plugin struct {
		Requests [pythonImportHookCount]PythonImportSourceExpr
		Actions  []struct {
			Op    string
			When  PythonImportSourceExpr
			Peers []string
		}
	}
	throw(json.Unmarshal(output, &plugin))

	for _, request := range plugin.Requests {
		request.write(w)
	}

	for _, action := range plugin.Actions {
		op := indexOfName(pythonImportEffectNames[:], action.Op)

		w.int(uint32(op))
		action.When.write(w)
		w.int(uint32(len(action.Peers)))

		for _, peer := range action.Peers {
			w.text(peer)
		}
	}
}, func(r *FactReader, _ string) *PythonImportPlugin {
	plugin := &PythonImportPlugin{}

	if !r.more() {
		return plugin
	}

	for i := range plugin.requests {
		plugin.requests[i] = readPythonImportExpr(r)
	}

	for r.more() {
		action := PythonImportAction{op: PythonImportEffect(r.int()), when: readPythonImportExpr(r)}

		for range r.int() {
			action.peers = append(action.peers, r.str().any())
		}

		plugin.actions = append(plugin.actions, action)
	}

	return plugin
})

var pythonImportExprNames = [...]string{
	"false", "true", "none", "text", "get", "strip", "not", "and", "or", "if", "equal", "in", "record", "data", "unsupported",
}

const (
	pythonImportRequested PythonImportCheckState = iota + 1
	pythonImportSuite
	pythonImportSkipped
)

const (
	pythonImportFromSources PythonImportHook = iota
	pythonImportFromMain
	pythonImportFromProgram
	pythonImportHookCount
)

const (
	pythonImportPeer PythonImportEffect = iota
	pythonImportRecord
	pythonImportSkip
	pythonImportUnskip
	pythonImportDump
	pythonImportDart
)

const (
	pythonImportFalse PythonImportExprOp = iota
	pythonImportTrue
	pythonImportNone
	pythonImportText
	pythonImportGet
	pythonImportStrip
	pythonImportNot
	pythonImportAnd
	pythonImportOr
	pythonImportIf
	pythonImportEqual
	pythonImportIn
	pythonImportRecordReady
	pythonImportDataReady
	pythonImportUnsupported
)

type PythonImportCheckState uint8

type PythonImportHook uint8

type PythonImportEffect uint8

type PythonImportAction struct {
	when  PythonImportExpr
	peers []ANY
	op    PythonImportEffect
}

type PythonImportPlugin struct {
	requests [pythonImportHookCount]PythonImportExpr
	actions  []PythonImportAction
}

func indexOfName(names []string, name string) int {
	for i, value := range names {
		if value == name {
			return i
		}
	}

	throwFmt("unknown Python import callback operation %q", name)

	return -1
}

type PythonImportExprOp uint8

type PythonImportSourceExpr struct {
	Op    string
	Value string
	Args  []PythonImportSourceExpr
}

func (e PythonImportSourceExpr) write(w *FactWriter) {
	op := PythonImportExprOp(indexOfName(pythonImportExprNames[:], e.Op))

	w.int(uint32(op))

	switch op {
	case pythonImportText, pythonImportGet, pythonImportUnsupported:
		w.text(e.Value)
	}

	w.int(uint32(len(e.Args)))

	for _, arg := range e.Args {
		arg.write(w)
	}
}

type PythonImportExpr struct {
	op   PythonImportExprOp
	key  ENV
	text string
	args []PythonImportExpr
}

func readPythonImportExpr(r *FactReader) PythonImportExpr {
	e := PythonImportExpr{op: PythonImportExprOp(r.int())}

	switch e.op {
	case pythonImportGet:
		e.key = internEnvSTR(r.str())
	case pythonImportText, pythonImportUnsupported:
		e.text = r.text()
	}

	if count := r.int(); count != 0 {
		e.args = make([]PythonImportExpr, count)

		for i := range e.args {
			e.args[i] = readPythonImportExpr(r)
		}
	}

	return e
}

type PythonImportValue struct {
	op   PythonImportExprOp
	text string
}

func pythonImportBool(value bool) PythonImportValue {
	if value {
		return PythonImportValue{op: pythonImportTrue}
	}

	return PythonImportValue{op: pythonImportFalse}
}

func (v PythonImportValue) truth() bool {
	return v.op == pythonImportTrue || v.op == pythonImportText && v.text != ""
}

type PythonImportDartState struct {
	record, skipped   bool
	data, dataSkipped bool
}

func (e PythonImportExpr) eval(env Environment, dart PythonImportDartState) PythonImportValue {
	switch e.op {
	case pythonImportText, pythonImportTrue, pythonImportFalse, pythonImportNone:
		return PythonImportValue{op: e.op, text: e.text}
	case pythonImportGet:
		value, ok := env.lookupENV(e.key)

		if !ok {
			return PythonImportValue{op: pythonImportNone}
		}

		return PythonImportValue{op: pythonImportText, text: value}
	case pythonImportStrip:
		value := e.args[0].eval(env, dart)

		if value.op != pythonImportText {
			throwFmt("Python import callback: strip() requires a string")
		}

		return PythonImportValue{op: pythonImportText, text: strings.TrimSpace(value.text)}
	case pythonImportNot:
		return pythonImportBool(!e.args[0].eval(env, dart).truth())
	case pythonImportAnd, pythonImportOr:
		var value PythonImportValue

		for _, arg := range e.args {
			value = arg.eval(env, dart)

			if e.op == pythonImportAnd && !value.truth() || e.op == pythonImportOr && value.truth() {
				break
			}
		}

		return value
	case pythonImportIf:
		if e.args[0].eval(env, dart).truth() {
			return e.args[1].eval(env, dart)
		}

		return e.args[2].eval(env, dart)
	case pythonImportEqual:
		return pythonImportBool(e.args[0].eval(env, dart) == e.args[1].eval(env, dart))
	case pythonImportIn:
		left := e.args[0].eval(env, dart)

		for _, choice := range e.args[1:] {
			if left == choice.eval(env, dart) {
				return pythonImportBool(true)
			}
		}

		return pythonImportBool(false)
	case pythonImportRecordReady:
		return pythonImportBool(dart.record)
	case pythonImportDataReady:
		return pythonImportBool(dart.data)
	default:
		throwFmt("unsupported Python import callback guard: %s", e.text)

		return PythonImportValue{}
	}
}

func (d *ModuleData) requestPythonProgramImportCheck(fs *Tree, env Environment, via PythonImportHook) {
	if d.pythonImportCheck != 0 {
		return
	}

	plugin := fact(fs, pythonImportPluginFact, pythonBuildPlugin)

	if plugin.requests[via].eval(env, PythonImportDartState{}).truth() {
		d.pythonImportCheck = pythonImportRequested
	}
}

func (d *ModuleData) finishPythonImportCheck(fs *Tree, env Environment, testEnvError string, warn func(Warn)) {
	if d.pythonImportCheck != pythonImportRequested {
		return
	}

	d.pythonImportCheck = 0

	plugin := fact(fs, pythonImportPluginFact, pythonTestPlugin)

	var dart PythonImportDartState

	for _, action := range plugin.actions {
		if !action.when.eval(env, dart).truth() {
			continue
		}

		switch action.op {
		case pythonImportPeer:
			d.peerdirs = append(d.peerdirs, action.peers...)
		case pythonImportRecord:
			dart.record, dart.skipped = false, false

			if testEnvError != "" {
				warn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(d.pathID.string()), Error: "Unexpected error while creating dart record ValueError('" + testEnvError + "'), field TEST-ENV"})
			} else if err := try(func() { d.expandPythonImportSkips(env) }); err != nil {
				warn(Warn{Kind: WarnSyntax, Where: makeFileWhere(d.pathID.string()), Error: "ADD_CHECK_PY_IMPORTS(): " + err.Error()})
			} else {
				dart.record = true
			}
		case pythonImportSkip, pythonImportUnskip:
			dart.skipped = action.op == pythonImportSkip
		case pythonImportDump:
			dart.data, dart.dataSkipped = true, dart.skipped
		case pythonImportDart:
			d.pythonImportCheck = pythonImportSuite

			if dart.dataSkipped {
				d.pythonImportCheck = pythonImportSkipped
			}
		}
	}
}
