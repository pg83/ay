package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os/exec"
)

//go:embed ros_plugin.py
var rosPluginAnalyzer string

var rosPluginPath = internStr("build/internal/plugins/ros.py")

type rosPlugin struct {
	converter                          STR
	converterNeedsZeroCopy             string
	converterNeedsSource, serviceError string
	splitVariable                      ENV
	splitValue                         STR
	registered, services               bool
}

var rosPluginFact = newFact("ros-srcs-plugin", 1, func(rel string, data [][]byte, w *FactWriter) {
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
		ServiceError              string `json:"service_error"`
		SplitVariable             string `json:"split_variable"`
		SplitValue                string `json:"split_value"`
		ConverterKeyword          string `json:"converter_keyword"`
		ConverterRequiresZeroCopy string `json:"converter_requires_zero_copy"`
		ConverterRequiresSource   string `json:"converter_requires_source"`
	}
	throw(json.Unmarshal(out, &plugin))
	w.flag(plugin.Registered)
	w.flag(plugin.Services)
	w.text(plugin.ServiceError)
	w.text(plugin.SplitVariable)
	w.text(plugin.SplitValue)
	w.text(plugin.ConverterKeyword)
	w.text(plugin.ConverterRequiresZeroCopy)
	w.text(plugin.ConverterRequiresSource)
}, func(r *FactReader, _ string) rosPlugin {
	plugin := rosPlugin{registered: r.int() != 0, services: r.int() != 0, serviceError: r.text()}
	if name := r.text(); name != "" {
		plugin.splitVariable = internEnv(name)
	}
	plugin.splitValue = r.str()
	plugin.converter = r.str()
	plugin.converterNeedsZeroCopy = r.text()
	plugin.converterNeedsSource = r.text()
	return plugin
})

func configuredRosPlugin(fs *Tree) rosPlugin {
	if plugin, ok := rosPluginFact.memo.get(rosPluginPath); ok {
		return plugin
	}
	if !fs.isFilePathClean(rosPluginPath.string()) {
		return rosPlugin{}
	}
	return fact(fs, rosPluginFact, rosPluginPath)
}
