package main

import (
	"slices"
	"strings"
)

var (
	envCompileKt       = internEnv("COMPILE_KT")
	envKotlincOpts     = internEnv("KOTLINC_OPTS_VALUE")
	envRealPrjName     = internEnv("REALPRJNAME")
	javaJavacRecipe    = commandRef{macroRef: macroRef{name: "COMPILE_JAVA_SRCLIST"}}
	javaExternalRecipe = commandRef{macroRef: macroRef{name: "COMPILE_JAVA"}}
	javaJavacOptsRef   = commandRef{macroRef: macroRef{name: "JAVAC_OPTS"}}
	javaKotlincOptsRef = commandRef{macroRef: macroRef{name: envKotlincOpts.string()}, nameID: envKotlincOpts.str(), envID: envKotlincOpts}
)

type javaKotlinCompile struct {
	args      []ANY
	inputs    []VFS
	tools     []NodeRef
	resources []STR
	cwd       ANY
	env       EnvVars
}

type javaCompileEnvironment struct {
	entries   EnvVars
	resources []STR
}

func (ctx *GenCtx) javaBindCommandResources(jm *JavaModule, env Environment) {
	for _, decl := range ctx.javaResourceGlobals(jm) {
		env.setResource(decl)
	}

	if !env.hasBindingID(envYMakePython3Global) {
		decl := resourceDeclForName(resourcePatternYMakePython3)
		decl.FetchKey = decl.Name
		env.setResource(decl)
	}
}

func (ctx *GenCtx) javaBindCompileCommands(jm *JavaModule, env Environment) {
	env.setString(envRealPrjName, jm.name)

	d := jm.data
	external := jm.unit.kind == juExternal
	conf := jm.instance.Platform.conf
	scope := commandBindings{conf: conf, env: env}
	scope.env.resourceUses = &d.javacOpts.Resources

	var javac [24]ANY
	d.javacOpts.Args = ctx.na.anyList(scope.appendRef(javac[:0], &javaJavacOptsRef)...)
	d.compileEnv = ctx.bindJavaCompileEnvironment(scope, external)

	if !(jm.unit.kind == juJar && d.withKotlin || external && len(d.kotlincOpts.cur) != 0) {
		return
	}

	if d.kotlincOpts.hasCommandText {
		env.setString(envKotlincOpts, strings.Join(d.kotlincOpts.cur, " "))
	} else {
		var opts [16]ANY
		local := confMacroBinding{name: envKotlincOpts.str(), values: appendInternAnys(opts[:0], d.kotlincOpts.cur), bound: true}
		locals := []confMacroBinding{local}
		scope.locals, scope.moduleVars = locals, locals
	}

	if external {
		opts := new(CompilerFlagValue)
		scope.env.resourceUses = &opts.Resources
		var args [16]ANY
		opts.Args = ctx.na.anyList(scope.appendRef(args[:0], &javaKotlincOptsRef)...)
		d.externalKotlincOpts = opts

		return
	}

	// Bind the Kotlin invocation once. KAPT wraps the same argv with its
	// processor classpath and plugin arguments.
	kt := new(javaKotlinCompile)
	d.kotlinCompile = kt
	scope.env.resourceUses = &kt.resources
	scope.resolve = func(flags macroFlags, operand ANY) ANY {
		var input VFS
		if flags&modTool != 0 {
			var ref NodeRef
			ref, input = ctx.toolRef(jm.instance.Platform, internArgSTR(operand.relOrSelf()))
			kt.tools = append(kt.tools, ref)
		} else if rel := operand.str(); rel != 0 && rel.cleanPath() && !vfsHasPrefix(rel.string()) {
			input = ctx.programInputVFSID(jm.instance, d.srcDirs, rel)
		} else {
			input = ctx.programInputVFS(jm.instance, d.srcDirs, operand.string())
		}
		if !slices.Contains(kt.inputs, input) {
			kt.inputs = append(kt.inputs, input)
		}
		return input.any()
	}
	var envScratch [8]EnvVar
	entries := EnvVars(envScratch[:0])
	scope.effects = &commandEffects{
		attributeFlags: modCwd | modEnv,
		attribute: func(flags macroFlags, _, value ANY) ANY {
			switch {
			case flags&modCwd != 0:
				kt.cwd = cwdANY(value.string())
			case flags&modEnv != 0:
				entries.setCommandAttribute(flags, value.string())
				scope.env.recordCommandResourcePaths(value.string())
			}
			return value
		},
	}

	text := env.string(envCompileKt)
	recipe := conf.state.parseStructuredTemplate(structuredTemplateKey{text: text}, text == conf.platformEnv.string(envCompileKt))
	var args [48]ANY
	kt.args = ctx.na.anyList(scope.appendArgs(args[:0], recipe)...)
	kt.env = ctx.na.envList(entries...)
}

func (ctx *GenCtx) bindJavaCompileEnvironment(scope commandBindings, external bool) *javaCompileEnvironment {
	recipe := &javaJavacRecipe
	if external {
		recipe = &javaExternalRecipe
	}

	var envScratch [8]EnvVar
	entries := EnvVars(envScratch[:0])
	scope.discardArgs = true
	scope.env.resourceUses = nil
	scope.effects = &commandEffects{
		attributeFlags: modEnv,
		attribute: func(flags macroFlags, _, value ANY) ANY {
			entries.setCommandAttribute(flags, value.string())
			return value
		},
	}

	scope.appendRef(nil, recipe)
	if len(entries) == 0 {
		return nil
	}

	var resourceScratch [4]STR
	resources := resourceScratch[:0]
	scope.env.resourceUses = &resources
	for _, entry := range entries {
		scope.env.recordCommandResourcePaths(entry.Value.string())
	}

	slot := &ctx.javaCompileEnvMemo[btoi(external)]
	if previous := *slot; previous != nil && slices.Equal(previous.entries, entries) && slices.Equal(previous.resources, resources) {
		return previous
	}

	*slot = &javaCompileEnvironment{entries: ctx.na.envList(entries...), resources: ctx.na.strs.list(resources...)}
	return *slot
}

func (b *javaNodeBuilder) compileCommand(args []ANY, environment *javaCompileEnvironment) {
	if environment == nil {
		b.cmd(args, bldRootDirVFS)
		return
	}

	b.cmd(args, bldRootDirVFS, environment.entries...)
	b.cmds[len(b.cmds)-1].Resources = environment.resources
}

func (b *javaNodeBuilder) appendCompileFlags(args []ANY, opts CompilerFlagValue) []ANY {
	for _, resource := range opts.Resources {
		b.useResource(resource)
	}
	return append(args, opts.Args...)
}
