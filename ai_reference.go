package main

import (
	"path"
	"slices"
	"strings"
)

func applyAIReference(fs *Tree, modulePath string, stmt UnknownStmt, meta *TestMeta, env Environment, onWarn func(Warn)) {
	var files []ANY
	for _, arg := range stmt.Args {
		name := pluginArgLiteral(arg)
		rel := path.Clean(name)
		present, directory := false, false
		if !strings.HasPrefix(rel, "/") && !pathEscapesRoot(rel) {
			present, directory = fs.exists(srcRootRel, rel)
		}
		if !present {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: "AI_REFERENCE: " + name + " does not exist in Arcadia"})
			continue
		}
		if !directory {
			files = append(files, arg)
			continue
		}
		var fallback string
		witness := aiReferenceDirWitness(fs, rel, &fallback)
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
func aiReferenceDirWitness(fs *Tree, rel string, fallback *string) string {
	view := fs.listdirRel(rel)
	for _, name := range [...]string{"ya.make", "a.yaml"} {
		if present, directory := fs.dirHas(view, name); present && !directory {
			return path.Join(rel, name)
		}
	}

	var dirs []string
	var firstFile string
	for _, entry := range view.names {
		name := STR(entry >> 1).string()
		if entry&1 != 0 {
			dirs = append(dirs, name)
		} else if firstFile == "" || name < firstFile {
			firstFile = name
		}
	}
	if *fallback == "" && firstFile != "" {
		*fallback = path.Join(rel, firstFile)
	}
	slices.Sort(dirs)
	for _, name := range dirs {
		child := path.Join(rel, name)
		if !fs.backend.isSymlink(child) {
			if witness := aiReferenceDirWitness(fs, child, fallback); witness != "" {
				return witness
			}
		}
	}
	return ""
}
