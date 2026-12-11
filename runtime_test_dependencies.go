package main

import (
	"path"
	"slices"
	"strings"
)

type TestDependencyModule struct {
	instance     ModuleInstance
	bundle       bool
	complete     bool
	sharedObject bool
	unrollBundle bool
	includePeers bool
	final        bool
	multimodule  bool
	fake         bool
	peers        []TestBuildDependency

	peerInstances []ModuleInstance
}

func (e *EmitContext) recordTestDependencyModule(result *ModuleEmitResult, declaration TOK, env Environment) {
	d := e.d
	name := d.unit.Type
	bundle := isUnionModule(name) || name == tokPackageFinal || name == tokCiGroup || name == tokGenLibrary || name == tokGoLibrary || e.instance.Language == LangDescProto || d.nots != nil
	complete := isProgramModuleType(name) || testDependencySharedObject(name) || name == tokDllTool || name == tokPrebuiltProgram || name == tokPackageFinal || name == tokCiGroup || name == tokGoLibrary || name == tokProtoDescriptions || name == tokProtoRegistry || name == tokDocs || d.nots != nil
	includePeers := isUnionModule(name) || name == tokGenLibrary || e.instance.Language == LangDescProto
	multimodule := d.multimodule != 0 || e.instance.Language == LangTSPrepare || declaration == tokProtoLibrary || declaration == tokPy3Program || declaration == tokPy3Test || declaration == tokPy23Test || declaration == tokPy23Library || declaration == tokPy23NativeLibrary || hasSandboxPython2Library(declaration) || declaration == tokYqlUdf || declaration == tokYqlUdfContrib
	final := (isLinkingModuleType(name) || name == tokProtoDescriptions || name == tokProtoRegistry || name == tokDocs) && name != tokExectest && name != tokPy2Test && name != tokPytestBin

	if (declaration == tokYqlUdf || declaration == tokYqlUdfContrib) && e.instance.Kind == KindLib {
		final = false
	}

	// SDC_INSTALL_ALL is the final target of SDC_UNION by its .FINAL_TARGET=yes (sdc.conf); the
	// other submodules inherit .FINAL_TARGET=no of UNION (TModule::IsFinalTarget).
	if name == tokPackageFinal || name == tokCiGroup || d.nots != nil && e.instance.Language != LangTSPrepare || declaration == tokSdcUnion && d.conf.moduleFinalTarget(d.confModule) {
		final = true
	}

	sharedObject, unrollBundle := testDependencySharedObject(name), false

	if bundle {
		sharedObject, unrollBundle = testDependencyBundleRendering(env.string(envMODULE_TYPE))
	}

	result.testDependencyModule = TestDependencyModule{instance: e.instance, bundle: bundle, complete: complete, sharedObject: sharedObject, unrollBundle: unrollBundle, includePeers: includePeers, final: final, multimodule: multimodule,
		fake: !complete && env.bool(envFakeModule)}

	if unit := result.ModuleStmtName; isUnionModule(unit) || unit == tokPackageFinal || unit == tokCiGroup || unit == tokGenLibrary || unit == tokDocsLibrary {
		peers := make([]ModuleInstance, 0, len(d.selfPeers)+len(d.peerdirs))

		for _, language := range d.selfPeers {
			peer := e.instance

			peer.Language = language
			peers = append(peers, peer)
		}

		for _, dir := range d.peerdirs {
			peer := e.derivePeerInstanceVFS(dir.peerSource())

			peer.Demand = demandSelf
			peers = append(peers, peer)
		}

		result.testDependencyModule.peerInstances = peers
	}
}

func testDependencySharedObject(name TOK) bool {
	return name == tokDll || name == tokSoProgram || name == tokPy2Module || name == tokPy3Module || name == tokGoDll
}

func testDependencyBundleRendering(moduleType string) (bool, bool) {
	return moduleType == "DLL", moduleType != "PROGRAM" && moduleType != "DLL" && moduleType != "LIBRARY"
}

func (ctx *GenCtx) runtimeTestDependencyModule(dependency TestBuildDependency) TestDependencyModule {
	result := dependency.result

	if jm := result.java; jm != nil {
		sharedObject, unrollBundle := testDependencyBundleRendering(jm.data.moduleType)

		return TestDependencyModule{bundle: true, sharedObject: sharedObject, unrollBundle: unrollBundle, includePeers: true, final: jm.unit.finalTarget(), multimodule: len(javaModuleUnits[jm.stmt]) > 1 || jm.unit.proto || jm.unit.fbs, fake: jm.unit.kind == juContrib && jm.data.fakeModule, peers: result.testDependencyModule.peers}
	}

	return result.testDependencyModule
}

