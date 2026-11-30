package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path"
	"strings"
)

const largeFileDescriptor = `import json, sys
try:
    res_desc = json.load(sys.stdin)
    storage = res_desc["storage"]
    res_id = res_desc["resource_id"]
except Exception as e:
    sys.stdout.write(str(e))
    sys.exit(1)
print(json.dumps([storage.lower(), '{}'.format(res_id)]))
`

func readLargeFileDescriptor(fs *Tree, placeholder VFS) (string, string, string) {
	var values []string

	if err := try(func() { values = fact(fs, largeFileFact, placeholder.rel()) }); err != nil {
		return "", "", err.Error()
	}

	return values[0], values[1], values[2]
}

func parseLargeFileDescriptor(text []byte) (string, string, string) {
	var values [2]string

	if err := try(func() {
		cmd := exec.Command("python3", "-c", largeFileDescriptor)

		cmd.Stdin = bytes.NewReader(text)

		data, err := cmd.CombinedOutput()

		if err != nil {
			throwFmt("%s", strings.TrimSpace(string(data)))
		}

		throw(json.Unmarshal(data, &values))
	}); err != nil {
		return "", "", err.Error()
	}

	return values[0], values[1], ""
}

func resolveLargeFileSource(fs *Tree, codegen *CodegenRegistry, modulePath, name string, srcDirs []VFS) VFS {
	if rooted, ok := moduleRootedVFS(modulePath, name); ok {
		return rooted
	}

	dirs := append([]VFS{source(modulePath)}, srcDirs...)

	dirs = append(dirs, srcRootDirVFS)

	for _, dir := range dirs {
		if dir.isBuild() {
			candidate := buildClean(path.Join(dir.relString(), name))

			if codegen.lookup(candidate) != nil {
				return candidate
			}

			continue
		}

		candidate := source(path.Join(dir.relString(), name))

		if fs.backend.pathExists(candidate.relString()) {
			return candidate
		}
	}

	return 0
}

func applyLargeFiles(fs *Tree, codegen *CodegenRegistry, modulePath string, stmt UnknownStmt, d *ModuleData, onWarn func(Warn)) {
	args := stmt.Args

	if len(args) > 0 && args[0] == kwAUTOUPDATED.any() {
		args = args[1:]
	}

	for _, value := range args {
		arg := value.string()

		if arg == "AUTOUPDATED" {
			onWarn(Warn{Kind: WarnPlugin, Message: "Please set AUTOUPDATED argument before other file names"})

			continue
		}

		_, rooted := moduleRootedVFS(modulePath, arg)

		if src := resolveLargeFileSource(fs, codegen, modulePath, arg, d.srcDirs); !rooted && src != 0 && src.isSource() {
			onWarn(Warn{Kind: WarnPlugin, Message: "Used local large file " + src.string() + ". Don't forget to run 'ya upload --update-external' and commit " + src.string() + ".external"})

			d.copyFiles = append(d.copyFiles, CopyFileEntry{Src: src.string(), Dst: arg, DeclSeq: d.nextDeclSeq()})

			continue
		}

		external := arg + ".external"
		placeholder := resolveLargeFileSource(fs, codegen, modulePath, external, d.srcDirs)

		report := func(message string) {
			onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: message})
		}

		if placeholder == 0 || !placeholder.isSource() {
			report("LARGE_FILES: neither actual data nor placeholder is found for \"" + arg + "\"")

			return
		}

		if !fs.isFileVFS(placeholder) {
			report("LARGE_FILES: error processing placeholder file \"" + external + ".\": [Errno 2] No such file or directory: '" + fs.root() + "/" + placeholder.relString() + "'")

			return
		}

		storage, resource, err := readLargeFileDescriptor(fs, placeholder)

		if err != "" {
			report("LARGE_FILES: error processing placeholder file \"" + external + ".\": " + err)

			return
		}

		fromArgs := []string{"FILE", resource, "OUT_NOAUTO", arg}

		if slash := strings.LastIndexByte(arg, '/'); slash >= 0 {
			fromArgs = append(fromArgs, "RENAME", arg[slash+1:])
		}

		switch storage {
		case "sandbox":
			from := parseFromSandbox(internAnys(fromArgs), stmt.Line)

			from.DeclSeq = d.nextDeclSeq()
			d.fromSandboxes = append(d.fromSandboxes, from)
		case "mds":
			throwFmt("LARGE_FILES: FROM_MDS lowering is not modelled (placeholder \"%s\")", external)
		default:
			report("skip unknown statement: FROM_" + strings.ToUpper(storage) + " " + vecDump(internAnys(fromArgs)))
		}
	}
}
