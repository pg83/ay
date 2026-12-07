package main

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

func (e *EmitContext) notsTestGlobals(globals []ResourceDecl) []ResourceDecl {
	for _, check := range e.d.styleChecks {
		for _, resource := range check.Resources {
			peer := e.genPeerModule(e.derivePeerInstance(resource.peer.string()))

			globals = append(globals, peer.ResourceGlobalClosure...)
		}
	}

	if peerYaMakeExists(e.ctx.fs, buildPlatformPythonYmakePython3) {
		res := genModule(e.ctx, e.derivePeerInstance("build/platform/python/ymake_python3"))

		globals = append(globals, res.ResourceGlobalClosure...)
	}

	seen := map[STR]bool{}
	out := make([]ResourceDecl, 0, len(globals))

	for _, decl := range globals {
		if !seen[decl.GlobalVar] {
			seen[decl.GlobalVar] = true
			out = append(out, decl)
		}
	}

	return out
}

func (e *EmitContext) notsAllFiles(dir string) []VFS {
	info := e.codegen.lookup(build(dir, "/package.json"))

	if info == nil {
		return notsAllSourceFiles(e.ctx.fs, dir)
	}

	state := info.nots()

	if !state.SourcesLoaded {
		state.SourceFiles = notsAllSourceFiles(e.ctx.fs, dir)
		state.SourcesLoaded = true
	}

	return state.SourceFiles
}

func (e *EmitContext) notsFiles(dir string, outputs, excludes []string) []VFS {
	patterns := append(slices.Clone(e.d.nots.BaseExcludes), excludes...)

	for _, output := range outputs {
		patterns = append(patterns, strings.Trim(output, "/")+"/**/*")
	}

	return notsFilterFiles(e.notsAllFiles(dir), dir, patterns)
}

func notsFilterFiles(files []VFS, dir string, excludes []string) []VFS {
	out := slices.Clone(files)

	for _, exclude := range excludes {
		pattern := notsGlob(exclude)

		out = slices.DeleteFunc(out, func(file VFS) bool { return pattern.match(strings.TrimPrefix(file.relString(), dir+"/")) })
	}

	return out
}

func (e *EmitContext) notsSuite(name string, globals []ResourceDecl, meta TestMeta) *TestSuite {
	nameID := internStr(name)
	s := &TestSuite{p: e.instance.Platform, projectPath: e.instance.Path.rel(), name: nameID, testType: nameID, ciType: strTest, globals: globals, noCleanEnvironment: true}

	s.applyTestMeta(meta, false)
	s.split = 1

	return s
}

func (e *EmitContext) notsSuitePeers(target string) []string {
	pm := e.ctx.parsers
	return pm.notsPeers(target, pm.notsJSON(target+"/package.json"))
}

func (e *EmitContext) notsSuiteDependencies(target string, peers []string, legacyRecipeTool bool) []NodeRef {
	prepare := e.codegen.use(build(target, "/package.json"))
	refs := []NodeRef{prepare.ProducerRef}

	if legacyRecipeTool {
		refs = append(refs, prepare.nots().ToolRefs...)
	}

	for _, peer := range peers {
		info := e.codegen.use(build(peer, "/output.tar"))

		refs = append(refs, info.ProducerRef)

		for _, input := range info.notsInputs() {
			if dep := e.codegen.lookup(input); dep != nil && dep.nots() != nil {
				refs = append(refs, dep.ProducerRef)
			}
		}

		if info.nots().Schema {
			instance := e.notsPeerInstance(peer)

			instance.Language = LangProtoDescriptions

			result := genModule(e.ctx, instance)

			if result.ARPath != nil {
				refs = append(refs, result.ARRef)
			}
		}
	}

	return dedupRefs(refs)
}

func notsRecipeArgs(args []ANY, globals []ResourceDecl) string {
	out := make([]string, len(args))

	for i, arg := range args {
		out[i] = notsRecipeArgument(arg.string(), globals)
	}

	return strings.Join(out, " ")
}

func notsRecipeArgument(arg string, globals []ResourceDecl) string {
	for _, decl := range globals {
		arg = strings.ReplaceAll(arg, decl.Value.string(), "$"+decl.GlobalVar.string())
	}

	return strings.ReplaceAll(strings.ReplaceAll(arg, "$(S)", "$ARCADIA_ROOT"), "$(B)", "$ARCADIA_BUILD_ROOT")
}

