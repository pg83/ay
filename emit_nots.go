package main

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	notsGlobMemo         = newSparseMap[STR, *globMatcher](64)
	argNotsBuilderDir    = internArg(notsBuilderDir)
	argNotsBootstrapDir  = internArg(notsRootDir + "/bootstrap")
	argNotsTypescriptDir = internArg(notsBuilderDir + "/typescript")
)

const (
	notsRootDir    = "devtools/frontend_build_platform/nots"
	notsBuilderDir = notsRootDir + "/builder"
)

type NotsModule struct {
	Checks              []NotsCheck
	TestDirs            []string
	TestConfig          string
	DependsOnBuild      bool
	Kind                TOK
	Prepare             bool
	ConfiguredInputs    bool
	AfterBuildCommand   string
	Hermetic            bool
	LocalCLI            bool
	Bundle              bool
	ProductionBundle    bool
	BuildScript         string
	BuildCommand        string
	Outputs             []string
	BaseExcludes        []string
	Excludes            []string
	Configs             []string
	VCSInfo             string
	BuildEnv            []string
	OutputPrefix        string
	HasOutputPrefix     bool
	ProtoOptions        []string
	ProtoPeers          []ANY
	ProtoPackage        string
	ProtoDeps           string
	AutoProto           bool
	ProtoNonRecursive   bool
	ESLintConfig        string
	Typecheck           bool
	TypecheckConfig     string
	StylelintConfig     string
	BiomeConfig         string
	TestData            []string
	ConfigChanged       bool
	Forbids             map[STR]STR
	OutputPrefixInvalid bool
	TypecheckConfigs    []string
}

type NotsCheck struct {
	Script  string
	Command string
	Lint    bool
	Medium  bool
}

func isNotsModule(name TOK) bool {
	switch name {
	case tokTsPackage, tokTsLibrary, tokTsTestFor, tokTsTestJestFor, tokTsTestVitestFor:
		return true
	}

	return isNotsLegacyModule(name)
}

func isNotsLegacyModule(name TOK) bool {
	switch name {
	case tokTsTsc, tokTsNext, tokTsVite, tokTsRspack:
		return true
	}

	return false
}

func newNotsModule(kind TOK, language Language, env Environment, conf *Conf) *NotsModule {
	c := &NotsModule{Kind: kind, Configs: []string{"tsconfig.json"}, Prepare: language == LangTSPrepare}

	c.ConfiguredInputs = (kind == tokTsPackage || kind == tokTsLibrary) && !c.Prepare && conf.alias(strTsLibraryEpilogue) != nil

	if !c.ConfiguredInputs {
		c.BaseExcludes = strings.Fields(env.expand(env.string(envSetTsInputsBaseExcludes)))
	}

	switch kind {
	case tokProtoLibrary:
		c.ProtoPackage, c.ProtoDeps = "@yandex-proto/*", "library/typescript/ts-proto-deps"
	case tokTsTsc:
		c.BuildScript = "nots:build"
	case tokTsNext:
		c.BuildScript, c.BuildCommand, c.Outputs = "nots:build", "next build", []string{".next"}
	case tokTsVite:
		c.BuildScript, c.BuildCommand, c.Outputs = "nots:build", "vite build --config vite.config.ts", []string{"dist"}
	case tokTsRspack:
		c.BuildScript, c.BuildCommand, c.Outputs = "nots:build", "rspack --config rspack.config.js", []string{"bundle"}
	}

	return c
}

func (c *NotsModule) setTSCCommand() {
	var commands []string

	for _, config := range c.Configs {
		commands = append(commands, "tsc --project "+config+" --incremental false --composite false --pretty")
	}

	c.BuildCommand = strings.Join(commands, " && ")
}

func applyRunJavascriptAfterBuildProcessInputs(args []ANY, env Environment) {
	var inputs []string

	for _, input := range strings.Fields(env.string(envRunJavascriptAfterBuildInputs)) {
		if name, ok := notsVarName(input); ok {
			inputs = append(inputs, "${hide;input:"+name+"}")
		} else {
			inputs = append(inputs, `${hide;input:"`+input+`"}`)
		}
	}

	if script := path.Clean(args[0].string()); !strings.HasPrefix(script, "node_modules/") {
		inputs = append(inputs, `${hide;input:"`+script+`"}`)
	}

	env.setString(envRunJavascriptAfterBuildInputs, strings.Join(inputs, " "))
}

func notsVarName(s string) (string, bool) {
	word := func(w string) bool {
		return w != "" && !strings.ContainsFunc(w, func(r rune) bool { return r >= 128 || !isIdentByte(byte(r)) })
	}

	if strings.HasPrefix(s, "${") && strings.HasSuffix(s, "}") && word(s[2:len(s)-1]) {
		return s[2 : len(s)-1], true
	}

	if strings.HasPrefix(s, "$") && word(s[1:]) {
		return s[1:], true
	}

	return "", false
}

