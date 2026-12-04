package main

import (
	"bytes"
	_ "embed"
	"os/exec"
)

//go:embed nots_lockfile_contract.py
var notsLockfileAnalyzer string

var notsLockfilePlugin = internStr("build/plugins/lib/nots/package_manager/lockfile.py")

type notsLockfileContract struct {
	registryOnly bool
	acceptV6     bool
}

// The reader and the archive producer changed independently. Store only their
// two decisions in the source fact, shared by every module using the plugin.
var notsLockfileContractFact = newFact("nots-lockfile-contract", 3, func(rel string, data [][]byte, w *FactWriter) {
	cmd := exec.Command("python3", "-IS", "-c", notsLockfileAnalyzer)
	cmd.Stdin = bytes.NewReader(concatChunks(data))
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok {
		throwFmt("%s: %s", rel, exit.Stderr)
	}
	throw(err)
	if len(out) != 2 {
		throwFmt("%s: invalid lockfile contract", rel)
	}
	w.flag(out[0] == '1')
	w.flag(out[1] == '1')
}, func(r *FactReader, _ string) notsLockfileContract {
	return notsLockfileContract{registryOnly: r.int() != 0, acceptV6: r.int() != 0}
})

func (pm *IncludeParserManager) notsLockfileContract() notsLockfileContract {
	if !pm.fs.isFile(srcRootRel, notsLockfilePlugin.string()) {
		return notsLockfileContract{acceptV6: true}
	}
	return fact(pm.fs, notsLockfileContractFact, notsLockfilePlugin)
}
