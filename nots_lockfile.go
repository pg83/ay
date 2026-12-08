package main

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

var notsLockAxes = [3]string{"os", "cpu", "libc"}

var notsLockFact = newFact("pnpm-lock", 2, func(_ string, data [][]byte, w *FactWriter) {
	text := concatChunks(data)
	doc, ok := notsLockScan(text)

	if !ok {
		doc = notsLockDecode(text)
	}

	doc.encode(w)
}, func(r *FactReader, _ string) *NotsLock {
	return notsLockRead(r)
})

const notsYAMLFailure = "Failed to load YAML document"

const (
	notsLockAbsent uint32 = iota
	notsLockMap
	notsLockNone
	notsLockOther
)

type NotsLockAxis struct {
	kind   uint32
	values []string
}

type NotsLockPackage struct {
	key           string
	meta          uint32
	resolution    uint32
	directory     bool
	integrity     string
	integrityKind uint32
	axes          [3]NotsLockAxis
}

type NotsLockSnapshot struct {
	key      string
	optional bool
}

type NotsLock struct {
	failed        bool
	kind          uint32
	version       string
	packagesKind  uint32
	packages      []NotsLockPackage
	snapshotsKind uint32
	snapshots     []NotsLockSnapshot
	importersKind uint32
	importers     []string
	rootKind      uint32
	rootError     string
	rootPeers     []string
}

func (d *NotsLock) encode(w *FactWriter) {
	w.flag(d.failed)
	w.int(d.kind)
	w.text(d.version)
	w.int(d.packagesKind)
	w.int(uint32(len(d.packages)))

	for i := range d.packages {
		p := &d.packages[i]

		w.text(p.key)
		w.int(p.meta)
		w.int(p.resolution)
		w.flag(p.directory)
		w.text(p.integrity)
		w.int(p.integrityKind)

		for _, axis := range p.axes {
			w.int(axis.kind)
			w.int(uint32(len(axis.values)))

			for _, value := range axis.values {
				w.text(value)
			}
		}
	}

	w.int(d.snapshotsKind)
	w.int(uint32(len(d.snapshots)))

	for _, s := range d.snapshots {
		w.text(s.key)
		w.flag(s.optional)
	}

	w.int(d.importersKind)
	w.int(uint32(len(d.importers)))

	for _, importer := range d.importers {
		w.text(importer)
	}

	w.int(d.rootKind)
	w.text(d.rootError)
	w.int(uint32(len(d.rootPeers)))

	for _, peer := range d.rootPeers {
		w.text(peer)
	}
}

func notsLockRead(r *FactReader) *NotsLock {
	d := &NotsLock{failed: r.int() != 0, kind: r.int(), version: r.text(), packagesKind: r.int()}

	d.packages = make([]NotsLockPackage, r.int())

	for i := range d.packages {
		p := &d.packages[i]

		p.key, p.meta, p.resolution, p.directory = r.text(), r.int(), r.int(), r.int() != 0
		p.integrity, p.integrityKind = r.text(), r.int()

		for a := range p.axes {
			p.axes[a].kind = r.int()
			p.axes[a].values = make([]string, r.int())

			for v := range p.axes[a].values {
				p.axes[a].values[v] = r.text()
			}
		}
	}

	d.snapshotsKind = r.int()
	d.snapshots = make([]NotsLockSnapshot, r.int())

	for i := range d.snapshots {
		d.snapshots[i] = NotsLockSnapshot{key: r.text(), optional: r.int() != 0}
	}

	d.importersKind = r.int()
	d.importers = make([]string, r.int())

	for i := range d.importers {
		d.importers[i] = r.text()
	}

	d.rootKind, d.rootError = r.int(), r.text()
	d.rootPeers = make([]string, r.int())

	for i := range d.rootPeers {
		d.rootPeers[i] = r.text()
	}

	return d
}

func notsDocKind(v any) uint32 {
	switch v.(type) {
	case nil:
		return notsLockNone
	case yaml.MapSlice:
		return notsLockMap
	}

	return notsLockOther
}

func notsDocGet(m yaml.MapSlice, key string) (any, bool) {
	for _, item := range m {
		if name, ok := item.Key.(string); ok && name == key {
			return item.Value, true
		}
	}

	return nil, false
}

func notsDocKey(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}

		return "False"
	}

	return pyScalarStr(v)
}

