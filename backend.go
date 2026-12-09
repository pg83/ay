package main

type Backend interface {
	readFile(rel string) [][]byte
	readDir(dir STR, rel string) DirView
	pathExists(rel string) bool
	isLink(rel string) bool
	// os.stat of a path for the ported plugins: links are followed.
	statPath(rel string) (present, isDir bool)
	// os.scandir of a directory for the ported plugins: is_dir follows links.
	scanDir(rel string) []osDirEntry
	// TFsPath::RealLocation of a source-root relative path, relative to the source root.
	realLocation(rel string) (string, bool)
	confRoot() string
	testPathReadError(rel string) error
	hasIDs() bool
	objectID(buf *[]byte, rel string, slow bool) ObjectID
	dirNode(rel string) int32
	treeIDs() bool
	subtreeID(rel string) ObjectID
}

type osDirEntry struct {
	name  string
	isDir bool
	link  bool
}

func openBackend(fs *Tree) Backend {
	if dir := openDirBackend(fs); dir != nil {
		return dir
	}

	return openArchiveBackend(fs)
}
