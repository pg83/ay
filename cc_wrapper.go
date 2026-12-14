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
		ev.bindings.rewind(arena)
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
