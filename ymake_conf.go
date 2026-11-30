package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

var ymakeConfEnvKeys = []string{
	"PATH", "PATHEXT", "SYSTEMROOT", "USERPROFILE", "VCINSTALLDIR",
	"VCTOOLSINSTALLDIR", "WINDOWSSDKDIR", "WINDOWSSDKVERSION",
}

const (
	ymakeConfScript       = "build/ymake_conf.py"
	yaConfJSON            = "build/ya.conf.json"
	yaConfOpenSrcDir      = "devtools/ya/opensource/"
	yaConfJSONOpenSrc     = yaConfOpenSrcDir + "ya.conf.json"
	yaConfToolchainsDir   = "tools/toolchains"
	yaConfToolchainSuffix = ".toolchain.json"
	localYmakeConf        = "local.ymake"
	toolchainCxxTool      = "c++"
	toolchainArchDflt     = "x86_64"
	toolchainNameDflt     = "default"
	confBuildTypeDist     = "dist-"
	confVerbosityQuiet    = "no"
)

type Toolchain struct {
	Name      string
	MatchRoot string
	ToolVar   string
	Params    map[string]any
}

type YmakeConfRun struct {
	script string
	stdout bytes.Buffer
	stderr bytes.Buffer
	done   chan struct{}
	err    error
	fs     *Tree
	root   string
	slot   FactSlot
}

type YaConfToolchains struct {
	order   []string
	raw     map[string]json.RawMessage
	entries map[string]map[string]any
	bottles map[string]json.RawMessage
}

type yaConfPlatformSpec struct {
	OS   string `json:"os"`
	Arch string `json:"arch"`
}

type yaConfPlatform struct {
	Host    yaConfPlatformSpec `json:"host"`
	Target  yaConfPlatformSpec `json:"target"`
	Default bool               `json:"default"`
}

type yaConfToolchainHead struct {
	Name      string           `json:"name"`
	Platforms []yaConfPlatform `json:"platforms"`
}

func (cfg *YaConfToolchains) entry(key string) map[string]any {
	if entry, ok := cfg.entries[key]; ok {
		return entry
	}

	var entry map[string]any

	throw(json.Unmarshal(cfg.raw[key], &entry))
	cfg.entries[key] = entry

	return entry
}

func (cfg *YaConfToolchains) bottle(name string) (map[string]any, bool) {
	raw, ok := cfg.bottles[name]

	if !ok {
		return nil, false
	}

	var bottle map[string]any

	throw(json.Unmarshal(raw, &bottle))

	return bottle, bottle != nil
}

func toolchainPlatformName(os OS, isa ISA) string {
	return strings.ToUpper(toolchainNameDflt + "-" + string(os) + "-" + string(isa))
}

func readYaConfToolchains(fs *Tree) *YaConfToolchains {
	rel := yaConfJSON

	if !fs.isFile(srcRootRel, rel) {
		rel = yaConfJSONOpenSrc
	}

	if !fs.isFile(srcRootRel, rel) {
		throwFmt("ymake conf: no tool chain description, neither %s nor %s", yaConfJSON, yaConfJSONOpenSrc)
	}

	data := bytes.Clone(concatChunks(fs.read(rel)))
	out := &YaConfToolchains{raw: map[string]json.RawMessage{}, entries: map[string]map[string]any{}}

	ok := jsonObjectMembers(data, func(key string, raw []byte) {
		switch key {
		case "toolchain":
			if !jsonObjectMembers(raw, func(name string, entry []byte) {
				out.order = append(out.order, name)
				out.raw[name] = entry
			}) {
				throwFmt("%s: tool chain section is not an object", rel)
			}
		case "bottles":
			if string(raw) == "null" {
				return
			}

			out.bottles = map[string]json.RawMessage{}

			if !jsonObjectMembers(raw, func(name string, bottle []byte) { out.bottles[name] = bottle }) {
				throwFmt("%s: bottles section is not an object", rel)
			}
		}
	})

	if !ok {
		throwFmt("%s: not a JSON object", rel)
	}

	out.mergeToolchainFiles(fs, path.Join(path.Dir(rel), yaConfToolchainsDir))

	return out
}

