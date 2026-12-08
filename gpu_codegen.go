package main

import (
	"crypto/md5"
	"encoding/base32"
	"path"
	"slices"
	"strconv"
	"strings"
)

// Hand port of build/plugins/gpu_codegen.py (GPU_CODEGEN_ENVIRONMENT,
// environment_resource_name) and build/plugins/cute_dsl.py (_CUTE_DSL_KERNEL_IMPL).

const gpuCodegenDefaultShards = 32

type GpuCodegenStmt struct {
	Macro   STR
	Args    []ANY
	Vars    *GpuCodegenVars
	DeclSeq int
}

// A conf command is rendered when the module is emitted, but ya renders it where its
// statement stands: TCommandInfo::CollectVarsDeep (devtools/ymake/macro_processor.cpp)
// stores the values the command reads along with it. A second CUTE_DSL_KERNEL in one
// ya.make overwrites what _CUTE_DSL_SETUP set, so the assignments of each call are
// captured here and put back before its own commands are rendered.
type GpuCodegenVars struct {
	ids    []ENV
	kinds  []EnvKind
	values []STR
}

func gpuCodegenEnvValues(env Environment) ([]EnvKind, []STR) {
	env.s.settleAll()

	return slices.Clone(env.s.kind), slices.Clone(env.s.val)
}

func gpuCodegenEnvChanges(kinds []EnvKind, values []STR, env Environment) *GpuCodegenVars {
	env.s.settleAll()

	vars := &GpuCodegenVars{}

	for id, kind := range env.s.kind {
		if id < len(kinds) && kinds[id] == kind && values[id] == env.s.val[id] {
			continue
		}

		vars.ids = append(vars.ids, ENV(id))
		vars.kinds = append(vars.kinds, kind)
		vars.values = append(vars.values, env.s.val[id])
	}

	return vars
}

func (vars *GpuCodegenVars) restore(env Environment) {
	for i, id := range vars.ids {
		env.s.ensure(id)
		env.s.dropAppend(id)

		env.s.kind[id], env.s.val[id] = vars.kinds[i], vars.values[i]
	}
}

// environment_resource_name of build/plugins/gpu_codegen.py:
// "GPU_CODEGEN_ENV_" + _common.pathid(posixpath.normpath(_common.rootrel_arc_src(path, unit))).
func gpuCodegenEnvResource(rel string) string {
	sum := md5.Sum([]byte(path.Clean(rel)))

	return "GPU_CODEGEN_ENV_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
}

func gpuCodegenEnvironmentStmts(modulePath string, v *UnknownStmt, env Environment) []Stmt {
	args := expandStmtTokens(v.Args, env)

	if len(args) != 1 {
		throwFmt("%s: GPU_CODEGEN_ENVIRONMENT expects one resource uri, got %d arguments", modulePath, len(args))
	}

	name := internStr(gpuCodegenEnvResource(modulePath)).any()

	return []Stmt{&DeclareResourceStmt{Macro: tokDeclareExternalResource, Args: []ANY{name, args[0]}, Line: v.Line}}
}

func cuteDslKernelOption(arg ANY) bool {
	return arg == strShards.any() || arg == strPyDirs.any()
}

func cuteDslShardCount(values []ANY) int {
	if len(values) != 1 {
		return 0
	}

	text := values[0].string()

	if strings.IndexFunc(text, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0
	}

	count, err := strconv.Atoi(text)

	if err != nil {
		return 0
	}

	return count
}

// _CUTE_DSL_KERNEL_IMPL of build/plugins/cute_dsl.py.
func (d *ModuleData) applyCuteDslKernel(ctx *GenCtx, modulePath string, kind ModuleKind, language Language, v *UnknownStmt, env Environment, onWarn func(Warn), platform *Platform) {
	report := func(msg string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(modulePath), Error: msg})
	}

	args := expandStmtTokens(v.Args, env)

	if len(args) < 3 || slices.ContainsFunc(args[:3], cuteDslKernelOption) {
		report("CUTE_DSL_KERNEL requires Driver ClassName Environment")

		return
	}

	var options []ANY
	var optionArgs [][]ANY

	current := -1

	for _, arg := range args[3:] {
		switch {
		case cuteDslKernelOption(arg):
			if slices.Contains(options, arg) {
				report("Duplicate CUTE_DSL_KERNEL option: " + arg.string())

				return
			}

			current = len(options)
			options, optionArgs = append(options, arg), append(optionArgs, nil)
		case current < 0:
			report("Unexpected CUTE_DSL_KERNEL argument: " + arg.string())

			return
		default:
			optionArgs[current] = append(optionArgs[current], arg)
		}
	}

	shards, count := slices.Index(options, strShards.any()), gpuCodegenDefaultShards

	if shards >= 0 {
		if count = cuteDslShardCount(optionArgs[shards]); count < 1 {
			report("CUTE_DSL_KERNEL SHARDS requires exactly one positive integer")

			return
		}
	}

	collectStmts(ctx, modulePath, kind, language, []Stmt{&PeerdirStmt{Paths: args[2:3], Line: v.Line}}, env, d, onWarn, platform)

	kinds, values := gpuCodegenEnvValues(env)

	env.setString(envGpuCodegenEnvRoot, "${"+gpuCodegenEnvResource(d.rootRelArcSrc(ctx.fs, modulePath, args[2].string()))+"_RESOURCE_GLOBAL}")

	setup := slices.Clone(args[:3])

	for i, option := range options {
		if i != shards {
			setup = append(append(setup, option), optionArgs[i]...)
		}
	}

	d.callConfMacro(ctx, modulePath, kind, language, UnknownStmt{Name: internTokMaybeSTR(strCuteDslSetup), Raw: strCuteDslSetup, Args: setup, Line: v.Line}, env, onWarn, platform)

	vars := gpuCodegenEnvChanges(kinds, values, env)

	if count == 1 || env.is(envCuteDslNoSharding, strYes) {
		d.gpuCodegen = append(d.gpuCodegen, GpuCodegenStmt{Macro: strGpuCodegenGenerate, Vars: vars, DeclSeq: d.nextDeclSeq()})
	} else {
		shardCount := internStr(strconv.Itoa(count)).any()
		archives := append(make([]ANY, 0, count+1), shardCount)

		for index := 0; index < count; index++ {
			archive := internStr("generated_cpp/_codegen/" + args[1].string() + "_shard_" + strconv.Itoa(index) + "_of_" + strconv.Itoa(count) + ".tar").any()

			d.gpuCodegen = append(d.gpuCodegen, GpuCodegenStmt{Macro: strGpuCodegenCompileShard,
				Args: []ANY{internStr(strconv.Itoa(index)).any(), shardCount, archive}, Vars: vars, DeclSeq: d.nextDeclSeq()})

			archives = append(archives, archive)
		}

		d.gpuCodegen = append(d.gpuCodegen, GpuCodegenStmt{Macro: strGpuCodegenFinalize, Args: archives, Vars: vars, DeclSeq: d.nextDeclSeq()})
	}

	d.gpuCodegen = append(d.gpuCodegen, GpuCodegenStmt{Macro: strGpuCodegenPublish, Vars: vars, DeclSeq: d.nextDeclSeq()})
}
