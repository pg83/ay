package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
)

var notsDepSections = [5]string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies", "pnpm.overrides"}

var notsDepsFact = newFact("nots-deps", 1, func(_ string, data [][]byte, w *FactWriter) {
	var root map[string]json.RawMessage

	text := concatChunks(data)

	_ = json.Unmarshal(text, &root)

	w.text(pyJSONDecodeText(text))

	for i, name := range notsDepSections {
		raw, present := root[name]

		if i == 4 {
			raw, present = nil, false

			if pnpm, ok := root["pnpm"]; ok {
				var fields map[string]json.RawMessage

				if json.Unmarshal(pnpm, &fields) != nil || fields == nil {
					w.text("'" + pyJSONTypeName(pnpm) + "' object has no attribute 'get'")
					w.int(0)

					continue
				}

				raw, present = fields["overrides"]
			}
		}

		entries, failure := notsDepEntries(raw, present)

		w.text(failure)
		w.int(uint32(len(entries)))

		for _, entry := range entries {
			w.text(entry.name)
			w.text(entry.spec)
			w.flag(entry.text)
		}
	}
}, func(r *FactReader, _ string) *NotsManifestDeps {
	deps := &NotsManifestDeps{invalid: r.text()}

	for i := range deps.sections {
		section := &deps.sections[i]

		section.failure = r.text()
		section.entries = make([]NotsDependency, r.int())

		for k := range section.entries {
			section.entries[k] = NotsDependency{name: r.text(), spec: r.text(), text: r.int() != 0}
		}
	}

	return deps
})

const (
	notsNodeModulesLayer    = "node_modules.layer"
	notsNodeModulesBundle   = "workspace_node_modules.tar"
	notsPreparedBundle      = "_" + notsNodeModulesBundle
	notsPackageJSON         = "package.json"
	notsLockfileName        = "pnpm-lock.yaml"
	notsWorkspaceConfigName = "pnpm-workspace.yaml"
)

type NotsDependency struct {
	name string
	spec string
	text bool
}

type NotsDepSection struct {
	failure string
	entries []NotsDependency
}

type NotsManifestDeps struct {
	sections [5]NotsDepSection
	invalid  string
}

type NotsManifest struct {
	rel  string
	dir  string
	data any
	deps *NotsManifestDeps
}

func pyJSONTypeName(raw json.RawMessage) string {
	text := bytes.TrimSpace(raw)

	if len(text) == 0 {
		return "NoneType"
	}

	switch text[0] {
	case '{':
		return "dict"
	case '[':
		return "list"
	case '"':
		return "str"
	case 't', 'f':
		return "bool"
	case 'n':
		return "NoneType"
	}

	if bytes.ContainsAny(text, ".eE") {
		return "float"
	}

	return "int"
}

func pyJSONFalsy(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", "null", "false", "0", "0.0", `""`, "[]", "{}":
		return true
	}

	return false
}

func notsDepEntries(raw json.RawMessage, present bool) ([]NotsDependency, string) {
	if !present || pyJSONFalsy(raw) {
		return nil, ""
	}

	dec := json.NewDecoder(bytes.NewReader(raw))

	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil, "'" + pyJSONTypeName(raw) + "' object has no attribute 'items'"
	}

	var entries []NotsDependency

	for dec.More() {
		token, err := dec.Token()

		if err != nil {
			break
		}

		name, _ := token.(string)

		var value json.RawMessage

		if dec.Decode(&value) != nil {
			break
		}

		entry := NotsDependency{name: name, spec: pyJSONTypeName(value)}

		if len(value) > 0 && value[0] == '"' {
			entry.text = json.Unmarshal(value, &entry.spec) == nil
		}

		if at := slices.IndexFunc(entries, func(known NotsDependency) bool { return known.name == name }); at >= 0 {
			entries[at] = entry
		} else {
			entries = append(entries, entry)
		}
	}

	return entries, ""
}

func (pm *IncludeParserManager) notsAbsolute(rel string) string {
	return pm.fs.root() + "/" + rel
}

