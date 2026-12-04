package main

type Backend interface {
	readFile(rel string) [][]byte
	readDir(dir STR, rel string) DirView
	pathExists(rel string) bool
	nonSymlinkExists(rel string) bool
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
