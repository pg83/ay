package main

import (
	"path/filepath"
	"slices"
	"strings"
)

// The targets of the command line as ya and ymake take them: the start directories that
// are configured and the targets the result is checked against.
type MakeTargets struct {
	StartDirs []string
	Targets   []string
}

// devtools/ya/build/targets/__init__.py resolve joins a target with the source root when it
// is given and with the current directory otherwise, replaces a ya.make or CMakeLists.txt
// argument by its directory (fix_makelist_target) and normalizes the path; ymake then takes
// the real location of each target (TStartUpOptions::MineTargetsAndSourceRoot,
// devtools/ymake/options/startup_options.cpp) and adds it with AddTarget: the target
// relative to the source root, and its start directory -- the target itself when it is a
// directory, its parent otherwise. The paths are looked up in the source tree.
func resolveMakeTargets(fs *Tree, srcRoot, base string, args []string) MakeTargets {
	var out MakeTargets

	srcRoot = throw2(filepath.Abs(srcRoot))
	base = throw2(filepath.Abs(base))

	for _, arg := range args {
		path := arg

		if !filepath.IsAbs(path) {
			path = filepath.Join(base, path)
		}

		if name := filepath.Base(path); name == "ya.make" || name == "CMakeLists.txt" {
			path = filepath.Dir(path)
		}

		rel, err := filepath.Rel(srcRoot, filepath.Clean(path))

		if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
			throwFmt("Directory of user target '%s' not found", arg)
		}

		if rel == "." {
			rel = ""
		}

		target, ok := fs.backend.realLocation(filepath.ToSlash(rel))

		if !ok {
			throwFmt("Directory of user target '%s' not found", arg)
		}

		parent := ""

		if slash := strings.LastIndexByte(target, '/'); slash >= 0 {
			parent = target[:slash]
		}

		_, isDir := fs.existsRel(target)
		_, parentIsDir := fs.existsRel(parent)

		if !isDir && !parentIsDir {
			throwFmt("No directory for target %s", filepath.Join(srcRoot, target))
		}

		start := target

		if !isDir {
			start = parent
		}

		out.Targets = append(out.Targets, target)

		if !slices.Contains(out.StartDirs, start) {
			out.StartDirs = append(out.StartDirs, start)
		}
	}

	return out
}

// TYMake::InitTargets (devtools/ymake/main.cpp) checks each target against the configured
// graph after the start directories: a target that is no node of the graph, neither under
// the source root nor under the build root, is the error "Target '...' not found"; a
// directory with a module is a start target already; anything else that is not an output
// is "not a buildable target" and skipped; an output adds its producer to the results.
func (ctx *GenCtx) initUserTargets(targets []string) {
	var sources map[VFS]bool

	sourceNode := func(path VFS) bool {
		if sources == nil {
			sources = map[VFS]bool{}

			for _, node := range ctx.emit.nodes.s {
				if node == nil {
					continue
				}

				for _, chunk := range node.Inputs {
					for _, input := range chunk {
						if !input.isBuild() {
							sources[input] = true
						}
					}
				}
			}
		}

		return sources[path]
	}

	var outputs map[VFS]NodeRef

	// An output of the graph that no generated file record names, the object of a compile.
	outputNode := func(path VFS) (NodeRef, bool) {
		if outputs == nil {
			outputs = map[VFS]NodeRef{}

			for _, node := range ctx.emit.nodes.s {
				if node == nil {
					continue
				}

				for _, output := range node.Outputs {
					if _, seen := outputs[output]; !seen {
						outputs[output] = node.Ref
					}
				}
			}
		}

		ref, ok := outputs[path]

		return ref, ok
	}

	for _, target := range targets {
		dir := source(target)

		if _, isDir := ctx.fs.existsRel(target); isDir {
			if !ctx.fs.isFileID(dir.rel(), strYaMake) {
				ctx.onWarn(Warn{Kind: WarnUserTarget, Message: target + " is not a buildable target. Skip it."})
			}

			continue
		}

		if sourceNode(dir) {
			ctx.onWarn(Warn{Kind: WarnUserTarget, Message: target + " is not a buildable target. Skip it."})

			continue
		}

		reg := ctx.scannerTarget.codegen

		if info := reg.lookup(build(target)); info != nil {
			reg.use(info.OutputPath)
			ctx.emit.result(info.ProducerRef)

			continue
		}

		if ref, ok := outputNode(build(target)); ok {
			ctx.emit.result(ref)

			continue
		}

		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Error: "Target '" + target + "' not found"})
	}
}
