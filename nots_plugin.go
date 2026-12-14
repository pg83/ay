package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var (
	notsNonWord      = regexp.MustCompile(`\W+`)
	notsShellSafe    = regexp.MustCompile(`^[\w@%+=:,./-]*$`)
	notsPluginMacros map[STR]func(*NotsUnit, []string)
)

const (
	notsToolchainDocs  = "https://docs.yandex-team.ru/frontend-in-arcadia/_generated/toolchain"
	notsRequiredMarker = "~~required~~"
	notsRaiseHint      = "Configure error is reported. Add -DTS_RAISE to see actual exception"
)

type NotsModule struct {
	Checks     []NotsCheck
	CheckFiles []string
	CheckEnv   []string
	Messages   []NotsMessage
	Kind       TOK
	Hermetic   bool
}

type NotsMessage struct {
	level string
	text  string
}

type NotsCheck struct {
	Script      string
	Type        string
	Command     string
	Lint        bool
	Medium      bool
	HasCoverage bool
}

func isNotsModule(name TOK) bool {
	switch name {
	case tokTsPackage, tokTsLibrary, tokTsTestFor, tokTsProgram, tokTsLibraryFor:
		return true
	}

	return false
}

func (e *EmitContext) notsSuite(name string, globals []ResourceDecl) *TestSuite {
	nameID := internStr(name)
	s := &TestSuite{p: e.instance.Platform, projectPath: e.instance.Path.rel(), name: nameID, testType: nameID, ciType: strTest, globals: globals, noCleanEnvironment: true, frontend: true}

	s.applyTestMeta(e.d.test, false)
	s.split = 1

	return s
}

func notsScriptName(script string) string {
	var b strings.Builder

	separator := false

	for _, r := range script {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			if separator {
				b.WriteByte('_')
			}

			b.WriteRune(r)
			separator = false
		} else {
			separator = true
		}
	}

	if separator {
		b.WriteByte('_')
	}

	return b.String()
}

func notsJSONKeys(data []byte, keys ...string) []string {
	dec := json.NewDecoder(bytes.NewReader(data))

	var walk func(depth int) []string

	walk = func(depth int) []string {
		if t, err := dec.Token(); err != nil || t != json.Delim('{') {
			return nil
		}

		var out []string

		for dec.More() {
			t, err := dec.Token()

			if err != nil {
				return nil
			}

			key, _ := t.(string)

			switch {
			case depth == len(keys):
				out = append(out, key)

				var skip json.RawMessage

				if dec.Decode(&skip) != nil {
					return nil
				}
			case key == keys[depth]:
				return walk(depth + 1)
			default:
				var skip json.RawMessage

				if dec.Decode(&skip) != nil {
					return nil
				}
			}
		}

		return out
	}

	return walk(0)
}

type NotsUnit struct {
	ctx      *GenCtx
	dir      string
	kind     ModuleKind
	language Language
	env      Environment
	d        *ModuleData
	onWarn   func(Warn)
	platform *Platform
}

func init() {
	notsPluginMacros = map[STR]func(*NotsUnit, []string){
		strSetAppendWithDirective:      (*NotsUnit).setAppendWithDirective,
		strPeerdirTsResource:           (*NotsUnit).peerdirTSResource,
		strTsRuntimeBinConfigure:       (*NotsUnit).runtimeBinConfigure,
		strSetupBuildEnv:               (*NotsUnit).setupBuildEnv,
		strPrepareDepsConfigure:        (*NotsUnit).prepareDepsConfigure,
		strTsLibraryForArgs:            (*NotsUnit).libraryForArgs,
		strTsLibraryConfigure:          (*NotsUnit).libraryConfigure,
		strNodeModulesConfigure:        (*NotsUnit).nodeModulesConfigure,
		strValidateTsTestForArgs:       (*NotsUnit).validateTestForArgs,
		strSetTsForVars:                (*NotsUnit).setForVars,
		strTsLargeFiles:                (*NotsUnit).largeFiles,
		strDependsOnMod:                (*NotsUnit).dependsOnMod,
		strEscapeSpaces:                (*NotsUnit).escapeSpaces,
		strTsConfError:                 (*NotsUnit).confError,
		strTsCheckPrepareDepsConfigure: (*NotsUnit).checkPrepareDepsConfigure,
		strTsOutputPrefix:              (*NotsUnit).outputPrefix,
		strNotsToolConfigure:           (*NotsUnit).toolConfigure,
		strTsCheckConfigure:            (*NotsUnit).checkConfigure,
		strTsProtoConfigure:            (*NotsUnit).protoConfigure,
		strTsProtoAutoConfigure:        (*NotsUnit).protoAutoConfigure,
		strTsProtoAutoPrepareDepsConfigure: func(u *NotsUnit, _ []string) {
			u.protoAutoPrepareDepsConfigure()
		},
	}

	for name := range notsPluginMacros {
		pluginMacroNames[name] = true
	}
}

func (d *ModuleData) notsModuleBody(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, onWarn func(Warn), platform *Platform) {
	if d.nots == nil || d.confModule == nil {
		return
	}

	for _, call := range platform.conf.bodyCalls(d.confModule) {
		if !dirStatement(call.name) {
			d.notsBodyCall(ctx, modulePath, kind, language, call.name, platform.conf.expandArgs(env, call.args), strHasDollar(call.args.any()), env, onWarn, platform)
		}
	}
}

func (d *ModuleData) notsBodyCall(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, name STR, args []ANY, dynamic bool, env Environment, onWarn func(Warn), platform *Platform) {
	call := UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: args}
	macro := platform.conf.alias(name)

	if macro == nil {
		d.pending = append(d.pending, PendingStmt{key: statementPriority(name)<<32 | uint64(len(d.pending)+1), seq: d.declSeq, name: name, stmt: &call})
		d.declSeq += declSeqBlock

		return
	}

	platform.conf.macroCalls(macro, call, env, &d.confMacroDepth, onWarn, modulePath, func(callee STR, args []ANY) {
		switch {
		case dirStatement(callee):
		case !baseMacro(callee):
			d.notsBodyCall(ctx, modulePath, kind, language, callee, args, dynamic, env, onWarn, platform)
		case dynamic:
			var scratch [1]Stmt

			collectStmts(ctx, modulePath, kind, language, appendMacroCallStmts(scratch[:0], callee, args, args, 0, func(format string, a ...any) {
				throwFmt("%s: %s: "+format, append([]any{macro.file, callee.string()}, a...)...)
			}), env, d, onWarn, platform)
		}
	})
}

func (d *ModuleData) notsAliased(s Stmt, platform *Platform) Stmt {
	var name STR
	var args []ANY

	line := 0

	switch v := s.(type) {
	case *SrcsStmt:
		name, args, line = kwSRCS, v.Sources, v.Line
	case *PeerdirStmt:
		if v.Implicit {
			return s
		}

		name, args, line = kwPEERDIR, v.Paths, v.Line
	default:
		return s
	}

	alias := platform.conf.moduleAlias(d.confModule, name)

	if alias == name {
		return s
	}

	return &UnknownStmt{Name: internTokMaybeSTR(alias), Raw: alias, Args: args, Line: line}
}

func (d *ModuleData) notsEpilogue(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, env Environment, onWarn func(Warn), platform *Platform) {
	if d.nots == nil || d.confModule == nil || d.moduleStmt == nil {
		return
	}

	if name := d.confModule.epilogue; name != 0 {
		collectStmts(ctx, modulePath, kind, language, []Stmt{&UnknownStmt{Name: internTokMaybeSTR(name), Raw: name}}, env, d, onWarn, platform)
	}
}

func (d *ModuleData) runNotsPlugin(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, v UnknownStmt, env Environment, onWarn func(Warn), platform *Platform) bool {
	run := notsPluginMacros[v.Raw]

	if run == nil || d.nots == nil {
		return false
	}

	u := &NotsUnit{ctx: ctx, dir: modulePath, kind: kind, language: language, env: env, d: d, onWarn: onWarn, platform: platform}

	u.guarded(func() { run(u, anyStrs(v.Args)) })

	return true
}

func (u *NotsUnit) guarded(run func()) {
	if exc := try(run); exc != nil {
		u.configureError(exc.error())

		if raise, _ := u.get("TS_RAISE"); raise == "yes" {
			exc.throw()
		}

		u.message("WARN", notsRaiseHint)
	}
}

func (u *NotsUnit) configureError(text string) {
	u.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(u.dir), Error: text})
}

func (u *NotsUnit) message(level, text string) {
	u.d.nots.Messages = append(u.d.nots.Messages, NotsMessage{level: level, text: text})
}

func (u *NotsUnit) get(name string) (string, bool) {
	return u.env.lookup(name)
}

func (u *NotsUnit) value(name string) string {
	value, _ := u.env.lookup(name)

	return value
}