func applyNotsStmt(v UnknownStmt, c *NotsModule, env Environment) bool {
	name := v.Raw.string()

	if v.Name != tokInvalid {
		name = v.Name.string()
	}

	args := make([]string, len(v.Args))

	for i, a := range v.Args {
		args[i] = a.string()
	}

	switch name {
	case "RUN_JAVASCRIPT_AFTER_BUILD":
		if c.Prepare {
			return true
		}

		if c.Kind == tokTsPackage || c.Kind == tokTsLibrary {
			throwFmt("%s does not support RUN_JAVASCRIPT_AFTER_BUILD", c.Kind.string())
		}

		if !isNotsLegacyModule(c.Kind) {
			return false
		}

		if len(args) == 0 {
			throwFmt("RUN_JAVASCRIPT_AFTER_BUILD requires a script")
		}

		command := []string{"node", args[0]}
		input := false

		for i := 1; i < len(args); i++ {
			switch args[i] {
			case "IN":
				input = true
			case "OUTDIR":
				input = false

				if i+1 < len(args) {
					i++
					c.Outputs = append(c.Outputs, args[i])
				}
			default:
				if !input {
					command = append(command, args[i])
				}
			}
		}

		env.setString(envTsAfterBuildCommand, strings.Join(command, " "))
	case "TS_TEST_SRCS":
		c.TestDirs = args
	case "TS_TEST_CONFIG":
		if len(args) > 0 {
			c.TestConfig = args[0]
		}
	case "TS_ESLINT_CONFIG":
		if len(args) > 0 {
			c.ESLintConfig = args[0]
		}
	case "TS_TYPECHECK":
		c.Typecheck = true
		c.TypecheckConfigs = args

		if len(args) > 0 {
			c.TypecheckConfig = args[0]
		}
	case "NO_TS_TYPECHECK":
		c.Typecheck = false
	case "TS_STYLELINT":
		if len(args) > 0 {
			c.StylelintConfig = args[0]
		}
	case "TS_BIOME":
		if len(args) > 0 {
			c.BiomeConfig = args[0]
		}
	case "TS_TEST_DATA":
		c.TestData = append(c.TestData, args...)
	case "TS_PROTO_OPT":
		c.ProtoOptions = append(c.ProtoOptions, args...)
	case "TS_PROTO_PACKAGE_NAME":
		if len(args) > 0 {
			c.ProtoPackage = args[0]
		}
	case "TS_TEST", "TS_LINT":
		if len(args) == 0 {
			throwFmt("%s requires a script name", name)
		}

		check := NotsCheck{Lint: name == "TS_LINT"}

		var command []string

		for _, a := range args {
			if a == "TIMEOUT_MEDIUM" {
				check.Medium = true
			} else if check.Script == "" {
				check.Script = a
			} else {
				command = append(command, a)
			}
		}

		check.Command = strings.Join(command, " ")
		c.Checks = append(c.Checks, check)
	case "TS_TEST_DEPENDS_ON_BUILD":
		c.DependsOnBuild = true
	case "DISABLE_HERMETIC_NODE_MODULES":
		env.setBool(envTsHermeticNodeModules, false)
	case "WITH_NODE_MODULES":
		c.Bundle, c.ProductionBundle = true, slices.Contains(args, "PROD")
	case "TS_BUILD_SCRIPT":
		if len(args) > 0 {
			c.BuildScript, c.BuildCommand = args[0], strings.Join(args[1:], " ")
		}
	case "TS_BUILD_OUTPUTS", "TS_NEXT_OUTPUT", "TS_VITE_OUTPUT", "VITE_OUTPUT", "TS_RSPACK_OUTPUT":
		c.Outputs = args

		// The library epilogue reads the variables set by the configured macro.
		return !c.ConfiguredInputs || name != "TS_BUILD_OUTPUTS"
	case "TS_EXCLUDE_FILES_GLOB":
		if c.ConfiguredInputs {
			return false
		}

		c.Excludes = append(c.Excludes, args...)
	case "_ESCAPE_SPACES":
		if !c.ConfiguredInputs || len(args) != 1 {
			return false
		}

		id := internEnvSTR(v.Args[0].str())
		raw := env.string(id)

		if value := notsEscapeSpaces(raw); value != raw {
			env.setString(id, value)
		}
	case "TS_CONFIG":
		c.Configs = args
		c.ConfigChanged = true

	case "TS_VITE_CONFIG":
		var commands []string

		for _, config := range args {
			commands = append(commands, "vite build --config "+config)
		}

		c.BuildCommand = strings.Join(commands, " && ")
	case "TS_RSPACK_CONFIG":
		if len(args) > 0 {
			c.BuildCommand = "rspack --config " + args[0]
		}
	case "TS_NEXT_BUILD_OPTIONS":
		c.BuildCommand = strings.TrimSpace("next build " + strings.Join(args, " "))
	case "TS_NEXT_CONFIG", "TS_FILES", "TS_FILES_GLOB", "USE_LEGACY_PNPM_VIRTUAL_STORE", "INJECT_PEERS":
	case "VCS_INFO_FILE":
		c.VCSInfo = "vcs_info.json"

		if len(args) == 2 && args[0] == "FILE" {
			c.VCSInfo = args[1]
		}
	case "TS_OUTPUT_PREFIX":
		if len(args) > 1 {
			c.OutputPrefixInvalid = true

			break
		}

		c.HasOutputPrefix = true
		c.OutputPrefix = strings.Join(args, " ")
	default:
		return false
	}

	return true
}

func (c *NotsModule) finish(env Environment, report func(string)) {
	if c.Kind == tokTsTsc {
		c.setTSCCommand()
	}

	c.AfterBuildCommand = env.string(envTsAfterBuildCommand)
	c.ProtoNonRecursive = env.bool(envTsProtoNonRecursive)
	c.LocalCLI = stringIsTruthy(env.expand(env.string(envTsLocalCli)))
	hermetic := env.bool(envAutocheck)

	if value, ok := env.lookupENV(envTsHermeticNodeModules); ok {
		hermetic = stringIsTruthy(env.expand(value))
	}

	c.Hermetic = hermetic && !env.bool(envTsDisableHermeticNodeModules) && !c.LocalCLI
	c.setupBuildEnv(env, report)
}

func (c *NotsModule) setupBuildEnv(env Environment, report func(string)) {
	listed := map[string]bool{}

	if names, _ := env.lookupENV(envTsBuildEnv); names != "" && notsBuildEnvFor(env) {
		for _, name := range strings.Split(names, ",") {
			value, ok := env.lookup("TS_ENV_" + name)

			if !ok {
				report("Env var '" + name + "' is provided in a list, but var value is not provided")

				continue
			}

			c.BuildEnv = append(c.BuildEnv, "--env", name+"="+value)
			listed[name] = true
		}
	}

	defaults, _ := env.lookupENV(envTsBuildEnvDefaultsList)
	sep, _ := env.lookupENV(envTsBuildEnvDefaultsListSep)

	for _, entry := range strings.Split(strings.TrimPrefix(defaults, "$TS_BUILD_ENV_DEFAULTS_LIST"), sep) {
		entry = strings.TrimSpace(entry)

		if entry == "" {
			continue
		}

		name, _, ok := strings.Cut(entry, "=")

		if !ok {
			throwFmt("TS_BUILD_ENV expects key=value, got %q", entry)
		}

		if !listed[name] {
			c.BuildEnv = append(c.BuildEnv, "--env", entry)
		}
	}
}

func notsBuildEnvFor(env Environment) bool {
	targets, ok := env.lookupENV(envTsBuildEnvFor)

	return !ok || slices.Contains(strings.Split(targets, ":"), env.string(envMODDIR))
}

func (e *EmitContext) notsResource(dir, name string) ResourceDecl {
	result := genModule(e.ctx, e.derivePeerInstance(dir))

	for _, decl := range result.ResourceGlobalClosure {
		if decl.Name.string() == name {
			return decl
		}
	}

	panic(exceptionf("nots: %s did not declare resource %s", dir, name))
}

func (e *EmitContext) notsPeerInstance(dir string) ModuleInstance {
	instance := e.derivePeerInstance(dir)

	instance.Language = LangTS

	return instance
}

func (e *EmitContext) notsToolDir(env Environment) ARG {
	implementation := env.string(envTsNotsBuilderImpl)

	if implementation == "python" {
		return argNotsBuilderDir
	}

	pinned := env.is(envTsUsePrebuiltNotsTool, strYes) && (implementation == "" || env.is(envNotsBootstrapTypescript, strYes))

	// The CLI and its workspace peers use the pinned bootstrap when building from source.
	if !pinned && slices.Contains(strings.Fields(env.expand(env.string(envNotsBootstrapModules))), e.instance.Path.relString()) {
		return argNotsBootstrapDir
	}

	if implementation == "typescript" {
		return argNotsTypescriptDir
	}

	return argNotsBuilderDir
}

type notsMetadataPaths struct {
	erm, nodejs string
}

