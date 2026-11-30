//go:build !linux && !darwin

package main

func gitBackendFor(*DirBackend) Backend {
	return nil
}