func (pm *IncludeParserManager) notsManifest(dir string, emptyIfMissing bool) *NotsManifest {
	rel := joinRel(dir, notsPackageJSON)
	m := &NotsManifest{rel: rel, dir: dir}

	if present, _ := pm.fs.existsRel(rel); !present {
		if !emptyIfMissing {
			throwFmt("[Errno 2] No such file or directory: '%s'", pm.notsAbsolute(rel))
		}

		m.data, m.deps = map[string]any{}, &NotsManifestDeps{}

		return m
	}

	parsed := pm.parsedJSON(rel)

	m.deps = fact(pm.fs, notsDepsFact, internStr(rel))

	if parsed.Error != nil {
		if m.deps.invalid != "" {
			throwFmt("%s", m.deps.invalid)
		}

		parsed.Error.throw()
	}

	m.data = parsed.Value

	return m
}

func (m *NotsManifest) object() map[string]any {
	object, ok := m.data.(map[string]any)

	if !ok {
		throwFmt("'%s' object has no attribute 'get'", pythonTypeName(m.data))
	}

	return object
}

func pyGetObject(object map[string]any, key string) map[string]any {
	value, present := object[key]

	if !present {
		return nil
	}

	nested, ok := value.(map[string]any)

	if !ok {
		throwFmt("'%s' object has no attribute 'get'", pythonTypeName(value))
	}

	return nested
}

func (m *NotsManifest) nodejsVersion() (string, bool) {
	engines := pyGetObject(m.object(), "engines")
	value, present := engines["node"]

	if !present || value == nil {
		return "", false
	}

	text, ok := value.(string)

	if !ok {
		throwFmt("expected string or bytes-like object, got '%s'", pythonTypeName(value))
	}

	return text, true
}

func (m *NotsManifest) usePrebuilder() bool {
	return pythonTruthy(m.object()["usePrebuilder"])
}

func (m *NotsManifest) dependencies(visit func(NotsDependency) bool) {
	m.object()

	for i := range m.deps.sections {
		section := &m.deps.sections[i]

		if section.failure != "" {
			throwFmt("%s", section.failure)
		}

		for _, entry := range section.entries {
			if !visit(entry) {
				return
			}
		}
	}
}

func (m *NotsManifest) hasDependencies() bool {
	found := false

	m.dependencies(func(NotsDependency) bool {
		found = true

		return false
	})

	return found
}

func (m *NotsManifest) specifier(name string) (string, bool) {
	var spec string

	found := false

	m.dependencies(func(entry NotsDependency) bool {
		if entry.name == name {
			spec, found = entry.spec, pythonTruthyText(entry)
		}

		return entry.name != name
	})

	return spec, found
}

func pythonTruthyText(entry NotsDependency) bool {
	if entry.text {
		return entry.spec != ""
	}

	return entry.spec != "NoneType"
}

func (entry NotsDependency) prefixed(prefix string) bool {
	if !entry.text {
		throwFmt("'%s' object has no attribute 'startswith'", entry.spec)
	}

	return strings.HasPrefix(entry.spec, prefix)
}

func (m *NotsManifest) files() []string {
	value, present := m.object()["files"]

	if !present {
		return nil
	}

	list, ok := value.([]any)

	if !ok {
		throwFmt("'%s' object is not iterable", pythonTypeName(value))
	}

	out := make([]string, len(list))

	for i, item := range list {
		text, ok := item.(string)

		if !ok {
			throwFmt("'%s' object has no attribute 'startswith'", pythonTypeName(item))
		}

		out[i] = text
	}

	return out
}

func (pm *IncludeParserManager) notsWorkspaceSpecs(m *NotsManifest) []string {
	var out []string

	m.dependencies(func(entry NotsDependency) bool {
		if entry.prefixed("file:") {
			relative := entry.spec[len("file:"):]
			directory := path.Clean(path.Join(m.dir, relative))

			if !path.IsAbs(relative) && (pm.fs.isFilePathClean(directory+"/ya.make") || pm.fs.isFilePathClean(directory+"/output.tar.uuid")) {
				out = append(out, relative)
			}

			return true
		}

		if !strings.HasPrefix(entry.spec, "workspace:") {
			return true
		}

		relative := entry.spec[len("workspace:"):]

		if !strings.HasPrefix(relative, ".") {
			throwFmt("Expected relative path specifier for workspace dependency, but got '%s' for %s in %s", entry.spec, entry.name, pm.notsAbsolute(m.rel))
		}

		out = append(out, relative)

		return true
	})

	return out
}

