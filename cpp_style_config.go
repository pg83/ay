package main

import (
	"maps"
	"slices"
)

var (
	lintConstantsFile  = internStr("build/plugins/lib/test_const/__init__.py")
	lintDartFieldsFile = internStr("build/plugins/_dart_fields.py")
)

type cppStyleResource struct {
	peer, global STR
}

type cppStyleDefinition struct {
	resources   []cppStyleResource
	configTypes []STR
}

var cppStyleDefinitionsFact = newFact("cpp-style-definitions", 1, func(rel string, data [][]byte, w *FactWriter) {
	definitions := parseCPPStyleDefinitions(rel, string(concatChunks(data)))

	for _, name := range slices.Sorted(maps.Keys(definitions)) {
		definition := definitions[name]
		w.str(name)
		w.int(uint32(len(definition.resources)))
		w.int(uint32(len(definition.configTypes)))

		for _, resource := range definition.resources {
			w.str(resource.peer)
			w.str(resource.global)
		}

		for _, config := range definition.configTypes {
			w.str(config)
		}
	}
}, func(r *FactReader, _ string) map[STR]cppStyleDefinition {
	definitions := map[STR]cppStyleDefinition{}

	for r.more() {
		name := r.str()
		definition := cppStyleDefinition{resources: make([]cppStyleResource, r.int()), configTypes: make([]STR, r.int())}

		for i := range definition.resources {
			definition.resources[i] = cppStyleResource{peer: r.str(), global: r.str()}
		}

		for i := range definition.configTypes {
			definition.configTypes[i] = r.str()
		}

		definitions[name] = definition
	}

	return definitions
})

var clangFormatPathsFact = newFact("custom-clang-format-paths", 1, func(rel string, data [][]byte, w *FactWriter) {
	declarations := readStylePythonDecls(rel, string(concatChunks(data)))
	paths := declarations.declaration("LintExtraParams", "_CUSTOM_CLANG_FORMAT_ALLOWED_PATHS")
	paths.sequence(func() { w.text(declarations.value(paths)) })
}, func(r *FactReader, _ string) []string {
	paths := make([]string, r.strs())

	for i := range paths {
		paths[i] = r.text()
	}

	return paths
})

func parseCPPStyleDefinitions(rel, text string) map[STR]cppStyleDefinition {
	declarations := readStylePythonDecls(rel, text)
	definitions := map[STR]cppStyleDefinition{}
	resources := declarations.declaration("", "LINTER_TO_GLOBAL_RESOURCES")
	resources.expect("{")
	resources.items("}", func() {
		name := internStr(declarations.value(resources))
		resources.expect(":")
		var definition cppStyleDefinition
		resources.sequence(func() {
			resources.expect("(")
			peer := internStr(declarations.value(resources))
			resources.expect(",")
			global := internStr(declarations.value(resources))

			if resources.text == "," {
				resources.next()
			}

			resources.expect(")")
			definition.resources = append(definition.resources, cppStyleResource{peer, global})
		})
		definitions[name] = definition
	})

	configs := declarations.declaration("", "LINTER_CONFIG_TYPES")
	configs.expect("{")
	configs.items("}", func() {
		name := internStr(declarations.value(configs))
		configs.expect(":")
		definition := definitions[name]
		definition.configTypes = nil
		configs.sequence(func() {
			var config string
			count := 0

			configs.sequence(func() {
				config = declarations.value(configs)
				count++
			})

			// The C++ plugin reads one CONFIG_TYPE argument.
			if count == 1 {
				definition.configTypes = append(definition.configTypes, internStr(config))
			}
		})
		definitions[name] = definition
	})

	return definitions
}
