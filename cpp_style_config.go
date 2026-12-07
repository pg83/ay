package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"maps"
	"os/exec"
	"slices"
)

//go:embed cpp_style_declarations.py
var cppStyleAnalyzer string

var (
	lintConstantsFile  = internStr("build/plugins/lib/test_const/__init__.py")
	lintDartFieldsFile = internStr("build/plugins/_dart_fields.py")
)

type styleResource struct {
	peer, global STR
}

type styleDefinition struct {
	resources            []styleResource
	configTypes          [][]STR
	configTypeList       string
	configTypeListError  string
	unsupportedResources bool
}

func readCPPStyleDeclarations(rel string, data [][]byte, declaration string, result any) {
	cmd := exec.Command("python3", "-IS", "-c", cppStyleAnalyzer, declaration)
	cmd.Stdin = bytes.NewReader(concatChunks(data))
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, exit.Stderr)
	}
	throw(err)
	throw(json.Unmarshal(out, result))
}

func lookupStyleDefinition(fs *Tree, name STR) styleDefinition {
	definition := fact(fs, styleDefinitionsFact, lintConstantsFile)[name]

	if definition.unsupportedResources {
		throwFmt("%s: unsupported LINTER_TO_GLOBAL_RESOURCES declaration for %s", lintConstantsFile.string(), name.string())
	}

	return definition
}

var styleDefinitionsFact = newFact("style-definitions", 1, func(rel string, data [][]byte, w *FactWriter) {
	var definitions map[string]struct {
		Resources            [][2]string
		UnsupportedResources bool `json:"unsupported_resources"`
		Configs              *struct {
			Options     [][]string
			Description string
			JoinError   string `json:"join_error"`
		}
	}
	readCPPStyleDeclarations(rel, data, "definitions", &definitions)

	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		definition := definitions[name]
		w.text(name)
		w.int(uint32(len(definition.Resources)))
		w.flag(definition.UnsupportedResources)

		for _, resource := range definition.Resources {
			w.text(resource[0])
			w.text(resource[1])
		}

		configs := definition.Configs
		w.flag(configs != nil)
		if configs != nil {
			w.text(configs.Description)
			w.text(configs.JoinError)
			w.int(uint32(len(configs.Options)))
			for _, group := range configs.Options {
				w.int(uint32(len(group)))
				for _, config := range group {
					w.text(config)
				}
			}
		}
	}
}, func(r *FactReader, _ string) map[STR]styleDefinition {
	definitions := map[STR]styleDefinition{}

	for r.more() {
		name := r.str()
		definition := styleDefinition{resources: make([]styleResource, r.int()), unsupportedResources: r.int() != 0}

		for i := range definition.resources {
			definition.resources[i] = styleResource{peer: r.str(), global: r.str()}
		}

		if r.int() != 0 {
			definition.configTypeList, definition.configTypeListError = r.text(), r.text()
			definition.configTypes = make([][]STR, r.int())
			for i := range definition.configTypes {
				group := make([]STR, r.int())
				for j := range group {
					group[j] = r.str()
				}
				definition.configTypes[i] = group
			}
		}

		definitions[name] = definition
	}

	return definitions
})

var clangFormatPathsFact = newFact("custom-clang-format-paths", 2, func(rel string, data [][]byte, w *FactWriter) {
	var paths []string
	readCPPStyleDeclarations(rel, data, "paths", &paths)
	for _, path := range paths {
		w.text(path)
	}
}, func(r *FactReader, _ string) []string {
	paths := make([]string, r.strs())

	for i := range paths {
		paths[i] = r.text()
	}

	return paths
})
