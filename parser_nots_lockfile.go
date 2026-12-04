package main

import (
	"bytes"
	"fmt"
	"iter"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

var notsLockfilePlugin = internStr("build/plugins/lib/nots/package_manager/lockfile.py")

type notsLockfileContract struct {
	registryOnly bool
	acceptV6     bool
}

// The package manager dropped v6 and stopped using resolution.tarball in
// separate changes. Read the active plugin's entry points independently.
var notsLockfileContractFact = newFact("nots-lockfile-contract", 1, func(_ string, data [][]byte, w *FactWriter) {
	source := concatChunks(data)
	w.flag(bytes.Contains(source, []byte("\ndef _registry_tarball_from_package_key(")))
	w.flag(bytes.Contains(source, []byte("\n    def ensure_v9(")))
}, func(r *FactReader, _ string) notsLockfileContract {
	return notsLockfileContract{registryOnly: r.int() != 0, acceptV6: r.int() != 0}
})

func (pm *IncludeParserManager) notsLockfileContract() notsLockfileContract {
	if !pm.fs.isFile(srcRootRel, notsLockfilePlugin.string()) {
		return notsLockfileContract{acceptV6: true}
	}
	return fact(pm.fs, notsLockfileContractFact, notsLockfilePlugin)
}

type notsLockHeader struct {
	version          string
	invalidImporters string
	err              string
}

var notsLockHeaderFact = newFact("nots-lock-header", 1, func(_ string, data [][]byte, w *FactWriter) {
	var header notsLockHeader
	if extractFailure(w, func() { header = decodeNotsLockHeader(concatChunks(data)) }) {
		return
	}
	w.text(header.version)
	w.text(header.invalidImporters)
}, func(r *FactReader, _ string) notsLockHeader {
	if r.int() != 0 {
		return notsLockHeader{err: r.text()}
	}
	return notsLockHeader{version: r.text(), invalidImporters: r.text()}
})

func (pm *IncludeParserManager) notsLockfileHeader(rel string) notsLockHeader {
	header := fact(pm.fs, notsLockHeaderFact, internStr(rel))
	if header.err != "" {
		throwFmt("%s: %s", rel, header.err)
	}
	if header.version != "9.0" && !(header.version == "6.0" && pm.notsLockfileContract().acceptV6) {
		throwFmt("%s: unsupported lockfileVersion %q. Regenerate pnpm-lock.yaml using `ya tool nots --clean update-lockfile`", rel, header.version)
	}
	return header
}

func decodeNotsLockHeader(data []byte) notsLockHeader {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return notsLockHeader{version: "9.0"}
	}

	// pnpm writes the version first and importers in their own block. The
	// configure-time check can leave the package and snapshot tables alone.
	line, _, _ := bytes.Cut(data, []byte("\n"))
	if rest, found := bytes.CutPrefix(line, []byte("lockfileVersion:")); found {
		version, ok := notsLockScalar(bytes.TrimSpace(rest))
		if ok && (version == "9.0" || version == "6.0") {
			start := bytes.Index(data, []byte("\nimporters:"))
			if start < 0 {
				return notsLockHeader{version: version}
			}
			var doc struct{ Importers yaml.MapSlice }
			if err := yaml.Unmarshal(notsLockSection(data[start+1:]), &doc); err == nil {
				return notsLockHeader{version: version, invalidImporters: notsInvalidImporters(doc.Importers)}
			}
		}
	}

	var doc yaml.MapSlice
	throw(yaml.Unmarshal(data, &doc))
	if len(doc) == 0 {
		var value any
		throw(yaml.Unmarshal(data, &value))
		if object, isMap := value.(map[string]any); value == nil || isMap && len(object) == 0 {
			return notsLockHeader{version: "9.0"}
		}
	}

	header := notsLockHeader{version: "<no-version>"}
	for _, entry := range doc {
		switch entry.Key {
		case "lockfileVersion":
			header.version = fmt.Sprint(entry.Value)
			if n, ok := entry.Value.(float64); ok {
				header.version = strconv.FormatFloat(n, 'f', -1, 64)
				if !strings.Contains(header.version, ".") {
					header.version += ".0"
				}
			}
		case "importers":
			if m, ok := entry.Value.(map[string]any); ok {
				importers := make(yaml.MapSlice, 0, len(m))
				for k, v := range m {
					importers = append(importers, yaml.MapItem{Key: k, Value: v})
				}
				header.invalidImporters = notsInvalidImporters(importers)
			}
		}
	}
	return header
}

func notsInvalidImporters(importers yaml.MapSlice) string {
	if len(importers) == 0 || len(importers) == 1 && importers[0].Key == "." {
		return ""
	}

	peers := make(map[string]bool)
	for _, importer := range importers {
		if importer.Key != "." {
			continue
		}
		root := notsObject(importer.Value)
		for _, key := range [...]string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
			for _, dependency := range notsObject(root[key]) {
				if spec, ok := strings.CutPrefix(notsString(notsObject(dependency)["specifier"]), "workspace:"); ok {
					peers[spec] = true
				}
			}
		}
		break
	}

	var invalid []string
	for _, importer := range importers {
		if name := notsString(importer.Key); name != "." && !peers[name] {
			invalid = append(invalid, name)
		}
	}
	return strings.Join(invalid, ", ")
}

