package main

import (
	"bytes"
)

const notsTier0Path = "devtools/frontend_build_platform/nots/tier0-settings/src/settings.yaml"

type ParsedJSON struct {
	Value any
	Error *Exception
}

func (pm *IncludeParserManager) parsedJSON(rel string) ParsedJSON {
	return pm.parsedJSONID(internStr(rel))
}

func (pm *IncludeParserManager) parsedJSONID(key STR) ParsedJSON {
	return fact(pm.fs, jsonFact, key)
}

func (pm *IncludeParserManager) usrvDeps(rel string) *UsrvDeps {
	return pm.usrvDepsID(internStr(rel))
}

func (pm *IncludeParserManager) usrvDepsChecked(v VFS) (*UsrvDeps, string) {
	if !pm.fs.isFileVFS(v) {
		if pm.fs.isDir(srcRootRel, v.relString()) {
			return nil, "IsADirectoryError(21, 'Is a directory')"
		}

		return nil, "FileNotFoundError(2, 'No such file or directory')"
	}

	if doc := fact(pm.fs, usrvFact, v.rel()); doc.err != "" {
		return nil, doc.pyErr
	} else {
		return doc, ""
	}
}

func (pm *IncludeParserManager) usrvDepsID(key STR) *UsrvDeps {
	doc := fact(pm.fs, usrvFact, key)

	if doc.err != "" {
		throwFmt("%s", doc.err)
	}

	return doc
}

func (pm *IncludeParserManager) notsJSON(rel string) map[string]any {
	return pm.notsJSONID(internStr(rel))
}

func (pm *IncludeParserManager) notsJSONID(key STR) map[string]any {
	parsed := pm.parsedJSONID(key)

	if parsed.Error != nil {
		parsed.Error.throw()
	}

	object, ok := parsed.Value.(map[string]any)

	if !ok {
		throwFmt("expected JSON object in %s", key.string())
	}

	return object
}

func notsObject(v any) map[string]any {
	obj, _ := v.(map[string]any)

	return obj
}

func notsString(v any) string {
	s, _ := v.(string)

	return s
}

func notsLockScalar(s []byte) (string, bool) {
	if len(s) == 0 {
		return "", true
	}

	if s[0] == '\'' {
		if len(s) < 2 || s[len(s)-1] != '\'' {
			return "", false
		}

		body := s[1 : len(s)-1]

		if bytes.IndexByte(body, '\'') < 0 {
			return string(body), true
		}

		if bytes.Contains(bytes.ReplaceAll(body, []byte("''"), nil), []byte("'")) {
			return "", false
		}

		return string(bytes.ReplaceAll(body, []byte("''"), []byte("'"))), true
	}

	if s[0] == '"' || s[0] == '|' || s[0] == '>' || s[0] == '&' || s[0] == '*' || s[0] == '!' || s[0] == '%' || s[0] == '@' || s[0] == '`' || bytes.Contains(s, []byte(" #")) {
		return "", false
	}

	return string(s), true
}

func notsLockTopKey(line []byte) bool {
	colon := bytes.IndexByte(line, ':')

	if colon <= 0 || !isLockKeyByte(line[0]) || line[0] >= '0' && line[0] <= '9' {
		return false
	}

	for _, b := range line[1:colon] {
		if !isLockKeyByte(b) && b != '-' && b != '.' {
			return false
		}
	}

	return true
}

func isLockKeyByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}
