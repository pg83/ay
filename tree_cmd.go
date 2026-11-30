package main

import (
	"fmt"
	"os"
)

func treeIndexDirArg(args []string) string {
	if len(args) != 1 {
		throwFmt("usage: ay dev tree stat|merge <index-dir>")
	}

	return args[0]
}

func cmdTreeStat(_ GlobalFlags, args []string) int {
	keys, strs, size := 0, 0, 0

	for _, path := range treeIndexFiles(treeIndexDirArg(args)) {
		f := openTreeIndexFile(path)

		if f == nil {
			fmt.Fprintf(os.Stdout, "%s: not a tree index\n", path)

			continue
		}

		fmt.Fprintf(os.Stdout, "%s: keys=%d strings=%d words=%d bytes=%d\n", path, len(f.keys), len(f.strs)-1, len(f.words), len(f.raw))

		keys, strs, size = keys+len(f.keys), strs+len(f.strs)-1, size+len(f.raw)

		f.close()
	}

	fmt.Fprintf(os.Stdout, "total: keys=%d strings=%d bytes=%d\n", keys, strs, size)

	return 0
}

func cmdTreeMerge(_ GlobalFlags, args []string) int {
	dir := treeIndexDirArg(args)

	if out := mergeTreeIndexFiles(dir, treeIndexFiles(dir)); out != "" {
		fmt.Fprintln(os.Stdout, out)
	}

	return 0
}
