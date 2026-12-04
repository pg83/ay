package main

import (
	"strings"
	"syscall"
)

const maxIndexedTargetLinks = 40

func (b *ArchiveBackend) targetPath(rel string) (string, error) {
	resolved, node, err := b.resolveTargetPath(rel)

	if err != nil || node >= 0 {
		return resolved, err
	}

	dir, name := splitDirName(rel)
	resolved, node, err = b.resolveTargetPath(dir)

	if err != nil {
		return "", err
	}

	if node < 0 || !b.tree.isDir(node) {
		return "", syscall.ENOENT
	}

	return joinRel(resolved, name), nil
}

func (b *ArchiveBackend) isSymlink(rel string) bool {
	i := b.nodeOf(rel)

	return i >= 0 && b.tree.mode(i)&indexedModeLink != 0
}

func (b *ArchiveBackend) resolveTargetPath(rel string) (string, int, error) {
	t := b.tree
	node, links := 0, 0
	resolved, pending := "", rel

	for pending != "" {
		if !t.isDir(node) || t.mode(node)&ownerExec == 0 {
			return "", -1, nil
		}

		name, rest, more := strings.Cut(pending, "/")

		if more && rest == "" {
			rest = "."
		}

		switch name {
		case "", ".":
		case "..":
			if resolved == "" {
				return "", -1, errTargetOutsideRoot
			}

			resolved, _ = splitDirName(resolved)
			node = b.lookupRel(resolved)
		default:
			child := t.child(node, name)

			if child < 0 {
				return "", -1, nil
			}

			if t.mode(child)&indexedModeLink != 0 {
				links++

				if links > maxIndexedTargetLinks {
					return "", -1, nil
				}

				target := t.linkText(child)

				if target == "" {
					var ok bool
					target, ok = t.legacyLinkPath(child)

					if !ok {
						return "", -1, nil
					}

					resolved, node = "", 0
				} else if target[0] == '/' {
					return "", -1, errTargetOutsideRoot
				}

				pending = joinRel(target, rest)

				continue
			}

			if links == 0 {
				resolved = rel[:len(rel)-len(pending)+len(name)]
			} else {
				resolved = joinRel(resolved, name)
			}

			node = child
		}

		pending = rest
	}

	return resolved, node, nil
}

// Old archives share the child ranges or data extents of links and their
// targets. Recover the path only when there is a unique matching entry.
func (t *IndexedTree) legacyLinkPath(link int) (string, bool) {
	target := t.entries[link]
	target.mode &^= indexedModeLink
	var path string
	var found bool
	var buf []byte

	var visit func(int) bool
	visit = func(i int) bool {
		e := &t.entries[i]

		if e.mode&indexedModeLink != 0 {
			return true
		}

		if e.kind == target.kind && e.mode == target.mode && e.a == target.a && e.b == target.b {
			if found {
				return false
			}

			path, found = string(buf), true
		}

		if t.isDir(i) {
			first, count := t.children(i)
			start := len(buf)

			if start != 0 {
				buf = append(buf, '/')
			}

			prefix := len(buf)

			for child := first; child < first+count; child++ {
				buf = append(buf[:prefix], t.name(child)...)

				if !visit(child) {
					return false
				}
			}

			buf = buf[:start]
		}

		return true
	}

	unique := visit(0) && found

	return path, unique
}
