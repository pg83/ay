package main

import (
	"fmt"
	"slices"
	"strings"
)

func (e *EmitContext) genPeerModule(instance ModuleInstance) *ModuleEmitResult {
	result := genModule(e.ctx, instance)

	// A peer whose tags the module does not take has no variant for it: the caller reports
	// it as an incompatible PEERDIR.
	if result == nil {
		return nil
	}

	e.recordPeerModule(result)

	return result
}

func (e *EmitContext) recordPeerModule(result *ModuleEmitResult) {
	e.ctx.consumeModuleWarnings(result)

	if e.ctx.peerTests || e.instance.Platform != e.ctx.host {
		e.frame.testPeers = append(e.frame.testPeers, result)
	}
}

func (ctx *GenCtx) prepareDiscoveredModuleTests(discovered []DiscoveredTargets) []*TestSuite {
	if len(ctx.testRoots) == 0 {
		return nil
	}

	groups := map[VFS][]*ModuleEmitResult{}
	live := ctx.emit.reachableNodes(ctx.emit.publicationFrontier())

	var projects []VFS
	var visit func(*ModuleEmitResult)

	ctx.discoverEpoch++

	visit = func(result *ModuleEmitResult) {
		if result.discoverEpoch == ctx.discoverEpoch {
			return
		}

		result.discoverEpoch = ctx.discoverEpoch

		if ctx.peerTests {
			for _, peer := range result.testPeers {
				visit(peer)
			}
		}

		if project := result.testProject; project != 0 {
			if _, ok := groups[project]; !ok {
				projects = append(projects, project)
			}

			groups[project] = append(groups[project], result)
		}
	}

	visitRoot := func(result *ModuleEmitResult) {
		if result.ModuleStmtName == tokPy2Library && ctx.moduleNameVFS(result.testProject) == tokPy23Library &&
			(result.ARRef == 0 || !live.has(uint32(result.ARRef))) && (result.GlobalRef == nil || !live.has(uint32(*result.GlobalRef))) {
			return
		}

		visit(result)
	}

	if ctx.testMode {
		rootProjects := map[VFS][]*ModuleEmitResult{}

		for _, result := range ctx.testRoots {
			rootProjects[result.testProject] = append(rootProjects[result.testProject], result)
		}

		for _, targets := range discovered {
			for _, project := range targets.TestOrder {
				for _, result := range rootProjects[project] {
					visitRoot(result)
				}

				delete(rootProjects, project)
			}
		}
	}

	for _, result := range ctx.testRoots {
		visitRoot(result)
	}

	var javaSuites []*TestSuite

	own := newSuiteIndex()

	for _, project := range projects {
		javaStart := len(javaSuites)

		for _, result := range groups[project] {
			var suites []*TestSuite

			if result.java != nil {
				for _, suite := range ctx.javaTestSuites(result.java) {
					if !mergeCheckSuite(javaSuites[javaStart:], suite) {
						javaSuites = append(javaSuites, suite)
					}
				}

				suites = ctx.javaCPPStyleSuites(result.java)
			} else {
				suites = ctx.moduleTestSuites(result)
			}

			for _, suite := range suites {
				own.add(suite)
			}
		}
	}

	suites := append(javaSuites, own.suites...)

	if len(suites) == 0 {
		return nil
	}

	prepared := suites[:0]

	for _, suite := range suites {
		ctx.prepareTestDependencies(suite)

		if err := ctx.testDataReadError(suite); err != nil {
			ctx.onWarn(Warn{Kind: WarnModuleFailed, Message: fmt.Sprintf("suite configuration failed for %s: %s", suite.projectPath.string(), err)})

			continue
		}

		prepared = append(prepared, suite)
	}

	return prepared
}

