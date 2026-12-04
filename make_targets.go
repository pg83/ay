package main

import "path/filepath"

type MakeTargets struct {
	dirs     []VFS
	fileArgs []VFS
}

func selectMakeTargets(fs *Tree, args []string, onWarn func(Warn)) MakeTargets {
	var targets MakeTargets
	seen := make(map[VFS]bool, len(args))

	for _, arg := range args {
		if filepath.IsAbs(arg) {
			arg = throw2(filepath.Rel(throw2(filepath.Abs(fs.root())), arg))
		}

		path := cleanDir(arg)

		if pathEscapesRoot(path) {
			throwFmt("target %q is outside the source root", arg)
		}

		if parent, name := splitDirName(path); name == "ya.make" || name == "CMakeLists.txt" {
			path = parent
		}

		dir := source(path)
		_, isDir := fs.existsRel(path)

		if !isDir {
			parent, _ := splitDirName(path)

			if _, parentIsDir := fs.existsRel(parent); !parentIsDir {
				throwFmt("Directory of user target '%s' not found", path)
			}

			targets.fileArgs = append(targets.fileArgs, dir)
			dir = source(parent)
		}

		// A failed listing leaves the makefile to the normal reader so it can report the error.
		if fs.listdir(dir.rel()).listable() && !fs.isFileID(dir.rel(), strYaMake) {
			if isDir {
				onWarn(unbuildableTarget(path))
			}

			continue
		}

		if !seen[dir] {
			seen[dir] = true
			targets.dirs = append(targets.dirs, dir)
		}
	}

	return targets
}

func unbuildableTarget(path string) Warn {
	if path == "" {
		path = "."
	}

	return Warn{Kind: WarnUnbuildableTarget, Message: path + " is not a buildable target. Skip it."}
}

func (ctx *GenCtx) selectFileTargets(paths []VFS) {
	if len(paths) == 0 {
		return
	}

	matches := make(map[VFS]*Node, 2*len(paths))

	for _, path := range paths {
		matches[path] = nil
		matches[path.rel().build()] = nil
	}

	// Non-directory arguments are looked up in the graph configured from their parent directories.
	for _, node := range ctx.emit.nodes.s {
		if node == nil {
			continue
		}

		for _, output := range node.Outputs {
			if _, requested := matches[output]; requested {
				matches[output] = node
			}
		}

		for _, chunk := range node.Inputs {
			for _, input := range chunk {
				if _, requested := matches[input]; requested && input.isSource() {
					matches[input] = node
				}
			}
		}
	}

	for _, path := range paths {
		switch output := matches[path.rel().build()]; {
		case matches[path] != nil && ctx.fs.isFileVFS(path):
			ctx.onWarn(unbuildableTarget(path.relString()))
		case output != nil:
			ctx.emit.result(output.Ref)
		default:
			ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: "At top level", Error: "Target '" + path.relString() + "' not found"})
		}
	}
}