func (cfg *YaConfToolchains) mergeToolchainFiles(fs *Tree, dir string) {
	var files []string

	for _, packed := range fs.listdir(dirKey(dir)).names {
		if name := STR(packed >> 1).string(); packed&1 == 0 && strings.HasSuffix(name, yaConfToolchainSuffix) {
			files = append(files, name)
		}
	}

	slices.Sort(files)

	var order []string

	chains, bottles := map[string]bool{}, map[string]bool{}

	for _, file := range files {
		rel := dir + "/" + file

		ok := jsonObjectMembers(bytes.Clone(concatChunks(fs.read(rel))), func(key string, raw []byte) {
			switch key {
			case "toolchains":
				if !jsonObjectMembers(raw, func(name string, entry []byte) {
					if !chains[name] {
						chains[name] = true
						order = append(order, name)
						cfg.raw[name] = entry
					}
				}) {
					throwFmt("%s: toolchains section is not an object", rel)
				}
			case "bottles":
				if cfg.bottles == nil {
					cfg.bottles = map[string]json.RawMessage{}
				}

				if !jsonObjectMembers(raw, func(name string, bottle []byte) {
					if !bottles[name] {
						bottles[name] = true
						cfg.bottles[name] = bottle
					}
				}) {
					throwFmt("%s: bottles section is not an object", rel)
				}
			}
		})

		if !ok {
			throwFmt("%s: not a JSON object", rel)
		}
	}

	for _, name := range cfg.order {
		if !chains[name] {
			order = append(order, name)
		}
	}

	cfg.order = order
}

func toolchainPlatform(name string, spec any, fallback map[string]any) map[string]any {
	m, _ := spec.(map[string]any)

	if m == nil {
		if fallback == nil {
			throwFmt("ya.conf.json: tool chain %s lacks a host platform", name)
		}

		return maps.Clone(fallback)
	}

	arch, _ := m["arch"].(string)

	if arch == "" {
		arch = toolchainArchDflt
	}

	return map[string]any{"os": m["os"], "arch": arch, "toolchain": name, "visible_name": name}
}

func toolchainSpecNameIs(toolchain string, spec *yaConfPlatformSpec, want string) bool {
	arch := spec.Arch

	if arch == "" {
		arch = toolchainArchDflt
	}

	for _, part := range [...]string{toolchain, "-", spec.OS, "-", arch} {
		if len(want) < len(part) || !strings.EqualFold(want[:len(part)], part) {
			return false
		}

		want = want[len(part):]
	}

	return want == ""
}

func stringizeToolchainPlatform(p map[string]any, sep string) string {
	os, _ := p["os"].(string)
	arch, _ := p["arch"].(string)
	tc, _ := p["toolchain"].(string)

	return strings.ToUpper(tc + sep + os + sep + arch)
}

func resolveCxxToolchain(fs *Tree, cfg *YaConfToolchains, host, target string) *Toolchain {
	cxxKey := []byte(`"` + toolchainCxxTool + `"`)

	for _, key := range cfg.order {
		if !bytes.Contains(cfg.raw[key], cxxKey) {
			continue
		}

		var head yaConfToolchainHead

		throw(json.Unmarshal(cfg.raw[key], &head))

		name := key

		if head.Name != "" {
			name = head.Name
		}

		for i := range head.Platforms {
			spec := &head.Platforms[i]
			hostSpec, targetSpec := &spec.Host, &spec.Target

			if *hostSpec == (yaConfPlatformSpec{}) {
				throwFmt("ya.conf.json: tool chain %s lacks a host platform", name)
			}

			if *targetSpec == (yaConfPlatformSpec{}) {
				targetSpec = hostSpec
			}

			matches := func(toolchain string) bool {
				return toolchainSpecNameIs(toolchain, hostSpec, host) && toolchainSpecNameIs(toolchain, targetSpec, target)
			}

			toolchain := name

			if !matches(toolchain) {
				if !spec.Default || !matches(toolchainNameDflt) {
					continue
				}

				toolchain = toolchainNameDflt
			}

			descr := cfg.entry(key)
			tools, _ := descr["tools"].(map[string]any)
			tool, ok := tools[toolchainCxxTool].(map[string]any)

			if !ok {
				break
			}

			platforms, _ := descr["platforms"].([]any)
			platform, _ := platforms[i].(map[string]any)
			h := toolchainPlatform(name, platform["host"], nil)
			t := toolchainPlatform(name, platform["target"], h)

			h["toolchain"] = toolchain
			t["toolchain"] = toolchain

			return newToolchain(fs, cfg, key, descr, tool, h, t)
		}
	}

	panic(exceptionf("ymake conf: unsupported platforms host=%s target=%s for tool %s", host, target, toolchainCxxTool))
}