func pyScalarStr(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case nil:
		return "None"
	case bool:
		if x {
			return "True"
		}

		return "False"
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case float64:
		text := strconv.FormatFloat(x, 'g', -1, 64)

		if !strings.ContainsAny(text, ".einN") {
			text += ".0"
		}

		return text
	}

	return "<" + pythonTypeName(v) + ">"
}

func notsLockDecode(text []byte) NotsLock {
	if len(bytes.TrimSpace(text)) == 0 {
		return NotsLock{}
	}

	var root any

	if err := yaml.UnmarshalWithOptions(text, &root, yaml.UseOrderedMap()); err != nil {
		return NotsLock{failed: true}
	}

	top, ok := root.(yaml.MapSlice)

	if root == nil || ok && len(top) == 0 {
		return NotsLock{}
	}

	if !ok {
		return NotsLock{kind: notsLockOther, version: "<no-version>"}
	}

	d := NotsLock{kind: notsLockMap, version: "<no-version>"}

	if version, ok := notsDocGet(top, "lockfileVersion"); ok {
		d.version = pyScalarStr(version)
	}

	if packages, ok := notsDocGet(top, "packages"); ok {
		d.packagesKind = notsDocKind(packages)

		for _, item := range asMapSlice(packages) {
			d.packages = append(d.packages, notsLockPackageOf(notsDocKey(item.Key), item.Value))
		}
	}

	if snapshots, ok := notsDocGet(top, "snapshots"); ok {
		d.snapshotsKind = notsDocKind(snapshots)

		for _, item := range asMapSlice(snapshots) {
			optional, _ := notsDocGet(asMapSlice(item.Value), "optional")

			d.snapshots = append(d.snapshots, NotsLockSnapshot{key: notsDocKey(item.Key), optional: optional == true})
		}
	}

	if importers, ok := notsDocGet(top, "importers"); ok && pyDocTruthy(importers) {
		d.importersKind = notsDocKind(importers)

		for _, item := range asMapSlice(importers) {
			d.importers = append(d.importers, notsDocKey(item.Key))
		}

		if root, ok := notsDocGet(asMapSlice(importers), "."); ok {
			d.rootKind = notsDocKind(root)
			d.rootPeers, d.rootError = notsLockRootPeers(root)
		}
	}

	return d
}

func asMapSlice(v any) yaml.MapSlice {
	m, _ := v.(yaml.MapSlice)

	return m
}

func pyDocTruthy(v any) bool {
	switch x := v.(type) {
	case yaml.MapSlice:
		return len(x) > 0
	case []any:
		return len(x) > 0
	}

	return pythonTruthy(v)
}

func pyDocTypeName(v any) string {
	switch v.(type) {
	case yaml.MapSlice:
		return "dict"
	}

	return pythonTypeName(v)
}

func notsLockRootPeers(root any) ([]string, string) {
	sections, ok := root.(yaml.MapSlice)

	if !ok {
		return nil, "'" + pyDocTypeName(root) + "' object has no attribute 'items'"
	}

	var peers []string

	for _, section := range sections {
		switch notsDocKey(section.Key) {
		case "dependencies", "devDependencies", "peerDependencies", "optionalDependencies":
		default:
			continue
		}

		deps, ok := section.Value.(yaml.MapSlice)

		if !ok {
			return peers, "'" + pyDocTypeName(section.Value) + "' object has no attribute 'items'"
		}

		for _, dep := range deps {
			fields, ok := dep.Value.(yaml.MapSlice)

			if !ok {
				return peers, "'" + pyDocTypeName(dep.Value) + "' object has no attribute 'get'"
			}

			specifier, _ := notsDocGet(fields, "specifier")

			if !pyDocTruthy(specifier) {
				continue
			}

			text, ok := specifier.(string)

			if !ok {
				return peers, "'" + pyDocTypeName(specifier) + "' object has no attribute 'startswith'"
			}

			if rest, ok := strings.CutPrefix(text, "workspace:"); ok {
				peers = append(peers, rest)
			}
		}
	}

	return peers, ""
}