// The JSON facts own both maps. Keep them immutable across module contexts.
type notsMetadata struct {
	paths       notsMetadataPaths
	erm, nodejs map[string]any
}

func (e *EmitContext) notsMetadata() notsMetadata {
	ctx := e.ctx
	env := Environment{s: &e.frame.ifEnv}
	paths := notsMetadataPaths{
		erm:    moduleSourceRel("", env.expandVariable(env.string(envErmPackagesPath))),
		nodejs: moduleSourceRel("", env.expandVariable(env.string(envNodejsCatalogPath))),
	}

	if paths.erm == "" {
		throwFmt("nots: ERM_PACKAGES_PATH is not configured")
	}

	erm := ctx.parsers.notsJSON(paths.erm)
	nodejs := notsObject(erm["nodejs"])

	if paths.nodejs != "" {
		nodejs = ctx.parsers.notsJSON(paths.nodejs)
	}

	return notsMetadata{paths: paths, erm: erm, nodejs: nodejs}
}

func (m notsMetadata) nodejsVersion(engine any) (string, string) {
	if engine != nil {
		return notsSelectVersion(m.nodejs, "nodejs", notsString(engine))
	}

	file := m.paths.nodejs

	if file == "" {
		file = m.paths.erm
	}

	return notsDefaultVersion(m.nodejs, "nodejs", file), ""
}

func (m notsMetadata) prebuilderVersion() string {
	const name = "@yatool/prebuilder"

	return notsDefaultVersion(notsObject(m.erm[name]), name, m.paths.erm)
}

func (e *EmitContext) bindNotsNodejs(env Environment, version string, separateCatalog bool) []ResourceDecl {
	major := notsVersionParts(version)[0]

	if major < 20 {
		throwFmt("Node.js %d is unsupported. Update Node.js please. See https://nda.ya.ru/t/Yk0qYZe17DeVKP", major)
	}

	if major < 22 {
		e.ctx.onWarn(Warn{Kind: WarnPlugin, Message: "Node.js " + strconv.Itoa(major) + " is deprecated. Update Node.js please. See https://nda.ya.ru/t/LVuJXYQ47adsqL"})
	}

	dir := "build/platform/nodejs/" + version

	if separateCatalog {
		dir = "build/platform/nodejs/v" + strconv.Itoa(major) + "/v" + version
	}

	name := "NODEJS_" + strings.ReplaceAll(version, ".", "_")
	result := genModule(e.ctx, e.derivePeerInstance(dir))
	globals := slices.Clone(result.ResourceGlobalClosure)
	env.setString(envNodejsRoot, "")
	env.setString(envNodejsRootVarName, name+resourceGlobalSuffix)

	for _, decl := range globals {
		switch decl.Name.string() {
		case name:
			env.setString(envNodejsRoot, "$"+decl.GlobalVar.string())
		case "WITH_" + name:
			env.setString(envNotsWithNodejsRoot, "$"+decl.GlobalVar.string())
		}
	}

	if major < 25 {
		return globals
	}

	if separateCatalog {
		env.setBool(envNotsTargetNeedsLibatomic, e.instance.Platform.OS == OSLinux)

		if e.ctx.host.OS == OSLinux {
			env.setString(envNotsLDLibraryPathArgs, "--ld-library-path $NODEJS_ROOT/libs")
		}
	} else if e.instance.Platform.OS == OSLinux {
		atomic := e.notsResource("build/platform/nodejs/libatomic", "LIBATOMIC_1_2_0")

		globals = append(globals, atomic)
		env.setString(envNotsLDLibraryPathArgs, "--ld-library-path $"+atomic.GlobalVar.string())
	}

	return globals
}

func (e *EmitContext) bindNotsRuntime(pj map[string]any, c *NotsModule, metadata notsMetadata) ([]ResourceDecl, bool) {
	version, err := metadata.nodejsVersion(notsObject(pj["engines"])["node"])

	if err != "" {
		e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()), Error: err})

		return nil, false
	}

	env := Environment{s: &e.frame.ifEnv}
	globals := e.bindNotsNodejs(env, version, metadata.paths.nodejs != "")
	pnpm := e.notsResource("build/external_resources/pnpm", "PNPM")
	globals = append(globals, pnpm)
	env.setString(envPnpmRoot, "$"+pnpm.GlobalVar.string())
	env.setStringID(envPnpmRootVarName, pnpm.GlobalVar)

	const bunDir = "build/platform/bun"

	if peerYaMakeExists(e.ctx.fs, source(bunDir)) {
		globals = append(globals, e.notsResource(bunDir, "BUN"))
	}

	if c.Hermetic {
		env.setString(envNotsHermeticNodeModulesArg, "--hermetic-node-modules yes")

		if e.instance.Platform.OS == OSLinux && e.instance.Platform.ISA == ISAX8664 {
			squash := e.notsResource("devtools/frontend_build_platform/nots/squashfs", "SQUASHFS_TOOLS")

			globals = append(globals, squash)
			env.setString(envNotsSquashfsToolsArg, "--squashfs-tools-path $"+squash.GlobalVar.string())
		}
	}

	if pj["usePrebuilder"] == true {
		v := metadata.prebuilderVersion()
		name := "YATOOL_PREBUILDER_" + strings.ReplaceAll(v, ".", "_")
		prebuilder := e.notsResource("build/external_resources/yatool_prebuilder/"+v, name)

		globals = append(globals, prebuilder)
		env.setString(envYatoolPrebuilderRoot, "$"+prebuilder.GlobalVar.string())
		env.setString(envNotsYatoolPrebuilderArg, "--yatool-prebuilder-path $YATOOL_PREBUILDER_ROOT/node_modules/@yatool/prebuilder")
	}

	return globals, true
}

func (e *EmitContext) notsBaseArgs(globals []ResourceDecl) ([]ANY, []STR, string) {
	env := Environment{s: &e.frame.ifEnv}

	for _, decl := range slices.Backward(globals) {
		env.setResource(decl)
	}

	nodejs := env.expand("$NODEJS_ROOT")

	var resources []STR

	env.resourceUses = &resources
	args := commandVariableArgs(env, envNotsToolBaseArgs)

	return args, resources, nodejs
}

func (e *EmitContext) notsRequirements() *Requirements {
	req := &Requirements{CPU: 4, RAM: 32, Network: nwRestricted}

	if e.d.nots.Hermetic {
		req.HasRAMDisk, req.RAMDisk = true, 4
	}

	return req
}

func (e *EmitContext) emitNotsNode(n NodeSpec, toolInputs ...VFS) NodeRef {
	e.addNotsPythonSBOM(&n.Node)
	e.resolveNodeCodegenDeps(&n)

	if len(toolInputs) != 0 {
		// The host producers are already in ForeignDepRefs. Resolve only the
		// other inputs in this platform's registry before adding the tools.
		na := e.ctx.na
		n.setRegularInputs(len(n.regularInputs()) + 1)
		n.Inputs = na.inputList(na.vfsList(toolInputs...), n.Inputs...)
	}

	return e.emitNotsOutput(&n.Node)
}