func newToolchain(fs *Tree, cfg *YaConfToolchains, key string, descr, tool, host, target map[string]any) *Toolchain {
	params, _ := descr["params"].(map[string]any)
	env, _ := descr["env"].(map[string]any)
	bottle, _ := tool["bottle"].(string)

	if local, _ := params["local"].(bool); !local {
		if _, ok := params["match_root"]; !ok {
			throwFmt("KeyError: 'match_root'")
		}

		if bottle == "" {
			throwFmt("json.decoder.JSONDecodeError: Expecting value: line 1 column 1 (char 0)")
		}
	}

	var formula any

	if bottle != "" {
		b, ok := cfg.bottle(bottle)

		if !ok {
			throwFmt("ymake conf: tool chain %s uses bottle %s that is not described", key, bottle)
		}

		formula = b["formula"]
	}

	info := map[string]any{
		"platform":        map[string]any{"host": host, "target": target},
		"env":             orEmptyMap(env),
		"params":          orEmptyMap(params),
		"formula":         formula,
		"name":            key,
		"bottle_name":     nilIfEmpty(bottle),
		"executable_path": tool["executable"],
	}

	tc := &Toolchain{Name: key, Params: info}
	root, _ := params["match_root"].(string)

	if root == "" {
		return tc
	}

	if useBundle, _ := params["use_bundle"].(bool); useBundle && formula != nil {
		tc.ToolVar = mappingVarName(root, toolchainFormulaValue(fs, formula))
	} else {
		tc.ToolVar = stringizeToolchainPlatform(target, "_")
	}

	tc.MatchRoot = root

	info["tool_var"] = tc.ToolVar
	info["env"] = substToolVar(info["env"], root, tc.ToolVar)
	info["params"] = substToolVar(info["params"], root, tc.ToolVar)

	return tc
}

func orEmptyMap(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}

	return m
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}

	return s
}

func toolchainFormulaValue(fs *Tree, formula any) map[string]any {
	if m, ok := formula.(map[string]any); ok {
		return m
	}

	rel, _ := formula.(string)

	if !fs.isFile(srcRootRel, rel) {
		throwFmt("ymake conf: tool chain formula %s is missing", rel)
	}

	var m map[string]any

	throw(json.Unmarshal(concatChunks(fs.read(rel)), &m))

	return m
}

func substToolVar(x any, root, toolVar string) any {
	switch v := x.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))

		for k, e := range v {
			out[substToolVar(k, root, toolVar).(string)] = substToolVar(e, root, toolVar)
		}

		return out
	case []any:
		out := make([]any, len(v))

		for i, e := range v {
			out[i] = substToolVar(e, root, toolVar)
		}

		return out
	case string:
		if v == root {
			return toolVar
		}

		return strings.ReplaceAll(v, "$("+root+")", "$("+toolVar+")")
	}

	return x
}