func testDependencyOutput(result *ModuleEmitResult) VFS {
	if result.java != nil {
		return result.java.target
	}

	if result.LDPath != nil {
		return *result.LDPath
	}

	return 0
}

func (ctx *GenCtx) runtimeTestDependencies(dir STR) []TestBuildDependency {
	roots := ctx.testBuildDependencies(dir)

	var artifacts []TestBuildDependency

	ctx.testWalkEpoch++

	var visit func(TestBuildDependency, bool)

	visit = func(dependency TestBuildDependency, root bool) {
		result := dependency.result

		if result.testWalkEpoch == ctx.testWalkEpoch {
			return
		}

		module := ctx.runtimeTestDependencyModule(dependency)

		if root && module.multimodule && module.bundle && !module.final {
			return
		}

		result.testWalkEpoch = ctx.testWalkEpoch

		if (!root || !module.multimodule || module.final) && !module.fake && testDependencyOutput(result) != 0 {
			artifacts = append(artifacts, dependency)
		}

		if module.bundle && module.includePeers {
			for _, peer := range module.peers {
				visit(peer, false)
			}
		}
	}

	for _, dependency := range roots {
		visit(dependency, true)
	}

	if len(artifacts) > 1 {
		type keyed struct {
			build bool
			rel   string
			dep   TestBuildDependency
		}

		items := make([]keyed, len(artifacts))

		for i, dep := range artifacts {
			out := testDependencyOutput(dep.result)

			items[i] = keyed{out.isBuild(), out.relString(), dep}
		}

		slices.SortFunc(items, func(a, b keyed) int {
			if a.build != b.build {
				if a.build {
					return -1
				}

				return 1
			}

			return strings.Compare(a.rel, b.rel)
		})

		for i := range items {
			artifacts[i] = items[i].dep
		}
	}

	return slices.CompactFunc(artifacts, func(a, b TestBuildDependency) bool {
		return testDependencyOutput(a.result) == testDependencyOutput(b.result)
	})
}

func (ctx *GenCtx) runtimeTestOutputDirs(dependency TestBuildDependency, dirs []string) []string {
	result := dependency.result

	if result.testWalkEpoch == ctx.testWalkEpoch {
		return dirs
	}

	result.testWalkEpoch = ctx.testWalkEpoch

	module := &result.testDependencyModule
	sharedObject, unrollBundle := module.sharedObject, module.unrollBundle

	if jm := result.java; jm != nil {
		sharedObject, unrollBundle = testDependencyBundleRendering(jm.data.moduleType)
	}

	if output := testDependencyOutput(result); output != 0 && sharedObject {
		return append(dirs, path.Dir(output.string()))
	}

	// BuildPlan.get_target_outputs_by_type (devtools/ya/build/build_plan/build_plan.pyx)
	// unrolls a bundle through the deps of its node. The jar of a Java module is compiled
	// against the classpath its own dependency management selects, so every Java module on
	// the way leads to its own closure: a library the root excludes is still reached through
	// the peer that compiles against it.
	if jm := result.java; jm != nil && unrollBundle {
		for peer := range ctx.javaManagedPeersClosure(jm) {
			if peer.java != nil {
				dirs = ctx.runtimeTestOutputDirs(TestBuildDependency{peer.java.instance, peer.java.result}, dirs)
			} else if peer.foreign != nil {
				dirs = ctx.runtimeTestOutputDirs(TestBuildDependency{peer.foreign.testDependencyModule.instance, peer.foreign}, dirs)
			}
		}

		for _, peer := range jm.unmanageable {
			dirs = ctx.runtimeTestOutputDirs(TestBuildDependency{peer.res.testDependencyModule.instance, peer.res}, dirs)
		}

		return dirs
	}

	if unrollBundle {
		for _, peer := range module.peers {
			dirs = ctx.runtimeTestOutputDirs(peer, dirs)
		}
	}

	return dirs
}

func (ctx *GenCtx) testDependencyMainRefs(project VFS) map[NodeRef]bool {
	refs := map[NodeRef]bool{}

	for entry := range ctx.memo.each(project.rel()) {
		result := entry.result

		if result == nil {
			continue
		}

		module := ctx.runtimeTestDependencyModule(TestBuildDependency{result: result})

		if module.fake || module.multimodule && !module.final || testDependencyOutput(result) == 0 {
			continue
		}

		ref := result.LDRef

		if result.java != nil {
			ref = result.java.outRef
		}

		refs[ref] = true
	}

	return refs
}
