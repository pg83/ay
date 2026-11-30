package main

import (
	"os"
	"strings"
	"syscall"
)

func (b *DirBackend) testPathReadError(rel string) error {
	if err, cached := b.testReadErrors[rel]; cached {
		return err
	}

	roots := []string{rel}

	if present, isDir := b.fs.existsRel(rel); present && isDir {
		roots = nil

		for _, packed := range b.fs.listdirRel(rel).names {
			roots = append(roots, joinRel(rel, STR(packed>>1).string()))
		}
	}

	var readErr error

	for _, root := range roots {
		b.fs.walk(root, func(name string, isDir bool) bool {
			if readErr != nil {
				return false
			}

			if isDir {
				base := baseName(name)

				return base != ".svn" && base != ".cache" && base != ".idea"
			}

			if strings.HasSuffix(name, ".pyc") || b.fs.fileKnown(name) {
				return false
			}

			file := b.fs.rootSlash + name
			info, err := os.Lstat(file)

			if err == nil && info.Mode().IsRegular() {
				var cached bool

				readErr, cached = b.testReadErrors[name]

				if !cached {
					b.fs.countRead(name)

					readErr = b.readTestPathFile(file)
					b.testReadErrors[strings.Clone(name)] = readErr
				}
			}

			return false
		})
	}

	b.testReadErrors[rel] = readErr

	return readErr
}

func (b *DirBackend) readTestPathFile(name string) error {
	fd, err := syscall.Open(name, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)

	if err != nil {
		return &os.PathError{Op: "open", Path: name, Err: err}
	}

	defer b.closeFile(fd)

	for {
		n, err := chaosTestDataRead(fd, b.readBuf)

		if err == syscall.EINTR {
			continue
		}

		if err != nil {
			return &os.PathError{Op: "read", Path: name, Err: err}
		}

		if n == 0 {
			return nil
		}
	}
}