func (e *EmitContext) addNotsPythonSBOM(n *Node) {
	if sbomActive(e.ctx, e.instance) {
		if ref, file := pythonToolchainSbomComponent(e.ctx, e.instance.Platform); ref != nil && file != nil {
			n.Inputs = append(n.Inputs, e.ctx.na.vfsList(*file))
			n.DepRefs = e.ctx.na.refList(append(slices.Clone(n.DepRefs), *ref)...)
		}
	}
}

func (e *EmitContext) emitNotsOutput(n *Node) NodeRef {
	ref := e.ctx.emit.emitNodePtr(n)

	for _, out := range n.Outputs {
		e.register(GeneratedFileSpec{OutputPath: out, ProducerRef: ref, ProducerMainOut: n.Outputs[0]})
	}

	return ref
}

type NotsPrepared struct {
	BaseArgs        []ANY
	Globals         []ResourceDecl
	Nodejs          string
	ConfigInputs    []VFS
	ToolRef         NodeRef
	ToolPath        VFS
	HasDependencies bool
	HasPnpmHooks    bool
	Schema          bool
	SourceFiles     []VFS
	SourcesLoaded   bool
}

func notsResult(output VFS, ref NodeRef, c *NotsModule, globals []ResourceDecl) *ModuleEmitResult {
	return &ModuleEmitResult{ARRef: ref, ARPath: ptr(output), LDRef: ref, LDPath: ptr(output), ModuleStmtName: c.Kind, ResourceGlobalClosure: globals}
}

func (e *EmitContext) emitNotsModule() *ModuleEmitResult {
	var result *ModuleEmitResult

	switch e.d.nots.Kind {
	case tokTsTestFor, tokTsTestJestFor, tokTsTestVitestFor:
		result = e.emitNotsTest()
	default:
		if e.instance.Language == LangTSPrepare {
			result = e.emitNotsPrepare()
		} else {
			result = e.emitNotsBuild()
		}
	}

	result.TestSuites = append(result.TestSuites, e.styleSuites(result.ResourceGlobalClosure)...)

	return result
}

func (e *EmitContext) emitNotsPrepare() *ModuleEmitResult {
	c := e.d.nots
	output := build(e.instance.Path.relString(), "/package.json")

	if info := e.codegen.use(output); info != nil {
		return notsResult(output, info.ProducerRef, c, info.nots().Globals)
	}

	p := e.notsPrepare()

	if p.state.ToolPath == 0 {
		return &ModuleEmitResult{}
	}

	prepRef := e.emitNotsNode(p.node, p.state.ToolPath)

	p.state.Globals = e.notsTestGlobals(p.state.Globals)

	info := e.codegen.lookup(output)

	info.attributes.nots.put(info.id, &p.state)
	info.GeneratorRefs = p.peerRefs
	info.attributes.notsInputs.put(info.id, p.peerInputs)
	info.rareFields().LateOutputs = p.lateOutputs

	return notsResult(output, prepRef, c, p.state.Globals)
}

type notsPreparation struct {
	state       NotsPrepared
	peerRefs    []NodeRef
	peerInputs  []VFS
	lateOutputs []VFS
	node        NodeSpec
}