func notsLockPackageOf(key string, value any) NotsLockPackage {
	p := NotsLockPackage{key: key, meta: notsDocKind(value)}
	meta := asMapSlice(value)

	if resolution, ok := notsDocGet(meta, "resolution"); ok {
		p.resolution = notsDocKind(resolution)

		fields := asMapSlice(resolution)

		if typ, _ := notsDocGet(fields, "type"); typ == "directory" {
			p.directory = true
		}

		if integrity, ok := notsDocGet(fields, "integrity"); ok {
			if text, ok := integrity.(string); ok {
				p.integrity, p.integrityKind = text, notsLockMap
			} else {
				p.integrity, p.integrityKind = pyDocTypeName(integrity), notsLockOther
			}
		}
	}

	for a, name := range notsLockAxes {
		wanted, ok := notsDocGet(meta, name)

		if !ok || wanted == nil {
			continue
		}

		p.axes[a].kind = notsLockOther

		if list, ok := wanted.([]any); ok {
			values := make([]string, 0, len(list))

			for _, item := range list {
				if text, ok := item.(string); ok {
					values = append(values, text)
				}
			}

			if len(values) == len(list) {
				p.axes[a] = NotsLockAxis{kind: notsLockMap, values: values}
			}
		}
	}

	return p
}

func notsLockPlainEntry(entry []byte) bool {
	key, value, found := bytes.Cut(entry, []byte(": "))

	if !found || len(key) == 0 || len(value) == 0 {
		return false
	}

	for _, part := range [...][]byte{key, value} {
		for _, b := range part {
			if !isLockKeyByte(b) && b != '-' && b != '.' {
				return false
			}
		}
	}

	return true
}

func notsLockScan(data []byte) (NotsLock, bool) {
	d := NotsLock{kind: notsLockMap, version: "<no-version>"}

	const (
		sectionNone = iota
		sectionPackages
		sectionSnapshots
		sectionImporters
		sectionOther
	)

	section := sectionNone
	root, validated := false, false
	seen := false

	for len(data) != 0 {
		line := data

		var next []byte

		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			line, next = data[:i], data[i+1:]
		}

		data = next
		line = bytes.TrimRight(line, " \r")

		if len(line) == 0 {
			continue
		}

		if line[0] == '#' {
			return d, false
		}

		if line[0] != ' ' {
			seen = true

			key, rest, found := bytes.Cut(line, []byte(":"))

			if !found || !notsLockTopKey(line) {
				return d, false
			}

			rest = bytes.TrimSpace(rest)
			section = sectionOther

			switch string(key) {
			default:
				if len(rest) != 0 {
					return d, false
				}
			case "lockfileVersion":
				if len(rest) < 2 || rest[0] != '\'' {
					return d, false
				}

				value, ok := notsLockScalar(rest)

				if !ok {
					return d, false
				}

				d.version = value
			case "packages", "snapshots", "importers":
				if len(rest) != 0 {
					return d, false
				}

				switch string(key) {
				case "packages":
					section, d.packagesKind = sectionPackages, notsLockMap
				case "snapshots":
					section, d.snapshotsKind = sectionSnapshots, notsLockMap
				default:
					section, d.importersKind = sectionImporters, notsLockMap
				}
			}

			continue
		}

		if section == sectionNone {
			return d, false
		}

		if section == sectionOther {
			if len(line) < 3 || line[0] != ' ' || line[1] != ' ' || line[2] == ' ' || !notsLockPlainEntry(line[2:]) {
				return d, false
			}

			continue
		}

		if !bytes.HasPrefix(line, []byte("  ")) {
			return d, false
		}

		if line[2] != ' ' {
			name, rest, ok := notsLockEntryKey(line[2:])

			if !ok {
				return d, false
			}

			empty := string(rest) == "{}"

			if len(rest) != 0 && !empty {
				return d, false
			}

			switch section {
			case sectionPackages:
				if empty {
					return d, false
				}

				d.packages = append(d.packages, NotsLockPackage{key: name, meta: notsLockMap})
			case sectionSnapshots:
				d.snapshots = append(d.snapshots, NotsLockSnapshot{key: name})
			default:
				d.importers = append(d.importers, name)
				root, validated = name == ".", false

				if root {
					d.rootKind = notsLockMap
				}
			}

			continue
		}

		if !bytes.HasPrefix(line, []byte("    ")) {
			return d, false
		}

		switch section {
		case sectionPackages:
			if len(d.packages) == 0 {
				return d, false
			}

			if line[4] == ' ' {
				continue
			}

			if !notsLockPackageField(&d.packages[len(d.packages)-1], line[4:]) {
				return d, false
			}
		case sectionSnapshots:
			if len(d.snapshots) == 0 {
				return d, false
			}

			if rest, ok := bytes.CutPrefix(line, []byte("    optional:")); ok {
				switch string(bytes.TrimSpace(rest)) {
				case "true":
					d.snapshots[len(d.snapshots)-1].optional = true
				case "false":
				default:
					return d, false
				}
			}
		default:
			if !root {
				continue
			}

			if line[4] != ' ' {
				key, rest, found := bytes.Cut(line[4:], []byte(":"))

				if !found || len(bytes.TrimSpace(rest)) != 0 {
					return d, false
				}

				switch string(key) {
				case "dependencies", "devDependencies", "peerDependencies", "optionalDependencies":
					validated = true
				default:
					validated = false
				}

				continue
			}

			if !validated {
				continue
			}

			if !bytes.HasPrefix(line, []byte("      ")) {
				return d, false
			}

			if line[6] != ' ' {
				if _, rest, ok := notsLockEntryKey(line[6:]); !ok || len(rest) != 0 {
					return d, false
				}

				continue
			}

			if rest, ok := bytes.CutPrefix(line, []byte("        specifier:")); ok {
				value, ok := notsLockScalar(bytes.TrimSpace(rest))

				if !ok || value == "" {
					return d, false
				}

				if peer, ok := strings.CutPrefix(value, "workspace:"); ok {
					d.rootPeers = append(d.rootPeers, peer)
				}
			} else if !bytes.HasPrefix(line, []byte("        version:")) {
				return d, false
			}
		}
	}

	return d, seen
}

