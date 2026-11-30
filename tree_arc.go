package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	hexcode "encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zeebo/xxh3"
)

const (
	arcLineLimit = 1 << 20
	arcDumpBatch = 2000
	arcTypeTree  = "TypeTree"
	arcTypeBlob  = "TypeBlob"
)

type ArcTreeEntry struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	ID      string `json:"id"`
	Symlink bool   `json:"symlink"`
}

type ArcTreeObject struct {
	Hash    string         `json:"hash"`
	Type    string         `json:"type"`
	Entries []ArcTreeEntry `json:"entries"`
}

func (o *ArcTreeObject) entries(out []TreeEntry) ([]TreeEntry, bool) {
	out = out[:0]

	if o.Type != arcTypeTree {
		return out, false
	}

	for i := range o.Entries {
		e := &o.Entries[i]
		entry := TreeEntry{name: e.Name, dir: e.Type == arcTypeTree}

		if e.Symlink || !entry.dir && e.Type != arcTypeBlob || len(e.ID) != 2*len(entry.id) {
			return out, false
		}

		if _, err := hexcode.Decode(entry.id[:], []byte(e.ID)); err != nil {
			return out, false
		}

		out = append(out, entry)
	}

	return out, true
}

func arcTreeObjects(root string, ids []ObjectID, visit func(i int, entries []TreeEntry)) {
	wanted := make(map[ObjectID][]int, len(ids))

	var order []ObjectID

	for i := range ids {
		if wanted[ids[i]] == nil {
			order = append(order, ids[i])
		}

		wanted[ids[i]] = append(wanted[ids[i]], i)
	}

	var entries []TreeEntry

	for len(order) != 0 {
		batch := order[:min(len(order), arcDumpBatch)]

		order = order[len(batch):]

		args := []string{"dump", "object", "--json"}

		for i := range batch {
			args = append(args, hexcode.EncodeToString(batch[i][:]))
		}

		cmd := exec.Command("arc", args...)

		cmd.Dir = root

		out, err := cmd.StdoutPipe()

		if err != nil || cmd.Start() != nil {
			return
		}

		dec := json.NewDecoder(out)

		for {
			var o ArcTreeObject
			var id ObjectID

			if dec.Decode(&o) != nil {
				break
			}

			if _, err := hexcode.Decode(id[:], []byte(o.Hash)); err != nil || len(o.Hash) != 2*len(id) {
				continue
			}

			var ok bool

			if entries, ok = o.entries(entries); ok {
				for _, i := range wanted[id] {
					visit(i, entries)
				}
			}
		}

		cmd.Wait()
	}
}

type ArcEntry struct {
	path string
	id   ObjectID
	dir  bool
	ok   bool
}

func parseArcEntry(line string, e *ArcEntry) bool {
	tab := strings.IndexByte(line, '\t')

	if tab < 0 {
		return false
	}

	head := strings.Fields(line[:tab])

	if len(head) != 3 || len(head[2]) != 2*len(e.id) {
		return false
	}

	if _, err := hexcode.Decode(e.id[:], []byte(head[2])); err != nil {
		return false
	}

	e.path = line[tab+1:]
	e.dir = head[1] == "tree"
	e.ok = e.dir && head[0] == "040000" || head[1] == "blob" && (head[0] == "100644" || head[0] == "100755")

	return e.path != "" && e.path[0] != '"'
}

func arcLsTree(root, commit, path string, recursive bool, visit func(e *ArcEntry)) {
	args := []string{"ls-tree", "-t"}

	if recursive {
		args = append(args, "-r")
	}

	args = append(args, commit)

	if path != "" {
		args = append(args, path)
	}

	var stderr bytes.Buffer

	cmd := exec.Command("arc", args...)

	cmd.Dir = root
	cmd.Stderr = &stderr

	out := throw2(cmd.StdoutPipe())

	throw(cmd.Start())

	lines := bufio.NewScanner(out)

	lines.Buffer(make([]byte, 1<<16), arcLineLimit)

	var e ArcEntry

	for lines.Scan() {
		if !parseArcEntry(lines.Text(), &e) {
			cmd.Process.Kill()
			cmd.Wait()
			throwFmt("arc ls-tree %s %s: unexpected line %q", commit, path, lines.Text())
		}

		visit(&e)
	}

	scanErr := lines.Err()

	if err := cmd.Wait(); err != nil {
		throwFmt("arc ls-tree %s %s: %v\n%s", commit, path, err, stderr.String())
	}

	throw(scanErr)
}

