package main

import "syscall"

func statTimes(st *syscall.Stat_t) (syscall.Timespec, syscall.Timespec) {
	return st.Mtimespec, st.Ctimespec
}

func (b *DirBackend) lstat(_ *[]byte, rel string, st *syscall.Stat_t) bool {
	return syscall.Lstat(b.fs.rootSlash+rel, st) == nil
}