func (pm *IncludeParserManager) notsLocalConfig(m *NotsManifest) map[string]any {
	object := m.object()
	rel := joinRel(m.dir, "nots.yaml")

	if present, _ := pm.fs.existsRel(rel); !present {
		out := map[string]any{"nots": map[string]any{}}

		if nots, ok := object["nots"]; ok {
			out["nots"] = nots
		}

		if pnpm, ok := object["pnpm"]; ok && pythonTruthy(pnpm) {
			fields, ok := pnpm.(map[string]any)

			if !ok {
				throwFmt("'%s' object is not a mapping", pythonTypeName(pnpm))
			}

			maps.Copy(out, fields)
		}

		return out
	}

	doc := fact(pm.fs, yamlAnyFact, internStr(rel))

	if doc.err != "" {
		throwFmt("%s", notsYAMLFailure)
	}

	_, pnpm := object["pnpm"]
	_, nots := object["nots"]

	if pnpm || nots {
		throwFmt("%s: move package.json#pnpm and package.json#nots settings to nots.yaml", pm.notsAbsolute(m.rel))
	}

	data, ok := doc.value.(map[string]any)

	if !ok {
		throwFmt("%s: nots.yaml must contain a mapping", pm.notsAbsolute(rel))
	}

	if value, present := data["nots"]; present {
		if _, ok := value.(map[string]any); !ok {
			throwFmt("%s: nots must be a mapping", pm.notsAbsolute(rel))
		}
	}

	if _, present := data["catalogs"]; present {
		throwFmt("%s: catalogs are only allowed in a common config referenced by nots.commonConfigPath", pm.notsAbsolute(rel))
	}

	return data
}

func (pm *IncludeParserManager) notsTier0() map[string]any {
	doc := fact(pm.fs, yamlAnyFact, internStr(notsTier0Path))

	if doc.err != "" {
		throwFmt("%s", notsYAMLFailure)
	}

	data, _ := doc.value.(map[string]any)

	return data
}

func pySubscript(object any, key string) any {
	fields, ok := object.(map[string]any)

	if !ok {
		throwFmt("'%s' object is not subscriptable", pythonTypeName(object))
	}

	value, present := fields[key]

	if !present {
		throwFmt("%s", pyRepr(key))
	}

	return value
}

func (pm *IncludeParserManager) notsSettingTypes() map[string]any {
	types, ok := pySubscript(pySubscript(pm.notsTier0(), "pnpm"), "supportedCustomSettings").(map[string]any)

	if !ok {
		throwFmt("pnpm.supportedCustomSettings of %s is not a mapping", notsTier0Path)
	}

	return types
}

func (pm *IncludeParserManager) notsSelectSettings(source any) map[string]any {
	fields, ok := source.(map[string]any)
	out := map[string]any{}

	if !ok {
		return out
	}

	for key := range pm.notsSettingTypes() {
		if value, present := fields[key]; present && key != "catalogs" {
			out[key] = pyDeepCopy(value)
		}
	}

	return out
}

func pyDeepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))

		for key, value := range x {
			out[key] = pyDeepCopy(value)
		}

		return out
	case []any:
		out := make([]any, len(x))

		for i, value := range x {
			out[i] = pyDeepCopy(value)
		}

		return out
	}

	return v
}

func pyRelPath(target, base string) string {
	if relative := relativePath(notsPathParts(target), notsPathParts(base)); relative != "" {
		return relative
	}

	return "."
}

func notsPathParts(p string) string {
	if p == "." {
		return ""
	}

	return p
}

func pyText(v any) string {
	text, ok := v.(string)

	if !ok {
		throwFmt("expected string or bytes-like object, got '%s'", pythonTypeName(v))
	}

	return text
}

func notsRebase(value, sourceDir, targetDir string, patch bool) string {
	scheme, rest := "", value

	for _, prefix := range [...]string{"workspace:", "file:", "link:"} {
		if tail, ok := strings.CutPrefix(value, prefix); ok && !strings.Contains(strings.TrimSuffix(tail, "\n"), "\n") {
			scheme, rest = prefix, tail

			break
		}
	}

	if !patch && (scheme == "" || path.IsAbs(rest) || scheme == "workspace:" && !strings.HasPrefix(rest, "./") && !strings.HasPrefix(rest, "../")) {
		return value
	}

	if patch {
		rest = value
	}

	relative := pyRelPath(path.Clean(path.Join(sourceDir, rest)), targetDir)

	if patch {
		return relative
	}

	if !strings.HasPrefix(relative, ".") {
		relative = "./" + relative
	}

	return scheme + relative
}