func (e *EmitContext) notsRecipes(builder, target string, head []ANY, globals []ResourceDecl, extract, output, userFirst bool) string {
	var recipes []string

	if userFirst {
		recipes = append(recipes, e.d.test.recipes...)
	}

	if extract {
		layer := "workspace_node_modules.tar"
		extra := ""

		if e.d.nots.Hermetic {
			layer = "node_modules.layer"

			for _, decl := range globals {
				if decl.Name == kwSQUASHFS_TOOLS {
					extra = " --squashfs-tools-path $" + decl.GlobalVar.string()
				}
			}
		}

		recipes = append(recipes, builder+" extract-node-modules "+target+" "+layer+extra)
	} else {
		recipes = append(recipes, builder+" install-node-modules "+notsRecipeArgs(head, globals)+" --nm-bundle no --for-path "+target)
	}

	if output {
		recipes = append(recipes, builder+" extract-output-tars "+target)
	}

	if !userFirst {
		recipes = append(recipes, e.d.test.recipes...)
	}

	return testRecipes(recipes)
}

func (e *EmitContext) notsCheckSuites(target string, globals []ResourceDecl, files []VFS, head []ANY, node string) []*TestSuite {
	if !e.ctx.testMode || len(files) == 0 || len(e.d.nots.Checks) == 0 {
		return nil
	}

	checks, globals := e.notsDartChecks(target, node, head, globals)

	if len(checks) == 0 {
		return nil
	}

	var suites []*TestSuite

	names := make([]string, len(files))
	var related []ANY

	for i, file := range files {
		names[i] = strings.TrimPrefix(file.relString(), target+"/")
		related = append(related, file.any())
	}

	// TsCheckSuite sorts the module-relative file list from DART for the runner.
	slices.Sort(names)

	related = sortedUniqueByText(append(related, source(target, "/package.json").any()))

	deps := e.notsSuiteDependencies(target, e.notsSuitePeers(target), false)

	for _, check := range checks {
		kind, ciType := "test", "test"

		if check.Lint {
			kind, ciType = "lint", "style"
		}

		name := "ts_" + kind + "_" + notsScriptName(check.Script)
		s := e.notsSuite(name, globals, check.meta)

		s.deps = slices.Clone(deps)

		if check.recipeTool != 0 {
			s.deps = append(s.deps, check.recipeTool)
		}

		if e.d.nots.Kind == tokTsTestFor && e.d.nots.DependsOnBuild {
			s.depends = append(slices.Clone(s.depends), internStr(target))
		}

		s.ciType = internStr(ciType)
		s.noRetries = true

		if check.Medium {
			s.size, s.timeout = strMedium, 600
		} else if check.Lint {
			s.size, s.timeout = strSmall, 60
		}

		for key, value := range map[string]string{"cpu": "4", "ram": "16", "ram_disk": "4"} {
			if _, exists := s.requirements[key]; !exists {
				s.requirements[key] = value
			}
		}

		s.relatedPaths = append(slices.Clone(related), sortedUniqueByText(s.relatedPaths)...)
		s.runCmd = func(work string, _ TestChunk) []ANY {
			args := []string{testToolHostPath, "run_ts_check", "--source-root", testSourceRoot, "--build-root", testBuildRoot, "--output-dir", work + "/testing_out_stuff", "--tracefile", work + "/ytest.report.trace", "--log-path", work + "/testing_out_stuff/ts-check.log", "--target_path", target, "--nodejs", node, "--script-name", check.Script}

			if check.Command != "" {
				args = append(args, "--command", check.Command)
			}

			args = append(args, "--test-type", s.testType.string())
			args = append(args, names...)

			return testArgs(args)
		}
		suites = append(suites, s)
	}

	return suites
}

func (e *EmitContext) notsBuildSuites(dir string, state *NotsPrepared, files []VFS) []*TestSuite {
	if !e.ctx.testMode || e.d.nots.Kind == tokProtoLibrary {
		return nil
	}

	head := state.BaseArgs
	suites := e.notsCheckSuites(dir, state.Globals, files, head, state.Nodejs)

	if !isNotsLegacyModule(e.d.nots.Kind) {
		return suites
	}

	return append(suites, e.notsLegacyStyles(dir, state, head, files)...)
}