func (e *EmitContext) notsPrepare() notsPreparation {
	ctx, dir, c := e.ctx, e.instance.Path.relString(), e.d.nots
	pm, na := ctx.parsers, ctx.na
	env := Environment{s: &e.frame.ifEnv}
	policy := e.notsPolicyPath(env)

	var pj map[string]any
	var config notsProjectInputs

	if !c.AutoProto {
		pj = pm.notsJSON(dir + "/package.json")
		config = pm.notsProjectInputs(dir, pj, policy)
	}

	metadata := e.notsMetadata()
	globals, ok := e.bindNotsRuntime(pj, c, metadata)

	if !ok {
		return notsPreparation{}
	}

	if pj["usePrebuilder"] == true {
		if msg := e.notsPrebuilderError(dir, pj, config, metadata.prebuilderVersion()); msg != "" {
			ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(dir), Error: msg})
		}
	}

	var peerRefs []NodeRef
	var peerInputs []VFS
	var prepInputs []VFS
	var lateOutputs []VFS

	addPeer := func(result *ModuleEmitResult) {
		globals = append(globals, result.ResourceGlobalClosure...)

		if result.ARPath == nil {
			return
		}

		if info := e.codegen.lookup(*result.ARPath); info != nil {
			peerRefs = append(peerRefs, info.GeneratorRefs...)
			peerInputs = append(peerInputs, info.notsInputs()...)
			lateOutputs = append(lateOutputs, info.lateOutputs()...)
		}

		peerRefs = append(peerRefs, result.ARRef)
		peerInputs = append(peerInputs, *result.ARPath)
		lateOutputs = append(lateOutputs, *result.ARPath)
	}

	localPeers := pm.notsPeers(dir, pj)

	if c.Hermetic {
		ctx.recordConfiguration(e.instance, nil, internStrs(localPeers))
	}

	for _, peer := range localPeers {
		result := e.genPeerModule(e.notsPeerInstance(peer))

		addPeer(result)

		prepInputs = append(prepInputs, build(peer, "/pnpm-workspace.yaml"))
	}

	var explicitPeers []ANY

	if c.Kind != tokProtoLibrary {
		explicitPeers = e.d.peerdirs
	} else if c.ProtoNonRecursive {
		explicitPeers = c.ProtoPeers
	}

	if c.AutoProto {
		explicitPeers = append(slices.Clone(explicitPeers), internStr(c.ProtoDeps).any())
	}

	for _, peer := range explicitPeers {
		result := e.genPeerModule(e.notsPeerInstance(peer.string()))

		addPeer(result)
	}

	peerRefs = dedupRefs(peerRefs)
	peerInputs = dedup(peerInputs)

	toolRef, toolPath := e.tool(e.notsToolDir(env))

	if c.Hermetic || c.AutoProto {
		prepInputs = append(prepInputs, peerInputs...)
	}

	prepArgs := []string{"prepare-deps", "--tarballs-store", "__tarballs__"}
	var platform notsTarballPlatform

	if !c.AutoProto {
		prepInputs = append(prepInputs, source(dir, "/package.json"))
		platform = notsHostTarballPlatform(env)

		if platform[0] != "" {
			command := e.instance.Platform.conf.moduleProperty(e.d.confModule, moduleCommand)
			switch commandVariableUsage(command.string(), env, envNotsPrepareDepsPlatformArg) {
			case commandVariableActive:
				prepArgs = append(prepArgs, "--tarballs-platform", platform[0], platform[1], platform[2])
			case commandVariableUnused:
				// A declared slot enables filtering even when the command omits it.
				if !env.hasBindingID(envNotsPrepareDepsPlatformArg) {
					platform = notsTarballPlatform{}
				}
			}
		}
	}

	hasDeps := notsHasDependencies(pj) || config.hasOverrides

	if hasDeps || ctx.fs.isFilePathClean(dir+"/pnpm-lock.yaml") {
		prepInputs = append(prepInputs, source(dir, "/pnpm-lock.yaml"))
	}

	prepInputs = append(prepInputs, config.files...)

	workspace := build(dir, "/pnpm-workspace.yaml")
	prepOutputs := []VFS{build(dir, "/package.json"), build(dir, "/pnpm-lock.yaml"), workspace}
	lateOutputs = append(lateOutputs, workspace)

	if c.Hermetic {
		prepOutputs = append(prepOutputs, build(dir, "/node_modules.layer"))
	}

	var uris []string
	var tarballs []string

	if hasDeps {
		if !c.LocalCLI {
			var supported any
			if platform[0] != "" {
				supported = config.supportedArchitectures()
			}
			for pkg := range pm.notsTarballs(dir+"/pnpm-lock.yaml", policy, platform, supported) {
				uris = append(uris, pkg.URI)
				tarballs = append(tarballs, pkg.Path)
			}
		}

		prepArgs = append(prepArgs, "--resource-root", "$(RESOURCE_ROOT)")
	}

	if c.AutoProto {
		if c.Hermetic {
			for pkg := range pm.notsTarballs(c.ProtoDeps+"/pnpm-lock.yaml", policy, notsTarballPlatform{}, nil) {
				uris = append(uris, pkg.URI)
			}

			prepArgs = append(prepArgs, "--resource-root", "$(RESOURCE_ROOT)")
		}

		prepArgs = append(prepArgs, "--ts-proto-auto-deps-path", c.ProtoDeps, "--ts-proto-auto-package-name", c.ProtoPackage)

		if c.ProtoNonRecursive && len(c.ProtoPeers) > 0 {
			values := anyStrs(c.ProtoPeers)
			peers := append([]string{"$_TS_PROTO_PEERS"}, values...)

			slices.Sort(peers)

			env.setString(envTsProtoPeers, strings.Join(values, " "))

			prepArgs = append(prepArgs, "--ts-proto-workspace-peers")
			prepArgs = append(prepArgs, strings.Fields(env.expand(strings.Join(slices.Compact(peers), " ")))...)
		}
	}

	slices.Sort(uris)
	slices.Sort(tarballs)

	for _, tarball := range tarballs {
		prepOutputs = append(prepOutputs, build(dir, "/__tarballs__/", tarball))
	}

	base, resources, _ := e.notsBaseArgs(globals)
	argv := na.chunkList(na.anyList(toolPath.any()), base, na.anyList(appendInternAnys(nil, prepArgs)...))
	cmd := Cmd{CmdArgs: argv, Env: envVarsVCS, Resources: resources}
	prepInputs = e.notsToolInputs(&cmd, prepInputs, env, policy)
	inputs := na.rootInputList(na.vfsList(prepInputs...))
	prep := NodeSpec{Node: Node{Platform: e.instance.Platform, Cmds: na.cmdList(cmd), Env: envVarsVCS, Inputs: inputs, Outputs: na.vfsList(prepOutputs...), KV: &KV{P: pkTSDep, PC: pcMagenta}, ForeignDepRefs: na.refList(toolRef), Requirements: e.notsRequirements(), Extra: &NodeExtra{ResourceURIs: make([]STR, len(uris)), KVExts: []KVExt{{Key: "text", Val: dir}}}}, input: InputSpec{roots: inputs}}

	for i, uri := range uris {
		prep.Extra.ResourceURIs[i] = internStr(uri)
	}

	if c.Hermetic || c.AutoProto {
		prep.DepRefs = na.refList(peerRefs...)
	}

	return notsPreparation{
		state:    NotsPrepared{Globals: globals, ConfigInputs: config.files, ToolRef: toolRef, ToolPath: toolPath, HasDependencies: hasDeps, HasPnpmHooks: config.hasHooks, Schema: e.d.moduleStmt.Schema},
		peerRefs: peerRefs, peerInputs: peerInputs, lateOutputs: na.vfsList(dedup(lateOutputs)...), node: prep,
	}
}

