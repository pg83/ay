package main

import (
	"bytes"

	"github.com/goccy/go-yaml"
)

// pnpm emits two-space block collections with simple scalars and inline
// resolution maps. Validate that entire subset while collecting lockfile
// fields. Other YAML syntax goes through the full decoder.
func notsLockfileScan(data []byte) (parsedNotsLockfile, bool) {
	var doc parsedNotsLockfile
	var blocks [16]byte
	var importers, snapshots []byte
	var restrictions map[string]notsPlatformConstraints
	inPackages := false
	depth, open := 0, false
	blocks[0] = ':'

	for len(data) > 0 {
		start := data
		var line []byte
		line, data, _ = bytes.Cut(data, []byte("\n"))
		line = bytes.TrimRight(line, " \r")
		content := bytes.TrimLeft(line, " ")
		if len(content) == 0 {
			continue
		}
		if content[0] == '#' && notsLockPrintable(content) {
			continue
		}

		indent := len(line) - len(content)
		level := indent / 2
		if indent%2 != 0 || level >= len(blocks) {
			return parsedNotsLockfile{}, false
		}

		kind := byte(':')
		var key, value []byte
		if item, ok := bytes.CutPrefix(content, []byte("- ")); ok || bytes.Equal(content, []byte("-")) {
			kind, value = '-', bytes.TrimLeft(item, " ")
			if !ok {
				value = nil
			}
		} else {
			var ok bool
			key, value, ok = notsLockPair(content)
			if !ok {
				return parsedNotsLockfile{}, false
			}
		}
		if level > depth {
			if !open || level != depth+1 {
				return parsedNotsLockfile{}, false
			}
			blocks[level] = kind
		} else if blocks[level] != kind {
			return parsedNotsLockfile{}, false
		}
		depth, open = level, len(value) == 0

		if level == 0 {
			inPackages = false
			switch string(key) {
			case "lockfileVersion":
				version, ok := notsLockScalar(value)
				if !ok || version != "9.0" && version != "6.0" {
					return parsedNotsLockfile{}, false
				}
				doc.header.version = version
			case "packages":
				doc.entries, restrictions = nil, nil
				if !open && !bytes.Equal(value, []byte("{}")) {
					return parsedNotsLockfile{}, false
				}
				inPackages = true
				continue
			case "importers":
				importers = start
			case "snapshots":
				if !open && !bytes.Equal(value, []byte("{}")) {
					return parsedNotsLockfile{}, false
				}
				snapshots = data
			}
		}

		if inPackages {
			switch level {
			case 1:
				if kind != ':' || !open && !bytes.Equal(value, []byte("{}")) {
					return parsedNotsLockfile{}, false
				}
				doc.entries = append(doc.entries, notsLockEntry{name: internBytes(key)})
			case 2:
				if kind != ':' {
					return parsedNotsLockfile{}, false
				}
				entry := &doc.entries[len(doc.entries)-1]
				switch string(key) {
				case "resolution":
					if !notsLockFlow(value, entry) {
						return parsedNotsLockfile{}, false
					}
					continue
				case "requiresBuild":
					switch string(value) {
					case "true":
						entry.requiresBuild = true
					case "false":
						entry.requiresBuild = false
					default:
						return parsedNotsLockfile{}, false
					}
				case "hasAddons":
					entry.hasAddons = true
				default:
					for axis, name := range notsPlatformAxes {
						if string(key) == name {
							values, list := notsLockPlatformList(value)
							if !list {
								if _, scalar := notsLockScalarBytes(value); !scalar || open {
									return parsedNotsLockfile{}, false
								}
							}
							switch string(value) {
							case "~", "null", "Null", "NULL":
							default:
								setNotsPlatformConstraint(&restrictions, entry.name.string(), axis, values, list)
							}
							break
						}
					}
				}
			}
		}

		if len(value) != 0 && (value[0] == '|' || value[0] == '>') {
			var ok bool
			data, ok = skipNotsLockBlockScalar(value, data, indent)
			if !ok {
				return parsedNotsLockfile{}, false
			}
		} else if !notsLockFlow(value, nil) {
			return parsedNotsLockfile{}, false
		}
	}

	if doc.header.version == "" {
		return parsedNotsLockfile{}, false
	}
	if importers != nil {
		var root yaml.MapSlice
		if err := yaml.UnmarshalWithOptions(notsLockSection(importers), &root, yaml.UseOrderedMap(), yaml.AllowDuplicateMapKey()); err != nil {
			return parsedNotsLockfile{}, false
		}
		doc.header.invalidImporters = notsInvalidImporters(notsLockMap(root, "importers"))
	}
	if len(restrictions) != 0 && len(snapshots) != 0 {
		var ok bool
		doc.optional, ok = scanNotsOptionalConstraints(restrictions, snapshots)
		if !ok {
			return parsedNotsLockfile{}, false
		}
	}
	return doc, true
}