func (e *EmitContext) notsForSuites(target string, ref NodeRef, globals []ResourceDecl) []*TestSuite {
	if !e.ctx.testMode {
		return nil
	}

	prepare := e.codegen.lookup(build(target, "/package.json"))

	if prepare == nil || prepare.nots() == nil {
		return nil
	}

	c := e.d.nots
	pj := e.ctx.parsers.notsJSON(target + "/package.json")
	config := *c

	if c.Kind != tokTsTestFor {
		config.Hermetic = false
	}

	ownGlobals, ok := e.bindNotsRuntime(pj, &config, e.notsMetadata())

	if !ok {
		return nil
	}

	globals = e.notsTestGlobals(append(ownGlobals, globals...))
	head, _, node := e.notsBaseArgs(globals)

	if c.Kind == tokTsTestFor {
		return e.notsCheckSuites(target, globals, e.notsFiles(target, nil, c.Excludes), head, node)
	}

	name := "jest"

	if c.Kind == tokTsTestVitestFor {
		name = "vitest"
	}

	s := e.notsSuite(name, globals, e.d.test)

	peers := e.notsSuitePeers(target)
	e.ctx.recordConfiguration(e.instance, nil, nil, internStrs(peers))
	s.deps = append(e.notsSuiteDependencies(target, peers, true), ref)
	s.runInputs = []VFS{e.instance.Path}
	s.supportsCanonization = true
	s.smoothShutdown = []string{"SIGUSR2"}
	s.inputNames = []STR{internV(target, "/package.json")}
	s.recipes = e.notsRecipes(notsBuilderDir+"/builder", target, head, globals, false, true, false)

	testConfig := name + ".config.js"

	if name == "vitest" {
		testConfig = "vitest.config.ts"
	}

	if c.TestConfig != "" {
		testConfig = strings.TrimPrefix(path.Join(e.instance.Path.relString(), c.TestConfig), target+"/")
	}

	tsconfig := c.Configs[0]

	if c.ConfigChanged {
		tsconfig = strings.TrimPrefix(path.Join(e.instance.Path.relString(), tsconfig), target+"/")
	}

	var dataDirs []string

	for _, glob := range c.TestData {
		for _, file := range globMatch(e.ctx.fs, path.Join(e.instance.Path.relString(), glob)) {
			dataDirs = append(dataDirs, path.Dir(file))
		}
	}

	dataDirs = sortedUnique(dataDirs)
	s.runCmd = func(work string, _ TestChunk) []ANY {
		args := []string{testToolHostPath, "run_" + name, "--source-root", testSourceRoot, "--build-root", testBuildRoot, "--project-path", s.projectPath.string(), "--test-work-dir", work, "--output-dir", work + "/testing_out_stuff", "--tracefile", work + "/ytest.report.trace", "--test-for-path", build(target).string(), "--node-path", build(target, "/node_modules").string(), "--nodejs", node}

		if len(dataDirs) > 0 {
			args = append(args, "--test-data-dirs")
			args = append(args, dataDirs...)
		}

		args = append(args, "--config", testConfig, "--ts-config-path", tsconfig, "--timeout", strconv.Itoa(s.timeout), "--verbose")

		return testArgs(args)
	}

	return []*TestSuite{s}
}