// subst is unit.get_subst: TModuleWrapper::GetSubst (devtools/ymake/module_wrapper.h) expands
// a value that holds a $ with TCommandInfo::SubstVarDeeply, which leaves a variable no scope
// defines as it is written (TCommandInfo::SubstData, devtools/ymake/macro_processor.cpp), and
// strips the result.
func (u *NotsUnit) subst(name string) string {
	value := u.value(name)

	if !strings.ContainsRune(value, '$') {
		return value
	}

	return strings.TrimSpace(expandConfigMacroBody(value, u.env))
}

func (u *NotsUnit) is(name, want string) bool {
	value, ok := u.env.lookup(name)

	return ok && value == want
}

func (u *NotsUnit) set(name, value string) {
	id := internEnv(name)

	u.env.setString(id, value)
	u.platform.conf.set(u.env, id, &u.d.setVars)
}

func (u *NotsUnit) setAppend(name string, values ...string) {
	u.setAppendWith(name, " ", values...)
}

func (u *NotsUnit) setAppendWith(name, delimiter string, values ...string) {
	if old := u.value(name); old != "" {
		values = append([]string{old}, values...)
	}

	u.set(name, strings.Join(values, delimiter))
}

func (u *NotsUnit) statement(stmt Stmt) {
	collectStmts(u.ctx, u.dir, u.kind, u.language, []Stmt{stmt}, u.env, u.d, u.onWarn, u.platform)
}

func (u *NotsUnit) onpeerdir(dirs ...string) {
	if len(dirs) > 0 {
		u.statement(&PeerdirStmt{Paths: internAnys(dirs), Implicit: true})
	}
}

func (u *NotsUnit) ondepends(dirs ...string) {
	u.statement(&UnknownStmt{Name: tokDepends, Raw: tokDepends.str(), Args: internAnys(dirs)})
}

func (u *NotsUnit) ondata(paths ...string) {
	u.statement(&UnknownStmt{Name: tokData, Raw: tokData.str(), Args: internAnys(paths)})
}

func (u *NotsUnit) call(macro string, args ...string) {
	name := internStr(macro)

	u.d.callConfMacro(u.ctx, u.dir, u.kind, u.language, UnknownStmt{Name: internTokMaybeSTR(name), Raw: name, Args: internAnys(args)}, u.env, u.onWarn, u.platform)
}

func (u *NotsUnit) pm() *IncludeParserManager {
	return u.ctx.parsers
}

func (u *NotsUnit) resolveArc(name string) string {
	for _, prefix := range [...]string{"$S/", "$(S)/"} {
		if rel, ok := strings.CutPrefix(name, prefix); ok {
			return path.Clean(rel)
		}
	}

	for _, candidate := range [...]string{path.Clean(path.Join(u.dir, name)), path.Clean(name)} {
		if candidate == ".." || strings.HasPrefix(candidate, "../") {
			continue
		}

		if present, _ := u.ctx.fs.existsRel(candidate); present {
			return candidate
		}
	}

	return ""
}

func (u *NotsUnit) arcPath(name string) string {
	if rel, ok := strings.CutPrefix(name, "${ARCADIA_ROOT}/"); ok {
		return path.Clean(rel)
	}

	if resolved := u.resolveArc(name); resolved != "" {
		return resolved
	}

	return path.Clean(name)
}

func (u *NotsUnit) sourceDir() string {
	if pythonTruthyString(u.get("TS_FOR")) {
		return strings.TrimPrefix(u.value("TS_FOR_DIR"), "$S/")
	}

	return u.dir
}

func pythonTruthyString(value string, ok bool) bool {
	return ok && value != ""
}

func (u *NotsUnit) packageManager() *NotsPM {
	module := u.value("MODDIR")

	if pythonTruthyString(u.get("TS_FOR")) {
		module = u.value("TS_FOR_PATH")
	}

	return &NotsPM{pm: u.pm(), sources: u.sourceDir(), module: module}
}

func (u *NotsUnit) hermetic() bool {
	return u.subst("TS_LOCAL_CLI") != "yes" && u.is("_SUPPORTS_HERMETIC_NODE_MODULES", "yes") && u.subst("TS_HERMETIC_NODE_MODULES") == "yes"
}

func (u *NotsUnit) configureHermetic() {
	u.set("_HERMETIC_NODE_MODULES_ARG", "--hermetic-node-modules yes")
	u.set("NOTS_TOOL_REQUIREMENTS__NO_UID__", `${hide;requirements:"cpu:4 ram_disk:4"}`)

	if u.is("OS_LINUX", "yes") && u.is("ARCH_X86_64", "yes") {
		u.onpeerdir("devtools/frontend_build_platform/nots/squashfs")
		u.set("_SQUASHFS_TOOLS_ARG", "--squashfs-tools-path $SQUASHFS_TOOLS_RESOURCE_GLOBAL")
		u.set("_SQUASHFS_TOOLS_RECIPE_ARG", "--squashfs-tools-path $SQUASHFS_TOOLS_RESOURCE_GLOBAL")
	}
}

func (u *NotsUnit) on(macro string, args ...string) {
	run := notsPluginMacros[internStr(macro)]

	u.guarded(func() { run(u, args) })
}

func (u *NotsUnit) setupPrebuilder() {
	u.on("_PEERDIR_TS_RESOURCE", "@yatool/prebuilder")
	u.set("_YATOOL_PREBUILDER_ARG", "--yatool-prebuilder-path $YATOOL_PREBUILDER_ROOT/node_modules/@yatool/prebuilder")
}

func (u *NotsUnit) setAppendWithDirective(args []string) {
	if len(args) < 2 {
		throwFmt("_SET_APPEND_WITH_DIRECTIVE() missing %d required positional arguments", 2-len(args))
	}

	wrapped := make([]string, 0, len(args)-2)

	for _, value := range args[2:] {
		wrapped = append(wrapped, "${"+args[1]+`:"`+value+`"}`)
	}

	u.setAppend(args[0], strings.Join(wrapped, " "))
}

type NotsVersion [3]int

func notsParseVersion(text string) NotsVersion {
	parts := strings.SplitN(strings.TrimSpace(text), ".", 3)

	var version NotsVersion

	for i := range version {
		if i >= len(parts) {
			throwFmt("list index out of range")
		}

		n, err := strconv.Atoi(strings.TrimSpace(parts[i]))

		if err != nil {
			throwFmt("invalid literal for int() with base 10: %s", pyRepr(parts[i]))
		}

		version[i] = n
	}

	return version
}

func (v NotsVersion) String() string {
	return strconv.Itoa(v[0]) + "." + strconv.Itoa(v[1]) + "." + strconv.Itoa(v[2])
}

type NotsToolchain struct {
	data map[string]any
}

func (u *NotsUnit) toolchain() *NotsToolchain {
	raw := u.pm().notsJSON(u.arcPath(u.value("ERM_PACKAGES_PATH")))
	data := make(map[string]any, len(raw))

	for name, value := range raw {
		if !strings.HasPrefix(name, "_") {
			data[name] = value
		}
	}

	return &NotsToolchain{data: data}
}

func notsCanonizeName(name string) string {
	return strings.Trim(notsNonWord.ReplaceAllString(name, "_"), "_")
}

func (t *NotsToolchain) resource(name string) map[string]any {
	resource := t.data[name]

	if !pyDocTruthy(resource) {
		throwFmt("Requested resource %s is not a toolchain item", name)
	}

	fields, ok := resource.(map[string]any)

	if !ok {
		throwFmt("'%s' object has no attribute 'get'", pythonTypeName(resource))
	}

	return fields
}

func notsToolchainVersions(resource map[string]any) []NotsVersion {
	versions, ok := resource["versions"].(map[string]any)

	if !ok {
		throwFmt("'%s' object has no attribute 'keys'", pythonTypeName(resource["versions"]))
	}

	out := make([]NotsVersion, 0, len(versions))

	for text := range versions {
		out = append(out, notsParseVersion(text))
	}

	slices.SortFunc(out, func(a, b NotsVersion) int { return slices.Compare(a[:], b[:]) })

	return out
}

func (t *NotsToolchain) selectVersion(name string, constraint string, ranged bool) (NotsVersion, bool) {
	resource := t.resource(name)

	if !ranged {
		fallback, ok := resource["default"].(string)

		if !ok {
			throwFmt("'%s' object has no attribute 'strip'", pythonTypeName(resource["default"]))
		}

		return notsParseVersion(fallback), true
	}

	operatorStart, operatorEnd, versionStart, versionEnd, ok := notsVersionRangeMatch(constraint)

	if !ok {
		throwFmt("Unsupported version range: '%s'. Currently we only support ranges with stable versions and GE / EQ: '>= 1.2.3' / '= 1.2.3' / '1.2.3'", constraint)
	}

	want := notsParseVersion(constraint[versionStart:versionEnd])
	atLeast := constraint[operatorStart:operatorEnd] == ">="

	for _, version := range notsToolchainVersions(resource) {
		if order := slices.Compare(version[:], want[:]); order == 0 || atLeast && order > 0 {
			return version, true
		}
	}

	return NotsVersion{}, false
}