func arcTreeID(root, commit, path string) ObjectID {
	var id ObjectID

	parent, _ := splitDirName(path)

	arcLsTree(root, commit, parent, false, func(e *ArcEntry) {
		if e.path == path && e.dir {
			id = e.id
		}
	})

	return id
}

type ArcDir struct {
	rel   string
	id    ObjectID
	names []string
	dirs  []bool
	ids   []ObjectID
	bad   bool
}

func (d *ArcDir) holds(path string) bool {
	return d.rel == "" || len(path) > len(d.rel) && path[len(d.rel)] == '/' && strings.HasPrefix(path, d.rel)
}

type TreeImport struct {
	dir      string
	b        *TreeIndexBuilder
	w        FactWriter
	imported int
	skipped  int
	entries  int
}

func (t *TreeImport) emit(d *ArcDir) {
	if d.rel == "" {
		return
	}

	if d.bad || !d.id.known() {
		t.skipped++

		return
	}

	order := make([]int, len(d.names))

	for i := range order {
		order[i] = i
	}

	slices.SortFunc(order, func(x, y int) int { return strings.Compare(d.names[x], d.names[y]) })

	w := &t.w

	w.reset()

	for _, i := range order {
		h := xxh3.HashString128(d.names[i])

		w.strs = append(w.strs, t.b.addString(d.names[i], h.Hi, h.Lo))
	}

	for _, i := range order {
		if d.dirs[i] {
			w.int(1)
		} else {
			w.int(0)
		}
	}

	for _, i := range order {
		for k := 0; k < len(d.ids[i]); k += 4 {
			w.int(binary.LittleEndian.Uint32(d.ids[i][k:]))
		}
	}

	t.b.addValue(kindDir.key(d.rel, &d.id), w.finish())
	t.imported++
	t.entries += len(order)
}

func (t *TreeImport) load(root, commit, path string) {
	top := &ArcDir{rel: path}

	if path != "" {
		top.id = arcTreeID(root, commit, path)

		if !top.id.known() {
			throwFmt("arc ls-tree %s: %s is not a directory of that revision", commit, path)
		}
	}

	stack := []*ArcDir{top}

	arcLsTree(root, commit, path, true, func(e *ArcEntry) {
		for len(stack) > 1 && !stack[len(stack)-1].holds(e.path) {
			t.emit(stack[len(stack)-1])
			stack = stack[:len(stack)-1]
		}

		parent := stack[len(stack)-1]
		name := ""

		if parent.holds(e.path) {
			name = strings.TrimPrefix(e.path[len(parent.rel):], "/")
		}

		if name == "" || strings.IndexByte(name, '/') >= 0 {
			throwFmt("arc ls-tree %s %s: %s is listed outside its directory", commit, path, e.path)
		}

		if !e.ok {
			parent.bad = true
		}

		parent.names = append(parent.names, name)
		parent.dirs = append(parent.dirs, e.dir)
		parent.ids = append(parent.ids, e.id)

		if e.dir {
			stack = append(stack, &ArcDir{rel: e.path, id: e.id, bad: !e.ok})
		}
	})

	for i := len(stack) - 1; i >= 0; i-- {
		t.emit(stack[i])
	}
}

func cmdTreeImport(_ GlobalFlags, args []string) int {
	if len(args) < 2 {
		throwFmt("usage: ay dev tree import <index-dir> <commit> [<path>...]")
	}

	root := findSourceRoot(throw2(os.Getwd()))
	t := &TreeImport{dir: args[0], b: newTreeIndexBuilder()}
	paths := args[2:]

	if len(paths) == 0 {
		paths = []string{""}
	}

	throw(os.MkdirAll(t.dir, 0o755))

	for _, path := range paths {
		t.load(root, args[1], cleanRel(path))
	}

	if t.imported != 0 {
		out := filepath.Join(t.dir, treeIndexName())

		t.b.write(out)
		fmt.Fprintln(os.Stdout, out)
	}

	fmt.Fprintf(os.Stdout, "imported: directories=%d entries=%d skipped=%d\n", t.imported, t.entries, t.skipped)

	return 0
}