func (e *EmitContext) emitNotsBuild() *ModuleEmitResult {
	ctx, dir, c := e.ctx, e.instance.Path.relString(), e.d.nots
	na := ctx.na
	output := build(dir, "/output.tar")
	instance := e.instance

	instance.Language = LangTSPrepare

	prepare := e.genPeerModule(instance)

	if info := e.codegen.use(output); info != nil {
		state := info.nots()
		result := notsResult(output, info.ProducerRef, c, state.Globals)

		if files, ok := e.notsBuildFiles(dir); ok {
			result.TestSuites = e.notsBuildSuites(dir, state, files)
		} else {
			result.TestSuites = e.notsFailedBuildSuites(dir, state)
		}

		return result
	}

	var state *NotsPrepared
	var peerRefs, prepRefs []NodeRef
	var peerInputs, prepOutputs []VFS
	var lateOutputs []VFS

	if prepare.ARPath != nil {
		info := e.codegen.lookup(*prepare.ARPath)

		state, peerRefs, peerInputs = info.nots(), info.GeneratorRefs, info.notsInputs()
		lateOutputs = info.lateOutputs()
		prepRefs, prepOutputs = []NodeRef{prepare.ARRef}, []VFS{*prepare.ARPath}
	} else {
		p := e.notsPrepare()

		if p.state.ToolPath == 0 {
			return &ModuleEmitResult{}
		}

		state, peerRefs, peerInputs = &p.state, p.peerRefs, p.peerInputs
		lateOutputs = p.lateOutputs
	}

	var pj map[string]any

	if !c.AutoProto {
		pj = ctx.parsers.notsJSON(dir + "/package.json")
		if state.HasDependencies {
			lock := ctx.parsers.notsLockfileHeader(dir + "/pnpm-lock.yaml")
			if lock.invalidImporters != "" {
				throwFmt("Invalid importers in lockfile: %s", lock.invalidImporters)
			}
		}
	}

	globals, ok := e.bindNotsRuntime(pj, c, e.notsMetadata())

	if !ok {
		return &ModuleEmitResult{}
	}

	globals = append(globals, state.Globals...)
	toolRef, hasDeps := state.ToolRef, state.HasDependencies
	autotar := buildScriptsAutotarGendirsPy
	cmds := []Cmd{{CmdArgs: na.chunkList(na.anyList(wrapccPython3STR.any(), autotar.any(), strUnpack.any(), strExt.any(), strGentar.any())), Env: envVarsVCS, Cwd: build(dir).cwd()}}
	inputs := append([]VFS{autotar}, prepOutputs...)

	inputs = append(inputs, peerInputs...)

	buildFrom := slices.Clone(inputs)
	buildLeaves := append(slices.Clone(peerInputs), prepOutputs...)
	outputs := []VFS{output}

	if c.VCSInfo != "" && c.Kind != tokTsPackage {
		vcs := ldVcsInfoVFS
		vcsOut := build(dir, "/", c.VCSInfo)

		cmds = append(cmds, Cmd{CmdArgs: na.chunkList(na.anyList(wrapccPython3STR.any(), vcs.any(), strOutputJson.any(), strVcsVcsJson.any(), vcsOut.any())), Env: envVarsVCS})
		inputs = append(inputs, vcs)
		buildFrom = append(buildFrom, vcs)
		outputs = append(outputs, vcsOut)
	}

	if c.Bundle && hasDeps {
		bundle := "--nm-bundle yes"

		if c.ProductionBundle {
			bundle += " --nm-bundle-prod yes"
		}

		env := Environment{s: &e.frame.ifEnv}
		env.setString(envNotsNodeModulesBundleArg, bundle)
	}

	kind, command := pkTSLib, "build-library"

	if c.Kind == tokTsPackage {
		kind, command = pkTSPkg, "build-package"
	} else if c.Kind == tokProtoLibrary {
		kind, command = pkTSProto, "build-ts-proto"
	}

	args := []string{command}

	if c.HasOutputPrefix {
		prefix := c.OutputPrefix

		if prefix == "" {
			prefix = dir
		}

		args = append(args, "--output-prefix="+prefix)
	}

	args = append(args, "--output-file", output.string(), "--vcs-info", c.VCSInfo)
	args = append(args, c.BuildEnv...)

	outputs = append(outputs, build(dir, "/output.tar.uuid"))

	foreignRefs := []NodeRef{toolRef}
	toolInputs := []VFS{state.ToolPath}

	if c.Kind == tokProtoLibrary {
		protoArgs, protoInputs, protoRefs, protoLeaves, protocRef, protoGlobals := e.notsProtoInputs()
		globals = append(globals, protoGlobals...)
		foreignRefs = append(foreignRefs, protocRef)
		toolInputs = append(toolInputs, protoInputs[0])
		args = append(args, protoArgs...)
		inputs = append(inputs, protoInputs[1:]...)
		buildFrom = append(buildFrom, protoInputs[1:]...)
		peerRefs = append(slices.Clone(peerRefs), protoRefs...)
		inputs = append(inputs, protoLeaves...)
		buildFrom = append(buildFrom, protoLeaves...)
		buildLeaves = append(buildLeaves, protoLeaves...)
	} else {
		if len(c.Outputs) > 0 {
			args = append(args, "--outputs")
			args = append(args, c.Outputs...)
		}

		args = append(args, "--exclude-globs")
		args = append(args, c.BaseExcludes...)

		if !c.ConfiguredInputs {
			args = append(args, c.Excludes...)
		}

		if c.Kind != tokTsPackage {
			args = append(args, "--build-script", c.BuildScript)

			command := c.BuildCommand

			if c.AfterBuildCommand != "" {
				command += " && " + c.AfterBuildCommand
			}

			if command != "" {
				args = append(args, "--build-command", command)
			}
		}
	}

	sourceFiles, ok := e.notsBuildFiles(dir)

	if !ok {
		return e.emitFailedNotsBuild(output, state, globals, lateOutputs)
	}

	inputs = append(inputs, sourceFiles...)
	buildFrom = append(buildFrom, sourceFiles...)

	if c.Kind != tokProtoLibrary {
		inputs = append(inputs, source(dir, "/ya.make"), source(dir, "/package.json"))
		buildFrom = append(buildFrom, source(dir, "/ya.make"), source(dir, "/package.json"))
	}

	if c.Bundle && hasDeps {
		outputs = append(outputs, build(dir, "/workspace_node_modules.tar"))
	}

	globals = e.notsTestGlobals(globals)
	base, resources, nodejs := e.notsBaseArgs(globals)
	argv := na.chunkList(na.anyList(state.ToolPath.any()), base, na.anyList(appendInternAnys(nil, args)...))
	cmd := Cmd{CmdArgs: argv, Env: envVarsVCS, Resources: resources}
	env := Environment{s: &e.frame.ifEnv}
	runtimeStart := len(inputs)

	if state.HasPnpmHooks || hasDeps && !c.Hermetic {
		inputs = append(inputs, state.ConfigInputs...)
	}

	inputs = e.notsToolInputs(&cmd, inputs, env, e.notsPolicyPath(env))
	cmds = append(cmds, cmd)

	var copyResources []STR
	cmds, inputs, outputs, copyResources = e.appendNotsPostbuild(env, cmds, inputs, outputs)
	buildFrom = append(buildFrom, inputs[runtimeStart:]...)
	inputs = dedup(inputs)

	refs := append(slices.Clone(peerRefs), prepRefs...)

	if c.VCSInfo != "" {
		refs = append(refs, ctx.vcsRef)
	}

	nodeResources := usesPython3

	if len(copyResources) != 0 {
		nodeResources = resourceKeyUnion(nodeResources, copyResources)
	}

	n := NodeSpec{Node: Node{Platform: e.instance.Platform, Cmds: na.cmdList(cmds...), Env: envVarsVCS, Inputs: na.rootInputList(na.vfsList(inputs...)), Outputs: na.vfsList(outputs...), KV: &KV{P: kind, PC: pcMagenta}, ForeignDepRefs: na.refList(foreignRefs...), DepRefs: na.refList(dedupRefs(refs)...), Requirements: e.notsRequirements(), Resources: nodeResources}, input: InputSpec{roots: na.inputList(na.vfsList(dedup(buildFrom)...)), text: na.vfsList(sourceFiles...)}}
	ref := e.emitNotsNode(n, toolInputs...)
	info := e.codegen.lookup(output)

	builtState := *state
	builtState.BaseArgs, builtState.Globals, builtState.Nodejs = base, globals, nodejs
	info.attributes.nots.put(info.id, &builtState)
	info.GeneratorRefs = dedupRefs(append(slices.Clone(peerRefs), prepRefs...))
	info.attributes.notsInputs.put(info.id, dedup(buildLeaves))
	info.rareFields().LateOutputs = lateOutputs

	result := notsResult(output, ref, c, globals)

	result.TestSuites = e.notsBuildSuites(dir, &builtState, sourceFiles)

	return result
}

