package main

import (
	"path"
	"slices"
	"strings"
)

func usrvAllSources(fs *Tree, module string, args []string) []string {
	var dirs, excludes []string

	recursive, suffix := false, ""
	dst := &dirs

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "RECURSIVE":
			recursive = true
		case "EXCLUDE":
			dst = &excludes
		case "SUFFIX":
			i++

			if i == len(args) {
				throwFmt("USRV_ALL_SRCS: missing SUFFIX")
			}

			suffix = args[i]
		default:
			*dst = append(*dst, args[i])
		}
	}

	if len(dirs) == 0 {
		dirs = []string{"."}
	}

	dirs = dedupKeepOrder(dirs)

	var files []string

	for _, dir := range dirs {
		pattern := path.Join(module, dir) + "/*"

		if recursive {
			pattern += "*/*"
		}

		for _, f := range globMatch(fs, pattern) {
			ext := path.Ext(f)

			if !slices.Contains([]string{".c", ".cc", ".cpp", ".h", ".hpp", ".hxx", ".make"}, ext) || !strings.HasSuffix(strings.TrimSuffix(f, ext), suffix) {
				continue
			}

			rel := strings.TrimPrefix(f, module+"/")

			if rel == "ya.make" {
				continue
			}

			excluded := false

			for _, p := range excludes {
				if sourceGlobMatches(p, rel) {
					excluded = true

					break
				}
			}

			if !excluded {
				if path.Base(f) == "ya.make" {
					throwFmt("USRV_ALL_SRCS: nested module %s", f)
				}

				files = append(files, rel)
			}
		}
	}

	return dedupKeepOrder(files)
}

func sourceGlobMatches(pattern, file string) bool {
	return sourceGlobMatchAt(pattern, 0, file, 0)
}

func sourceGlobMatchAt(p string, i int, f string, j int) bool {
	if i > len(p) {
		return j > len(f)
	}

	pe := pathSegmentEnd(p, i)
	seg := p[i:pe]

	if seg == "**" {
		return sourceGlobMatchAt(p, pe+1, f, j) || j <= len(f) && sourceGlobMatchAt(p, i, f, pathSegmentEnd(f, j)+1)
	}

	if j > len(f) {
		return false
	}

	fe := pathSegmentEnd(f, j)

	return globSegMatch(seg, f[j:fe]) && sourceGlobMatchAt(p, pe+1, f, fe+1)
}

func pathSegmentEnd(s string, i int) int {
	if k := strings.IndexByte(s[i:], '/'); k >= 0 {
		return i + k
	}

	return len(s)
}
