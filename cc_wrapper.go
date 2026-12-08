package main

import "slices"

type renderedFragment struct {
	args      []ANY
	inputs    []VFS
	tools     []NodeRef
	resources []STR
}

// A command fragment of the configuration rendered in the context of the module, with
// the modifiers of the command engine applied to it.
func (e *EmitContext) renderFragment(name, text STR, locals ...confMacroBinding) renderedFragment {
	ev := e.ctx.takeCmdEval()
	arena := ev.bindings

	defer func() {
		ev.bindings = arena
		ev.locals, ev.auto = nil, false

		e.ctx.cmdEvals = append(e.ctx.cmdEvals, ev)
	}()

	ev.start(e.ctx, e, name)

	ev.auto = true
	ev.locals = locals

	ev.render(e.ctx.cmdFragment(text).script)

	out := renderedFragment{resources: slices.Clone(ev.resources)}

	for _, cmd := range ev.cmds {
		for _, chunk := range cmd.CmdArgs {
			out.args = append(out.args, chunk...)
		}
	}

	// A command keeps every input once (TNodeAddCtx::AddUniqueDep), and a recipe of the
	// configuration may name the same file twice.
	for _, input := range ev.inputs {
		if !slices.Contains(out.inputs, input.path) {
			out.inputs = append(out.inputs, input.path)
		}
	}

	for _, tool := range ev.tools {
		out.tools = append(out.tools, tool.ref)
		out.inputs = append(out.inputs, tool.binary)
	}

	return out
}

// $_C_CPP_WRAPPER wraps the compiler invocation of every C and C++ command
// (build/conf/compilers/gnu_compiler.conf). It is one of the _UNPRIVATE_VARS of
// build/conf/settings.conf, so a makefile may replace it: market/report/tools/pch
// prepends its precompiled header driver that way, keeping the configured wrapper after
// a -- separator. The replacement names the source with ${input:SRC} and brings its own
// inputs and tools along, so it is rendered per source by the command engine; a module
// that leaves the variable as the platform set it keeps the plain wrapcc prefix.
func (e *EmitContext) ccWrapperFor(src VFS) *renderedFragment {
	value := Environment{s: &e.frame.ifEnv}.str(envCCppWrapper)

	if value == 0 || value == e.instance.Platform.ifEnv.str(envCCppWrapper) {
		return nil
	}

	if cached, ok := e.ccWrappers[src]; ok {
		return cached
	}

	rendered := e.renderFragment(envCCppWrapper.str(), value, confMacroBinding{name: strSrc, values: []ANY{src.any()}, bound: true})

	// The wrapper names headers of its own, such as the prefix header of a precompiled
	// header, and a command depends on what they include.
	for _, input := range slices.Clone(rendered.inputs) {
		if input == src || !input.isSource() || !isHeaderSource(input.relString()) {
			continue
		}

		sc := e.scanner.getScanCtx(e.d.scanCtx, scanDomainCC, nil)
		closure := sc.closureOf(input)

		e.scanner.putScanCtx(sc)

		rendered.inputs = append(rendered.inputs, closure.self)

		for _, bucket := range closure.bucketList() {
			rendered.inputs = append(rendered.inputs, bucket...)
		}
	}

	if e.ccWrappers == nil {
		e.ccWrappers = map[VFS]*renderedFragment{}
	}

	e.ccWrappers[src] = &rendered

	return &rendered
}