func (pm *IncludeParserManager) notsRebaseSettings(settings map[string]any, sourceDir, targetDir string) map[string]any {
	result, _ := pyDeepCopy(settings).(map[string]any)

	if path.Clean(sourceDir) == path.Clean(targetDir) {
		return result
	}

	if files, present := result["pnpmfile"]; present {
		list, ok := files.([]any)

		if !ok {
			throwFmt("'%s' object is not iterable", pythonTypeName(files))
		}

		for i, value := range list {
			list[i] = notsRebase(pyText(value), sourceDir, targetDir, true)
		}
	}

	types := pm.notsSettingTypes()

	for _, key := range slices.Sorted(maps.Keys(types)) {
		kind, _ := types[key].(string)

		if key == "catalogs" || kind != "dependency-map" && kind != "patch-map" && kind != "package-extensions" {
			continue
		}

		entries, present := result[key]

		if !present {
			continue
		}

		fields, ok := entries.(map[string]any)

		if !ok {
			throwFmt("'%s' object has no attribute 'items'", pythonTypeName(entries))
		}

		for name, value := range fields {
			if kind != "package-extensions" {
				fields[name] = notsRebase(pyText(value), sourceDir, targetDir, kind == "patch-map")

				continue
			}

			sections, ok := value.(map[string]any)

			if !ok {
				throwFmt("'%s' object has no attribute 'items'", pythonTypeName(value))
			}

			for section, dependencies := range sections {
				if section == "peerDependenciesMeta" {
					continue
				}

				specs, ok := dependencies.(map[string]any)

				if !ok {
					throwFmt("'%s' object has no attribute 'items'", pythonTypeName(dependencies))
				}

				for dep, spec := range specs {
					specs[dep] = notsRebase(pyText(spec), sourceDir, targetDir, false)
				}
			}
		}
	}

	return result
}

func notsJoinSettings(common, target any) any {
	commonMap, commonIsMap := common.(map[string]any)
	targetMap, targetIsMap := target.(map[string]any)

	if commonIsMap && targetIsMap {
		result, _ := pyDeepCopy(commonMap).(map[string]any)

		for key, value := range targetMap {
			result[key] = notsJoinSettings(result[key], value)
		}

		return result
	}

	commonList, commonIsList := common.([]any)
	targetList, targetIsList := target.([]any)

	if commonIsList && targetIsList {
		var out []any

		for _, item := range append(slices.Clone(commonList), targetList...) {
			if !slices.ContainsFunc(out, func(known any) bool { return pyScalarEqual(known, item) }) {
				out = append(out, item)
			}
		}

		return out
	}

	return pyDeepCopy(target)
}

func pyScalarEqual(a, b any) bool {
	switch a.(type) {
	case map[string]any, []any:
		return false
	}

	return a == b
}

type NotsCommonConfig struct {
	file     string
	settings map[string]any
}

func (pm *IncludeParserManager) notsEffectiveConfig(m *NotsManifest, targetDir string) NotsCommonConfig {
	local := pm.notsLocalConfig(m)
	out := NotsCommonConfig{settings: map[string]any{}}

	if config, present := pyGetObject(local, "nots")["commonConfigPath"]; present && config != nil {
		out.file = path.Clean(path.Join(m.dir, pyText(config)))

		if present, _ := pm.fs.existsRel(out.file); !present {
			throwFmt("[Errno 2] No such file or directory: '%s'", pm.notsAbsolute(out.file))
		}

		doc := fact(pm.fs, yamlAnyFact, internStr(out.file))

		if doc.err != "" {
			throwFmt("%s", notsYAMLFailure)
		}

		data, ok := doc.value.(map[string]any)

		if !ok {
			throwFmt("argument of type '%s' is not iterable", pythonTypeName(doc.value))
		}

		if _, nots := data["nots"]; nots {
			throwFmt("%s: nots is only allowed in the module nots.yaml, not in a common config", pm.notsAbsolute(out.file))
		}

		out.settings = pm.notsRebaseSettings(pm.notsSelectSettings(data), path.Dir(out.file), targetDir)
	}

	rebased := pm.notsRebaseSettings(pm.notsSelectSettings(local), m.dir, targetDir)

	out.settings, _ = notsJoinSettings(out.settings, rebased).(map[string]any)

	return out
}