func (e *EmitContext) notsLegacyStyles(dir string, state *NotsPrepared, head []ANY, sourceFiles []VFS) []*TestSuite {
	c := e.d.nots
	excludes := append([]string{"(build|dist|bundle|.next)/**/*"}, c.Excludes...)
	all := notsFilterFiles(e.notsAllFiles(dir), dir, excludes)

	var checks []struct{ name, config, pattern string }

	if e.d.noLint != "none" {
		config := c.ESLintConfig

		if config == "" {
			config = ".eslintrc.js"
		}

		checks = append(checks, struct{ name, config, pattern string }{"eslint", config, "**/*.(ts|tsx|js|jsx)"})
	}

	if c.Typecheck {
		config := c.TypecheckConfig

		if config == "" {
			config = c.Configs[0]
		}

		checks = append(checks, struct{ name, config, pattern string }{"tsc_typecheck", config, "**/*"})
	}

	if c.StylelintConfig != "" {
		checks = append(checks, struct{ name, config, pattern string }{"ts_stylelint", c.StylelintConfig, "**/*.(css|scss|less)"})
	}

	if c.BiomeConfig != "" {
		checks = append(checks, struct{ name, config, pattern string }{"ts_biome", c.BiomeConfig, "**/*.(ts|tsx|js|jsx|css|json|gql|graphql)"})
	}

	var suites []*TestSuite
	var deps []NodeRef

	node := state.Nodejs

	for _, check := range checks {
		pattern := notsGlob(check.pattern)

		var files []string
		var related []ANY

		candidates := all

		if check.name == "tsc_typecheck" {
			candidates = sourceFiles
		}

		for _, file := range candidates {
			rel := strings.TrimPrefix(file.relString(), dir+"/")

			if pattern.match(rel) {
				files = append(files, rel)
				related = append(related, file.any())
			}
		}

		if len(files) == 0 {
			continue
		}

		if check.name == "tsc_typecheck" {
			if message := notsTypecheckConfigError(e.ctx.fs, dir, c, check.config); message != "" {
				e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(dir), Error: message})

				continue
			}
		}

		if check.name == "eslint" {
			if present, _ := e.ctx.fs.exists(srcRootRel, path.Join(dir, check.config)); !present {
				where := makeFileWhere(dir)

				e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "Unexpected error while creating dart record Exception('eslint config not found: " + check.config + "'), field ESLINT_CONFIG_PATH"})
				e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: where, Error: "'NoneType' object does not support item assignment"})

				return nil
			}
		}

		if tool, macro := notsMissingConfigNames(check.name); tool != "" {
			if present, _ := e.ctx.fs.exists(srcRootRel, path.Join(dir, check.config)); !present {
				e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(dir), Error: "Config for " + tool + " not found: " + check.config + ".\nSet the correct value in `" + macro + "(<config_filename>)` macro in the `ya.make` file."})
			}
		}

		if deps == nil {
			peers := e.notsSuitePeers(dir)
			e.ctx.recordConfiguration(e.instance, nil, nil, internStrs(peers))
			deps = e.notsSuiteDependencies(dir, peers, true)
		}
		s := e.notsSuite(check.name, state.Globals, e.d.test)

		s.ciType = strStyle
		s.relatedPaths = sortedUniqueByText(append(related, source(path.Join(dir, check.config)).any(), source(dir, "/package.json").any()))
		s.runInputs = []VFS{build(dir, "/package.json")}
		s.deps = slices.Clone(deps)
		s.runCwd = build(dir).string()
		s.recipes = e.notsRecipes(notsBuilderDir+"/builder", dir, head, state.Globals, false, check.name == "ts_biome", true)
		s.runCmd = func(work string, _ TestChunk) []ANY {
			args := []string{testToolHostPath, "run_" + check.name, "--source-root", testSourceRoot, "--build-root", testBuildRoot}

			switch check.name {
			case "eslint":
				args = append(args, "--source-folder-path", dir, "--nodejs", node, "--eslint-config-path", check.config, "--ts-config-path", c.Configs[0], "--tracefile", work+"/ytest.report.trace")
			case "tsc_typecheck":
				args = append(args, "--source-folder-path", dir, "--nodejs", node, "--ts-config-path", check.config, "--tracefile", work+"/ytest.report.trace", "--log-path", work+"/testing_out_stuff/run_tsc_typecheck.log")
			default:
				args[1] = "run_biome"

				if check.name == "ts_stylelint" {
					args[1] = "run_stylelint"
				}

				args = append(args, "--project-path", dir, "--nodejs-dir", node, "--test-config", check.config, "--trace", work+"/ytest.report.trace")
			}

			for _, file := range files {
				if check.name == "tsc_typecheck" && !slices.Contains([]string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}, path.Ext(file)) {
					continue
				}

				args = append(args, file)
			}

			return testArgs(args)
		}
		suites = append(suites, s)
	}

	return suites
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

func notsMissingConfigNames(check string) (string, string) {
	switch check {
	case "ts_stylelint":
		return "stylelint", "TS_STYLELINT"
	case "ts_biome":
		return "biome", "TS_BIOME"
	}

	return "", ""
}

func notsTypecheckConfigError(fs *Tree, dir string, c *NotsModule, config string) string {
	switch {
	case len(c.TypecheckConfigs) > 1:
		return "You have set several tsconfig files for TS_TYPECHECK: " + pyListRepr(c.TypecheckConfigs) + ". Only one tsconfig is allowed for `TS_TYPECHECK(<config_filename>)` macro."
	case len(c.TypecheckConfigs) == 0 && len(c.Configs) > 1:
		macros := make([]string, len(c.Configs))

		for i, config := range c.Configs {
			macros[i] = "TS_TYPECHECK(" + config + ")"
		}

		return "Module uses several tsconfig files, specify which one to use for typecheck: " + strings.Join(macros, " or ")
	}

	if present, _ := fs.exists(srcRootRel, path.Join(dir, config)); !present {
		return "tsconfig for typecheck not found: " + config
	}

	return ""
}