func (t *NotsToolchain) matchingVersion(name, constraint string, ranged bool) NotsVersion {
	var version NotsVersion

	exc := try(func() {
		found, ok := t.selectVersion(name, constraint, ranged)

		if !ok || found == (NotsVersion{}) {
			throwFmt("There is no allowed version to satisfy this range: '%s'", constraint)
		}

		version = found
	})

	if exc == nil {
		return version
	}

	available := notsToolchainVersions(t.resource(name))
	names := make([]string, len(available))

	for i, v := range available {
		names[i] = v.String()
	}

	shown := constraint

	if !ranged {
		shown = "None"
	}

	throwFmt("Requested %s version range '%s' could not be satisfied. \nPlease use a range that would include one of the following: %s. \nFor further details please visit the link: %s \nOriginal error: %s \n", name, shown, strings.Join(names, ", "), notsToolchainDocs, exc.error())

	return version
}

func (t *NotsToolchain) flag(name, field string) bool {
	return pyDocTruthy(t.resource(name)[field])
}

func (u *NotsUnit) setResourceVars(t *NotsToolchain, tool string, version NotsVersion, nodejsMajor int) {
	resource := strings.ToUpper(notsCanonizeName(tool))
	name := resource + "_" + strings.ReplaceAll(version.String(), ".", "_")

	if t.flag(tool, "multiplatform") {
		name += "_NODEJS_" + strconv.Itoa(nodejsMajor)
	}

	variable := name + "_RESOURCE_GLOBAL"

	u.set(resource+"_ROOT", "$"+variable)
	u.set(resource+"-ROOT-VAR-NAME", variable)

	if tool == "nodejs" {
		u.set("WITH_NODEJS_ROOT", "$WITH_"+variable)
	}
}

func (u *NotsUnit) peerdirTSResource(resources []string) {
	manifest := u.pm().notsManifest(u.sourceDir(), true)
	toolchain := u.toolchain()

	toolchain.data["nodejs"] = map[string]any(u.pm().notsJSON(u.arcPath(u.value("NODEJS_CATALOG_PATH"))))

	constraint, ranged := manifest.nodejsVersion()
	nodejs := toolchain.matchingVersion("nodejs", constraint, ranged)

	if nodejs[0] < 20 {
		throwFmt("Node.js %d is unsupported. Update Node.js please. See https://nda.ya.ru/t/Yk0qYZe17DeVKP", nodejs[0])
	}

	if nodejs[0] < 22 {
		u.message("WARN", "Node.js "+strconv.Itoa(nodejs[0])+" is deprecated. Update Node.js please. See https://nda.ya.ru/t/LVuJXYQ47adsqL")
	}

	var dirs []string

	for _, tool := range resources {
		if tool == "pnpm" {
			dirs = append(dirs, "build/external_resources/pnpm")

			u.set("PNPM_ROOT", "$PNPM_RESOURCE_GLOBAL")
			u.set("PNPM-ROOT-VAR-NAME", "PNPM_RESOURCE_GLOBAL")

			continue
		}

		name := notsCanonizeName(tool)

		switch {
		case toolchain.flag(tool, "useDirectly"):
		case tool == "nodejs":
			dirs = append(dirs, path.Join("build", "platform", name, "v"+strconv.Itoa(nodejs[0]), "v"+nodejs.String()))

			u.setResourceVars(toolchain, tool, nodejs, 0)

			if nodejs[0] >= 25 {
				if u.is("OS_LINUX", "yes") {
					u.set("_TARGET_NEEDS_LIBATOMIC", "yes")
				}

				if u.is("HOST_OS_LINUX", "yes") {
					u.set("_LD_LIBRARY_PATH_ARGS", "--ld-library-path $NODEJS_ROOT/libs")
				}
			}
		case toolchain.flag(tool, "multiplatform"):
			version, _ := toolchain.selectVersion(tool, "", false)
			nodejsDir := "NODEJS_" + strconv.Itoa(nodejs[0])

			if notsHasNodejsResource(toolchain.resource(tool), version, nodejs[0]) {
				dirs = append(dirs, path.Join("build", "external_resources", name, version.String(), nodejsDir))

				u.setResourceVars(toolchain, tool, version, nodejs[0])
			} else {
				u.message("WARN", "Missing "+tool+"@"+version.String()+" for "+nodejsDir)
			}
		default:
			version, _ := toolchain.selectVersion(tool, "", false)

			dirs = append(dirs, path.Join("build", "external_resources", name, version.String()))

			u.setResourceVars(toolchain, tool, version, nodejs[0])
		}
	}

	u.onpeerdir(dirs...)
}

func notsHasNodejsResource(resource map[string]any, version NotsVersion, major int) bool {
	resources, _ := notsObject(notsObject(resource["versions"])[version.String()])["resources"].([]any)

	for _, item := range resources {
		if n, ok := notsObject(item)["nodejs"].(float64); ok && int(n) == major {
			return true
		}
	}

	return false
}

func (u *NotsUnit) runtimeBinConfigure(_ []string) {
	if !u.is("_WITH_NODEJS_BIN", "yes") && !u.is("_WITH_BUN_BIN", "yes") {
		return
	}

	for _, dir := range sortedUnique([]string{u.dir, u.sourceDir()}) {
		if present, _ := u.ctx.fs.existsRel(dir + "/.nots-runtime"); present && !u.ctx.fs.backend.isLink(dir+"/.nots-runtime") {
			u.configureError(".nots-runtime is reserved for WITH_NODEJS_BIN/WITH_BUN_BIN outputs")

			return
		}
	}

	if u.is("_WITH_NODEJS_BIN", "yes") {
		u.set("COPY_NODEJS_CMD", `$COPY_CMD $WITH_NODEJS_ROOT/node ${output:".nots-runtime/node"}`)

		if u.is("_TARGET_NEEDS_LIBATOMIC", "yes") {
			u.set("COPY_LIBATOMIC_CMD", `$COPY_CMD $WITH_NODEJS_ROOT/libs/libatomic.so.1 ${output:".nots-runtime/libatomic.so.1"}`)
		}
	}

	if u.is("_WITH_BUN_BIN", "yes") {
		u.set("COPY_BUN_CMD", `$COPY_CMD $WITH_BUN_RESOURCE_GLOBAL/bun ${output:".nots-runtime/bun"}`)
	}
}

func (u *NotsUnit) parseList(name, separator string) []string {
	var out []string

	for _, item := range strings.Split(strings.TrimPrefix(u.value(name), "$"+name), separator) {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}

	return out
}

func (u *NotsUnit) setupBuildEnv(_ []string) {
	var options, names []string

	if listed, ok := u.get("TS_BUILD_ENV"); ok && listed != "" && u.buildEnvApplies() {
		for _, name := range strings.Split(listed, ",") {
			value, ok := u.get("TS_ENV_" + name)

			if !ok {
				u.configureError("Env var '" + name + "' is provided in a list, but var value is not provided")

				continue
			}

			options = append(options, "--env", `"`+name+"="+strings.ReplaceAll(value, `"`, `\"`)+`"`)
			names = append(names, name)
		}
	}

	for _, entry := range u.parseList("TS_BUILD_ENV_DEFAULTS_LIST", u.value("TS_BUILD_ENV_DEFAULTS_LIST_SEP")) {
		name, value, ok := strings.Cut(entry, "=")

		if !ok {
			throwFmt("not enough values to unpack (expected 2, got 1)")
		}

		if slices.Contains(names, name) {
			continue
		}

		options = append(options, "--env", `"`+name+"="+strings.ReplaceAll(value, `"`, `\"`)+`"`)
	}

	u.set("NOTS_TOOL_BUILD_ENV", strings.Join(options, " "))
}

func (u *NotsUnit) buildEnvApplies() bool {
	targets, ok := u.get("TS_BUILD_ENV_FOR")

	return !ok || slices.Contains(strings.Split(targets, ":"), u.value("MODDIR"))
}

func notsDirectives(flags []string, paths []string) string {
	var parts []string

	for _, flag := range flags {
		if flag != "" {
			parts = append(parts, flag)
		}
	}

	prefix := "${" + strings.Join(parts, ";") + `:"`
	expressions := make([]string, len(paths))

	for i, p := range paths {
		expressions[i] = prefix + p + `"}`
	}

	return strings.Join(expressions, " ")
}

func (u *NotsUnit) autoProto() bool {
	if !u.is("TS_PROTO", "yes") && !u.is("TS_PROTO_PREPARE_DEPS", "yes") {
		return false
	}

	return !u.realFile(joinRel(u.dir, notsPackageJSON))
}

func (u *NotsUnit) realFile(rel string) bool {
	return u.ctx.fs.isFilePathClean(rel) && !u.ctx.fs.backend.isLink(rel)
}