func notsSettingValues(settings map[string]any, key string) []any {
	value, present := settings[key]

	if !present {
		return nil
	}

	fields, ok := value.(map[string]any)

	if !ok {
		throwFmt("'%s' object has no attribute 'values'", pythonTypeName(value))
	}

	out := make([]any, 0, len(fields))

	for _, name := range slices.Sorted(maps.Keys(fields)) {
		out = append(out, fields[name])
	}

	return out
}

func notsWorkspaceSettingPaths(settings map[string]any) []string {
	overrides := notsSettingValues(settings, "overrides")
	specs := slices.Clone(overrides)

	for _, extension := range notsSettingValues(settings, "packageExtensions") {
		fields, ok := extension.(map[string]any)

		if !ok {
			throwFmt("'%s' object has no attribute 'get'", pythonTypeName(extension))
		}

		for _, section := range [...]string{"dependencies", "optionalDependencies", "peerDependencies"} {
			specs = append(specs, notsSettingValues(fields, section)...)
		}
	}

	var paths []string

	for _, spec := range specs {
		text := pyText(spec)

		if strings.HasPrefix(text, "workspace:./") || strings.HasPrefix(text, "workspace:../") {
			paths = append(paths, text[len("workspace:"):])
		}
	}

	for _, spec := range overrides {
		if text, ok := spec.(string); !ok {
			throwFmt("'%s' object has no attribute 'startswith'", pythonTypeName(spec))
		} else if strings.HasPrefix(text, "file:") {
			paths = append(paths, text[len("file:"):])
		}
	}

	return paths
}

func (pm *IncludeParserManager) notsCommonConfigInputs(m *NotsManifest, config NotsCommonConfig) []string {
	var inputs []string

	if config.file != "" {
		inputs = append(inputs, config.file)
	}

	if local := joinRel(m.dir, "nots.yaml"); pm.fs.isFilePathClean(local) {
		inputs = append(inputs, local)
	}

	for _, patch := range notsSettingValues(config.settings, "patchedDependencies") {
		inputs = append(inputs, path.Clean(path.Join(m.dir, pyText(patch))))
	}

	if files, present := config.settings["pnpmfile"]; present {
		list, ok := files.([]any)

		if !ok {
			throwFmt("Value after * must be an iterable, not %s", pythonTypeName(files))
		}

		for _, file := range list {
			inputs = append(inputs, path.Clean(path.Join(m.dir, pyText(file))))
		}
	}

	return sortedUnique(inputs)
}

type NotsPM struct {
	pm      *IncludeParserManager
	sources string
	module  string
}

func (p *NotsPM) manifest() *NotsManifest {
	return p.pm.notsManifest(p.sources, false)
}

func (p *NotsPM) localPeers(m *NotsManifest, settings map[string]any) []string {
	if m == nil {
		m = p.manifest()
	}

	if settings == nil {
		settings = p.pm.notsEffectiveConfig(m, p.sources).settings
	}

	var peers []string

	for _, relative := range p.pm.notsWorkspaceSpecs(m) {
		peers = append(peers, path.Clean(path.Join(p.module, relative)))
	}

	candidates := notsWorkspaceSettingPaths(settings)

	m.dependencies(func(entry NotsDependency) bool {
		if entry.prefixed("file:") {
			candidates = append(candidates, entry.spec[len("file:"):])
		}

		return true
	})

	for _, relative := range candidates {
		if path.IsAbs(relative) {
			continue
		}

		if p.pm.fs.isFilePathClean(path.Clean(path.Join(p.sources, relative)) + "/ya.make") {
			peers = append(peers, path.Clean(path.Join(p.module, relative)))
		}
	}

	return sortedUnique(peers)
}

type NotsLockMeta struct {
	url       string
	path      string
	integrity string
}

func (meta NotsLockMeta) uri() string {
	return meta.url + "#integrity=" + meta.integrity
}

