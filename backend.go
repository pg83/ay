package main

type TreeEntry struct {
	name string
	id   ObjectID
	dir  bool
}

type Backend interface {
	readFile(rel string) [][]byte
	readDir(dir STR, rel string) DirView
	pathExists(rel string) bool
	confRoot() string
	testPathReadError(rel string) error
	hasIDs() bool
	objectID(buf *[]byte, rel string, slow bool) ObjectID
	dirNode(rel string) int32
	treeObjects(ids []ObjectID, visit func(i int, entries []TreeEntry))
}

func openBackend(fs *Tree) Backend {
	if dir := openDirBackend(fs); dir != nil {
		return dir
	}

	return openArchiveBackend(fs)
}