func (u *NotsUnit) tarballsPlatform() []string {
	system, cpu := "", ""

	for _, candidate := range [...][2]string{{"HOST_OS_LINUX", "linux"}, {"HOST_OS_DARWIN", "darwin"}, {"HOST_OS_WINDOWS", "win32"}} {
		if u.is(candidate[0], "yes") {
			system = candidate[1]

			break
		}
	}

	for _, candidate := range [...][2]string{{"HOST_ARCH_X86_64", "x64"}, {"HOST_ARCH_ARM64", "arm64"}, {"HOST_ARCH_X86", "ia32"}} {
		if u.is(candidate[0], "yes") {
			cpu = candidate[1]

			break
		}
	}

	if system == "" || cpu == "" {
		return nil
	}

	platform := []string{system, cpu, "unknown"}

	u.set("_PREPARE_DEPS_PLATFORM_ARG", "--tarballs-platform "+strings.Join(platform, " "))

	return platform
}

func (u *NotsUnit) pnpmSettings(p *NotsPM, manifest *NotsManifest) NotsCommonConfig {
	return u.pm().notsEffectiveConfig(manifest, manifest.dir)
}

func (u *NotsUnit) prepareDepsConfigure(_ []string) {
	if u.is("TS_PROTO_PREPARE_DEPS", "yes") && u.is("_TS_PROTO_NON_RECURSIVE", "yes") {
		if !u.autoProto() {
			throwFmt("TS_PROTO_NON_RECURSIVE() requires auto-proto (a module without package.json)")
		}

		var peers []string

		for _, peer := range sortedUnique(strings.Fields(u.subst("_TS_PROTO_PEERS"))) {
			if !u.realFile(peer + "/" + notsPackageJSON) {
				peers = append(peers, peer)
			}
		}

		u.onpeerdir(peers...)
	}

	if u.autoProto() {
		u.on("_TS_PROTO_AUTO_PREPARE_DEPS_CONFIGURE")

		return
	}

	p := u.packageManager()
	manifest := p.manifest()
	localCLI := u.subst("TS_LOCAL_CLI") == "yes"
	hermetic := u.hermetic()
	config := u.pnpmSettings(p, manifest)
	hasDeps := manifest.hasDependencies() || pyDocTruthy(config.settings["overrides"])
	platform := u.tarballsPlatform()
	ins, outs, resources := p.prepareDeps(u.value("_TARBALLS_STORE"), hasDeps, localCLI, platform, config.settings["supportedArchitectures"])

	for _, input := range u.pm().notsCommonConfigInputs(manifest, config) {
		ins = append(ins, sRooted(input))
	}

	outs = slices.DeleteFunc(outs, func(out string) bool {
		base := path.Base(out)

		return base == notsPackageJSON || base == notsWorkspaceConfigName
	})

	if hermetic {
		u.configureHermetic()

		if manifest.usePrebuilder() {
			u.setupPrebuilder()
		}

		u.setAppend("_PREPARE_DEPS_INOUTS", "${hide:PEERS}")

		for _, patch := range notsSettingValues(u.pm().notsLocalConfig(manifest), "patchedDependencies") {
			ins = append(ins, sRooted(path.Clean(path.Join(p.module, pyText(patch)))))
		}

		outs = append(outs, bRooted(path.Join(p.module, notsNodeModulesLayer)))

		if hasDeps && u.is("_WITH_NODE_MODULES_PROD", "yes") {
			u.set("_NODE_MODULES_BUNDLE_ARG", "--nm-bundle-prod yes")
			u.set("_PREPARE_DEPS_BUNDLE_ARGS", "$_TS_OUTPUT_PREFIX_ARG")

			outs = append(outs, bRooted(path.Join(p.module, notsPreparedBundle)))
		}
	}

	if peers := p.localPeers(manifest, config.settings); len(peers) > 0 {
		u.onpeerdir(peers...)

		if hermetic {
			u.ondepends(peers...)
			u.setAppend("_PREPARE_DEPS_INOUTS", "${hide:PEERS_LATE_OUTS}")
		}
	}

	if hasDeps {
		slices.Sort(resources)

		quoted := make([]string, len(resources))

		for i, uri := range resources {
			quoted[i] = `${resource:"` + uri + `"}`
		}

		u.set("_PREPARE_DEPS_RESOURCES", strings.Join(quoted, " "))
		u.set("_PREPARE_DEPS_USE_RESOURCES_FLAG", "--resource-root $(RESOURCE_ROOT)")
	}

	store := path.Join("$B", p.module, u.value("_TARBALLS_STORE")) + "/"

	slices.SortStableFunc(outs, func(a, b string) int {
		if inA, inB := strings.HasPrefix(a, store), strings.HasPrefix(b, store); inA != inB {
			if inB {
				return -1
			}

			return 1
		}

		return strings.Compare(a, b)
	})

	slices.Sort(ins)

	u.setAppend("_PREPARE_DEPS_INOUTS", notsDirectives([]string{"hide", "input"}, ins))
	u.setAppend("_PREPARE_DEPS_INOUTS", notsDirectives([]string{"hide", "output"}, outs))
}

func (u *NotsUnit) protoAutoPrepareDepsConfigure() {
	deps := u.value("_TS_PROTO_AUTO_DEPS")

	u.onpeerdir(deps)

	p := u.packageManager()
	localCLI := u.subst("TS_LOCAL_CLI") == "yes"
	_, outs, resources := p.prepareDeps("", false, localCLI, nil, nil)

	outs = slices.DeleteFunc(outs, func(out string) bool {
		base := path.Base(out)

		return base == notsPackageJSON || base == notsWorkspaceConfigName
	})

	if u.hermetic() {
		u.configureHermetic()

		outs = append(outs, bRooted(path.Join(p.module, notsNodeModulesLayer)))

		u.set("_PREPARE_DEPS_RESOURCES", u.protoAutoQuoted(deps, resources))
		u.set("_PREPARE_DEPS_USE_RESOURCES_FLAG", "--resource-root $(RESOURCE_ROOT)")
	}

	slices.Sort(outs)

	u.setAppend("_PREPARE_DEPS_INOUTS", notsDirectives([]string{"hide", "output"}, outs))

	var peers []string

	if u.is("_TS_PROTO_NON_RECURSIVE", "yes") {
		peers = sortedUnique(strings.Fields(u.value("_TS_PROTO_PEERS")))
	}

	flag := "--ts-proto-auto-deps-path " + deps + " --ts-proto-auto-package-name " + u.value("_TS_PROTO_AUTO_PACKAGE_NAME")

	if len(peers) > 0 {
		flag += " --ts-proto-workspace-peers " + strings.Join(peers, " ")
	}

	u.set("_PREPARE_DEPS_TS_PROTO_AUTO_FLAG", flag)
	u.setAppend("_PREPARE_DEPS_INOUTS", "${hide:PEERS} ${hide:PEERS_LATE_OUTS}")
}

// The resource references of the packages of the lockfile of the dependencies directory, with
// those the package manager gave, sorted and quoted. Those of the lockfile alone are the same for
// every TS proto module that names the directory, so they are made once.
func (u *NotsUnit) protoAutoQuoted(deps string, resources []string) string {
	pm := u.pm()

	if len(resources) == 0 {
		if quoted, ok := pm.notsProtoAutoQuoted[deps]; ok {
			return quoted
		}
	}

	own := len(resources)

	for _, meta := range pm.notsPackagesMeta(joinRel(deps, notsLockfileName), nil, nil) {
		resources = append(resources, meta.uri())
	}

	slices.Sort(resources)

	quoted := make([]string, 0, len(resources))

	for _, uri := range resources {
		quoted = append(quoted, `${resource:"`+uri+`"}`)
	}

	joined := strings.Join(quoted, " ")

	if own == 0 {
		if pm.notsProtoAutoQuoted == nil {
			pm.notsProtoAutoQuoted = map[string]string{}
		}

		pm.notsProtoAutoQuoted[deps] = joined
	}

	return joined
}

func (u *NotsUnit) bundleNeeded(module string) bool {
	if u.is("_WITH_NODE_MODULES", "yes") {
		return true
	}

	targets, ok := u.get("NODE_MODULES_FOR")

	return ok && targets != "" && slices.Contains(strings.Split(targets, ":"), module)
}

func notsLibraryForPaths(target, source string) (string, string) {
	source, target = path.Clean(source), path.Clean(target)

	if strings.HasPrefix(source, "/") || strings.HasPrefix(source, ".") || !strings.HasPrefix(target, source+"/") {
		throwFmt("TS_LIBRARY_FOR expects an Arcadia-relative path to a parent project")
	}

	digest := sha256.Sum256([]byte(target))

	return source, source + "__" + strings.ReplaceAll(target[len(source)+1:], "/", "__") + "." + fmt.Sprintf("%x", digest[:])[:32]
}

