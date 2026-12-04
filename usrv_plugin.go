package main

import (
	"path/filepath"
	"strings"
)

var strProcessUsrvFiles = internStr("_PROCESS_USRV_FILES")

type usrvInvocation struct {
	fs     *Tree
	conf   *Conf
	module *ModuleData
	path   string
	warn   func(Warn)
}

func (d *ModuleData) collectUsrvActions(ctx *GenCtx, conf *Conf, module string, args []ANY, warn func(Warn)) bool {
	callback := ctx.fs.sourceCallback(strProcessUsrvFiles)
	if callback == nil {
		return false
	}

	call := usrvInvocation{fs: ctx.fs, conf: conf, module: d, path: module, warn: warn}
	if failure := callback.run(ctx.fs, &call, args); failure != "" {
		call.report(strProcessUsrvFiles.string() + ": " + failure)
	}

	return true
}

func (p *usrvInvocation) report(message string) {
	p.warn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(p.path), Error: message})
}

func (p *usrvInvocation) unitPath() string { return "$S/" + p.path }

func (p *usrvInvocation) resolveArcPath(name string) string {
	if strings.HasPrefix(name, "$S/") || strings.HasPrefix(name, "$B/") {
		return name
	}

	file := copyFileInputVFS(p.fs, p.module.pathID.source(), name)
	if file.isBuild() {
		return "$B/" + file.relString()
	}

	return "$S/" + file.relString()
}

func (p *usrvInvocation) resolvePath(name string) string {
	if rel, ok := strings.CutPrefix(name, "$S/"); ok {
		return p.fs.rootSlash + rel
	}

	return name
}

func (p *usrvInvocation) openSource(name string) sourceStream {
	rel, sourceRoot := strings.CutPrefix(name, p.fs.rootSlash)

	if !sourceRoot && !filepath.IsAbs(name) {
		rel, sourceRoot = strings.CutPrefix(p.resolveArcPath(name), "$S/")
	}

	if sourceRoot {
		rel = cleanRel(rel)

		if rel == "" {
			panic(sourceFault{kind: "IsADirectoryError", repr: "IsADirectoryError(21, 'Is a directory')"})
		}

		if pathIsClean(rel) {
			file := internStr(rel)
			if _, ok := p.fs.usrvDocs.paths[file]; ok {
				return sourceStream(file)
			}

			if present, dir := p.fs.existsRel(rel); present {
				if dir {
					panic(sourceFault{kind: "IsADirectoryError", repr: "IsADirectoryError(21, 'Is a directory')"})
				}

				return sourceStream(file)
			}
		}
	}

	panic(sourceFault{kind: "FileNotFoundError", repr: "FileNotFoundError(2, 'No such file or directory')"})
}

func (p *usrvInvocation) loadJSON(stream sourceStream) *sourceJSONDocument {
	doc := sourceFact(p.fs, usrvDocumentFact, &p.fs.usrvDocs, STR(stream))

	if doc.error != "" {
		panic(sourceFault{kind: "JSONDecodeError", repr: doc.error})
	}

	return &doc.value
}

func (p *usrvInvocation) submit(name string, args []any) {
	command := p.conf.program.commands[name]

	if command == nil || command.cmd == "" {
		p.report("Unknown configured command " + name)

		return
	}

	var scratch [16]ANY
	p.module.addConfiguredAction(name, command, appendSourceMacroArgs(scratch[:0], args), nil)
}