// $_LD_ARCHIVER (build/conf/linkers/ld.conf) ends every archive command, the plain one
// and the global one, with $_LD_ARCHIVER_KV_PLUGIN: the recipe that hands the archive
// plugin of the module (AR_PLUGIN) to link_lib.py. The configuration leaves that recipe
// empty without a plugin and under SYSTEM_STATIC_ANALYZE, and it names the plugin with
// ${input:_AR_PLUGIN}, so a generated plugin brings its producer along.
func (e *EmitContext) arPluginRecipe(global bool) *renderedFragment {
	recipe := envLdArchiverKvPlugin

	if !e.arPluginDone {
		e.arPluginDone = true

		env := Environment{s: &e.frame.ifEnv}

		if value := env.str(recipe); value != 0 && value != strEmpty {
			rendered := e.renderFragment(recipe.str(), value)

			if len(rendered.args) > 0 || len(rendered.inputs) > 0 {
				e.arPlugin = &rendered
			}
		}
	}

	if e.arPlugin == nil {
		return nil
	}

	command := envLinkLib

	if global {
		command = envGlobalLinkLib
	}

	if !e.commandReadsVar(command, recipe, 0) {
		return nil
	}

	return e.arPlugin
}

// $_LD_LINK_LIB_EXTRA_INPUT of build/conf/linkers/ld.conf ends the archive command
// ($_LD_TAIL_LINK_LIB) with what a module added to it: GEN_PCH_FILE of
// build/internal/conf/project_specific/sdc/sdc.conf appends ${hide;input:_SDC_PCH_INPUTS},
// so the precompiled header it generates becomes an input of the archive of its module.
func (e *EmitContext) linkLibExtraInput() *renderedFragment {
	if e.linkLibExtraDone {
		return e.linkLibExtra
	}

	e.linkLibExtraDone = true

	env := Environment{s: &e.frame.ifEnv}

	if value := env.str(envLdLinkLibExtraInput); value != 0 && value != strEmpty {
		rendered := e.renderFragment(envLdLinkLibExtraInput.str(), value)

		if len(rendered.args) > 0 || len(rendered.inputs) > 0 {
			e.linkLibExtra = &rendered
		}
	}

	return e.linkLibExtra
}

// The archive command that reads $_LD_LINK_LIB_EXTRA_INPUT gets it, as with the plugin
// recipe: both LINK_LIB and GLOBAL_LINK_LIB of build/conf/linkers/ld.conf end with
// $_LD_TAIL_LINK_LIB, but a configuration may spell the tail in one of them only.
func (e *EmitContext) linkLibExtraFor(global bool) *renderedFragment {
	extra := e.linkLibExtraInput()

	if extra == nil {
		return nil
	}

	command := envLinkLib

	if global {
		command = envGlobalLinkLib
	}

	if !e.commandReadsVar(command, envLdLinkLibExtraInput, 0) {
		return nil
	}

	return extra
}

// Whether a command of the configuration reads a variable, through the variables it
// refers to: build/conf/linkers/ld.conf keeps the archive plugin recipe in
// $_LD_ARCHIVER, which both LINK_LIB and GLOBAL_LINK_LIB use, but a configuration may
// put it in one of them only.
func (e *EmitContext) commandReadsVar(command, name ENV, depth int) bool {
	if command == name {
		return true
	}

	if depth == confMacroCallStackSize {
		return false
	}

	text := Environment{s: &e.frame.ifEnv}.str(command)

	if text == 0 || text == strEmpty {
		return false
	}

	for _, cmd := range e.ctx.cmdFragment(text).script {
		for _, arg := range cmd {
			if e.argReadsVar(arg, name, depth) {
				return true
			}
		}
	}

	return false
}

func (e *EmitContext) argReadsVar(arg CmdArg, name ENV, depth int) bool {
	for _, term := range arg {
		switch term.kind {
		case cmdTermVar:
			if e.commandReadsVar(term.env, name, depth+1) {
				return true
			}
		case cmdTermXfm:
			if e.argReadsVar(CmdArg{term.xfm.body}, name, depth+1) {
				return true
			}

			for _, mod := range term.xfm.mods {
				for _, modArg := range mod.args {
					if e.argReadsVar(modArg, name, depth+1) {
						return true
					}
				}
			}
		case cmdTermCall:
			for _, callArg := range term.call.args {
				if e.argReadsVar(callArg, name, depth+1) {
					return true
				}
			}
		}
	}

	return false
}
