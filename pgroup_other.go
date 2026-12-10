//go:build !linux && !darwin

package main

func setOwnProcessGroup([]string) {}
