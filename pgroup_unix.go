//go:build linux || darwin

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// NYa::SetOwnProcessGroupId (devtools/ya/cpp/lib/pgroup.cpp), which the entry point of ya
// (devtools/ya/cpp/entry/entry.cpp) calls first: the launcher leads a process group of its
// own unless the policy says otherwise, and tells the processes it starts not to do it
// again through YA_NEW_PGROUP.
func setOwnProcessGroup(argv []string) {
	if !shouldSetOwnProcessGroup(argv) {
		return
	}

	_ = syscall.Setpgid(0, 0)

	throw(os.Setenv("YA_NEW_PGROUP", "no"))
}

// NYa::ShouldSetOwnProcessGroupId: YA_NEW_PGROUP decides when it says yes or no; otherwise a
// terminal on any standard stream (an interactive session) or --no-new-pgroup among the
// leading options keeps the inherited group.
func shouldSetOwnProcessGroup(argv []string) bool {
	switch os.Getenv("YA_NEW_PGROUP") {
	case "no", "0":
		return false
	case "yes", "1":
		return true
	}

	if isTerminal(0) || isTerminal(1) || isTerminal(2) {
		return false
	}

	for _, arg := range argv[1:] {
		if len(arg) == 0 || arg[0] != '-' {
			break
		}

		if arg == "--no-new-pgroup" {
			return false
		}
	}

	return true
}

func isTerminal(fd uintptr) bool {
	var termios syscall.Termios

	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, ioctlReadTermios, uintptr(unsafe.Pointer(&termios)))

	return errno == 0
}