func (u *NotsUnit) libraryForArgs(args []string) {
	if len(args) != 1 {
		throwFmt("_TS_LIBRARY_FOR_ARGS() takes 2 positional arguments but %d were given", len(args)+1)
	}

	source, build := notsLibraryForPaths(u.value("MODDIR"), args[0])

	u.setForVars([]string{"$S/" + source})
	u.set("_FOR_MOD_PATH", "${ARCADIA_ROOT}/"+source)
	u.set("_TS_LIBRARY_OUTPUT_FILE", `${output:"$B/`+build+`/output.tar"}`)
	u.set("_TS_LIBRARY_FOR_BUILD_DIR", "${ARCADIA_BUILD_ROOT}/"+build)
	u.set("_TS_LIBRARY_FOR", "yes")
	u.set("_TS_LIBRARY_MANIFEST_INPUT", `${hide;input:"$S/`+source+`/package.json"}`)
	u.set("_TS_LIBRARY_OUTPUT_ARGS", `${hide;output:"$B/`+build+`/output.tar.uuid"}`)
	u.onpeerdir(source)
	u.set("_TS_LIBRARY_FOR_BASE_ARGS", "--moddir "+source+" --build-suffix "+build[len(source):])

	if u.hermetic() {
		u.configureHermetic()
	}

	p := u.packageManager()
	manifest := u.pm().notsManifest(source, false)

	u.pnpmSettings(p, manifest)

	if manifest.usePrebuilder() {
		u.setupPrebuilder()
	}

	if peers := p.localPeers(nil, nil); len(peers) > 0 {
		u.ondepends(peers...)
		u.setAppend("_NODE_MODULES_INOUTS", "${hide:PEERS_LATE_OUTS}")
	}
}

func (u *NotsUnit) configureProgram() {
	if u.bundleNeeded(u.value("MODDIR")) || u.is("_WITH_NODEJS_BIN", "yes") || u.is("_WITH_BUN_BIN", "yes") {
		throwFmt("TS_PROGRAM does not support separate node_modules or runtime outputs")
	}

	system, arch := "", ""

	switch {
	case u.is("OS_LINUX", "yes") && !u.is("MUSL", "yes"):
		system = "linux"
	case u.is("OS_DARWIN", "yes"):
		system = "darwin"
	}

	switch {
	case u.is("ARCH_X86_64", "yes"):
		arch = "x64"
	case u.is("ARCH_ARM64", "yes") || u.is("ARCH_AARCH64", "yes"):
		arch = "arm64"
	}

	if system == "" || arch == "" {
		throwFmt("TS_PROGRAM supports glibc Linux and macOS on x86_64 and arm64")
	}

	u.setAppend("NOTS_TOOL_BUILD_ENV", "--env TS_PROGRAM_BUN_TARGET=bun-"+system+"-"+arch, "--env TS_PROGRAM_BUN_TARGET_BIN=${WITH_BUN_RESOURCE_GLOBAL}/bun")
	u.setAppend("TS_GLOB_EXCLUDE_ADDITIONAL", u.subst("REALPRJNAME"))
}

func notsNormalizeOutput(p string) string {
	return strings.Trim(strings.TrimPrefix(p, "./"), "/")
}

func (u *NotsUnit) libraryConfigure(_ []string) {
	libraryFor := u.is("_TS_LIBRARY_FOR", "yes")

	if libraryFor && u.bundleNeeded(u.value("MODDIR")) {
		u.configureError("TS_LIBRARY_FOR does not support WITH_NODE_MODULES or NODE_MODULES_FOR")

		return
	}

	if vcs := u.value("VCS_INFO_FILE"); libraryFor && vcs != "" {
		u.set("_NOTS_VCS_INFO_FILE", "${BINDIR}/"+vcs)
	}

	isPackage := u.is("_TS_PACKAGE", "yes")
	isProgram := u.is("_TS_MOD_NAME", "TS_PROGRAM")
	outputs := u.parseList("_TS_OUTPUTS", " ")

	if u.value("_TS_BUILD_SCRIPT") == "" && !isPackage {
		u.configureError("\nModule build script is required but not set.\nUse macro " + tsCyan + "TS_BUILD_SCRIPT(nots:build)" + tsReset + " to set it up.")

		return
	}

	if len(outputs) == 0 {
		if !isPackage {
			u.configureError("\nModule outputs are required but not set.\nUse macro " + tsCyan + "TS_BUILD_OUTPUTS(build)" + tsReset + " to set it up.")

			return
		}

		u.set("_TS_OUTPUTS_JOINED", "__ts_package_fake_output__")
	}

	normalized := make([]string, len(outputs))

	for i, output := range outputs {
		normalized[i] = notsNormalizeOutput(output)
	}

	if len(normalized) > 0 {
		u.set("_TS_OUTPUTS_JOINED", strings.Join(normalized, "|"))
	}

	if isProgram {
		u.configureProgram()
	} else {
		p := u.packageManager()
		files := p.manifest().files()

		for i, file := range files {
			files[i] = notsNormalizeOutput(file)
		}

		var missing []string

		for _, output := range normalized {
			if !slices.ContainsFunc(files, func(file string) bool {
				return file == output || strings.HasPrefix(file, output+"/") || strings.HasPrefix(output, file+"/")
			}) {
				missing = append(missing, output)
			}
		}

		if len(missing) > 0 && !libraryFor {
			u.configureError("\nDirectories from " + tsCyan + "TS_BUILD_OUTPUTS()" + tsReset + " are expected to be listed in " + tsCyan + "package.json#files" + tsReset + ".\n" +
				"Following directories are missing in " + tsCyan + "package.json#files" + tsReset + ": " + tsRed + strings.Join(missing, ", ") + tsReset)
		}
	}

	if command := u.value("_TS_BUILD_COMMAND"); libraryFor && command != "" {
		u.set("_TS_BUILD_COMMAND", command)
		u.set("_TS_BUILD_COMMAND_ARG", `--build-command "`+strings.ReplaceAll(command, `"`, `\"`)+`"`)
	}

	if u.is("TS_YNDEXING", "yes") {
		u.call("_DO_TS_YNDEXING")
	}
}

func (u *NotsUnit) nodeModulesConfigure(_ []string) {
	p := u.packageManager()
	manifest := p.manifest()
	config := u.pnpmSettings(p, manifest)
	hasDeps := manifest.hasDependencies() || pyDocTruthy(config.settings["overrides"])
	prodBundle := u.is("_WITH_NODE_MODULES_PROD", "yes")
	hermetic := u.hermetic()

	if hermetic {
		u.configureHermetic()
	}

	if peers := p.localPeers(manifest, config.settings); len(peers) > 0 {
		u.onpeerdir(peers...)
		u.setAppend("_NODE_MODULES_INOUTS", "${hide:PEERS} ${hide:PEERS_LATE_OUTS}")
	}

	inputs := func() []string {
		var out []string

		for _, input := range u.pm().notsCommonConfigInputs(manifest, config) {
			out = append(out, sRooted(input))
		}

		return out
	}

	if !hasDeps && pyDocTruthy(config.settings["pnpmfile"]) {
		u.setAppend("_NODE_MODULES_INOUTS", notsDirectives([]string{"hide", "input"}, inputs()))
	}

	if !hasDeps {
		return
	}

	bundleNeeded := u.bundleNeeded(p.module)
	copyPrepared := bundleNeeded && prodBundle && hermetic

	if copyPrepared {
		prepared := bRooted(path.Join(p.module, notsPreparedBundle))
		bundle := bRooted(path.Join(p.module, notsNodeModulesBundle))

		u.set("_NODE_MODULES_BUNDLE_COPY_CMD", `$COPY_CMD ${input:"`+prepared+`"} ${output:"`+bundle+`"}`)
	} else if bundleNeeded {
		args := "--nm-bundle yes"

		if prodBundle {
			args += " --nm-bundle-prod yes"
		}

		u.set("_NODE_MODULES_BUNDLE_ARG", args)
	}

	var ins, outs []string

	if bundleNeeded && !copyPrepared {
		outs = append(outs, bRooted(path.Join(p.module, notsNodeModulesBundle)))
	}

	if !hermetic || pyDocTruthy(config.settings["pnpmfile"]) {
		ins = append(ins, inputs()...)

		for _, patch := range notsSettingValues(u.pm().notsLocalConfig(manifest), "patchedDependencies") {
			ins = append(ins, sRooted(path.Clean(path.Join(p.module, pyText(patch)))))
		}
	}

	slices.Sort(ins)
	slices.Sort(outs)

	u.setAppend("_NODE_MODULES_INOUTS", notsDirectives([]string{"hide", "input"}, ins))

	if !pythonTruthyString(u.get("TS_FOR")) {
		u.setAppend("_NODE_MODULES_INOUTS", notsDirectives([]string{"hide", "output"}, outs))
	}

	lock := joinRel(p.sources, notsLockfileName)
	document := &NotsLock{}

	if present, _ := u.ctx.fs.existsRel(lock); present {
		document = u.pm().notsLock(lock)
	}

	document.validateImporters()

	if manifest.usePrebuilder() {
		u.setupPrebuilder()

		if messages := u.prebuildsProblems(manifest, config.settings); len(messages) > 0 {
			u.configureError("Project is configured to use @yatool/prebuilder. \nSome packages are misconfigured.\n" +
				"Run " + tsGreen + "ya tool nots update-lockfile" + tsReset + " to fix pnpm-lock.yaml and package.json.\n" +
				"Validation details: \n" + strings.Join(messages, "\n"))
		}
	}
}