func (ctx *GenCtx) emitDiscoveredModuleTests(suites []*TestSuite) {
	if len(suites) == 0 {
		return
	}

	suites = ctx.resolvedTestSuites(suites)

	outputs, mainOutputs := ctx.projectModuleIndex(suites)

	for _, suite := range suites {
		if suite.importCheckEnv && ctx.testSuiteSelected(suite) && len(outputs[suite.projectPath.source()]) == 0 {
			ctx.onWarn(Warn{Kind: WarnTestDependency, Message: fmt.Sprintf("cannot resolve project dependency %s for import_test", suite.projectPath.string())})

			continue
		}

		for _, project := range suite.dependencyProjects {
			suite.deps = append(suite.deps, mainOutputs[project]...)
		}

		if suite.projectBuildDeps {
			suite.deps = append(suite.deps, outputs[suite.projectPath.source()]...)
		}

		if suite.frontend {
			suite.deps = ctx.emit.tsTransientDeps(suite.deps)
		}

		for _, ref := range ctx.emitTestSuite(suite) {
			ctx.emit.result(ref)
			ctx.emit.testRequired.add(uint32(ref))

			for _, dependency := range suite.deps {
				ctx.emit.testRequired.add(uint32(dependency))
			}
		}
	}
}

func (ctx *GenCtx) resolvedTestSuites(suites []*TestSuite) []*TestSuite {
	var live *BitSet

	resolved := suites[:0]

	for _, suite := range suites {
		if len(suite.unpublishedDeps) == 0 || !ctx.testSuiteSelected(suite) {
			resolved = append(resolved, suite)

			continue
		}

		if live == nil {
			reachable := ctx.emit.reachableNodes(ctx.emit.publicationFrontier())

			live = &reachable
		}

		missing := false

		for _, dependency := range suite.unpublishedDeps {
			output := testDependencyOutput(dependency.result)
			info, _ := ctx.scannerFor(dependency.instance).codegen.byRel.get(output.rel())

			if !live.has(uint32(info.ProducerRef)) {
				missing = true

				ctx.onWarn(Warn{Kind: WarnTestDependency, Message: fmt.Sprintf("Cannot resolve dependency '%s' for test '%s (%s)'", output.relString(), suite.projectPath.string(), suite.name.string())})
			}
		}

		if missing {
			ctx.onWarn(Warn{Kind: WarnTestDependency, Message: fmt.Sprintf("Skipping test '%s (%s)' due to unresolved dependencies", suite.projectPath.string(), suite.name.string())})

			continue
		}

		resolved = append(resolved, suite)
	}

	return resolved
}

func (ctx *GenCtx) testDataReadError(suite *TestSuite) error {
	if ctx.tests.cacheTests && ctx.testSuiteSelected(suite) {
		for _, entry := range suite.data {
			if rel, ok := strings.CutPrefix(entry, "arcadia/"); ok {
				if err := ctx.fs.testDataReadError(rel); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

// BaseFrontendSuite.setup_dependencies (devtools/ya/test/test_types/ts_test.py): ymake
// propagates the dependencies of TS modules (.PEERDIR_POLICY=as_build_from,
// .NODE_TYPE=Bundle), so a test that depends on the node of a TS module also depends on the
// TS modules that node depends on, one level down (_propagate_ts_transient_deps): the
// output.tar of a peer brings its pnpm-workspace.yaml.
func (e *StreamingEmitter) tsTransientDeps(deps []NodeRef) []NodeRef {
	tsModule := func(tag string) bool {
		return tag == "ts" || tag == "ts_proto" || tag == "ts_proto_from_schema" || tag == "ts_proto_auto"
	}

	present := make(map[NodeRef]bool, len(deps))

	for _, dep := range deps {
		present[dep] = true
	}

	seen := map[NodeRef]bool{}
	out := slices.Clip(deps)

	for _, dep := range deps {
		node := e.nodes.s[dep]

		if node == nil || !tsModule(e.tsModuleTags[dep]) {
			continue
		}

		for transient := range node.buildDeps(e.fetchRefs) {
			if present[transient] || seen[transient] {
				continue
			}

			seen[transient] = true

			if tag, ok := e.tsModuleTags[transient]; ok && (tsModule(tag) || tag == "ts_prepare_deps") {
				out = append(out, transient)
			}
		}
	}

	return out
}