func (e *EmitContext) emitFailedNotsBuild(output VFS, state *NotsPrepared, globals []ResourceDecl, lateOutputs []VFS) *ModuleEmitResult {
	na := e.ctx.na
	node := e.configuredFailModule(output)

	if len(node.Cmds) == 0 {
		return &ModuleEmitResult{}
	}

	if len(node.Resources) != 0 {
		e.addNotsPythonSBOM(&node.Node)
	}

	e.resolveNodeCodegenDeps(&node)

	// The failed command keeps the module's peer outputs, including the
	// preparation variant's late workspace output. Their producers are known.
	var peerInputs []VFS
	var peerRefs []NodeRef

	for _, path := range dedup(lateOutputs) {
		if info := e.codegen.use(path); info != nil {
			peerInputs = append(peerInputs, path)
			peerRefs = append(peerRefs, info.ProducerRef)
		}
	}

	peerInputs = na.vfsList(peerInputs...)
	peerRefs = na.uniqueRefs(peerRefs)

	if len(peerInputs) != 0 {
		node.setRegularInputs(len(node.regularInputs()) + 1)
		node.Inputs = na.inputList(peerInputs, node.Inputs...)
		node.DepRefs = na.uniqueRefs(peerRefs, node.DepRefs)
	}

	ref := e.emitNotsOutput(&node.Node)
	info := e.codegen.mustInfo(output)
	builtState := *state
	builtState.Globals = e.notsTestGlobals(globals)
	dir := e.instance.Path.relString()

	if e.ctx.testMode && len(e.d.nots.Checks) != 0 {
		builtState.BaseArgs, _, builtState.Nodejs = e.notsBaseArgs(builtState.Globals)
	}

	info.attributes.nots.put(info.id, &builtState)
	info.GeneratorRefs = peerRefs
	info.attributes.notsInputs.put(info.id, peerInputs)
	info.rareFields().LateOutputs = lateOutputs

	result := notsResult(output, ref, e.d.nots, builtState.Globals)
	result.TestSuites = e.notsFailedBuildSuites(dir, &builtState)

	return result
}

func (e *EmitContext) notsFailedBuildSuites(dir string, state *NotsPrepared) []*TestSuite {
	if !e.ctx.testMode || len(e.d.nots.Checks) == 0 {
		return nil
	}

	c := e.d.nots

	// The suite can still run under keep-going with individual source files.
	return e.notsBuildSuites(dir, state, e.notsFiles(dir, c.Outputs, c.Excludes))
}

func (e *EmitContext) configuredFailModule(output VFS) NodeSpec {
	na := e.ctx.na
	env := Environment{s: &e.frame.ifEnv}
	var inputs []VFS
	var resources []STR
	var kv KV
	var extra *NodeExtra
	valid := true

	policy := substPolicy{command: true, emptyUnknown: true, literal: rootVar, rewrite: func(_ string, ref macroRef) (string, int) {
		switch {
		case ref.flags&modInput != 0:
			values := []string{ref.name}

			if !ref.raw {
				values = splitShellWords(env.expandVariable(env.string(internEnv(ref.name))))
			}

			var words []string

			for _, value := range values {
				file := e.notsToolInput(env.expandVariable(value))

				if ref.flags&modDirAllowed == 0 && e.ctx.fs.isSourceDirectory(file) {
					e.reportDirectoryInput("[unspecified macro]", "", file)
					valid = false

					break
				}

				inputs = append(inputs, file)

				if ref.flags&modHide == 0 {
					words = append(words, strconv.Quote(file.string()))
				}
			}

			return strings.Join(words, " "), ref.end
		case ref.flags&modKeyValue != 0:
			value := ref.name

			if !ref.raw {
				value = env.expand(env.string(internEnv(ref.name)))
			}

			key, value, _ := strings.Cut(value, " ")

			switch key {
			case "p":
				if index := slices.Index(procKindStr[:], value); index >= 0 {
					kv.P = ProcKind(index)

					return "", ref.end
				}
			case "pc":
				if index := slices.Index(pColorStr[:], value); index >= 0 {
					kv.PC = PColor(index)

					return "", ref.end
				}
			}

			if extra == nil {
				extra = &NodeExtra{}
			}

			extra.KVExts = append(extra.KVExts, KVExt{Key: key, Val: value})

			return "", ref.end
		case ref.flags&modHide != 0:
			return "", ref.end
		case !ref.raw && ref.name == "TARGET":
			return strconv.Quote(output.string()), ref.end
		case !ref.raw && ref.name == "YMAKE_PYTHON3":
			resources = usesPython3

			return wrapccPython3STR.string(), ref.end
		default:
			return "", 0
		}
	}}
	command := substMacroDeeply(env.string(internEnv("FAIL_MODULE_CMD")), nil, env, nil, &policy)
	var cmds []Cmd
	var args []ANY
	flush := func() {
		if len(args) != 0 {
			cmds = append(cmds, Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: envVarsVCS})
			args = args[:0]
		}
	}

	if !valid || !eachShellToken(command, 0, true, func(word STR) {
		if word == 0 {
			flush()
		} else {
			args = append(args, pathAny(word))
		}
	}) {
		return NodeSpec{}
	}

	flush()

	return NodeSpec{Node: Node{Platform: e.instance.Platform, Cmds: na.cmdList(cmds...), Env: envVarsVCS,
		Inputs: na.rootInputList(na.vfsList(dedup(inputs)...)), Outputs: na.vfsList(output), KV: &kv, Extra: extra, Resources: resources}}
}

func notsEscapeSpaces(value string) string {
	const root = "${ARCADIA_ROOT}/"

	var escaped strings.Builder

	if !strings.HasPrefix(value, root) {
		escaped.WriteString(root)
	}

	start := 0

	for i := 0; i < len(value); i++ {
		// The root prefix after a space starts the next entry.
		if value[i] == ' ' && !strings.HasPrefix(value[i+1:], root) {
			escaped.WriteString(value[start:i])
			escaped.WriteString(`\ `)
			start = i + 1
		}
	}

	if escaped.Len() == 0 {
		return value
	}

	escaped.WriteString(value[start:])

	return escaped.String()
}

func (e *EmitContext) notsBuildFiles(dir string) ([]VFS, bool) {
	c := e.d.nots

	if !c.ConfiguredInputs {
		return e.notsFiles(dir, c.Outputs, c.Excludes), true
	}

	env := Environment{s: &e.frame.ifEnv}
	value := env.expandVariable(env.string(envTsGlobFiles))

	if value == "" {
		return nil, true
	}

	files := make([]VFS, 0, strings.Count(value, " ")+1)

	producersDeclared := false
	declareProducers := func() {
		if !producersDeclared {
			producersDeclared = true
			e.emitDeclaredProducers(nil)
		}
	}

	add := func(word string) bool {
		file, rooted := moduleRootedVFS(dir, word)
		var isDir bool

		if !rooted {
			file, isDir = e.notsRelativeTextInput(word, declareProducers)
		} else if file.isSource() {
			isDir = e.ctx.fs.isSourceDirectory(file)
		} else if e.codegen.lookup(file) == nil {
			declareProducers()

			if e.codegen.lookup(file) == nil {
				e.ctx.onWarn(Warn{Kind: WarnMissingProducer, Where: makeFileWhere(dir), Error: "cannot find source file: " + ymakeVFS(file)})
			}
		}

		if isDir {
			e.reportDirectoryInput("[unspecified macro]", "$L/TEXT/", file)

			return false
		}

		files = append(files, file)

		return true
	}

	if strings.ContainsAny(value, `\'"`) {
		ok := true

		eachQuotedWord(value, 0, func(word STR) {
			if ok {
				ok = add(word.string())
			}
		})

		if !ok {
			return nil, false
		}
	} else {
		for word := range strings.FieldsFuncSeq(value, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\r' || r == '\n'
		}) {
			if !add(word) {
				return nil, false
			}
		}
	}

	return files, true
}