func (u *NotsUnit) prebuildsProblems(manifest *NotsManifest, settings map[string]any) []string {
	overrides := map[string]bool{}

	for name := range notsObject(settings["overrides"]) {
		overrides[name] = true
	}

	for name := range notsObject(u.pm().notsLocalConfig(manifest)["overrides"]) {
		overrides[name] = true
	}

	flags := notsObject(pyGetObject(manifest.object(), "@yatool/prebuilder")["usePrebuild"])

	var missing []string

	for _, key := range fact(u.ctx.fs, prebuildKeysFact, internStr(manifest.rel)) {
		if pythonTruthy(flags[key]) && !overrides[key] {
			missing = append(missing, "  - "+key)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	return append([]string{"These packages have addons but overrides are not set:"}, missing...)
}

func (u *NotsUnit) validateTestForArgs(args []string) {
	if len(args) != 2 {
		throwFmt("_VALIDATE_TS_TEST_FOR_ARGS() takes 3 positional arguments but %d were given", len(args)+1)
	}

	target, root := args[0], args[1]

	if target == "." || target == "./" {
		u.configureError("Tests should be for parent module but got path '" + target + "'")

		return
	}

	arcRoot := root == "${ARCADIA_ROOT}"

	if u.is("_ALLOW_REL_FOR_PATH", "no") && !arcRoot {
		u.configureError("TS_TEST_FOR does not support RELATIVE path.\nUpdate your module to " + tsCyan + "TS_TEST_FOR(" + path.Clean(u.rootRelative(root+"/"+target)) + ")" + tsReset + "\n" +
			"See more details in https://st.yandex-team.ru/FBP-3073")

		return
	}

	if arcRoot && strings.HasPrefix(target, ".") {
		u.configureError("You are using a relative path for a module. You have to add RELATIVE key, like (RELATIVE " + target + ")")
	}
}

func (u *NotsUnit) rootRelative(src string) string {
	for _, prefix := range [...]string{"${ARCADIA_ROOT}/", "${ARCADIA_BUILD_ROOT}/", "$(B)/"} {
		if rel, ok := strings.CutPrefix(src, prefix); ok {
			return rel
		}
	}

	if rel, ok := strings.CutPrefix(src, "${CURDIR}/"); ok {
		return u.dir + "/" + rel
	}

	if resolved := u.resolveArc(src); resolved != "" {
		return resolved
	}

	return src
}

func (u *NotsUnit) setForVars(args []string) {
	if len(args) != 1 {
		throwFmt("_SET_TS_FOR_VARS() takes 2 positional arguments but %d were given", len(args)+1)
	}

	rel := path.Clean(u.rootRelative(args[0]))

	u.set("TS_FOR", "yes")
	u.set("TS_FOR_DIR", "$S/"+rel)
	u.set("TS_FOR_PATH", rel)
}

func (u *NotsUnit) largeFiles(args []string) {
	if len(args) == 0 {
		throwFmt("_TS_LARGE_FILES() missing 1 required positional argument: 'destination'")
	}

	destination, files := args[0], args[1:]

	if destination == notsRequiredMarker {
		u.configureError("Macro TS_LARGE_FILES() requires to use DESTINATION parameter.\n   TS_LARGE_FILES(\n       DESTINATION some_dir\n       large/file1\n       large/file2\n   )\n" +
			"Docs: https://docs.yandex-team.ru/frontend-in-arcadia/references/TS_PACKAGE#ts-large-files.")

		return
	}

	moves := make([]string, len(files))
	inputs := make([]string, len(files))

	for i, file := range files {
		input := path.Join("${BINDIR}", file)

		moves[i] = "$MOVE_FILE " + input + " " + path.Join("${BINDIR}", destination, file)
		inputs[i] = input
	}

	u.setAppendWith("_TS_PROJECT_SETUP_CMD", " && ", moves...)
	u.setAppend("_TS_LARGE_FILES_INPUTS", notsDirectives([]string{"hide", "context=TEXT", "input=TEXT"}, inputs))
}

func (u *NotsUnit) dependsOnMod(_ []string) {
	if pythonTruthyString(u.get("_TS_TEST_DEPENDS_ON_BUILD")) {
		u.ondepends(u.value("TS_FOR_PATH"))
	}
}

func (u *NotsUnit) escapeSpaces(args []string) {
	if len(args) != 1 {
		throwFmt("_ESCAPE_SPACES() takes 2 positional arguments but %d were given", len(args)+1)
	}

	const prefix = "${ARCADIA_ROOT}/"

	files := strings.Split(strings.TrimPrefix(u.value(args[0]), prefix), " "+prefix)

	for i, file := range files {
		files[i] = prefix + strings.ReplaceAll(file, " ", `\ `)
	}

	u.set(args[0], strings.Join(files, " "))
}

func (u *NotsUnit) confError(args []string) {
	u.configureError(tsColors.Replace(strings.ReplaceAll(strings.Join(args, " "), `\n`, "\n")))
}

func (u *NotsUnit) checkPrepareDepsConfigure(_ []string) {
	u.onpeerdir(u.value("TS_FOR_PATH"))
}

func pyShellQuote(text string) string {
	if text == "" {
		return "''"
	}

	if notsShellSafe.MatchString(text) {
		return text
	}

	return "'" + strings.ReplaceAll(text, "'", `'"'"'`) + "'"
}

func (u *NotsUnit) outputPrefix(args []string) {
	if len(args) > 1 {
		throwFmt("TS_OUTPUT_PREFIX accepts at most one path")
	}

	prefix := u.value("MODDIR")

	if len(args) == 1 {
		prefix = args[0]
	}

	u.set("_TS_OUTPUT_PREFIX_ARG", pyShellQuote("--output-prefix="+prefix))
}

func (u *NotsUnit) toolConfigure(_ []string) {
	bootstrap := !u.is("TS_USE_PREBUILT_NOTS_TOOL", "yes") && slices.Contains(strings.Fields(u.value("_NOTS_BOOTSTRAP_MODULES")), u.value("MODDIR"))
	tool := "devtools/frontend_build_platform/nots/builder"

	if bootstrap {
		tool = "devtools/frontend_build_platform/nots/bootstrap"
	}

	u.onpeerdir("build/platform/bun", "devtools/frontend_build_platform/nots/bsdtar")
	u.set("_NOTS_BSDTAR_ENV", "NOTS_BSDTAR_PATH=$BSDTAR_RESOURCE_GLOBAL/bsdtar")

	u.set("NOTS_TOOL", `${tool:"`+tool+`"} ${hide:TS_FAKEID} ${hide;input:T0_SETTINGS_PATH}`+
		` ${env:_NOTS_BSDTAR_ENV} ${hide;input:"devtools/frontend_build_platform/nots/tier0-settings/src/settings.schema.json"}`+
		` ${hide;input:"devtools/frontend_build_platform/nots/tier0-settings/src/pnpmfile.mjs"}`)

	u.set("_NOTS_RECIPE_DEPENDS", tool)
	u.set("_NOTS_RECIPE", tool+"/nots-recipe")
}

func pyShlexSplit(text string) []string {
	const (
		idle    = 0
		word    = 'a'
		escaped = '\\'
	)

	var (
		out    []string
		token  []byte
		state  byte
		resume byte
	)

	for i := 0; i < len(text); i++ {
		ch := text[i]
		space := ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n'

		switch state {
		case idle:
			switch {
			case space:
			case ch == escaped:
				resume, state = word, escaped
			case ch == '\'' || ch == '"':
				state = ch
			default:
				token, state = append(token, ch), word
			}
		case '\'', '"':
			switch {
			case ch == state:
				state = word
			case ch == escaped && state == '"':
				resume, state = state, escaped
			default:
				token = append(token, ch)
			}
		case escaped:
			if resume == '"' && ch != escaped && ch != resume {
				token = append(token, escaped)
			}

			token, state = append(token, ch), resume
		default:
			switch {
			case space:
				out, token, state = append(out, string(token)), token[:0], idle
			case ch == '\'' || ch == '"':
				state = ch
			case ch == escaped:
				resume, state = word, escaped
			default:
				token = append(token, ch)
			}
		}
	}

	switch state {
	case '\'', '"':
		throwFmt("No closing quotation")
	case escaped:
		throwFmt("No escaped character")
	case word:
		out = append(out, string(token))
	}

	return out
}

func notsParseChecks(raw, separator string) [][4]string {
	var out [][4]string

	for _, check := range strings.Split(strings.TrimPrefix(raw, "$_TS_CHECK_LIST"), separator) {
		fields := pySplitMax(strings.TrimSpace(check), 3)

		if len(fields) == 0 {
			continue
		}

		if len(fields) < 3 {
			throwFmt("not enough values to unpack (expected 4, got %d)", len(fields))
		}

		var entry [4]string

		copy(entry[:], fields)

		out = append(out, entry)
	}

	return out
}

func pySplitMax(text string, limit int) []string {
	var out []string

	for len(out) < limit {
		text = strings.TrimLeft(text, " \t\n\r\v\f")

		if text == "" {
			return out
		}

		end := strings.IndexAny(text, " \t\n\r\v\f")

		if end < 0 {
			return append(out, text)
		}

		out, text = append(out, text[:end]), text[end:]
	}

	if text = strings.TrimLeft(text, " \t\n\r\v\f"); text != "" {
		out = append(out, text)
	}

	return out
}

func (u *NotsUnit) checkFiles() []string {
	base := u.value("MODDIR")

	if pythonTruthyString(u.get("TS_FOR")) {
		base = u.value("TS_FOR_PATH")
	}

	var out []string

	for _, file := range pyShlexSplit(strings.TrimSpace(u.subst("_TS_GLOB_FILES"))) {
		file = strings.ReplaceAll(strings.TrimSpace(file), `${"$"}`, "$")

		if file == "" || file == `""` || file == "''" {
			continue
		}

		rel := u.rootRelative(file)

		if strings.HasPrefix(rel, base) {
			rel = rel[min(len(base)+1, len(rel)):]
		}

		if rel != "" {
			out = append(out, rel)
		}
	}

	return out
}

func (u *NotsUnit) checkConfigure(args []string) {
	if len(args) != 1 {
		throwFmt("_TS_CHECK_CONFIGURE() takes 2 positional arguments but %d were given", len(args)+1)
	}

	if u.is("CPP_ANALYSIS_MODE", "yes") {
		return
	}

	if ymakeTrue(u.subst("TS_COVERAGE")) {
		u.on("_PEERDIR_TS_RESOURCE", "nyc")
	}

	checks := notsParseChecks(u.value("_TS_CHECK_LIST"), u.value("_TS_CHECK_SEPARATOR"))

	if len(checks) == 0 {
		if args[0] == "TS_TEST_FOR" {
			u.configureError(tsRed + "Missing test script" + tsReset + " \n" + tsCyan + "TS_TEST_FOR" + tsReset + " requires to use at least one " + tsCyan + "TS_TEST" + tsReset + " macro \n" +
				"https://docs.yandex-team.ru/frontend-in-arcadia/references/TS_TEST_FOR")
		}

		return
	}

	files := u.checkFiles()

	if len(files) == 0 {
		return
	}

	p := u.packageManager()
	test := &u.d.test
	recipes := test.recipes

	test.recipes = nil

	hermetic := u.hermetic()

	if hermetic {
		u.call("_SETUP_EXTRACT_NODE_MODULES_LAYER_RECIPE", p.module)
	} else {
		manifest := p.manifest()

		var data []string

		for _, input := range u.pm().notsCommonConfigInputs(manifest, u.pm().notsEffectiveConfig(manifest, manifest.dir)) {
			data = append(data, "arcadia/"+input)
		}

		u.ondata(data...)
		u.call("_SETUP_INSTALL_NODE_MODULES_RECIPE", p.module)
	}

	u.call("_SETUP_EXTRACT_OUTPUT_TARS_RECIPE", p.module)

	test.recipes = append(test.recipes, recipes...)

	if peers := p.localPeers(nil, nil); len(peers) > 0 {
		u.ondepends(peers...)
	}

	var env []string

	if u.value("_LD_LIBRARY_PATH_ARGS") != "" {
		env = pyShlexSplit(u.subst("TEST_ENV_VALUE") + ` "LD_LIBRARY_PATH=$` + u.value("NODEJS-ROOT-VAR-NAME") + `/libs"`)
	}

	scripts := notsObject(p.manifest().object()["scripts"])
	nots := u.d.nots

	nots.CheckFiles, nots.CheckEnv, nots.Hermetic, nots.Checks = files, env, hermetic, nots.Checks[:0]

	for _, check := range checks {
		_, coverage := scripts[check[0]+":coverage"]

		nots.Checks = append(nots.Checks, NotsCheck{Script: check[0], Lint: check[1] == "lint", Type: check[1], Medium: check[2] == "yes", Command: check[3], HasCoverage: check[3] == "" && coverage})
	}
}

func (u *NotsUnit) protoConfigure(_ []string) {
	if u.autoProto() {
		u.on("_TS_PROTO_AUTO_CONFIGURE")

		return
	}

	if u.is("_TS_PROTO_NON_RECURSIVE", "yes") {
		throwFmt("TS_PROTO_NON_RECURSIVE() requires auto-proto (a module without package.json)")
	}

	u.set("_TS_PROTO_AUTO_ARGS", "")
	u.on("_NODE_MODULES_CONFIGURE")

	if !u.d.grpc {
		return
	}

	for _, option := range strings.Fields(u.value("_TS_PROTO_OPT")) {
		if strings.HasPrefix(option, "outputServices") {
			return
		}
	}

	if version, _ := u.pm().notsManifest(u.sourceDir(), false).specifier("@grpc/grpc-js"); version != "" {
		u.setAppend("_TS_PROTO_OPT", "--ts-proto-opt outputServices=grpc-js")

		return
	}

	u.configureError("\nya.make includes macro " + tsCyan + "GRPC()" + tsReset + " but " + tsRed + "package.json is missing @grpc/grpc-js" + tsReset + " dependency.\n" +
		"Call " + tsGreen + "ya tool nots add @grpc/grpc-js" + tsReset + " to fix the issue.\n" +
		"Docs: https://docs.yandex-team.ru/frontend-in-arcadia/references/TS_PROTO#grpc_custom_package")
}

func (u *NotsUnit) protoAutoConfigure(_ []string) {
	u.onpeerdir(u.value("_TS_PROTO_AUTO_DEPS"))

	if u.hermetic() {
		u.configureHermetic()
		u.setAppend("_NODE_MODULES_INOUTS", notsDirectives([]string{"hide", "input"}, []string{bRooted(path.Join(u.value("MODDIR"), notsNodeModulesLayer))}))
	}

	if !u.d.grpc {
		return
	}

	supported := []string{"grpc-js", "generic-definitions", "default", "false", "none"}

	var given, wrong []string

	for _, option := range strings.Fields(u.value("_TS_PROTO_OPT")) {
		if strings.HasPrefix(option, "outputServices") {
			parts := strings.Split(option, "=")

			if len(parts) < 2 {
				throwFmt("list index out of range")
			}

			given = append(given, parts[1])
		}
	}

	if len(given) == 0 {
		u.setAppend("_TS_PROTO_OPT", "--ts-proto-opt outputServices=grpc-js")

		return
	}

	for _, value := range given {
		if !slices.Contains(supported, value) && !slices.Contains(wrong, value) {
			wrong = append(wrong, value)
		}
	}

	if len(wrong) == 0 {
		return
	}

	u.configureError("\nya.make includes macro " + tsCyan + "GRPC()" + tsReset + " but " + tsCyan + "TS_PROTO_OPT()" + tsReset + " has " +
		"outputServices option with unsupported value(s): " + tsRed + strings.Join(wrong, ", ") + tsReset + ".\n" +
		"Remove outputServices from " + tsCyan + "TS_PROTO_OPT()" + tsReset + " to use default " + tsGreen + "grpc-js" + tsReset + ".\n" +
		"Or set one of supported values: " + tsGreen + strings.Join(supported, ", ") + tsReset + ".\n" +
		"Docs: https://docs.yandex-team.ru/frontend-in-arcadia/references/TS_PROTO#grpc")
}

func (e *EmitContext) notsPeer(dir STR) *ModuleEmitResult {
	ctx, instance := e.ctx, e.instance
	where := makeFileWhere(instance.Path.relString())

	if rel := dir.string(); rel == "." || strings.HasPrefix(rel, "./") || strings.HasPrefix(rel, "..") {
		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "Relative path [[imp]]" + rel + "[[rst]] is not allowed in [[alt1]]PEERDIR[[rst]]"})

		return nil
	}

	if !dir.cleanPath() {
		dir = internStr(path.Clean(dir.string()))
	}

	target := dir.source()

	if target == instance.Path {
		ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: moduleNodeName(instance, &ModuleEmitResult{}, e.d.moduleStmt) + " has PEERDIR to its own dir"})

		return nil
	}

	request := e.derivePeerInstanceVFS(target)
	explicit := slices.Contains(e.d.explicitPeers, target.rel().any())

	if explicit {
		request.Peer |= peerExplicit
	} else {
		request.Peer |= peerOptional
	}

	if explicit && !ctx.fs.listdir(dir).listable() {
		if present, isDir := ctx.fs.existsID(srcRootRel, dir); present && !isDir {
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "[[alt1]]PEERDIR[[rst]] to non-directory $S/" + dir.string()})

			return nil
		}
	}

	result := genModule(ctx, request)

	switch {
	case explicit && (result == nil || result.ModuleStmtName == 0) && ctx.fs.isFileID(dir, strYaMake) && ctx.dirDeclaration(target, ctx.target) == nil:
		ctx.noModuleRef(target)
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "No modules for [[alt1]]PEERDIR[[rst]] in [[imp]]$S/" + dir.string() + "[[rst]]"})

		return nil
	case result == nil:
		if explicit {
			tag := Environment{s: &e.frame.ifEnv}.string(envMODULE_TAG)

			ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "[[alt1]]PEERDIR[[rst]] from module tagged [[alt1]]" + tag + "[[rst]] to [[imp]]$S/" + dir.string() + "[[rst]] is prohibited by incompatible tags and skipped"})
		}

		return nil
	case result.missingMakefile:
		ctx.onWarn(Warn{Kind: WarnModuleFailed, Where: where, Error: "[[alt1]]PEERDIR[[rst]] to " + ctx.missingDirectory(dir) + "[[imp]]$S/" + dir.string() + "[[rst]]"})

		return nil
	}

	e.recordPeerModule(result)

	return result
}

