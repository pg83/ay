package main

import (
	"iter"
	"maps"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
)

type NotsPackage struct {
	Path string
	URI  string
}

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

func (pm *IncludeParserManager) notsYAML(rel string) map[string]any {
	doc := fact(pm.fs, yamlFact, internStr(rel))

	if doc.err != "" {
		throwFmt("%s", doc.err)
	}

	return doc.value
}

func notsObject(v any) map[string]any {
	obj, _ := v.(map[string]any)

	return obj
}

func notsString(v any) string {
	s, _ := v.(string)

	return s
}

func notsDependencies(pj map[string]any) []map[string]any {
	return []map[string]any{notsObject(pj["dependencies"]), notsObject(pj["devDependencies"]), notsObject(pj["peerDependencies"]), notsObject(pj["optionalDependencies"]), notsObject(notsObject(pj["pnpm"])["overrides"])}
}

func notsHasDependencies(pj map[string]any) bool {
	for _, deps := range notsDependencies(pj) {
		if len(deps) > 0 {
			return true
		}
	}

	return false
}

func (pm *IncludeParserManager) notsPeers(dir string, pj map[string]any) []string {
	var peers []string

	for _, deps := range notsDependencies(pj) {
		for _, value := range deps {
			spec := notsString(value)
			rel, workspace := strings.CutPrefix(spec, "workspace:")

			if workspace {
				if !strings.HasPrefix(rel, ".") {
					throwFmt("%s/package.json: expected relative workspace dependency, got %q", dir, spec)
				}
			} else {
				var file bool
				rel, file = strings.CutPrefix(spec, "file:")

				if !file || path.IsAbs(rel) || !pm.fs.isFilePathClean(path.Join(dir, rel, "ya.make")) {
					continue
				}
			}

			peers = append(peers, path.Join(dir, rel))
		}
	}

	slices.Sort(peers)

	return slices.Compact(peers)
}

func notsVersionParts(s string) []int {
	parts := strings.Split(s, ".")

	if len(parts) != 3 {
		throwFmt("nots: invalid stable version %q", s)
	}

	out := make([]int, 3)

	for i, p := range parts {
		out[i] = throw2(strconv.Atoi(p))
	}

	return out
}

func notsDefaultVersion(resource map[string]any, tool, metadataPath string) string {
	version := notsString(resource["default"])

	if version == "" {
		throwFmt("nots: no default version for %s in %s", tool, metadataPath)
	}

	return version
}

func notsSelectVersion(resource map[string]any, tool, constraint string) (string, string) {
	original := "There is no allowed version to satisfy this range: '" + constraint + "'"
	selected := ""

	if os, oe, vs, ve, ok := notsVersionRangeMatch(constraint); !ok {
		original = "Unsupported version range: '" + constraint + "'. Currently we only support ranges with stable versions and GE / EQ: '>= 1.2.3' / '= 1.2.3' / '1.2.3'"
	} else {
		operator := constraint[os:oe]
		want := notsVersionParts(constraint[vs:ve])

		for version := range notsObject(resource["versions"]) {
			cmp := slices.Compare(notsVersionParts(version), want)

			if cmp != 0 && !(operator == ">=" && cmp > 0) {
				continue
			}

			if selected == "" || slices.Compare(notsVersionParts(version), notsVersionParts(selected)) < 0 {
				selected = version
			}
		}
	}

	if selected != "" {
		return selected, ""
	}

	versions := slices.Collect(maps.Keys(notsObject(resource["versions"])))

	slices.SortFunc(versions, func(a, b string) int { return slices.Compare(notsVersionParts(a), notsVersionParts(b)) })

	return "", "Requested " + tool + " version range '" + constraint + "' could not be satisfied. \n" +
		"Please use a range that would include one of the following: " + strings.Join(versions, ", ") + ". \n" +
		"For further details please visit the link: https://docs.yandex-team.ru/frontend-in-arcadia/_generated/toolchain \n" +
		"Original error: " + original
}

type notsLockEntry struct {
	name, tarball, integrity            STR
	directory, requiresBuild, hasAddons bool
}

func (pm *IncludeParserManager) notsLockfile(rel string) LockDoc {
	doc := fact(pm.fs, lockFact, internStr(rel))

	if doc.err != "" {
		throwFmt("%s: %s", rel, doc.err)
	}

	return doc
}

