package main

import (
	"fmt"
	"path"
)

type TestBuildDependency struct {
	instance ModuleInstance
	result   *ModuleEmitResult
}

type testDependencyClosure struct {
	artifacts  []TestBuildDependency
	outputDirs []string
}

func (ctx *GenCtx) testDependencyInstances(dir STR) []ModuleInstance {
	if instances, ok := ctx.dependencyInstances[dir]; ok {
		return instances
	}

	instances := ctx.selectDependencyInstances(dir)

	if ctx.dependencyInstances == nil {
		ctx.dependencyInstances = map[STR][]ModuleInstance{}
	}

	ctx.dependencyInstances[dir] = instances

	return instances
}

func (ctx *GenCtx) selectDependencyInstances(dirID STR) []ModuleInstance {
	dir := dirID.string()
	declaration := ctx.dirDeclaration(dirID.sourceClean(), ctx.target)

	if declaration == nil {
		throwFmt("gen: %s has no module declaration (PROGRAM/LIBRARY)", dir)
	}

	instance := ctx.rootInstanceForDeclarationVFS(dirID.sourceClean(), demandSelf, declaration)
	name := declaration.Name

	if isSandboxPythonTask(name) {
		variants := ctx.sandboxPythonTaskVariants(instance, name)
		instances := sandboxPythonTaskInstances(instance, name)
		selected := instances[:0]

		for _, sub := range instances {
			if variants&sandboxPythonTaskVariantBit(sub) != 0 {
				selected = append(selected, sub)
			}
		}

		return selected
	}

	if name == tokPy3Program {
		configured := instance.Platform.conf.peerVariants(name.str())

		if len(configured) == 0 {
			return []ModuleInstance{instance}
		}

		variants := genSiblingModule(ctx, instance).ModuleVariants
		shapes := multimoduleShapes[name.str()]
		var selected []ModuleInstance

		for _, variant := range configured {
			if shape, ok := shapes[variant.sub]; ok && variants&(1<<shape.kind) != 0 {
				sub := instance
				sub.Kind, sub.Language = shape.kind, shape.language
				selected = append(selected, sub)
			}
		}

		return selected
	}
	if name == tokProtoLibrary {
		return ctx.protoDependencyInstances(instance, declaration)
	}

	frame := ctx.pushFrame()

	defer ctx.popFrame()

	if units := javaModuleUnits[name]; len(units) > 0 {
		var instances []ModuleInstance

		first := instance

		first.Kind, first.Language = units[0].sub, LangJava

		env := buildIfEnvInto(&frame.ifEnv, first)
		module := &JavaModule{dir: dir, path: first.Path, instance: first, unit: units[0], stmt: name}
		selection := collectJavaData(ctx, module, moduleStmts(ctx, dir), env)

		for _, unit := range units {
			excluded, specified := selection.excludeTags[unit.confTag(instance.Platform.conf, name)]

			if excluded || selection.onlyTags && !specified {
				continue
			}

			peer := instance

			peer.Kind, peer.Language = unit.sub, LangJava
			instances = append(instances, peer)
		}

		return instances
	}

	first := instance

	if name == tokPy23Library || name == tokPy23NativeLibrary || name == tokPy23Test {
		first.Language = LangPy2
	}

	env := buildIfEnvInto(&frame.ifEnv, first)
	d := collectModuleInto(ctx, first, moduleStmts(ctx, dir), env, ctx.onWarn, &frame.d, nil)

	instances := []ModuleInstance{instance}
	variants := d.moduleVariants

	if name == tokPy23Library || name == tokPy23NativeLibrary || name == tokPy23Test {
		variants |= 1 << LangPy2
	}

	if name == tokPackage {
		variants |= 1 << LangPackage
	}

	for _, language := range []Language{LangJava, LangPy, LangPy2, LangGo, LangDescProto, LangDocsProto, LangTSPrepare, LangTS, LangRosBindings, LangPackage} {
		if variants&(1<<language) != 0 {
			peer := instance

			peer.Language = language

			if language == LangJava {
				peer.Kind = KindJavaMain
			}

			instances = append(instances, peer)
		}
	}

	if name == tokYqlUdf || name == tokYqlUdfContrib {
		for _, current := range []bool{false, true} {
			peer := instance

			peer.Kind, peer.YqlCurrent = KindLib, current
			instances = append(instances, peer)
		}
	}

	selected := instances[:0]

	for _, peer := range instances {
		tag := multimoduleSub(multimoduleOwner(declaration), peer.Kind, peer.Language, peer.YqlCurrent)

		if tag == 0 {
			tag = resolveModuleUnit(name, peer.Kind, peer.Language).Tag
		}

		if tag != 0 && moduleExcludesTag(d, tag) {
			continue
		}

		selected = append(selected, peer)
	}

	return selected
}