func (pm *IncludeParserManager) notsLock(rel string) *NotsLock {
	d := fact(pm.fs, notsLockFact, internStr(rel))

	if d.failed {
		throwFmt("%s", notsYAMLFailure)
	}

	version := d.version

	if d.kind == notsLockAbsent {
		version = "9.0"
	}

	if version != "9.0" {
		throwFmt("Error of project configuration: %s has lockfileVersion: %s.\nOnly lockfileVersion 9.0 is supported. Regenerate pnpm-lock.yaml using `ya tool nots --clean update-lockfile`", pm.notsAbsolute(rel), version)
	}

	return d
}

func (d *NotsLock) validateImporters() {
	if d.rootKind != notsLockAbsent && d.rootError != "" {
		throwFmt("%s", d.rootError)
	}

	var problems []string

	for _, importer := range d.importers {
		if importer != "." && !slices.Contains(d.rootPeers, importer) {
			problems = append(problems, importer)
		}
	}

	if len(problems) > 0 {
		throwFmt("Invalid importers in lockfile: %s", strings.Join(problems, ", "))
	}
}

func notsSupportsPlatform(p *NotsLockPackage, platform []string, supported any, withSupported bool) bool {
	if len(platform) == 0 {
		return true
	}

	var architectures map[string]any

	if withSupported && supported != nil {
		fields, ok := supported.(map[string]any)

		if !ok {
			return true
		}

		architectures = fields
	}

	for a, name := range notsLockAxes {
		wanted, current := p.axes[a], platform[a]

		if wanted.kind == notsLockAbsent || current == "unknown" {
			continue
		}

		var values []string

		allowed, limited := architectures[name]

		if limited && allowed != nil {
			list, ok := allowed.([]any)

			if !ok {
				return true
			}

			for _, item := range list {
				text, ok := item.(string)

				if !ok {
					return true
				}

				values = append(values, text)
			}
		} else {
			limited = false
		}

		if wanted.kind != notsLockMap {
			return true
		}

		if len(wanted.values) == 1 && wanted.values[0] == "any" {
			continue
		}

		if !limited {
			values = []string{current}
		}

		matched := false

		for _, value := range values {
			if value == "current" {
				value = current
			}

			for _, entry := range wanted.values {
				if entry == "!"+value {
					return false
				}

				if entry == value {
					matched = true

					break
				}
			}
		}

		if !matched && slices.ContainsFunc(wanted.values, func(entry string) bool { return !strings.HasPrefix(entry, "!") }) {
			return false
		}
	}

	return true
}

func pyBase64Failure(text string) string {
	quad, pads, data := 0, 0, 0

	for i := 0; i < len(text); i++ {
		c := text[i]

		if c == '=' {
			if pads++; quad >= 2 && quad+pads >= 4 {
				return ""
			}

			continue
		}

		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '+' || c == '/') {
			continue
		}

		pads = 0
		quad = (quad + 1) & 3
		data++
	}

	switch quad {
	case 0:
		return ""
	case 1:
		return "Invalid base64-encoded string: number of data characters (" + strconv.Itoa(data) + ") cannot be 1 more than a multiple of 4"
	}

	return "Incorrect padding"
}

func (pm *IncludeParserManager) notsRegistry() string {
	registry := pyText(pySubscript(pySubscript(pySubscript(pm.notsTier0(), "pnpm"), "defaults"), "registry"))

	return strings.TrimRight(registry, "/")
}

func (pm *IncludeParserManager) notsPackageMeta(p *NotsLockPackage) (NotsLockMeta, bool) {
	switch p.meta {
	case notsLockNone:
		throwFmt("'NoneType' object is not subscriptable")
	case notsLockOther:
		throwFmt("package metadata of '%s' is not a mapping", p.key)
	}

	invalid := func(format string, args ...any) {
		throwFmt("Invalid package meta for '%s', "+format, append([]any{p.key}, args...)...)
	}

	if p.resolution == notsLockAbsent {
		invalid("missing 'resolution' key")
	}

	if p.resolution != notsLockMap {
		throwFmt("resolution of '%s' is not a mapping", p.key)
	}

	if p.directory {
		return NotsLockMeta{}, false
	}

	id, _, _ := strings.Cut(p.key, "(")

	if id == "" {
		throwFmt("Can't get package id from snapshot id: '%s'", p.key)
	}

	at := strings.LastIndexByte(id, '@')

	if at < 0 || !notsPackageKeyValid(id[:at]) || !notsPackageVersionValid(id[at+1:]) {
		invalid("parse error: cannot infer tarball URL from package key '%s'", p.key)
	}

	name, version := id[:at], id[at+1:]
	file := name[strings.LastIndexByte(name, '/')+1:] + "-" + version + ".tgz"
	meta := NotsLockMeta{url: pm.notsRegistry() + "/" + strings.ReplaceAll(name, "/", "%2f") + "/-/" + file, path: name + "/-/" + file}

	switch p.integrityKind {
	case notsLockAbsent:
		invalid("missing 'integrity' key")
	case notsLockOther:
		throwFmt("'%s' object has no attribute 'split'", p.integrity)
	}

	algorithm, hash, found := strings.Cut(p.integrity, "-")

	if !found {
		throwFmt("not enough values to unpack (expected 2, got 1)")
	}

	if algorithm != "sha1" && algorithm != "sha512" {
		invalid("parse error: Invalid package integrity algorithm, expected one of ('sha1', 'sha512'), got '%s'", algorithm)
	}

	if failure := pyBase64Failure(hash); failure != "" {
		throwFmt("%s", failure)
	}

	meta.integrity = p.integrity

	return meta, true
}

