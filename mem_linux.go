package main

import "syscall"

func releasePages(pages []byte) error {
	return syscall.Madvise(pages, syscall.MADV_DONTNEED)
}
