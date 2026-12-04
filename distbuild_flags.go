package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os/exec"
)

//go:embed distbuild_flags.py
var distbuildFlagsAnalyzer string

var distbuildOptionsFile = internStr("devtools/ya/build/build_opts/distbs/__init__.py")

type distbuildFlagEdit struct {
	action, key, value string
}

var distbuildFlagsFact = newFact("distbuild-flags", 3, func(rel string, data [][]byte, w *FactWriter) {
	// Execute only the embedded analyzer. The frontend source is AST input.
	cmd := exec.Command("python3", "-IS", "-c", distbuildFlagsAnalyzer)
	cmd.Stdin = bytes.NewReader(concatChunks(data))
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, exit.Stderr)
	}

	throw(err)

	var variants [][][3]string
	throw(json.Unmarshal(out, &variants))

	for _, edits := range variants {
		w.int(uint32(len(edits)))

		for _, edit := range edits {
			w.text(edit[0])
			w.text(edit[1])
			w.text(edit[2])
		}
	}
}, func(r *FactReader, _ string) [2][]distbuildFlagEdit {
	var variants [2][]distbuildFlagEdit

	for i := range variants {
		if !r.more() {
			variants[i] = variants[0]

			break
		}

		edits := make([]distbuildFlagEdit, r.int())

		for j := range edits {
			edits[j] = distbuildFlagEdit{r.text(), r.text(), r.text()}
		}

		variants[i] = edits
	}

	return variants
}).directFile()

func distbuildBoolOption(rootConf, makeConf map[string]any, name string, fallback bool) bool {
	if value, ok := makeConf[name].(bool); ok {
		return value
	}

	if value, ok := rootConf[name].(bool); ok {
		return value
	}

	return fallback
}

func (mf *MakeFlags) applyDistbuildOptions(fs *Tree, rootConf, makeConf map[string]any) {
	mf.dist = mf.dist || distbuildBoolOption(rootConf, makeConf, "use_distbuild", false)

	if !mf.dist {
		return
	}

	if !fs.backend.readableFile(distbuildOptionsFile.string()) {
		// Frozen slices omit the source of the frontend that set CONSISTENT_DEBUG alone.
		mf.globalFlags["CONSISTENT_DEBUG"] = "yes"

		return
	}

	// YMakeDumpGraphOptions defaults to using the JSON cache.
	variant := 0

	if !distbuildBoolOption(rootConf, makeConf, "use_json_cache", true) {
		variant = 1
	}

	for _, edit := range fact(fs, distbuildFlagsFact, distbuildOptionsFile)[variant] {
		switch edit.action {
		case "set":
			mf.globalFlags[edit.key] = edit.value
		case "delete":
			if _, present := mf.globalFlags[edit.key]; !present {
				throwFmt("%s: BuildMethodOptions.postprocess2: missing flag %q", distbuildOptionsFile.string(), edit.key)
			}

			delete(mf.globalFlags, edit.key)
		case "clear":
			clear(mf.globalFlags)
		}
	}
}
