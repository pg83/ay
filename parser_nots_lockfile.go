package main

import (
	"bytes"
	"fmt"
	"iter"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
)

type notsLockHeader struct {
	version          string
	invalidImporters string
}

type parsedNotsLockfile struct {
	header   notsLockHeader
	entries  []notsLockEntry
	optional map[string]notsPlatformConstraints
}

func (pm *IncludeParserManager) validateNotsLockfileVersion(rel string, header notsLockHeader) {
	if header.version != "9.0" && !(header.version == "6.0" && pm.notsLockfileContract().acceptV6) {
		throwFmt("%s: unsupported lockfileVersion %q. Regenerate pnpm-lock.yaml using `ya tool nots --clean update-lockfile`", rel, header.version)
	}
}

func (pm *IncludeParserManager) notsLockfileHeader(rel string) notsLockHeader {
	header := pm.notsLockfile(rel).header
	pm.validateNotsLockfileVersion(rel, header)
	return header
}

func decodeNotsLockfile(data []byte) parsedNotsLockfile {
	if len(bytes.TrimSpace(data)) == 0 {
		return parsedNotsLockfile{header: notsLockHeader{version: "9.0"}}
	}
	if doc, ok := notsLockfileScan(data); ok {
		return doc
	}

	// Decode the whole document so aliases can reach fields in other sections.
	var value any
	if err := yaml.UnmarshalWithOptions(data, &value, yaml.UseOrderedMap(), yaml.AllowDuplicateMapKey()); err != nil {
		throwFmt("Failed to load YAML document: %v", err)
	}
	root, isMap := value.(yaml.MapSlice)
	if value == nil || isMap && len(root) == 0 {
		return parsedNotsLockfile{header: notsLockHeader{version: "9.0"}}
	}
	header := notsLockHeader{version: "<no-version>"}
	for _, field := range root {
		if field.Key == "lockfileVersion" {
			header.version = fmt.Sprint(field.Value)
			if n, ok := field.Value.(float64); ok {
				header.version = strconv.FormatFloat(n, 'f', -1, 64)
				if !strings.Contains(header.version, ".") {
					header.version += ".0"
				}
			}
		}
	}
	header.invalidImporters = notsInvalidImporters(notsLockMap(root, "importers"))
	packages := notsLockMap(root, "packages")
	doc := parsedNotsLockfile{header: header, entries: make([]notsLockEntry, 0, len(packages))}
	var restrictions map[string]notsPlatformConstraints
	for _, item := range packages {
		meta, _ := item.Value.(yaml.MapSlice)
		resolution := notsLockMap(meta, "resolution")
		requiresBuild, _ := notsLockField(meta, "requiresBuild").(bool)
		name := notsString(item.Key)
		doc.entries = append(doc.entries, notsLockEntry{
			name: internStr(name), directory: notsLockField(resolution, "type") == "directory",
			tarball:       internStr(notsString(notsLockField(resolution, "tarball"))),
			integrity:     internStr(notsString(notsLockField(resolution, "integrity"))),
			requiresBuild: requiresBuild, hasAddons: slices.ContainsFunc(meta, func(field yaml.MapItem) bool {
				return field.Key == "hasAddons"
			}),
		})
		for i, axis := range notsPlatformAxes {
			if value := notsLockField(meta, axis); value != nil {
				values, ok := notsStringList(value)
				setNotsPlatformConstraint(&restrictions, name, i, values, ok)
			}
		}
	}
	doc.optional = notsOptionalConstraints(restrictions, func(yield func(string, bool) bool) {
		for _, snapshot := range notsLockMap(root, "snapshots") {
			meta, _ := snapshot.Value.(yaml.MapSlice)
			optional, _ := notsLockField(meta, "optional").(bool)
			if !yield(notsString(snapshot.Key), optional) {
				return
			}
		}
	})
	return doc
}

func notsLockField(m yaml.MapSlice, key string) any {
	for i := len(m) - 1; i >= 0; i-- {
		if m[i].Key == key {
			return m[i].Value
		}
	}
	return nil
}

func notsLockMap(m yaml.MapSlice, key string) yaml.MapSlice {
	value, _ := notsLockField(m, key).(yaml.MapSlice)
	return value
}

func notsInvalidImporters(importers yaml.MapSlice) string {
	if len(importers) == 0 || len(importers) == 1 && importers[0].Key == "." {
		return ""
	}

	peers := make(map[string]bool)
	root := notsLockMap(importers, ".")
	for _, key := range [...]string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"} {
		for _, dependency := range notsLockMap(root, key) {
			meta, _ := dependency.Value.(yaml.MapSlice)
			if spec, ok := strings.CutPrefix(notsString(notsLockField(meta, "specifier")), "workspace:"); ok {
				peers[spec] = true
			}
		}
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

func notsSupportsPlatform(constraints map[string]notsPlatformConstraints, name string, platform notsTarballPlatform, supported any) bool {
	restrictions, optional := constraints[name]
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