// Multi-line package descriptions use an implicitly indented block scalar.
// Check its indentation without decoding its text.
func skipNotsLockBlockScalar(header, data []byte, parent int) ([]byte, bool) {
	if len(header) > 2 || len(header) == 2 && header[1] != '-' && header[1] != '+' {
		return nil, false
	}
	indent, leading := 0, 0
	for len(data) > 0 {
		line, next, _ := bytes.Cut(data, []byte("\n"))
		line = bytes.TrimSuffix(line, []byte("\r"))
		text := bytes.TrimLeft(line, " ")
		spaces := len(line) - len(text)
		if len(text) == 0 {
			if indent == 0 {
				leading = max(leading, spaces)
			}
		} else {
			if spaces <= parent {
				break
			}
			if indent == 0 {
				indent = spaces
			}
			if spaces < indent || indent < leading || !notsLockPrintable(text) {
				return nil, false
			}
		}
		data = next
	}
	return data, true
}

func notsLockPair(line []byte) (key, value []byte, ok bool) {
	for offset := 0; offset < len(line); {
		colon := bytes.IndexByte(line[offset:], ':')
		if colon < 0 {
			break
		}
		colon += offset
		offset = colon + 1
		if offset < len(line) && line[offset] != ' ' {
			continue
		}
		raw := bytes.TrimRight(line[:colon], " ")
		if bytes.Equal(raw, []byte("<<")) {
			break
		}
		key, ok = notsLockScalarBytes(raw)
		return key, bytes.TrimLeft(line[offset:], " "), ok && len(raw) != 0
	}
	return nil, nil, false
}

// The common single-line flow collections contain only scalar entries.
func notsLockFlow(value []byte, resolution *notsLockEntry) bool {
	if len(value) == 0 || value[0] != '{' && value[0] != '[' {
		if resolution != nil {
			return false
		}
		_, valid := notsLockScalarBytes(value)
		return valid
	}

	mapping := value[0] == '{'
	close := byte(']')
	if mapping {
		close = '}'
	}
	if len(value) < 2 || value[len(value)-1] != close || resolution != nil && !mapping {
		return false
	}
	rest := bytes.Trim(value[1:len(value)-1], " ")
	for len(rest) > 0 {
		item, next, _ := bytes.Cut(rest, []byte(","))
		item = bytes.Trim(item, " ")
		if len(item) == 0 {
			return false
		}
		if mapping {
			key, scalar, ok := notsLockPair(item)
			if !ok {
				return false
			}
			decoded, ok := notsLockScalarBytes(scalar)
			if !ok {
				return false
			}
			if resolution != nil {
				switch string(key) {
				case "integrity":
					resolution.integrity = internBytes(decoded)
				case "tarball":
					resolution.tarball = internBytes(decoded)
				case "type":
					resolution.directory = bytes.Equal(decoded, []byte("directory"))
				}
			}
		} else if _, ok := notsLockScalarBytes(item); !ok {
			return false
		}
		rest = bytes.TrimLeft(next, " ")
	}
	return true
}

func notsLockScalar(s []byte) (string, bool) {
	value, ok := notsLockScalarBytes(s)
	return string(value), ok
}

func notsLockScalarBytes(s []byte) ([]byte, bool) {
	if len(s) == 0 {
		return s, true
	}
	if s[0] == '\'' {
		if len(s) < 2 || s[len(s)-1] != '\'' || !notsLockPrintable(s) {
			return nil, false
		}
		body := s[1 : len(s)-1]
		if bytes.IndexByte(body, '\'') != -1 {
			body = bytes.ReplaceAll(body, []byte("''"), []byte("'"))
			if bytes.Count(s[1:len(s)-1], []byte("'")) != 2*bytes.Count(body, []byte("'")) {
				return nil, false
			}
		}
		return body, true
	}

	switch s[0] {
	case '"', '|', '>', '&', '*', '!', '%', '@', '`', '?', '-', ':':
		return nil, false
	}
	for i, b := range s {
		if b < ' ' || b >= 127 || b == '#' || b == '[' || b == ']' || b == '{' || b == '}' ||
			b == ':' && (i+1 == len(s) || s[i+1] == ' ') {
			return nil, false
		}
	}
	return s, true
}

func notsLockPrintable(line []byte) bool {
	for _, b := range line {
		if b < ' ' || b >= 127 {
			return false
		}
	}
	return true
}