func (ctx *GenCtx) testBuildDependencies(dir STR) testDependencyClosure {
	if dependencies, ok := ctx.dependencyBuilds[dir]; ok {
		return dependencies
	}

	dependencies := ctx.buildTestDependencies(dir)

	if ctx.dependencyBuilds == nil {
		ctx.dependencyBuilds = map[STR]testDependencyClosure{}
	}

	ctx.dependencyBuilds[dir] = dependencies

	return dependencies
}

func (ctx *GenCtx) buildTestDependencies(dir STR) testDependencyClosure {
	var dependencies []TestBuildDependency

	final := false

	for _, instance := range ctx.testDependencyInstances(dir) {
		dependency := TestBuildDependency{instance, genModule(ctx, instance)}

		dependencies = append(dependencies, dependency)
		final = final || ctx.runtimeTestDependencyModule(dependency).final
	}

	if len(dependencies) == 0 || len(dependencies) > 1 && !final {
		ctx.onWarn(Warn{Kind: WarnBadMacroArgs, Message: fmt.Sprintf("DEPENDS(%s): directory has no selected module or multiple modules without a final target", dir.string())})

		return testDependencyClosure{}
	}

	use := testDependencyRuntime

	if !ctx.targetDirs[dir] {
		use |= testDependencyPublish
	}

	collector := testDependencyCollector{
		ctx:     ctx,
		visited: map[*ModuleEmitResult]testDependencyUse{},
	}

	for _, dependency := range dependencies {
		collector.visit(dependency, use, true, true)
	}

	collector.closure.artifacts = sortTestDependencyArtifacts(collector.closure.artifacts)

	return collector.closure
}

type testDependencyUse uint8

const (
	testDependencyPublish testDependencyUse = 1 << iota
	testDependencyRuntime
	testDependencyOutputDir
)

type testDependencyCollector struct {
	ctx             *GenCtx
	closure         testDependencyClosure
	visited         map[*ModuleEmitResult]testDependencyUse
	expandedManaged map[*JavaModule]testDependencyUse
}

func (c *testDependencyCollector) visit(dependency TestBuildDependency, use testDependencyUse, root, expandManaged bool) {
	result := dependency.result
	module := c.ctx.runtimeTestDependencyModule(dependency)
	seen := c.visited[result]

	if use&^seen&testDependencyPublish != 0 && !module.fake {
		for _, ref := range c.ctx.moduleResultRefs(dependency.instance, result) {
			c.ctx.emit.result(ref)
		}
	}

	if root && module.multimodule && module.bundle && !module.final {
		return
	}

	output := testDependencyOutput(result)

	if use&testDependencyRuntime != 0 && (!root || !module.multimodule || module.final) && !module.fake && output != 0 {
		if seen&testDependencyRuntime == 0 {
			c.closure.artifacts = append(c.closure.artifacts, dependency)
		}

		use |= testDependencyOutputDir
	}

	if use&^seen&testDependencyOutputDir != 0 && module.sharedObject && output != 0 {
		c.closure.outputDirs = append(c.closure.outputDirs, path.Dir(output.string()))
	}

	c.visited[result] = seen | use

	if !module.bundle || !module.includePeers {
		use &^= testDependencyRuntime
	}

	if !module.unrollBundle || module.sharedObject {
		use &^= testDependencyOutputDir
	}

	pending := use &^ seen

	if jm := result.java; jm != nil {
		c.visitJavaPeers(jm, use, pending, expandManaged)

		return
	}

	if pending == 0 {
		return
	}

	for _, peer := range module.peerInstances {
		c.visit(TestBuildDependency{peer, genModule(c.ctx, peer)}, pending, false, true)
	}
}

func (c *testDependencyCollector) visitJavaPeers(jm *JavaModule, use, pending testDependencyUse, expandManaged bool) {
	if jm.manageable {
		// Managed entries already use this root's versions and exclusions. A
		// module reached later through an independent edge can still expand.
		expand := use &^ c.expandedManaged[jm]

		if expandManaged && expand != 0 {
			if c.expandedManaged == nil {
				c.expandedManaged = map[*JavaModule]testDependencyUse{}
			}

			c.expandedManaged[jm] |= expand

			for peer := range c.ctx.javaManagedPeersClosure(jm) {
				if peer.java != nil {
					c.visit(TestBuildDependency{peer.java.instance, peer.java.result}, expand, false, false)
				} else if native := expand &^ testDependencyPublish; native != 0 {
					c.visit(TestBuildDependency{peer.foreign.testDependencyModule.instance, peer.foreign}, native, false, true)
				}
			}
		}
	} else if pending != 0 {
		for _, peer := range jm.managedPeers {
			c.visit(TestBuildDependency{peer.instance, peer.result}, pending, false, true)
		}
	}

	// Unmanageable peers attach directly to the configured Java module. The
	// consumed ones are included in its managed list and remain eligible here.
	if native := pending &^ testDependencyPublish; native != 0 {
		for _, peer := range jm.unmanageable {
			if !jm.consumesUnmanageable() || javaForeignFileName(peer) != 0 {
				c.visit(TestBuildDependency{peer.res.testDependencyModule.instance, peer.res}, native, false, true)
			}
		}
	}
}