func (pm *IncludeParserManager) notsPackagesMeta(rel string, platform []string, supported any) []NotsLockMeta {
	// With no platform the packages are filtered by nothing but the lockfile.
	if len(platform) == 0 {
		if out, ok := pm.notsMetas[rel]; ok {
			return out
		}
	}

	var out []NotsLockMeta

	exc := try(func() {
		present, _ := pm.fs.existsRel(rel)
		d := &NotsLock{}

		if present {
			d = pm.notsLock(rel)
		}

		switch d.packagesKind {
		case notsLockNone:
			throwFmt("'NoneType' object has no attribute 'items'")
		case notsLockOther:
			throwFmt("packages of the lockfile is not a mapping")
		}

		optional := map[string]bool{}

		if len(platform) != 0 {
			switch d.snapshotsKind {
			case notsLockNone:
				throwFmt("'NoneType' object has no attribute 'items'")
			case notsLockOther:
				throwFmt("snapshots of the lockfile is not a mapping")
			}

			for _, snapshot := range d.snapshots {
				id, _, _ := strings.Cut(snapshot.key, "(")

				if id == "" {
					throwFmt("Can't get package id from snapshot id: '%s'", snapshot.key)
				}

				known, seen := optional[id]

				optional[id] = (!seen || known) && snapshot.optional
			}
		}

		seen := map[string]bool{}

		for i := range d.packages {
			p := &d.packages[i]

			if len(platform) != 0 && optional[p.key] && !notsSupportsPlatform(p, platform, nil, false) && !(supported != nil && notsSupportsPlatform(p, platform, supported, true)) {
				continue
			}

			if meta, ok := pm.notsPackageMeta(p); ok && !seen[meta.path] {
				seen[meta.path] = true
				out = append(out, meta)
			}
		}
	})

	if exc != nil {
		throwFmt("Unable to process some lockfiles:\n%s: %s", pm.notsAbsolute(rel), exc.error())
	}

	out = out[:len(out):len(out)]

	if len(platform) == 0 {
		if pm.notsMetas == nil {
			pm.notsMetas = map[string][]NotsLockMeta{}
		}

		pm.notsMetas[rel] = out
	}

	return out
}

func sRooted(p string) string {
	return "$S/" + p
}

func bRooted(p string) string {
	return "$B/" + p
}

func (p *NotsPM) prepareDeps(store string, hasDeps, localCLI bool, platform []string, supported any) (ins, outs, resources []string) {
	ins = []string{sRooted(joinRel(p.module, notsPackageJSON))}

	if present, _ := p.pm.fs.existsRel(joinRel(p.sources, notsLockfileName)); hasDeps || present {
		ins = append(ins, sRooted(joinRel(p.module, notsLockfileName)))
	}

	outs = []string{bRooted(joinRel(p.module, notsPackageJSON)), bRooted(joinRel(p.module, notsWorkspaceConfigName))}

	if hasDeps && !localCLI {
		for _, meta := range p.pm.notsPackagesMeta(joinRel(p.sources, notsLockfileName), platform, supported) {
			resources = append(resources, meta.uri())
			outs = append(outs, bRooted(path.Join(p.module, store, meta.path)))
		}
	}

	return ins, outs, resources
}