type NotsPeerClosure struct {
	globals   []ResourceDecl
	refs      []NodeRef
	paths     []VFS
	sbomRefs  []NodeRef
	sbomPaths []VFS
}

func (e *EmitContext) notsPeerClosure(own []ResourceDecl) NotsPeerClosure {
	peers := e.confSelfPeers()

	for _, peer := range e.d.peerdirs {
		dir := peerdirModulePath(peer)

		if result := e.notsPeer(dir); result != nil {
			peers = append(peers, ResolvedPeer{path: dir, result: result, kind: peerKindUserPeer})
		}
	}

	globals := slices.Clip(own)

	var refs []NodeRef
	var paths []VFS

	seen := map[STR]bool{}

	for _, decl := range own {
		seen[decl.GlobalVar] = true
	}

	add := func(ref NodeRef, p VFS) {
		if !slices.Contains(paths, p) {
			refs, paths = append(refs, ref), append(paths, p)
		}
	}

	for _, peer := range peers {
		result := peer.result

		for _, decl := range result.ResourceGlobalClosure {
			if !seen[decl.GlobalVar] {
				seen[decl.GlobalVar] = true
				globals = append(globals, decl)
			}
		}

		if result.ARPath != nil {
			add(result.ARRef, *result.ARPath)
		}

		for i, p := range result.PeerArchiveClosurePaths {
			add(result.PeerArchiveClosureRefs[i], p)
		}
	}

	c := NotsPeerClosure{globals: globals, refs: refs, paths: paths}

	if e.ctx.sbomEnabled {
		dedupers.with(func(dd *DeDuper) {
			c.sbomRefs, c.sbomPaths, _ = aggregateSbomComponents(dd, e, e.d.moduleStmt.Name, false, peers, nil, nil)
		})
	}

	return c
}

