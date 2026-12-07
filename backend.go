package main

import "errors"

var errTargetOutsideRoot = errors.New("target is outside the source root")

type Backend interface {
	readFile(rel string) [][]byte
	readDir(dir STR, rel string) DirView
	witnessPath(rel string) (exists, regular bool)
	witnessEntries(rel string) []witnessEntry // sorted by name, including symlinks
	targetPath(rel string) (string, error)
	isSymlink(rel string) bool
	pathExists(rel string) bool
	nonSymlinkExists(rel string) bool
	readableFile(rel string) bool
	confRoot() string
	testPathReadError(rel string) error
	hasIDs() bool
	objectID(buf *[]byte, rel string, slow bool) ObjectID
	dirNode(rel string) int32
	treeIDs() bool
	subtreeID(rel string) ObjectID
}

func openBackend(fs *Tree) Backend {
	if dir := openDirBackend(fs); dir != nil {
		return dir
	}

	return openArchiveBackend(fs)
}
