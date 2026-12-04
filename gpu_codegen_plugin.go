package main

import "strings"

var (
	strCuteDslKernelImpl     = internStr("_CUTE_DSL_KERNEL_IMPL")
	strGPUCodegenEnvironment = internStr("GPU_CODEGEN_ENVIRONMENT")
)

type gpuCodegenInvocation struct {
	ctx      *GenCtx
	platform *Platform
	module   *ModuleData
	path     string
	line     int
	kind     ModuleKind
	language Language
	env      Environment
	warn     func(Warn)
	actions  configuredActionCapture
}

func (d *ModuleData) collectGPUCodegen(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, name STR, call UnknownStmt, env Environment, warn func(Warn), platform *Platform) bool {
	callback := ctx.fs.sourceCallback(name)
	if callback == nil {
		return false
	}

	invocation := gpuCodegenInvocation{ctx: ctx, platform: platform, module: d, path: modulePath, line: call.Line,
		kind: kind, language: language, env: env, warn: warn}

	if failure := invocation.run(callback, call.Args); failure != "" {
		invocation.report(name.string() + ": " + failure)
	}

	return true
}

func (p *gpuCodegenInvocation) run(callback *registeredSourceCallback, args []ANY) string {
	// The configuration writer already tracks assignments. Keep a snapshot at
	// submission so later unit calls can update the same module variables.
	s := p.env.s
	base := s.confBase

	p.actions.start = len(s.confWrites)
	s.confBase = s

	defer func() {
		s.confBase = base

		if base == nil {
			s.confWrites = s.confWrites[:p.actions.start]
		}
	}()

	return callback.run(p.ctx.fs, p, args)
}

func (p *gpuCodegenInvocation) unitPath() string { return "$S/" + p.path }

func (p *gpuCodegenInvocation) resolveArcPath(name string) string {
	if strings.HasPrefix(name, "$S/") || strings.HasPrefix(name, "$B/") {
		return name
	}

	if path, ok := moduleRootedVFS(p.path, name); ok {
		return ymakeVFS(path)
	}

	fs := p.ctx.fs
	if rel := cleanRel(joinRel(p.path, name)); rel != "" && pathIsClean(rel) {
		if exists, _ := fs.existsRel(rel); exists {
			return "$S/" + rel
		}
	}

	if rel := cleanRel(name); rel != "" && pathIsClean(rel) {
		if exists, _ := fs.existsRel(rel); exists {
			return "$S/" + rel
		}
	}

	return name
}

func (p *gpuCodegenInvocation) resolvePath(name string) string {
	if rel, ok := strings.CutPrefix(name, "$S/"); ok {
		return p.ctx.fs.rootSlash + rel
	}

	return name
}

func (p *gpuCodegenInvocation) getVariable(name string) any {
	if value, ok := p.env.lookup(name); ok {
		return value
	}

	return nil
}

func (p *gpuCodegenInvocation) setVariable(name, value string) {
	id := internEnv(name)
	p.env.setString(id, value)
	p.module.setVars.set(id.str(), internStr(value))
	p.platform.conf.set(p.env, id, &p.module.setVars)
}

func (p *gpuCodegenInvocation) report(message string) {
	p.warn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(p.path), Error: message})
}

func (p *gpuCodegenInvocation) submit(name string, args []any) {
	var scratch [8]ANY
	call := UnknownStmt{Raw: internStr(name), Args: appendSourceMacroArgs(scratch[:0], args), Line: p.line}
	call.Name = internTokMaybeSTR(call.Raw)
	p.module.callConfMacroMode(p.ctx, p.path, p.kind, p.language, call, p.env, p.warn, p.platform, &p.actions)
}
