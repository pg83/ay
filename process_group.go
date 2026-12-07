package main

import (
	"os"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Match the launcher policy in devtools/ya/cpp/lib/pgroup.cpp.
func setupYaProcessGroup(disabled bool) {
	const variable = "YA_NEW_PGROUP"

	switch os.Getenv(variable) {
	case "0", "no":
		return
	case "1", "yes":
		// An explicit environment setting takes precedence over the CLI.
	default:
		if disabled || term.IsTerminal(0) || term.IsTerminal(1) || term.IsTerminal(2) {
			return
		}
	}

	// A session leader already has its own process group. In either case,
	// tell child processes to inherit the group, as the ya launcher does.
	_ = unix.Setpgid(0, 0)
	throw(os.Setenv(variable, "no"))
}