func notsLockSection(data []byte) []byte {
	for rest := data; len(rest) > 0; {
		_, rest, _ = bytes.Cut(rest, []byte("\n"))
		if len(rest) != 0 && rest[0] != ' ' && rest[0] != '\n' && rest[0] != '\r' && rest[0] != '#' {
			return data[:len(data)-len(rest)]
		}
	}
	return data
}

type notsTarballPlatform [3]string

var notsPlatformAxes = [...]string{"os", "cpu", "libc"}

type notsPlatformConstraints struct {
	values  [3][]string
	invalid uint8
}

func setNotsPlatformConstraint(restrictions *map[string]notsPlatformConstraints, name string, axis int, values []string, valid bool) {
	if *restrictions == nil {
		*restrictions = make(map[string]notsPlatformConstraints)
	}
	item := (*restrictions)[name]
	item.values[axis] = values
	if !valid {
		item.invalid |= 1 << axis
	}
	(*restrictions)[name] = item
}

func notsLockPlatformList(flow []byte) ([]string, bool) {
	if len(flow) < 2 || flow[0] != '[' || flow[len(flow)-1] != ']' {
		return nil, false
	}
	values := []string{}
	for token := range bytes.SplitSeq(flow[1:len(flow)-1], []byte(",")) {
		token = bytes.TrimSpace(token)
		value, ok := notsLockScalar(token)
		if !ok || strings.ContainsAny(value, "[]{}:") {
			return nil, false
		}
		if value != "" {
			values = append(values, value)
		}
	}
	return values, true
}

func scanNotsOptionalConstraints(restrictions map[string]notsPlatformConstraints, data []byte) (map[string]notsPlatformConstraints, bool) {
	valid := true
	optional := notsOptionalConstraints(restrictions, func(yield func(string, bool) bool) {
		var name string
		var optional bool
		for len(data) != 0 {
			var line []byte
			line, data, _ = bytes.Cut(data, []byte("\n"))
			line = bytes.TrimRight(line, " \r")
			if len(line) == 0 {
				continue
			}
			if line[0] != ' ' {
				break
			}
			if bytes.HasPrefix(line, []byte("    ")) {
				if value, found := bytes.CutPrefix(line, []byte("    optional:")); found {
					switch string(bytes.TrimSpace(value)) {
					case "true":
						optional = true
					case "false":
						optional = false
					default:
						valid = false
						return
					}
				}
				continue
			}
			if name != "" && !yield(name, optional) {
				return
			}
			if !bytes.HasPrefix(line, []byte("  ")) {
				valid = false
				return
			}
			key, found := bytes.CutSuffix(line[2:], []byte(":"))
			if !found {
				key, found = bytes.CutSuffix(line[2:], []byte(": {}"))
			}
			name, valid = notsLockScalar(key)
			if !found || !valid || name == "" {
				valid = false
				return
			}
			optional = false
		}
		if name != "" {
			yield(name, optional)
		}
	})
	return optional, valid
}

func notsOptionalConstraints(restrictions map[string]notsPlatformConstraints, snapshots iter.Seq2[string, bool]) map[string]notsPlatformConstraints {
	if len(restrictions) == 0 {
		return nil
	}
	seenOptional := make(map[string]bool)
	for snapshot, optional := range snapshots {
		name := notsPackageID(snapshot)
		if _, constrained := restrictions[name]; constrained {
			if optional {
				seenOptional[name] = true
			} else {
				delete(restrictions, name)
			}
		}
	}
	for name := range restrictions {
		if !seenOptional[name] {
			delete(restrictions, name)
		}
	}
	return restrictions
}

func (doc LockDoc) supportsPlatform(name string, platform notsTarballPlatform, supported any) bool {
	restrictions, optional := doc.optional[name]
	if !optional || platform[0] == "" || restrictions.matches(platform, nil) {
		return true
	}
	if supported == nil {
		return false
	}
	axes, ok := supported.(map[string]any)
	return !ok || restrictions.matches(platform, axes)
}

func (constraints notsPlatformConstraints) matches(platform notsTarballPlatform, supported map[string]any) bool {
	for axis, current := range platform {
		if current == "unknown" {
			continue
		}
		if constraints.invalid&(1<<axis) != 0 {
			return true
		}
		wanted := constraints.values[axis]
		if wanted == nil {
			continue
		}
		values := []string{current}
		if value := supported[notsPlatformAxes[axis]]; value != nil {
			var ok bool
			values, ok = notsStringList(value)
			if !ok {
				return true
			}
		}
		if len(wanted) == 1 && wanted[0] == "any" {
			continue
		}
		matched := false
		for _, value := range values {
			if value == "current" {
				value = current
			}
			for _, requirement := range wanted {
				if negated, neg := strings.CutPrefix(requirement, "!"); neg && negated == value {
					return false
				}
				if requirement == value {
					matched = true
					break
				}
			}
		}
		if !matched {
			for _, requirement := range wanted {
				if !strings.HasPrefix(requirement, "!") {
					return false
				}
			}
		}
	}
	return true
}

func notsStringList(value any) ([]string, bool) {
	list, ok := value.([]any)
	if !ok {
		return nil, false
	}
	result := make([]string, len(list))
	for i, item := range list {
		if result[i], ok = item.(string); !ok {
			return nil, false
		}
	}
	return result, true
}
