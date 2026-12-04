package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"os/exec"
	"strings"
)

//go:embed go_lint_policy.py
var goLintPolicyAnalyzer string

var goSourcePlugin = internStr("build/plugins/gobuild.py")

type goLintPolicy struct {
	excluded []string
	clearVet bool
}

var goLintPolicyFact = newFact("go-source-lint-policy", 1, func(rel string, data [][]byte, w *FactWriter) {
	cmd := exec.Command("python3", "-IS", "-c", goLintPolicyAnalyzer)
	cmd.Stdin = bytes.NewReader(concatChunks(data))
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, exit.Stderr)
	}
	throw(err)

	var policy struct {
		ClearVet bool     `json:"clear_vet"`
		Prefixes []string `json:"prefixes"`
	}
	throw(json.Unmarshal(out, &policy))
	w.flag(policy.ClearVet)

	// Both calls to need_lint use source paths in ymake's $S/ spelling.
	for _, prefix := range policy.Prefixes {
		if rel, ok := strings.CutPrefix(prefix, "$S/"); ok {
			w.text(rel)
		} else if strings.HasPrefix("$S/", prefix) {
			w.text("")
		}
	}
}, func(r *FactReader, _ string) *goLintPolicy {
	policy := &goLintPolicy{clearVet: r.int() != 0, excluded: make([]string, r.strs())}
	for i := range policy.excluded {
		policy.excluded[i] = r.text()
	}
	return policy
})

func (ctx *GenCtx) goLintPolicy() *goLintPolicy {
	if ctx.goLint == nil {
		if ctx.fs.isFile(srcRootRel, goSourcePlugin.string()) {
			ctx.goLint = fact(ctx.fs, goLintPolicyFact, goSourcePlugin)
		} else {
			ctx.goLint = &goLintPolicy{}
		}
	}
	return ctx.goLint
}

func (p *goLintPolicy) allows(file VFS) bool {
	if !file.isSource() {
		return false
	}
	rel := file.relString()
	for _, prefix := range p.excluded {
		if strings.HasPrefix(rel, prefix) {
			return false
		}
	}
	return true
}
