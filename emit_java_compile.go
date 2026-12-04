package main

import "slices"

var (
	envCompileKt       = internEnv("COMPILE_KT")
	envRealPrjName     = internEnv("REALPRJNAME")
	javaJavacOptsRef   = macroRef{name: "JAVAC_OPTS"}
	javaKotlincOptsVar = internStr("KOTLINC_OPTS_VALUE")
)

type javaKotlinCompile struct {
	args      []ANY
	inputs    []VFS
	tools     []NodeRef
	resources []STR
	cwd       ANY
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
	ctx.javaBindCommandResources(jm, env)
	env.setString(envRealPrjName, jm.name)

	d := jm.data
	conf := jm.instance.Platform.conf
	scope := commandBindings{conf: conf, env: env}
	scope.env.resourceUses = &d.javacOpts.Resources

	var javac [24]ANY
	d.javacOpts.Args = ctx.na.anyList(scope.appendRef(javac[:0], &javaJavacOptsRef)...)

	if jm.unit.kind != juJar || !d.withKotlin {
		return
	}

	// Bind the Kotlin invocation once. KAPT wraps the same argv with its
	// processor classpath and plugin arguments.
	kt := new(javaKotlinCompile)
	d.kotlinCompile = kt

	// Keep the compiler and ABI plugin arguments collected by the Java module
	// as a structured list when the launch recipe refers to them.
	var opts [16]ANY
	local := confMacroBinding{name: javaKotlincOptsVar, values: appendInternAnys(opts[:0], d.kotlincOpts.cur), bound: true}
	locals := []confMacroBinding{local}
	scope.locals, scope.moduleVars = locals, locals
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
	scope.effects = &commandEffects{
		attributeFlags: modCwd,
		attribute: func(_ macroFlags, _, value ANY) ANY {
			kt.cwd = cwdANY(value.string())
			return value
		},
	}

	text := env.string(envCompileKt)
	recipe := conf.state.parseStructuredTemplate(structuredTemplateKey{text: text}, text == conf.platformEnv.string(envCompileKt))
	var args [48]ANY
	kt.args = ctx.na.anyList(scope.appendArgs(args[:0], recipe)...)
}

func (b *javaNodeBuilder) appendJavacOpts(args []ANY, opts CompilerFlagValue) []ANY {
	for _, resource := range opts.Resources {
		b.useResource(resource)
	}
	return append(args, opts.Args...)
}