func (e *EmitContext) emitNotsModule() *ModuleEmitResult {
	ctx, instance, d := e.ctx, e.instance, e.d
	text := instance.Platform.conf.moduleCommand(d.confModule)

	if text == "" {
		throwFmt("gen: %s: module %s has no .CMD", instance.Path.relString(), d.moduleStmt.Name.string())
	}

	own := e.resourceDeclarations()

	for _, decl := range own {
		emitResourceFetch(ctx, decl)
	}

	closure := e.notsPeerClosure(own)
	globals, paths := closure.globals, closure.paths

	e.frame.peerCtx = PeerContext{ResourceGlobals: globals}
	e.peers = &e.frame.peerCtx

	env := Environment{s: &e.frame.ifEnv}

	for _, decl := range globals {
		env.setResource(decl)
	}

	e.emitDeclaredProducers(nil)

	target := build(instance.Path.relString(), "/", env.expand(env.string(envREALPRJNAME))+env.expand(env.string(envMODULE_SUFFIX)))
	ev := ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings.rewind(arena)
		ev.locals = nil

		ctx.cmdEvals = append(ctx.cmdEvals, ev)
	}()

	ev.start(ctx, e, d.moduleStmt.Name.str())

	targets := [1]ANY{target.any()}
	peers := make([]ANY, len(paths))

	for i, p := range paths {
		peers[i] = p.any()
	}

	ev.peers = concat(paths, closure.sbomPaths)
	ev.peerRefs = concat(closure.refs, closure.sbomRefs)
	ev.locals = []confMacroBinding{{name: strTARGET, values: targets[:], bound: true}, {name: strPeers, values: peers, bound: true}}

	if d.moduleStmt.Name == tokProtoLibrary && instance.Language != LangTSPrepare {
		include := dedup(d.protoAddInclGlobal, descPeerClosure(e, d.peerdirs, false, false).includes)

		d.scanCtx = newModuleScanContext(ctx, instance, d, nil, nil, nil, include)
		d.srcDirs = append([]VFS{instance.Path}, d.srcDirs...)

		values := []ANY{bldRootDirVFS.any(), srcRootDirVFS.any()}

		for _, dir := range include {
			values = append(values, dir.any())
		}

		ev.locals = append(ev.locals, confMacroBinding{name: strProtoInclude, values: values, bound: true})
	}

	ev.renderModuleCommand(e, internStr(text))

	ref := ev.emitNode(e, target)

	if ctx.emit.tsModuleTags == nil {
		ctx.emit.tsModuleTags = map[NodeRef]string{}
	}

	ctx.emit.tsModuleTags[ref] = strings.ToLower(env.string(envMODULE_TAG))

	return &ModuleEmitResult{TestSuites: append(e.notsCheckSuites(globals), e.styleSuites(globals)...), ModuleStmtName: d.nots.Kind, ARRef: ref, ARPath: &target, LDRef: ref, LDPath: &target, ResourceGlobalClosure: globals, PeerArchiveClosureRefs: closure.refs, PeerArchiveClosurePaths: paths,
		PeerSbomClosureRefs: closure.sbomRefs, PeerSbomClosurePaths: closure.sbomPaths}
}

func (e *EmitContext) notsCheckSuites(globals []ResourceDecl) []*TestSuite {
	c := e.d.nots

	if !e.ctx.testMode || len(c.Checks) == 0 || len(c.CheckFiles) == 0 {
		return nil
	}

	env := Environment{s: &e.frame.ifEnv}
	files := slices.Sorted(slices.Values(c.CheckFiles))
	variable, _ := env.lookup("NODEJS-ROOT-VAR-NAME")

	if variable == "" {
		throwFmt("Suite cannot find nodejs_root_var_name in metadata. Check configuration errors.")
	}

	at := slices.IndexFunc(globals, func(decl ResourceDecl) bool { return decl.GlobalVar.string() == variable })

	if at < 0 {
		throwFmt("NodeJs resource is configured to be %s, but is not provided. Check configuration errors.", variable)
	}

	node := globals[at].Value.string()

	var suites []*TestSuite

	for _, check := range c.Checks {
		target := e.instance.Path.relString()

		if forPath := env.string(envTsForPath); !check.Lint && forPath != "" {
			target = forPath
		}

		s := e.notsSuite("ts_"+check.Type+"_"+notsScriptName(check.Script), globals)

		s.ciType, s.noRetries = strTest, true

		if check.Lint {
			s.ciType = strStyle
			s.env, s.tags, s.dockerImages = nil, nil, nil
			s.size, s.timeout = strSmall, testSizeTimeout(strSmall)
		}

		if check.Medium {
			s.size = strMedium

			if check.Lint || e.d.test.timeout == 0 {
				s.timeout = testSizeTimeout(strMedium)
			}
		}

		if c.CheckEnv != nil {
			s.env = c.CheckEnv
		}

		for key, value := range map[string]string{"cpu": "4", "ram": "16", "ram_disk": "4"} {
			if _, exists := s.requirements[key]; !exists {
				s.requirements[key] = value
			}
		}

		related := []ANY{source(target, "/package.json").any()}

		for _, file := range files {
			related = append(related, source(path.Clean(target+"/"+file)).any())
		}

		s.relatedPaths = append(sortedUniqueByText(related), sortedUniqueByText(s.relatedPaths)...)

		if info := e.codegen.use(build(target, "/pnpm-workspace.yaml")); info != nil {
			s.deps = append(s.deps, info.ProducerRef)
		}

		s.runCmd = func(work string, _ TestChunk) []ANY {
			args := []string{testToolHostPath, "run_ts_check", "--source-root", testSourceRoot, "--build-root", testBuildRoot, "--output-dir", work + "/testing_out_stuff", "--tracefile", work + "/ytest.report.trace",
				"--log-path", work + "/testing_out_stuff/ts-check.log", "--target_path", target, "--nodejs", node, "--script-name", check.Script}

			if check.Command != "" {
				args = append(args, "--command", check.Command)
			}

			args = append(args, "--test-type", s.testType.string())

			return testArgs(append(args, files...))
		}

		suites = append(suites, s)
	}

	return suites
}