func (e *EmitContext) notsRelativeTextInput(name string, declareProducers func()) (VFS, bool) {
	// Command inputs resolve the first existing entry before checking its type.
	resolveIn := func(dir VFS) (VFS, bool) {
		if dir.isBuild() {
			file := buildJoinClean(dir.relString(), name)

			if e.codegen.lookup(file) == nil {
				declareProducers()

				if e.codegen.lookup(file) == nil {
					return 0, false
				}
			}

			return file, false
		}

		present, isDir := e.ctx.fs.exists(dir.rel(), name)

		if !present {
			return 0, false
		}

		file := sourceJoinClean(dir.relString(), name)

		if !isDir {
			e.ctx.fs.noteFile(file)
		}

		return file, isDir
	}

	module := e.instance.Path

	if file, isDir := resolveIn(module); file != 0 {
		return file, isDir
	}

	for _, dir := range e.d.srcDirs {
		if file, isDir := resolveIn(dir); file != 0 {
			return file, isDir
		}
	}

	if file, isDir := resolveIn(srcRootDirVFS); file != 0 {
		return file, isDir
	}

	if file, _ := resolveIn(module.rel().build()); file != 0 {
		return file, false
	}

	if file, _ := resolveIn(bldRootDirVFS); file != 0 {
		return file, false
	}

	return sourceJoinClean(module.relString(), name), false
}

func (e *EmitContext) emitNotsTest() *ModuleEmitResult {
	dir, c, na := e.instance.Path.relString(), e.d.nots, e.ctx.na
	args := e.d.moduleStmt.Args
	relative := false
	target := ""

	for _, arg := range args {
		if arg == kwRELATIVE.any() {
			relative = true
		} else {
			target = arg.string()
		}
	}

	if target == "" || target == "." || target == "./" || relative && c.Kind == tokTsTestFor {
		throwFmt("%s: %s requires a tested module path", dir, c.Kind.string())
	}

	if relative {
		target = path.Join(dir, target)
	}

	instance := e.derivePeerInstance(target)

	if c.Kind == tokTsTestFor {
		instance.Language = LangTSPrepare
	}

	result := e.genPeerModule(instance)
	refs := []NodeRef{result.ARRef}

	var inputs []VFS

	if result.ARPath != nil {
		inputs = append(inputs, *result.ARPath)

		if info := e.codegen.lookup(*result.ARPath); info != nil {
			refs = append(refs, info.GeneratorRefs...)
			inputs = append(inputs, info.notsInputs()...)
		}
	}

	name := strings.ReplaceAll(archiveTailFor(dir), "/", "-")
	kind := pkTSJest

	if c.Kind == tokTsTestFor {
		bridge := build(dir, "/", name, ".test_for.prepare_deps.fake")
		ref := e.emitNotsTouch(bridge, refs, inputs, &KV{P: pkUN, PC: pcLightCyan})

		refs = append(refs, ref)
		inputs = append(inputs, bridge)
		kind = pkTSTest
	} else {
		name += ".ts_test.fake"

		testInputs := e.notsTestInputs(target)

		inputs = append(inputs, testInputs...)
	}

	output := build(dir, "/", name)
	ref := e.emitNotsTouch(output, na.refList(dedupRefs(refs)...), inputs, &KV{P: kind, PC: pcMagenta})
	emitted := notsResult(output, ref, c, result.ResourceGlobalClosure)

	emitted.TestSuites = e.notsForSuites(target, ref, result.ResourceGlobalClosure)

	return emitted
}

func (e *EmitContext) notsTestInputs(target string) []VFS {
	c, dir := e.d.nots, e.instance.Path.relString()

	var files []VFS

	testPattern := notsGlob("**/*.(test|spec).(ts|tsx|mts|cts|js|jsx|mjs|cjs)")
	mockPattern := notsGlob("**/__mocks__/*")
	hasTests := false

	for _, testDir := range c.TestDirs {
		base := path.Join(dir, testDir)

		e.ctx.fs.walk(base, func(rel string, isDir bool) bool {
			if isDir {
				return true
			}

			local := strings.TrimPrefix(rel, base+"/")
			isTest := testPattern.match(local)

			if isTest || mockPattern.match(local) {
				files = append(files, source(rel))
				hasTests = hasTests || isTest
			}

			return false
		})
	}

	if e.ctx.testMode && hasTests {
		config := path.Join(dir, c.TestConfig)

		if c.TestConfig == "" {
			name := "jest.config.js"

			if c.Kind == tokTsTestVitestFor {
				name = "vitest.config.ts"
			}

			config = path.Join(target, name)
		}

		files = append(files, source(config))
	}

	ctx := newScanContext(e.ctx.na, e.ctx.parsers, nil, nil, nil, nil)

	var inputs []VFS

	for _, file := range dedup(files) {
		inputs = append(inputs, file)

		view := e.scanner.walkClosure(file, ctx, scanDomainAux)

		for _, bucket := range view.bucketList() {
			inputs = append(inputs, bucket...)
		}
	}

	return dedup(inputs)
}

func (e *EmitContext) emitNotsTouch(output VFS, refs []NodeRef, inputs []VFS, kv *KV) NodeRef {
	na := e.ctx.na
	script := buildScriptsTouchPy

	return e.emitNotsNode(NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(wrapccPython3STR.any(), script.any(), output.any())), Env: envVarsVCS}),
		Env:  envVarsVCS, Inputs: na.rootInputList(na.vfsList(dedup(inputs)...), na.vfsList(script)), Outputs: na.vfsList(output), KV: kv,
		DepRefs: na.refList(dedupRefs(refs)...), Resources: usesPython3,
		Requirements: &Requirements{CPU: 1, RAM: 32, Network: nwRestricted}},
	})
}

func notsGlob(pattern string) *globMatcher {
	id := internStr(pattern)

	if matcher, ok := notsGlobMemo.get(id); ok {
		return matcher
	}

	var b strings.Builder
	b.WriteString("^")

	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				i++

				if i+1 < len(pattern) && pattern[i+1] == '/' {
					b.WriteString("(?:.*/)?")
					i++
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '(', ')', '|':
			b.WriteByte(pattern[i])
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}

	b.WriteString("$")

	matcher := newGlobMatcher(b.String())

	notsGlobMemo.put(id, matcher)

	return matcher
}

func notsAllSourceFiles(fs *Tree, dir string) []VFS {
	var files []VFS

	fs.walk(dir, func(rel string, isDir bool) bool {
		local := strings.TrimPrefix(rel, dir+"/")

		if isDir {
			return local != "node_modules" && local != ".idea" && local != ".vscode"
		}

		files = append(files, source(rel))

		return false
	})

	slices.SortFunc(files, func(a, b VFS) int { return strings.Compare(a.relString(), b.relString()) })

	return files
}
