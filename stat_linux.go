package main

import "syscall"

func statTimes(st *syscall.Stat_t) (syscall.Timespec, syscall.Timespec) {
	return st.Mtim, st.Ctim
}