func (pm *IncludeParserManager) notsTarballs(rel string, policy VFS, platform notsTarballPlatform, supported any) iter.Seq[NotsPackage] {
	return func(yield func(NotsPackage) bool) {
		doc := pm.notsLockfile(rel)
		pm.validateNotsLockfileVersion(rel, doc.header)
		if doc.packageCount == 0 {
			return
		}
		registryOnly := pm.notsLockfileContract().registryOnly
		var optional map[string]notsPlatformConstraints
		if platform[0] != "" {
			optional = doc.optionalConstraints()
		}
		seen := make(map[string]bool)
		var registry string
		for entry := range doc.entries {
			name := entry.name.string()
			if entry.directory || !notsSupportsPlatform(optional, name, platform, supported) {
				continue
			}

			var pkg NotsPackage
			if !registryOnly && !entry.tarball.isEmpty() {
				pkg = pm.notsLegacyTarball(rel, entry.tarball)
			} else {
				id := name
				if doc.header.version == "6.0" {
					id = strings.TrimPrefix(id, "/")
				}

				id = notsPackageID(id)
				pos := strings.LastIndexByte(id, '@')
				if pos <= 0 || !notsPackageKeyValid(id[:pos]) || !notsPackageVersionValid(id[pos+1:]) {
					throwFmt("%s: cannot infer tarball URL from package key %q", rel, name)
				}

				if registry == "" {
					if policy == 0 || !policy.isSource() {
						throwFmt("nots: T0_SETTINGS_PATH must name a source file to resolve registry tarballs")
					}
					defaults := notsObject(notsObject(pm.notsYAML(policy.relString())["pnpm"])["defaults"])
					registry = strings.TrimRight(notsString(defaults["registry"]), "/") + "/"
				}

				name := id[:pos]
				filename := path.Base(name) + "-" + id[pos+1:] + ".tgz"
				pkg.Path = name + "/-/" + filename
				pkg.URI = registry + strings.ReplaceAll(name, "/", "%2f") + "/-/" + filename
			}

			integrity := entry.integrity.string()
			notsValidateIntegrity(rel, integrity)
			if !seen[pkg.Path] {
				seen[pkg.Path] = true
				pkg.URI += "#integrity=" + integrity
				if !yield(pkg) {
					return
				}
			}
		}
	}
}

func notsPackageID(snapshot string) string {
	id, _, _ := strings.Cut(snapshot, "(")
	return id
}

func notsValidateIntegrity(rel, integrity string) {
	algo, hash, found := strings.Cut(integrity, "-")
	if !found || algo != "sha1" && algo != "sha512" || !notsBase64Valid(hash) {
		throwFmt("%s: invalid integrity %q", rel, integrity)
	}
}

var notsBase64Digits = func() [256]bool {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var digits [256]bool
	for i := range len(alphabet) {
		digits[alphabet[i]] = true
	}
	return digits
}()

// Match base64.b64decode's permissive mode without allocating decoded bytes.
func notsBase64Valid(hash string) bool {
	i := 0
	for i < len(hash) && notsBase64Digits[hash[i]] {
		i++
	}

	// Only the suffix starting at the first non-alphabet byte can affect padding.
	position, padding := i%4, 0
	for ; i < len(hash); i++ {
		b := hash[i]
		switch {
		case notsBase64Digits[b]:
			position = (position + 1) % 4
			padding = 0
		case b == '=':
			padding++
		case b >= 128:
			return false
		}
	}
	return position == 0 || position >= 2 && position+padding >= 4
}

const notsLegacyURLCacheSize = 1 << 12

type notsLegacyURL struct {
	key STR
	pkg NotsPackage
}

func (pm *IncludeParserManager) notsLegacyTarball(rel string, tarball STR) NotsPackage {
	if pm.notsLegacyURLs == nil {
		pm.notsLegacyURLs = new([notsLegacyURLCacheSize]notsLegacyURL)
	}

	cached := &pm.notsLegacyURLs[uint32(tarball)&(notsLegacyURLCacheSize-1)]
	if cached.key != tarball {
		// Cache successful parses by URL, so errors retain the current lockfile's path.
		pkg := parseNotsLegacyTarball(rel, tarball.string())
		*cached = notsLegacyURL{key: tarball, pkg: pkg}
	}
	return cached.pkg
}

func parseNotsLegacyTarball(rel, tarball string) NotsPackage {
	tarball, _, _ = strings.Cut(tarball, "?")
	if strings.HasPrefix(tarball, "file:") {
		throwFmt("%s: tarball cannot point to a file: %s", rel, tarball)
	}

	absolute := strings.HasPrefix(tarball, "https://") || strings.HasPrefix(tarball, "http://")
	if absolute && !strings.HasPrefix(tarball, "https://npm.yandex-team.ru/") && !strings.HasPrefix(tarball, "http://npm.yandex-team.ru/") {
		throwFmt("%s: tarball can only point to npm.yandex-team.ru, got %s", rel, tarball)
	}

	u := throw2(url.Parse(tarball))
	filename := path.Base(u.Path)
	packageEnd := strings.LastIndex(u.Path, "/-/")
	local := ""

	if packageEnd >= 0 {
		packagePath := u.Path[:packageEnd]
		parts := strings.Split(strings.TrimRight(packagePath, "/"), "/")

		local = parts[len(parts)-1]

		if len(parts) > 1 && strings.HasPrefix(parts[len(parts)-2], "@") {
			local = parts[len(parts)-2] + "/" + local
		}

		local += "/-/" + filename
	} else {
		parts := strings.Split(u.Path, "/")

		local = strings.Join(parts[max(0, len(parts)-3):], "/")
	}

	rawPath := u.EscapedPath()

	if sep := strings.LastIndex(rawPath, "/-/"); sep >= 0 && strings.Contains(rawPath[sep+3:], "/") {
		u.RawPath = rawPath[:sep+3] + path.Base(rawPath)
		u.Path = throw2(url.PathUnescape(u.RawPath))

		tarball = u.String()
	}

	if !absolute {
		tarball = "https://npm.yandex-team.ru/" + tarball
	}
	return NotsPackage{Path: local, URI: tarball}
}
