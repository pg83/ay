//go:build !linux

package main

import "syscall"

func releasePages([]byte) error {
	return syscall.ENOSYS
}