func mappingVarName(base string, formula map[string]any) string {
	byPlatform, ok := formula["by_platform"].(map[string]any)

	if !ok || len(byPlatform) == 0 {
		throwFmt("ymake conf: tool chain formula has no 'by_platform' mapping")
	}

	type resourceDesc struct {
		uri   string
		strip uint64
	}

	canon := make(map[string]resourceDesc, len(byPlatform))

	for platform, raw := range byPlatform {
		dest, _ := raw.(map[string]any)
		uri, _ := dest["uri"].(string)
		strip, _ := dest["strip_prefix"].(float64)

		canon[canonizeResourcePlatform(platform)] = resourceDesc{uri: uri, strip: uint64(strip)}
	}

	keys := make([]string, 0, len(canon))

	for k := range canon {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	var acc uint64

	for _, k := range keys {
		desc := canon[k]

		acc = utilCombineHashes(acc, utilCombineHashes(cityHash64([]byte(k)), cityHash64([]byte(desc.uri))^desc.strip))
	}

	return base + "-" + strconv.FormatUint(uint64(uint32(acc)), 10)
}

func canonizeResourcePlatform(platform string) string {
	p := strings.ToLower(platform)

	switch {
	case p == "any":
		return p
	case strings.HasPrefix(p, "linux"), strings.HasPrefix(p, "darwin"):
		os := "linux"

		if strings.HasPrefix(p, "darwin") {
			os = "darwin"
		}

		for _, arch := range []string{"aarch64", "ppc64le", "arm64"} {
			if strings.Contains(p, arch) {
				return os + "-" + arch
			}
		}

		return os
	case strings.HasPrefix(p, "win"):
		return "win32"
	}

	panic(exceptionf("ymake conf: unsupported resource platform %q", platform))
}

func readLocalYmake(fs *Tree) [][2]string {
	if !fs.isFile(srcRootRel, localYmakeConf) {
		return nil
	}

	var kv [][2]string

	for _, line := range strings.Split(string(concatChunks(fs.read(localYmakeConf))), "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		k, v, ok := strings.Cut(line, "=")

		if !ok || strings.TrimSpace(k) == "SANITIZER_TYPE" {
			continue
		}

		kv = append(kv, [2]string{strings.TrimSpace(k), strings.TrimSpace(v)})
	}

	slices.SortStableFunc(kv, func(a, b [2]string) int {
		return strings.Compare(a[0], b[0])
	})

	return kv
}

func extendConfBuildType(buildType string) string {
	if strings.HasPrefix(buildType, confBuildTypeDist) {
		return buildType
	}

	return confBuildTypeDist + buildType
}

func startYmakeConf(fs *Tree, srcRoot, buildType string, localDistbuild bool, localFlags [][2]string, flags map[string]string, tc *Toolchain) *YmakeConfRun {
	if !fs.isFile(srcRootRel, ymakeConfScript) {
		throwFmt("ymake conf: %s is missing in %s", ymakeConfScript, srcRoot)
	}

	confRoot := fs.backend.confRoot()
	script := filepath.Join(confRoot, ymakeConfScript)
	params := throw2(json.Marshal(tc.Params))

	args := []string{
		"-B", script, confRoot, extendConfBuildType(buildType), confVerbosityQuiet,
		"--toolchain-params", base64.StdEncoding.EncodeToString(params),
	}

	if localDistbuild {
		args = append(args, "-l")
	}

	for _, kv := range localFlags {
		args = append(args, "-D", kv[0]+"="+kv[1])
	}

	keys := make([]string, 0, len(flags))

	for k := range flags {
		keys = append(keys, k)
	}

	sort.Strings(keys)

	for _, k := range keys {
		args = append(args, "-D", k+"="+flags[k])
	}

	env := ymakeConfEnv()
	run := &YmakeConfRun{script: script, done: make(chan struct{}), fs: fs, root: confRoot}

	if !ymakeConfProbesSystem(tc, localFlags, flags) {
		run.slot = fs.confSlot(strings.ReplaceAll(strings.Join(args, "\x00"), confRoot, "$(S)") + "\x01" + strings.Join(env, "\x00"))
	}

	if run.slot.keyed {
		if words, f, ok := fs.store.find(run.slot.key); ok {
			r := newFactReader(words, f)

			run.stdout.WriteString(r.text())
			run.stderr.WriteString(r.text())
			run.slot.keyed = false
			close(run.done)

			return run
		}
	}

	if run.slot.keyed {
		fs.confRuns = append(fs.confRuns, run)
	}

	cmd := exec.Command("python3", args...)

	cmd.Env = env
	cmd.Stdout = &run.stdout
	cmd.Stderr = &run.stderr

	go func() {
		run.err = cmd.Run()

		close(run.done)
	}()

	return run
}

func ymakeConfProbesSystem(tc *Toolchain, localFlags [][2]string, flags map[string]string) bool {
	if params, ok := tc.Params["params"].(map[string]any); ok {
		if local, _ := params["local"].(bool); local {
			return true
		}

		if kind, _ := params["type"].(string); kind == "system_cxx" {
			return true
		}
	}

	probes := func(flag string) bool {
		return flag == "USE_ARCADIA_PYTHON" || strings.Contains(flag, "CUDA")
	}

	for _, kv := range localFlags {
		if probes(kv[0]) {
			return true
		}
	}

	for flag := range flags {
		if probes(flag) {
			return true
		}
	}

	return false
}

func ymakeConfEnv() []string {
	env := []string{"Y_PYTHON_ENTRY_POINT=:main"}

	for _, k := range ymakeConfEnvKeys {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}

	return env
}

func (r *YmakeConfRun) wait(parsers *IncludeParserManager) (map[string]string, *ConfFile) {
	<-r.done

	if r.err != nil {
		throwFmt("Config was not generated due to errors in %s (%v)\n%s", r.script, r.err, r.stderr.String())
	}

	if r.stderr.Len() > 0 {
		fmt.Fprintf(os.Stderr, "Non-empty stderr from ymake_conf.py:\n%s", r.stderr.String())
	}

	r.record()

	return parseYmakeConf(r.stdout.Bytes()), parsers.cache.conf.readFile(ymakeConfScript, r.stdout.String())
}

func (r *YmakeConfRun) record() {
	if !r.slot.keyed {
		return
	}

	<-r.done

	if r.err == nil && !bytes.Contains(r.stdout.Bytes(), []byte(r.root)) {
		w := factWriters.get()

		w.text(r.stdout.String())
		w.text(r.stderr.String())
		r.fs.factPut(&r.slot, w.finish())
		factWriters.put(w)
	}

	r.slot.keyed = false
}

func parseYmakeConf(out []byte) map[string]string {
	vars := map[string]string{}
	depth := 0
	lines := strings.Split(string(out), "\n")

	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")

		for strings.HasSuffix(line, "\\") && i+1 < len(lines) && confContinues(lines[i+1]) {
			i++
			line += "\n" + strings.TrimRight(lines[i], "\r")
		}

		trimmed := strings.TrimSpace(line)

		if depth == 0 {
			if trimmed == "" || trimmed[0] == '#' || trimmed[0] == '@' {
				continue
			}

			if strings.HasPrefix(trimmed, "=") || strings.HasPrefix(trimmed, "+=") {
				throwFmt("ymake conf: %s printed an assignment without a name: %q", ymakeConfScript, trimmed)
			}

			if name, value, appendOp, ok := confAssignment(line); ok {
				if prev := vars[name]; appendOp && prev != "" {
					if value != "" {
						value = prev + " " + value
					} else {
						value = prev
					}
				}

				vars[name] = value

				continue
			}
		}

		depth += strings.Count(trimmed, "{") - strings.Count(trimmed, "}")
		depth = max(depth, 0)
	}

	return vars
}

func confAssignment(line string) (name, value string, appendOp, ok bool) {
	eq := strings.IndexByte(line, '=')

	if eq <= 0 {
		return "", "", false, false
	}

	name = line[:eq]

	if strings.HasSuffix(name, "+") {
		name = name[:len(name)-1]
		appendOp = true
	}

	if name == "" || !isConfVarName(name) {
		return "", "", false, false
	}

	return name, line[eq+1:], appendOp, true
}

func isConfVarName(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]

		if !(c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || i > 0 && c >= '0' && c <= '9') {
			return false
		}
	}

	return true
}