func notsLockEntryKey(line []byte) (string, []byte, bool) {
	if len(line) == 0 {
		return "", nil, false
	}

	if line[0] == '\'' {
		end := bytes.IndexByte(line[1:], '\'')

		if end < 0 || end+2 >= len(line) || line[end+2] != ':' || bytes.IndexByte(line[end+2:], '\'') >= 0 {
			return "", nil, false
		}

		return string(line[1 : end+1]), bytes.TrimSpace(line[end+3:]), true
	}

	colon := bytes.LastIndexByte(line, ':')

	if colon <= 0 {
		return "", nil, false
	}

	rest := bytes.TrimSpace(line[colon+1:])

	if len(rest) != 0 {
		colon = bytes.Index(line, []byte(": "))

		if colon <= 0 {
			return "", nil, false
		}

		rest = bytes.TrimSpace(line[colon+1:])
	}

	name, ok := notsLockScalar(line[:colon])

	if !ok || name == "" || strings.ContainsAny(name, " {}[],&*#?|<>=%`\"'") || pyYAMLPlainTyped(name) && name != "." {
		return "", nil, false
	}

	return name, rest, true
}

func notsLockPackageField(p *NotsLockPackage, field []byte) bool {
	name, rest, found := bytes.Cut(field, []byte(":"))

	if !found {
		return false
	}

	rest = bytes.TrimSpace(rest)

	switch string(name) {
	case "resolution":
		if len(rest) < 2 || rest[0] != '{' || rest[len(rest)-1] != '}' {
			return false
		}

		p.resolution = notsLockMap

		for item := range bytes.SplitSeq(rest[1:len(rest)-1], []byte(",")) {
			item = bytes.TrimSpace(item)

			if len(item) == 0 {
				continue
			}

			key, raw, found := bytes.Cut(item, []byte(":"))

			if !found {
				return false
			}

			raw = bytes.TrimSpace(raw)

			value, ok := notsLockScalar(raw)

			if !ok || value == "" || strings.ContainsAny(value, "{}[]") || raw[0] != '\'' && pyYAMLPlainTyped(value) && string(key) != "integrity" {
				return false
			}

			switch string(bytes.TrimSpace(key)) {
			case "integrity":
				p.integrity, p.integrityKind = value, notsLockMap
			case "type":
				p.directory = value == "directory"
			}
		}
	case "os", "cpu", "libc":
		if len(rest) < 2 || rest[0] != '[' || rest[len(rest)-1] != ']' {
			return false
		}

		axis := NotsLockAxis{kind: notsLockMap}

		for item := range bytes.SplitSeq(rest[1:len(rest)-1], []byte(",")) {
			item = bytes.TrimSpace(item)

			if len(item) == 0 {
				return false
			}

			value, ok := notsLockScalar(item)

			if !ok || value == "" || item[0] != '\'' && (strings.ContainsAny(value, "{}[]:") || pyYAMLPlainTyped(value)) {
				return false
			}

			axis.values = append(axis.values, value)
		}

		for a, known := range notsLockAxes {
			if known == string(name) {
				p.axes[a] = axis
			}
		}
	}

	return true
}

func pyYAMLPlainTyped(value string) bool {
	switch value {
	case "null", "Null", "NULL", "~", "true", "True", "TRUE", "false", "False", "FALSE":
		return true
	}

	c := value[0]

	return c >= '0' && c <= '9' || c == '-' || c == '+' || c == '.'
}
