package main

import (
	"path"
	"strings"
)

type witnessEntry struct {
	name      string
	directory bool
	symlink   bool
}

func applyAIReference(fs *Tree, modulePath string, stmt UnknownStmt, meta *TestMeta, env Environment, onWarn func(Warn)) {
	var files []ANY
	for _, arg := range stmt.Args {
		name := pluginArgLiteral(arg)
		rel := path.Clean(name)
		present, regular := false, false
		if !strings.HasPrefix(rel, "/") && !pathEscapesRoot(rel) {
			present, regular = fs.backend.witnessPath(rel)
		}
		if !present {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "AI_REFERENCE: " + name + " does not exist in Arcadia"})
			continue
		}
		if regular {
			files = append(files, arg)
			continue
		}
		var fallback string
		witness := aiReferenceDirWitness(fs.backend, rel, &fallback)
		if witness == "" {
			witness = fallback
		}
		if witness != "" {
			files = append(files, internStr(witness).any())
		}
	}
	applyTestMacro(UnknownStmt{Name: tokDataFiles, Args: files}, meta, env)
}

// Match the plugin's sorted, top-down walk. A preferred file anywhere in
// the tree takes precedence over the first ordinary file encountered.
func aiReferenceDirWitness(backend Backend, rel string, fallback *string) string {
	entries := backend.witnessEntries(rel)
	var firstFile string
	var hasYAML bool
	for _, entry := range entries {
		if entry.directory {
			continue
		}
		switch entry.name {
		case "ya.make":
			return path.Join(rel, entry.name)
		case "a.yaml":
			hasYAML = true
		}
		if firstFile == "" {
			firstFile = entry.name
		}
	}
	if hasYAML {
		return path.Join(rel, "a.yaml")
	}
	if *fallback == "" && firstFile != "" {
		*fallback = path.Join(rel, firstFile)
	}
	for _, entry := range entries {
		if entry.directory && !entry.symlink {
			if witness := aiReferenceDirWitness(backend, path.Join(rel, entry.name), fallback); witness != "" {
				return witness
			}
		}
	}
	return ""
}
