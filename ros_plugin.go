package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os/exec"
	"slices"
)

//go:embed ros_plugin.py
var rosPluginAnalyzer string

var rosPluginPath = internStr("build/internal/plugins/ros.py")

type rosPlugin struct {
	converter              STR
	converterNeedsZeroCopy string
	converterNeedsSource   string
	splitVariable          ENV
	splitValue             STR
	registered, services   bool
	serviceChecks          [4]rosServiceCheck
	casePlans              [4][rosPluginSource]uint32
	plans                  []rosPluginPlan
	pathPrefixes           []STR
	variables              []ENV
}

type rosServiceCheck struct {
	Message string
	Stop    bool
}

type rosPluginPlan struct {
	calls     []rosPluginCall
	paths     []rosPluginPathTemplate
	variables bool
}

type rosPluginPathTemplate struct {
	prefix uint32
	suffix STR
}

type rosPluginCall struct {
	name STR
	args []rosPluginArgument
}

const (
	rosArgumentLiteral rosPluginArgKind = iota
	rosArgumentSource
	rosArgumentPath
	rosArgumentVariable
)

type rosPluginArgKind uint8

type rosPluginArgument struct {
	kind  rosPluginArgKind
	value uint32
}

// The projection enumerates each language in this order.
var rosPluginRole = [LangRosBindings + 1]uint8{LangCPP: 0, LangRosBindings: 1, LangPy: 2, LangGo: 3}

func (p *rosPlugin) plan(language Language, flags rosSourceFlags) *rosPluginPlan {
	return &p.plans[p.casePlans[rosPluginRole[language]][flags&(rosPluginSource-1)]]
}

func (p *rosPlugin) splitEnabled(env Environment) bool {
	return p.splitVariable != 0 && env.expandVariableView(env.string(p.splitVariable)) == p.splitValue.string()
}

var rosPluginFact = newFact("ros-srcs-plugin", 4, func(rel string, data [][]byte, w *FactWriter) {
	cmd := exec.Command("python3", "-IS", "-c", rosPluginAnalyzer)
	cmd.Stdin = bytes.NewReader(concatChunks(data))
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, bytes.TrimSpace(exit.Stderr))
	}
	throw(err)

	var plugin struct {
		Registered                bool
		Services                  bool
		ServiceChecks             [4]rosServiceCheck `json:"service_checks"`
		SplitVariable             string             `json:"split_variable"`
		SplitValue                string             `json:"split_value"`
		ConverterKeyword          string             `json:"converter_keyword"`
		ConverterRequiresZeroCopy string             `json:"converter_requires_zero_copy"`
		ConverterRequiresSource   string             `json:"converter_requires_source"`
		Cases                     [4][rosPluginSource]uint32
		Prefixes                  []string
		Variables                 []string
		Plans                     [][]struct {
			Name string
			Args []struct {
				Kind  rosPluginArgKind
				Index uint32
				Value string
			}
		}
	}
	throw(json.Unmarshal(out, &plugin))
	w.flag(plugin.Registered)
	w.flag(plugin.Services)
	w.text(plugin.SplitVariable)
	w.text(plugin.SplitValue)
	w.text(plugin.ConverterKeyword)
	w.text(plugin.ConverterRequiresZeroCopy)
	w.text(plugin.ConverterRequiresSource)
	for _, check := range plugin.ServiceChecks {
		w.text(check.Message)
		w.flag(check.Stop)
	}
	for _, roles := range plugin.Cases {
		for _, plan := range roles {
			w.int(plan)
		}
	}

	w.int(uint32(len(plugin.Plans)))
	for _, calls := range plugin.Plans {
		w.int(uint32(len(calls)))
		for _, call := range calls {
			w.text(call.Name)
			w.int(uint32(len(call.Args)))
			for _, arg := range call.Args {
				w.int(uint32(arg.Kind))
				w.int(arg.Index)
				w.text(arg.Value)
			}
		}
	}
	for _, names := range [][]string{plugin.Prefixes, plugin.Variables} {
		w.int(uint32(len(names)))
		for _, name := range names {
			w.text(name)
		}
	}
}, func(r *FactReader, _ string) *rosPlugin {
	plugin := &rosPlugin{registered: r.int() != 0, services: r.int() != 0}
	if name := r.text(); name != "" {
		plugin.splitVariable = internEnv(name)
	}
	plugin.splitValue = r.str()
	plugin.converter = r.str()
	plugin.converterNeedsZeroCopy = r.text()
	plugin.converterNeedsSource = r.text()
	for i := range plugin.serviceChecks {
		plugin.serviceChecks[i] = rosServiceCheck{Message: r.text(), Stop: r.int() != 0}
	}
	for i := range plugin.casePlans {
		for j := range plugin.casePlans[i] {
			plugin.casePlans[i][j] = r.int()
		}
	}
	plugin.plans = make([]rosPluginPlan, r.int())
	for i := range plugin.plans {
		plan := &plugin.plans[i]
		plan.calls = make([]rosPluginCall, r.int())
		for j := range plan.calls {
			call := &plan.calls[j]
			call.name = r.str()
			call.args = make([]rosPluginArgument, r.int())
			for k := range call.args {
				kind, index, value := rosPluginArgKind(r.int()), r.int(), r.str()
				switch kind {
				case rosArgumentPath:
					template := rosPluginPathTemplate{prefix: index, suffix: value}
					slot := slices.Index(plan.paths, template)
					if slot < 0 {
						slot = len(plan.paths)
						plan.paths = append(plan.paths, template)
					}
					index = uint32(slot)
				case rosArgumentLiteral:
					index = uint32(value)
				case rosArgumentVariable:
					plan.variables = true
				}
				call.args[k] = rosPluginArgument{kind: kind, value: index}
			}
		}
	}
	plugin.pathPrefixes = make([]STR, r.int())
	for i := range plugin.pathPrefixes {
		plugin.pathPrefixes[i] = r.str()
	}
	plugin.variables = make([]ENV, r.int())
	for i := range plugin.variables {
		plugin.variables[i] = internEnv(r.text())
	}
	return plugin
})

var missingRosPlugin rosPlugin

func configuredRosPlugin(fs *Tree) *rosPlugin {
	if plugin, ok := rosPluginFact.memo.get(rosPluginPath); ok {
		return plugin
	}
	if !fs.isFilePathClean(rosPluginPath.string()) {
		return &missingRosPlugin
	}
	return fact(fs, rosPluginFact, rosPluginPath)
}
