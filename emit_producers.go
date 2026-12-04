package main

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const submittedProducer = -1

const (
	prodCuda = iota
	prodImplib
	prodCopyFile
	prodConfigureFile
	prodAntlrRun
	prodAntlr4Grammar
	prodBuildInfo
	prodDecimalMD5
	prodBuildMn
	prodSplitCodegen
	prodBaseCodegen
	prodRunProgram
	prodRunPython
	prodRunJava
	prodArchiveAsm
	prodSrc
	prodEnum
	prodLj21
	prodArchive
	prodCheckConfigH
	prodCython
	prodSwigAll
	prodJoinSrcs
	prodSproto
	prodLlvmBc
	prodGoCgoCopy
	prodGoCgo1
	prodDocsCopy
	prodGoCodegen
	prodLlvmCompile
	prodLuaCompile
	prodUserverProto
	prodListProto
	prodFromArchive
	prodPchFile
	prodProto2Fbs
	prodPireInline
	prodFromSandbox
	prodBundle
	prodRagel6
	prodQueuedSrc
	prodResource
	prodPyGroup
	prodPyRegister
	prodPyNoCheck
	prodPyMain
	prodConfiguredAction
	prodKindCount
)

type ProducerPos struct {
	kind           int
	index          int
	outs           []VFS
	ins            []VFS
	done           bool
	searchPyInputs bool
	variantOutputs bool
	autoOutputs    int32 // Prefix of outs submitted for processing by extension.
	end            int
}

// These source handlers select their generator and its outputs in the
// language variant. Ordinary producer macros declare their own outputs.
func variantSourceOutputs(source ANY) bool {
	switch srcExtClassOf(source) {
	case srcExtProto, srcExtEv, srcExtCfgProto, srcExtGztProto, srcExtFbs, srcExtFbs64, srcExtRos:
		return true
	}

	return false
}

func (e *EmitContext) ownsOutput(output VFS) bool {
	if info := e.codegen.lookup(output); info != nil && info.OwnerModule == e.instance.Path && info.OwnerSerial == e.serial {
		return true
	}

	return e.producerOutputs[output] == submittedProducer
}

func (e *EmitContext) warnActionSkip(kind WarnKind, command, reason string) {
	message := reason + ". Skip command: "
	// The configure graph uses ymake's normalized command index.
	e.ctx.onWarn(Warn{Kind: kind, Where: makeFileWhere(e.instance.Path.relString()),
		Message: message + command, Error: message + "0"})
}

func (e *EmitContext) checkOutputOwner(command string, output VFS) bool {
	if !e.ownsOutput(output) {
		return true
	}

	e.warnActionSkip(WarnDupSrc, command, ymakeVFS(output)+" was already added in this project")
	return false
}

func (e *EmitContext) checkActionOutputs(command string, outputs []VFS, hasRealOutput bool) bool {
	var module VFS
	if len(outputs) != 0 {
		module = e.moduleMainOutput()
	}

	// Check the whole action before publishing a producer for any of its outputs.
	for _, output := range outputs {
		if !e.checkOutputOwner(command, output) {
			return false
		}

		if output == module {
			e.warnActionSkip(WarnMisconfiguration, command, "The name of intermediate output "+ymakeVFS(output)+" matches the module name")
			return false
		}
	}

	if !hasRealOutput {
		const suffix = " resulted in no outputs, can't add to graph"
		e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(e.instance.Path.relString()),
			Message: "macro " + command + suffix, Error: "macro 0" + suffix})
	}
	return hasRealOutput
}

func (e *EmitContext) recordSubmittedOutput(output VFS) {
	// Some accepted actions are deferred compiles or reuse a producer from a
	// sibling. The scheduler records those until they have an entry of their own.
	if e.producerOutputs == nil {
		e.producerOutputs = make(map[VFS]int)
	}
	e.producerOutputs[output] = submittedProducer
}

func (e *EmitContext) registerActionOutput(spec GeneratedFileSpec) *GeneratedFileInfo {
	info := e.register(spec)
	if e.codegen.lookup(spec.OutputPath) != info {
		e.recordSubmittedOutput(spec.OutputPath)
	}
	return info
}

func runInputBuildCandidate(modulePath, rel string) VFS {
	v := moduleInputCandidateVFS(modulePath, rel)

	if v.isBuild() {
		return v
	}

	return 0
}

func runInputBuildCandidateOf(modulePath string, tok ANY) VFS {
	if v := tok.vfs(); v != 0 && v.rel().cleanPath() {
		if v.isBuild() {
			return v
		}

		return 0
	}

	return runInputBuildCandidate(modulePath, tok.string())
}

func rootedBuildCandidate(modulePath, rel string) VFS {
	if v, ok := moduleRootedVFS(modulePath, rel); ok && v.isBuild() {
		return v
	}

	return 0
}

func (e *EmitContext) sourceInputForScheduling(name string) VFS {
	return e.schedulingSource(name, resolveSource(e.ctx, e.instance, name, e.d.srcDirs))
}

func (e *EmitContext) sourceInputForSchedulingOf(input ANY) VFS {
	if v := input.vfs(); v != 0 && v.rel().cleanPath() {
		return v
	}

	if input.vfs() == 0 {
		return e.schedulingSourceANY(input, resolveSourceANY(e.ctx, e.instance, input, e.d.srcDirs))
	}

	return e.sourceInputForScheduling(input.string())
}

func relUnderDir(rel, dir string) bool {
	return len(rel) > len(dir) && rel[len(dir)] == '/' && rel[:len(dir)] == dir
}

func (e *EmitContext) rootSourceOrGenerated(rel string) VFS {
	if !e.ctx.fs.isFile(srcRootRel, rel) && e.codegen.use(build(rel)) != nil {
		return build(rel)
	}

	return source(rel)
}

func (e *EmitContext) rootSourceOrGeneratedID(rel STR) VFS {
	if present, isDir := e.ctx.fs.existsID(srcRootRel, rel); (!present || isDir) && e.codegen.use(rel.build()) != nil {
		return rel.build()
	}

	return rel.source()
}

func (e *EmitContext) requireProducedInput(kind, token string, vfs VFS) VFS {
	if vfs.isBuild() && e.codegen.lookup(vfs) == nil && relUnderDir(vfs.relString(), e.instance.Path.relString()) {
		module := e.instance.Path.relString()

		if token == "" {
			token = vfs.string()
		}

		e.ctx.onWarn(Warn{Kind: WarnMissingProducer, Message: fmt.Sprintf("%s: %s %q resolves to build file %s that no declared macro produces", module, kind, token, vfs.string())})
	}

	return vfs
}

func (e *EmitContext) prodVFSTake(mark int) []VFS {
	n := len(e.prodVFS)

	if n == mark {
		return nil
	}

	return e.prodVFS[mark:n:n]
}

func (e *EmitContext) srcPosition(meta SrcMeta) (outs, ins []VFS, autoOutputs int32) {
	class := srcExtClassOf(meta.Source)
	if class == srcExtRos {
		return e.rosSourcePosition(meta)
	}
	if e.frame.entry.compileVariant != nil {
		if outputs, configured := e.configuredSourceAutoOutputs(meta); configured {
			return outputs, nil, int32(len(outputs))
		}
	}
	if class == srcExtGettext {
		input := meta.Resolved.Path
		mark := len(e.prodVFS)

		e.prodVFS = append(e.prodVFS, e.gettextOutput(input))

		outputs := e.prodVFSTake(mark)

		mark = len(e.prodVFS)

		if meta.Source.vfs() == 0 && input.isSource() && !meta.Resolved.Existing {
			e.prodVFS = append(e.prodVFS, input.rel().build())
		}

		e.prodVFS = append(e.prodVFS, input)

		return outputs, e.prodVFSTake(mark), 0
	}

	d := e.d
	pyProto := isPythonProtoModule(d) && !meta.Auto && !meta.Global
	tok := meta.Source

	outsMark := len(e.prodVFS)

	var protoRelID STR
	var protoInput VFS

	protoRel := ""
	auto := true

	switch class {
	case srcExtProto:
		protoInput = meta.Resolved.Path
		protoRelID = e.protoSourceRel(protoInput.any())
		protoRel = protoRelID.string()
	case srcExtEv, srcExtCfgProto:
		if class == srcExtEv && pyProto {
			protoInput = meta.Resolved.Path
			protoRelID = e.protoSourceRel(protoInput.any())
		} else {
			protoRelID = e.protoSourceRel(tok)
		}

		protoRel = protoRelID.string()
	}

	switch class {
	case srcExtCIn, srcExtCppIn:
		e.prodVFS = append(e.prodVFS, e.configureInputOutput(tok))
	case srcExtY:
		e.prodVFS = append(e.prodVFS, e.bisonSourceOutput(tok))
	case srcExtRl6:
		out := ragel6OutVFS(e.instance, e.moduleSourceRel(tok))
		e.prodVFS = append(e.prodVFS, out)
		auto = isCxxSource(out.relString())
	case srcExtRl:
		temporary, cpp := ragel5Outputs(e.instance, e.moduleSourceRel(tok))
		e.prodVFS = append(e.prodVFS, cpp, temporary)
	case srcExtFlex:
		e.prodVFS = append(e.prodVFS, flexGeneratedVFS(e.instance, e.moduleSourceRel(tok)))
	case srcExtGperf:
		e.prodVFS = append(e.prodVFS, build(e.instance.Path.relString(), "/", gperfGeneratedRel(e.moduleSourceRel(tok))))
	case srcExtAsp:
		e.prodVFS = append(e.prodVFS, build(e.instance.Path.relString(), "/", e.moduleSourceRel(tok), ".cpp"))
	case srcExtFml:
		e.prodVFS = append(e.prodVFS, build(e.instance.Path.relString(), "/", e.moduleSourceRel(tok), ".inc"))
		auto = false
	case srcExtSfdl:
		rel := e.moduleSourceRel(tok)

		e.prodVFS = append(e.prodVFS, build(e.instance.Path.relString(), "/", rel, ".tmp"), build(e.instance.Path.relString(), "/", strings.TrimSuffix(rel, filepath.Ext(rel))))
		auto = false
	case srcExtSc:
		input := meta.Resolved.Path

		e.prodVFS = append(e.prodVFS, build(input.relString(), ".h"))
		auto = false
	case srcExtFbs, srcExtFbs64:
		if class == srcExtFbs && (isGoModuleType(d.unit.Type) || e.instance.Language == LangFbsJavaNative) {
			break
		}

		input := meta.Resolved.Path
		variant := flatcVariantForExt(tok.string())

		e.prodVFS = append(e.prodVFS, build(input.relString(), ".h"), build(input.relString(), ".cpp"), build(strings.TrimSuffix(input.relString(), variant.srcExt), variant.bfbsExt))
	case srcExtProto:
		base := strings.TrimSuffix(protoRel, ".proto")

		if e.instance.Language == LangDocsProto {
			e.prodVFS = append(e.prodVFS, protoDocsOutput(protoRel))
		} else if pyProto {
			for _, suffix := range pyProtoSuffixes(d, false) {
				e.prodVFS = append(e.prodVFS, build(base, "__int", protoPythonVersion(d), "__", suffix))
			}

			if d.pyProtoMypy {
				e.prodVFS = append(e.prodVFS, build(base, "__int", protoPythonVersion(d), "___pb2.pyi"))
			}
		} else {
			autoOutputs = e.stageProtoOutputs(protoRelID, envCppProtoOuts)
			auto = false
		}
	case srcExtEv:
		if pyProto {
			base := strings.TrimSuffix(protoRel, ".ev")

			e.prodVFS = append(e.prodVFS, build(base, "__int", protoPythonVersion(d), "___ev_pb2.py"))
		} else {
			autoOutputs = e.stageProtoOutputs(protoRelID, envCppEvOuts)
			auto = false
		}
	case srcExtCfgProto:
		e.prodVFS = append(e.prodVFS, build(protoRel, ".pb.h"), build(protoRel, ".pb.cc"))
	case srcExtGztProto:
		if !isPythonProtoModule(d) {
			e.prodVFS = append(e.prodVFS, e.gztGenProto(tok.string()))
		}
	}

	outs = e.prodVFSTake(outsMark)
	module := e.instance.Path.relString()
	insMark := len(e.prodVFS)

	if class == srcExtProto || class == srcExtEv && pyProto {
		if _, rooted := moduleRootedANY(e.instance.Path, tok); !rooted && protoInput.isSource() && !meta.Resolved.Existing {
			protoInput = protoInput.rel().build()
		}

		e.prodVFS = append(e.prodVFS, protoInput)
	} else if v := runInputBuildCandidateOf(module, tok); v != 0 {
		e.prodVFS = append(e.prodVFS, v)
	}

	if auto {
		autoOutputs = int32(len(outs))
	}

	return outs, e.prodVFSTake(insMark), autoOutputs
}

func (e *EmitContext) stageProtoOutputs(rel STR, variable ENV) int32 {
	var scratch [8]protoOutput
	outputs := e.protoOutputs(scratch[:0], rel, variable)
	first := len(e.prodVFS)

	for _, output := range outputs {
		if output.flags&modNoAuto == 0 {
			e.prodVFS = append(e.prodVFS, output.path)
		}
	}

	auto := int32(len(e.prodVFS) - first)

	for _, output := range outputs {
		if output.flags&modNoAuto != 0 {
			e.prodVFS = append(e.prodVFS, output.path)
		}
	}

	return auto
}

func (e *EmitContext) srcInsCandidate(tok ANY) []VFS {
	if v := runInputBuildCandidateOf(e.instance.Path.relString(), tok); v != 0 {
		e.prodVFS = append(e.prodVFS, v)

		n := len(e.prodVFS)

		return e.prodVFS[n-1 : n : n]
	}

	return nil
}

func (d *ModuleData) hasProducerPositions(cythonPlans []CythonStmtPlan) bool {
	n := len(d.cudaSrcs) + len(d.implibs) + len(d.copyFiles) + len(d.configureFiles) + len(d.antlrRuns) + len(d.antlr4Grammars) +
		len(d.decimalMD5) + len(d.buildMns) + len(d.splitCodegens) + len(d.baseCodegens) + len(d.runPrograms) + len(d.runPython) + len(d.runJavaPrograms) +
		len(d.archiveAsm) + len(d.srcs) + len(d.ymapsSprotoSrcs) + len(d.llvmBc) + len(d.enumSrcs) +
		len(d.archives) + len(d.checkConfigHeaders) + len(d.joinSrcs) + len(d.goCodegens) + len(d.cgoSrcs) +
		len(d.llvmCompile) + len(d.luaCompile) + len(d.userverProtos) + len(d.listProtos) + len(d.fromArchives) + len(d.pchFiles) + len(d.proto2Fbs) + len(d.pireInline) +
		len(d.ragel6Builds)

	return n != 0 || d.docs != nil && len(d.docs.copies) != 0 ||
		d.createBuildInfoFor != nil || d.lj21 != nil || len(cythonPlans) > 0 || len(d.swigC) > 0
}

func (d *ModuleData) hasStandaloneProducers() bool {
	return d.hasProducerPositions(nil) || len(d.configuredActions)+len(d.fromSandboxes)+len(d.bundles) != 0
}

func (e *EmitContext) producerPositions(cythonPlans []CythonStmtPlan) ([]ProducerPos, []SrcMeta) {
	d := e.d
	module := e.instance.Path.relString()

	goModule := isGoModuleType(d.moduleStmt.Name)

	if goModule {
		goProcessSrcsErrors(d, module, Environment{s: &e.frame.ifEnv}, func(message string) {
			e.ctx.onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(module), Error: message})
		})
	}

	if d.flagSyntax != "" {
		reportFlagSyntax(d, module, e.ctx.onWarn)
	}

	if !d.hasProducerPositions(cythonPlans) {
		return nil, nil
	}

	backing := e.prodBacking[:0]
	positions := e.prodPos[:0]

	defer func() {
		e.prodBacking = backing[:0]
		e.prodPos = retainMaxLen(e.prodPos, positions)
	}()

	push := func(kind, index, outStart, outEnd int) {
		positions = append(positions, ProducerPos{
			kind:  kind,
			index: index,
			outs:  backing[outStart:outEnd],
			ins:   backing[outEnd:len(backing)],
		})
	}

	runOuts := func(outFiles, outNoAuto, outGlobal []ANY, stdout *ANY, stdoutNoAuto bool) int32 {
		for _, f := range outFiles {
			backing = append(backing, copyFileOutputVFS(module, f.string()))
		}

		auto := int32(len(outFiles) + len(outGlobal))

		if stdout != nil && !stdoutNoAuto {
			backing = append(backing, copyFileOutputVFS(module, stdout.string()))
			auto++
		}

		for _, f := range outGlobal {
			backing = append(backing, copyFileOutputVFS(module, f.string()))
		}

		for _, f := range outNoAuto {
			backing = append(backing, copyFileOutputVFS(module, f.string()))
		}

		if stdout != nil && stdoutNoAuto {
			backing = append(backing, copyFileOutputVFS(module, stdout.string()))
		}

		return auto
	}

	if d.docs != nil {
		for i, entry := range d.docs.copies {
			start := len(backing)
			dst := buildJoinClean(module, entry.namespace)

			for _, file := range entry.files {
				backing = append(backing, buildJoinClean(dst.relString(), file))
			}

			end := len(backing)

			for _, file := range entry.files {
				backing = append(backing, docsSource(strings.TrimRight(entry.from, "/")+"/"+file))
			}

			push(prodDocsCopy, i, start, end)
		}
	}

	for i, stmt := range d.cudaSrcs {
		start := len(backing)

		for _, src := range stmt.Sources {
			backing = append(backing, build(module, "/", cudaSourceBase(src.string()), ".cudafe1.cpp"))
		}

		outEnd := len(backing)

		for _, src := range stmt.Sources {
			if v := runInputBuildCandidate(module, src.string()); v != 0 {
				backing = append(backing, v)
			}
		}

		push(prodCuda, i, start, outEnd)
	}

	for i, entry := range d.implibs {
		start := len(backing)

		backing = append(backing, implibOutputs(module, entry.Path)...)

		outEnd := len(backing)

		command, scope := e.configuredImplib(entry)
		scope.visitInputs(command, func(operand ANY) {
			if v := runInputBuildCandidateOf(module, operand); v != 0 {
				backing = append(backing, v)
			}
		})

		push(prodImplib, i, start, outEnd)
		positions[len(positions)-1].autoOutputs = int32(outEnd - start)
	}

	for i := range d.copyFiles {
		entry := &d.copyFiles[i]

		entry.Resolved = resolveSource(e.ctx, e.instance, entry.Src, d.srcDirs)

		start := len(backing)

		backing = append(backing, copyFileOutputVFS(module, entry.Dst))

		outEnd := len(backing)

		backing = append(backing, e.schedulingSource(entry.Src, entry.Resolved))

		push(prodCopyFile, i, start, outEnd)
		if entry.Auto {
			positions[len(positions)-1].autoOutputs = 1
		}
	}

	for i := range d.ragel6Builds {
		stmt := &d.ragel6Builds[i]

		stmt.Resolved = resolveSource(e.ctx, e.instance, stmt.Src, d.srcDirs)

		start := len(backing)

		backing = append(backing, ragel6OutVFS(e.instance, stmt.Src))

		outEnd := len(backing)

		backing = append(backing, e.schedulingSource(stmt.Src, stmt.Resolved))

		push(prodRagel6, i, start, outEnd)
		if isCxxSource(backing[start].relString()) {
			positions[len(positions)-1].autoOutputs = 1
		}
	}

	for i, entry := range d.fromArchives {
		start := len(backing)

		auto := runOuts(entry.OUTFiles, entry.OUTNoAutoFiles, nil, nil, false)

		outEnd := len(backing)

		if v := runInputBuildCandidate(module, entry.Source.string()); v != 0 {
			backing = append(backing, v)
		}

		push(prodFromArchive, i, start, outEnd)
		positions[len(positions)-1].autoOutputs = auto
	}

	for i, cf := range d.configureFiles {
		start := len(backing)

		backing = append(backing, copyFileOutputVFS(module, cf.Dst))

		outEnd := len(backing)

		if v := rootedBuildCandidate(module, cf.Src); v != 0 {
			backing = append(backing, v)
		}

		push(prodConfigureFile, i, start, outEnd)
	}

	for i, run := range d.antlrRuns {
		start := len(backing)

		auto := runOuts(run.OUTFiles, run.OUTNoAutoFiles, nil, nil, false)

		outEnd := len(backing)

		for _, f := range run.INFiles {
			if run.Python {
				backing = append(backing, e.sourceInputForSchedulingOf(f))
			} else if v := rootedBuildCandidate(module, f.string()); v != 0 {
				backing = append(backing, v)
			}
		}

		push(prodAntlrRun, i, start, outEnd)
		positions[len(positions)-1].autoOutputs = auto
	}

	for i := range d.antlr4Grammars {
		push(prodAntlr4Grammar, i, len(backing), len(backing))
	}

	if d.createBuildInfoFor != nil {
		start := len(backing)

		backing = append(backing, build(module, "/", d.createBuildInfoFor.string()))
		push(prodBuildInfo, 0, start, len(backing))
	}

	for i, stmt := range d.decimalMD5 {
		start := len(backing)

		backing = append(backing, copyFileOutputVFS(module, stmt.File))

		outEnd := len(backing)

		for _, opt := range stmt.Opts {
			if v := rootedBuildCandidate(module, opt.string()); v != 0 {
				backing = append(backing, v)
			}
		}

		push(prodDecimalMD5, i, start, outEnd)
		positions[len(positions)-1].autoOutputs = 1
	}

	for i, stmt := range d.buildMns {
		start := len(backing)

		backing = append(backing, build(module, "/mn.", stmt.Name, ".cpp"), build(module, "/MN_External_", stmt.Name, ".rodata"))
		push(prodBuildMn, i, start, len(backing))
		positions[len(positions)-1].autoOutputs = 2
	}

	for i, sc := range d.splitCodegens {
		start := len(backing)
		prefix := sc.Prefix.string()

		for part := 0; part < sc.OutNum; part++ {
			backing = append(backing, copyFileOutputVFS(module, prefix+"."+strconv.Itoa(part)+".cpp"))
		}

		backing = append(backing, copyFileOutputVFS(module, filepath.Base(prefix)+".cpp"), copyFileOutputVFS(module, filepath.Base(prefix)+".h"))

		outEnd := len(backing)

		backing = append(backing, e.sourceInputForScheduling(prefix+".in"))
		push(prodSplitCodegen, i, start, outEnd)
		positions[len(positions)-1].autoOutputs = int32(sc.OutNum)
	}

	for i, bc := range d.baseCodegens {
		start := len(backing)
		prefix := filepath.Base(bc.Prefix.string())

		backing = append(backing, copyFileOutputVFS(module, prefix+".cpp"), copyFileOutputVFS(module, prefix+".h"))
		push(prodBaseCodegen, i, start, len(backing))
	}

	runIns := func(inFiles []ANY) {
		for _, f := range inFiles {
			backing = append(backing, e.sourceInputForSchedulingOf(f))
		}
	}

	for i, lp := range d.listProtos {
		start := len(backing)
		out := copyFileOutputVFS(module, lp.Output.string())

		backing = append(backing, out, listProtoHeader(out))

		outEnd := len(backing)

		runIns(lp.Files)
		push(prodListProto, i, start, outEnd)
	}

	for i, stmt := range d.proto2Fbs {
		output := copyFileOutputVFS(module, strings.TrimSuffix(stmt.Source.string(), filepath.Ext(stmt.Source.string()))+".fbs").rel().build()

		positions = append(positions, ProducerPos{kind: prodProto2Fbs, index: i, outs: e.ctx.na.vfsList(output), ins: e.srcInsCandidate(stmt.Source), autoOutputs: 1})
	}

	for i, token := range d.pireInline {
		input := e.moduleSourceVFS(token.Value)
		output, _ := composeCCPaths(e.instance, e.moduleSourceRel(token.Value), input, ModuleCCInputs{}, "")
		start := len(backing)

		backing = append(backing, output, input)
		push(prodPireInline, i, start, start+1)
	}

	for i, rp := range d.runPrograms {
		outputs := e.prepareRunProgramOutputs(rp)
		e.prOutputs = append(e.prOutputs, outputs)

		start := len(backing)
		runIns(rp.INFiles)
		positions = append(positions, ProducerPos{kind: prodRunProgram, index: i, outs: outputs.paths, ins: backing[start:]})
	}

	for i, rp := range d.runJavaPrograms {
		r := parseJavaRunProgram(module, rp.Call)
		start := len(backing)

		for _, name := range r.out {
			backing = append(backing, copyFileOutputVFS(module, name.string()))
		}

		auto := backing[start:]
		for _, out := range javaRunProgramOutputs(module, r) {
			if !slices.Contains(auto, out) {
				backing = append(backing, out)
			}
		}

		outEnd := len(backing)

		runIns(r.in)
		push(prodRunJava, i, start, outEnd)
		positions[len(positions)-1].autoOutputs = int32(len(auto))
	}

	for i, rp := range d.runPython {
		outputs := e.prepareRunPythonOutputs(rp)
		e.pyRunOutputs = append(e.pyRunOutputs, outputs)

		start := len(backing)
		runIns(rp.INFiles)
		backing = append(backing, 0) // The script is bound when this action reaches the queue head.
		positions = append(positions, ProducerPos{kind: prodRunPython, index: i, outs: outputs.paths, ins: backing[start:]})
	}

	for i, archive := range d.archiveAsm {
		start := len(backing)

		backing = append(backing, build(module, "/", archive.Name, d.cc.objSufDot(), ".rodata"))

		outEnd := len(backing)

		for _, file := range archive.Files {
			backing = append(backing, moduleInputCandidateVFS(module, file))
		}

		push(prodArchiveAsm, i, start, outEnd)
		positions[len(positions)-1].autoOutputs = 1
	}

	srcs := e.prodSrcs[:0]

	for i := range d.srcs {
		meta := &d.srcs[i]

		if e.instance.Language == LangDocsProto && srcExtClassOf(meta.Source) != srcExtProto {
			continue
		}

		if !meta.Auto && (e.deferCC || isCodegenProducingSrcID(meta.Source)) {
			e.resolveSrc(meta)

			if e.collectExplicitArchiveInput(*meta) {
				continue
			}

			srcs = append(srcs, *meta)
		}
	}

	defer func() { e.prodSrcs = srcs }()

	for i, st := range d.goCodegens {
		outsMark := len(e.prodVFS)

		for _, name := range st.outputNames() {
			e.prodVFS = append(e.prodVFS, build(module, "/", name))
		}

		outs := e.prodVFSTake(outsMark)
		insMark := len(e.prodVFS)

		for _, input := range st.files {
			e.prodVFS = append(e.prodVFS, e.sourceInputForScheduling(input.string()))
		}

		positions = append(positions, ProducerPos{kind: prodGoCodegen, index: i, outs: outs, ins: e.prodVFSTake(insMark)})
	}

	for i, batch := range d.userverProtos {
		start := len(e.prodVFS)

		for _, file := range batch.files {
			e.prodVFS = append(e.prodVFS, batch.outputs(file.path)...)
		}

		outs := e.prodVFSTake(start)

		start = len(e.prodVFS)

		if batch.descriptor != "" {
			e.prodVFS = append(e.prodVFS, copyFileOutputVFS(module, batch.descriptor))
		}

		for _, file := range batch.files {
			e.prodVFS = append(e.prodVFS, build(file.path))
		}

		positions = append(positions, ProducerPos{kind: prodUserverProto, index: i, outs: outs, ins: e.prodVFSTake(start), autoOutputs: int32(len(outs))})
	}

	if goModule {
		for _, index := range goModuleCgoExports(d) {
			src := d.srcs[index].Source
			out := build(module, "/", src.string())
			outsMark := len(e.prodVFS)

			e.prodVFS = append(e.prodVFS, out)

			srcs[index].Source = out.any()
			srcs[index].Resolved = ResolvedSource{Path: out, Fixed: true}

			positions = append(positions, ProducerPos{
				kind:  prodGoCgoCopy,
				index: index,
				outs:  e.prodVFSTake(outsMark),
				ins:   e.srcInsCandidate(src),
			})
		}
	}

	for i, m := range srcs {
		if isPythonProtoModule(d) {
			m.Stmt = -i - 1
			srcs[i] = m
		}

		var outs, ins []VFS
		var autoOutputs int32

		if isCodegenProducingSrcID(m.Source) {
			outs, ins, autoOutputs = e.srcPosition(m)
		} else {
			mark := len(e.prodVFS)

			e.prodVFS = append(e.prodVFS, e.schedulingSourceANY(m.Source, m.Resolved))
			ins = e.prodVFSTake(mark)

			if m.Prio == stmtPrioSrcs && srcExtClassOf(m.Source) == srcExtCSource {
				if _, known := moduleRootedANY(e.instance.Path, m.Source); known {
					ins = nil
				}
			}
		}

		positions = append(positions, ProducerPos{
			kind:           prodSrc,
			index:          i,
			outs:           outs,
			ins:            ins,
			variantOutputs: len(outs) > 0 && variantSourceOutputs(m.Source),
			autoOutputs:    autoOutputs,
		})
	}

	if goModule {
		if len(d.cgoSrcs) > 0 {
			outsMark := len(e.prodVFS)

			for _, f := range d.cgoSrcs {
				e.prodVFS = append(e.prodVFS, e.goCgoOut(f, ".cgo1.go"), e.goCgoOut(f, ".cgo2.c"))
			}

			e.prodVFS = append(e.prodVFS,
				build(module, "/_cgo_export.h"),
				build(module, "/_cgo_export.c"),
				build(module, "/_cgo_gotypes.go"),
				build(module, "/_cgo_main.c"))

			outs := e.prodVFSTake(outsMark)
			insMark := len(e.prodVFS)

			for _, f := range d.cgoSrcs {
				e.prodVFS = append(e.prodVFS, source(module, "/", f.string()))
			}

			positions = append(positions, ProducerPos{kind: prodGoCgo1, index: 0, outs: outs, ins: e.prodVFSTake(insMark)})
		}
	}

	for i, srcTok := range d.ymapsSprotoSrcs {
		protoRelPath := e.protoSourceRel(srcTok.Value).string()
		sprotoMark := len(e.prodVFS)

		e.prodVFS = append(e.prodVFS, build(strings.TrimSuffix(protoRelPath, ".proto"), ".sproto.h"))

		positions = append(positions, ProducerPos{
			kind:  prodSproto,
			index: i,
			outs:  e.prodVFSTake(sprotoMark),
			ins:   e.srcInsCandidate(srcTok.Value),
		})
	}

	for i, stmt := range d.pchFiles {
		start := len(backing)
		backing = append(backing, copyFileOutputVFS(module, stmt.Output.string()))
		command, locals := e.configuredPch(stmt)
		pch := pchCommand{emit: e, locals: locals}
		pch.bindings(nil).visitInputs(command, func(operand ANY) {
			if input := e.sourceInputForSchedulingOf(operand); input.isBuild() {
				backing = append(backing, input)
			}
		})
		push(prodPchFile, i, start, start+1)
	}

	for i, stmt := range d.llvmCompile {
		var outputs []VFS

		if stmt.Kind == tokBpfStatic {
			outputs = e.ctx.na.vfsList(copyFileOutputVFS(module, stmt.Output), copyFileOutputVFS(module, stmt.Source+".bpf.o"))
		} else {
			outputs = e.ctx.na.vfsList(copyFileOutputVFS(module, stmt.Output))
		}

		positions = append(positions, ProducerPos{
			kind: prodLlvmCompile, index: i,
			outs: outputs,
			ins:  e.srcInsCandidate(internStr(stmt.Source).any()),
		})
	}

	for i := range d.luaCompile {
		stmt := &d.luaCompile[i]

		stmt.Resolved = resolveSource(e.ctx, e.instance, stmt.Source, d.srcDirs)

		positions = append(positions, ProducerPos{
			kind: prodLuaCompile, index: i,
			outs: e.ctx.na.vfsList(copyFileOutputVFS(module, stmt.Source+".o")),
			ins:  e.srcInsCandidate(internStr(stmt.Source).any()),
		})
	}

	for i, stmt := range d.llvmBc {
		suffix := e.llvmBcSuffix(stmt)
		outsMark := len(e.prodVFS)

		e.prodVFS = append(e.prodVFS,
			build(module, "/", stmt.Name, "_optimized", suffix, ".bc"),
			build(module, "/", stmt.Name, "_merged", suffix, ".bc"))

		if stmt.GenerateMachineCode {
			e.prodVFS = append(e.prodVFS, build(module, "/", stmt.Name, "_optimized", suffix, ".bc.o"))
		}

		if !stmt.NoCompile {
			for _, src := range stmt.Sources {
				e.prodVFS = append(e.prodVFS, build(e.llvmBcRootRelArcSrc(src), suffix, ".bc"))
			}
		}

		outs := e.prodVFSTake(outsMark)
		insMark := len(e.prodVFS)

		for _, src := range stmt.Sources {
			if stmt.NoCompile {
				e.prodVFS = append(e.prodVFS, build(e.llvmBcRootRelArcSrc(src), suffix, ".bc"))
			} else if v := runInputBuildCandidate(module, src); v != 0 {
				e.prodVFS = append(e.prodVFS, v)
			}
		}

		positions = append(positions, ProducerPos{
			kind:  prodLlvmBc,
			index: i,
			outs:  outs,
			ins:   e.prodVFSTake(insMark),
		})
	}

	for i := range d.enumSrcs {
		stmt := d.enumSrcs[i]
		enDir, enSep, enBase := e.enumSerializedBaseParts(stmt)
		outsMark := len(e.prodVFS)

		if stmt.Variant != "noexcept_header" {
			e.prodVFS = append(e.prodVFS, build(enDir, enSep, enBase, "_serialized.cpp"))
		}

		if stmt.Variant == "with_header" || stmt.Variant == "noexcept_header" {
			e.prodVFS = append(e.prodVFS, build(enDir, enSep, enBase, "_serialized.h"))
		}

		outs := e.prodVFSTake(outsMark)
		insMark := len(e.prodVFS)

		e.prodVFS = append(e.prodVFS, e.enumHeaderSourceInput(stmt.Header, d.srcDirs).rel().build())

		if _, rooted := moduleRootedVFS(module, stmt.Header.string()); !rooted {
			e.prodVFS = append(e.prodVFS, enumHeaderBuildClean(stmt.Header))
		}

		positions = append(positions, ProducerPos{
			kind:  prodEnum,
			index: i,
			outs:  outs,
			ins:   e.prodVFSTake(insMark),
		})

		if stmt.Variant != "noexcept_header" {
			positions[len(positions)-1].autoOutputs = 1
		}
	}

	if d.lj21 != nil {
		outsMark := len(e.prodVFS)

		for _, lua := range d.lj21.Luas {
			e.prodVFS = append(e.prodVFS, build(module, "/", strings.TrimSuffix(lua, ".lua"), ".raw"))
		}

		positions = append(positions, ProducerPos{kind: prodLj21, outs: e.prodVFSTake(outsMark)})
	}

	for i, a := range d.archives {
		if a.Name == "" {
			continue
		}

		outsMark := len(e.prodVFS)

		e.prodVFS = append(e.prodVFS, copyFileOutputVFS(module, a.Name))

		outs := e.prodVFSTake(outsMark)
		insMark := len(e.prodVFS)

		for _, f := range a.Files {
			e.prodVFS = append(e.prodVFS, moduleInputCandidateVFS(module, f))
		}

		positions = append(positions, ProducerPos{
			kind:  prodArchive,
			index: i,
			outs:  outs,
			ins:   e.prodVFSTake(insMark),
		})
	}

	for i, conf := range d.checkConfigHeaders {
		outsMark := len(e.prodVFS)

		e.prodVFS = append(e.prodVFS, checkConfigHGeneratedVFS(module, conf.Value))

		positions = append(positions, ProducerPos{
			kind:        prodCheckConfigH,
			index:       i,
			outs:        e.prodVFSTake(outsMark),
			autoOutputs: 1,
		})
	}

	for i := range cythonPlans {
		plan := &cythonPlans[i]

		plan.source = resolveSource(e.ctx, e.instance, plan.stmt.Src, d.srcDirs)

		positions = append(positions, ProducerPos{kind: prodCython, index: i,
			outs:        append([]VFS{plan.generatedVFS}, plan.headerVFS...),
			ins:         []VFS{e.schedulingSource(plan.stmt.Src, plan.source)},
			autoOutputs: 1,
		})
	}

	if len(d.swigC) > 0 {
		outsMark := len(e.prodVFS)

		for _, stmt := range d.swigC {
			prefix := swigOutputPrefix(stmt.Src, stmt.Module)

			e.prodVFS = append(e.prodVFS, build(module, "/", prefix, ".swg", cythonOutExt(stmt.CMode)), build(module, "/", prefix, ".py"))
		}

		outs := e.prodVFSTake(outsMark)
		positions = append(positions, ProducerPos{kind: prodSwigAll, outs: outs, autoOutputs: int32(len(outs))})
	}

	for i, js := range d.joinSrcs {
		outsMark := len(e.prodVFS)

		e.prodVFS = append(e.prodVFS, copyFileOutputVFS(module, js.OutputName))

		outs := e.prodVFSTake(outsMark)
		insMark := len(e.prodVFS)

		for _, src := range js.Sources {
			if v := runInputBuildCandidate(module, src.string()); v != 0 {
				e.prodVFS = append(e.prodVFS, v)
			}
		}

		positions = append(positions, ProducerPos{
			kind:        prodJoinSrcs,
			index:       i,
			outs:        outs,
			ins:         e.prodVFSTake(insMark),
			autoOutputs: 1,
		})
	}

	return positions, srcs
}

func (e *EmitContext) emitDeclaredProducers(cythonPlans []CythonStmtPlan) {
	if e.peers != nil {
		env := Environment{s: &e.frame.ifEnv}

		for _, decl := range e.peers.ResourceGlobals {
			env.setResource(decl)
		}
	}

	positions, srcs := e.producerPositions(cythonPlans)

	positions = e.orderedProducerPositions(positions, cythonPlans)
	e.prodPos = positions

	if e.producerOutputs == nil {
		e.producerOutputs = make(map[VFS]int, len(positions))
	}

	e.pendingProducers = 0

	for _, i := range e.prodOrder {
		pos := &positions[i]

		if len(pos.outs) > 0 {
			e.pendingProducers++
		}

		for _, output := range pos.outs {
			e.producerOutputs[output] = i
		}
	}

	if e.deferCC {
		for i := range e.srcs {
			e.queueSource(i)
		}
	}

	e.commandQueueActive = true
	e.drainCommands(cythonPlans, srcs)
}

func (e *EmitContext) queueSource(index int) {
	e.resolveSrc(&e.srcs[index])

	meta := e.srcs[index]
	outs, ins, _ := e.srcPosition(meta)
	pos := ProducerPos{kind: prodQueuedSrc, index: index, outs: outs, ins: ins,
		variantOutputs: len(outs) > 0 && variantSourceOutputs(meta.Source)}

	if len(outs) > 0 {
		e.pendingProducers++
	}

	for _, output := range outs {
		if e.producerOutputs[output] != submittedProducer {
			e.producerOutputs[output] = len(e.prodPos)
		}
	}

	e.prodOrder = append(e.prodOrder, len(e.prodPos))
	e.prodPos = append(e.prodPos, pos)
}

func (e *EmitContext) bindDeclaredProgramInputs(inputs []VFS, tokens []ANY) {
	for i, token := range tokens {
		if !inputs[i].isBuild() {
			continue
		}

		if _, declared := e.producerOutputs[inputs[i]]; declared {
			continue
		}

		if _, rooted := moduleRootedANY(e.instance.Path, token); rooted {
			continue
		}

		root := buildClean(token.string())

		if _, declared := e.producerOutputs[root]; declared {
			inputs[i] = root
		}
	}
}

func (e *EmitContext) includesPendingOutput(info *GeneratedFileInfo, pi int) bool {
	others := e.pendingProducers

	if len(e.prodPos[pi].outs) > 0 {
		others--
	}

	if others <= 0 {
		return false
	}

	local := info.parsedIncludes().bucket(parsedIncludesLocal)

	if len(local) == 0 {
		return false
	}

	dir := pathDir(info.OutputPath.relString())

	for _, d := range local {
		target := d.target.str()
		candidates := [2]STR{target}

		if d.quotedLike() && dir != "" {
			candidates[1] = internedV(dir, "/", target.string())
		}

		for _, rel := range candidates {
			if from, declared := e.producerOutputs[rel.build()]; rel != 0 && declared && from >= 0 && from != pi && !e.prodPos[from].done {
				return true
			}
		}
	}

	return false
}

func (e *EmitContext) producerInputPending(input VFS, pi int) bool {
	if info := e.codegen.lookup(input); info != nil {
		return e.includesPendingOutput(info, pi)
	}

	from, declared := e.producerOutputs[input]

	return declared && from >= 0 && from != pi && !e.prodPos[from].done
}

func (e *EmitContext) drainCommands(cythonPlans []CythonStmtPlan, srcs []SrcMeta) {
	blocked := 0
	e.archiveAction = e.archiveInputExts.declared()

	for e.commandHead < len(e.prodOrder) {
		pi := e.prodOrder[e.commandHead]
		pos := e.prodPos[pi]

		e.commandHead++

		ready := true
		switch pos.kind {
		case prodRunProgram:
			e.bindDeclaredProgramInputs(pos.ins, e.d.runPrograms[pos.index].INFiles)
		case prodRunPython:
			stmt := e.d.runPython[pos.index]
			e.bindDeclaredProgramInputs(pos.ins, stmt.INFiles)
			script := &pos.ins[len(stmt.INFiles)]
			if *script == 0 {
				*script = e.bindRunScript(stmt.ScriptPath, pi)
			}
			ready = *script != 0
		case prodRunJava:
			call := parseJavaRunProgram(e.instance.Path.relString(), e.d.runJavaPrograms[pos.index].Call)

			e.bindDeclaredProgramInputs(pos.ins, call.in)
		}

		for _, input := range pos.ins {
			if e.producerInputPending(input, pi) {
				ready = false

				break
			}
		}

		if ready && pos.searchPyInputs && e.pendingProducers > 0 {
			ready = !e.pyInputsPending(e.d.pySrcGroups[pos.index], pi)
		}

		if !ready {
			e.prodOrder = append(e.prodOrder, pi)
			blocked++

			if blocked == len(e.prodOrder)-e.commandHead {
				throwFmt("gen: %s declares a dependency cycle among generating macros", e.instance.Path.relString())
			}

			continue
		}

		blocked = 0
		e.prodPos[pi].done = true

		if len(pos.outs) > 0 {
			e.pendingProducers--
		}

		switch pos.kind {
		case prodConfiguredAction:
			e.emitConfiguredAction(e.d.configuredActions[pos.index])
		case prodResource:
			e.emitResourceFile(e.resources[pos.index:pos.end], e.d.unit.HashTag)
		case prodPyGroup:
			e.emitPySourceGroup(pos.index)
		case prodPyRegister:
			e.emitPyRegistration(e.d.pyRegister[pos.index])
		case prodPyNoCheck:
			e.emitNoCheckImportsObjcopy()
		case prodPyMain:
			e.emitPyMainObjcopy()
		case prodQueuedSrc:
			meta := e.srcs[pos.index]

			e.srcs[pos.index] = SrcMeta{}
			e.emitOneSource(meta)
		case prodFromSandbox:
			e.emitFromSandbox(e.d.fromSandboxes[pos.index])
		case prodBundle:
			e.emitBundle(e.d.bundles[pos.index])
		case prodPireInline:
			e.emitPireInline(pos.ins[0], pos.outs[0])
		case prodProto2Fbs:
			e.emitProto2Fbs(e.d.proto2Fbs[pos.index], pos.outs[0])
		case prodFromArchive:
			e.emitFromArchive(e.d.fromArchives[pos.index])
		case prodDocsCopy:
			e.emitDocsCopy(e.d.docs.copies[pos.index])
		case prodCuda:
			e.emitCudaSrcs(e.d.cudaSrcs[pos.index])
		case prodImplib:
			e.emitImplib(e.d.implibs[pos.index])
		case prodCopyFile:
			e.emitCopyFileStmt(e.d.copyFiles[pos.index], pos)
		case prodConfigureFile:
			e.emitExplicitCF(e.d.configureFiles[pos.index])
		case prodAntlrRun:
			e.emitAntlrRunStmt(e.d.antlrRuns[pos.index])
		case prodAntlr4Grammar:
			e.emitAntlr4GrammarStmt(e.d.antlr4Grammars[pos.index])
		case prodBuildInfo:
			e.emitBuildInfoStmt()
		case prodDecimalMD5:
			e.emitDecimalMD5Stmt(e.d.decimalMD5[pos.index])
		case prodBuildMn:
			e.emitBuildMnStmt(e.d.buildMns[pos.index])
		case prodSplitCodegen:
			e.emitSplitCodegenStmt(e.d.splitCodegens[pos.index])
		case prodBaseCodegen:
			e.emitBaseCodegen(e.d.baseCodegens[pos.index])
		case prodRunProgram:
			e.emitRunProgramStmt(e.d.runPrograms[pos.index], e.prOutputs[pos.index])
			e.prOutputs[pos.index] = runOutputPlan{}
		case prodRunJava:
			e.emitNativeJavaProgram(e.d.runJavaPrograms[pos.index])
		case prodRunPython:
			e.emitRunPythonStmt(e.d.runPython[pos.index], e.pyRunOutputs[pos.index], pos.ins[len(pos.ins)-1])
			e.pyRunOutputs[pos.index] = runPythonOutputs{}
		case prodArchiveAsm:
			e.emitArchiveAsmForAR(e.d.archiveAsm[pos.index])
		case prodSrc:
			meta := srcs[pos.index]

			if srcExtClassOf(meta.Source) == srcExtRos {
				e.emitRosSource(meta)
			} else if srcExtClassOf(meta.Source) == srcExtGettext {
				input := pos.ins[len(pos.ins)-1]

				if len(pos.ins) > 1 {
					info := e.codegen.lookup(pos.ins[0])

					if info == nil {
						throwFmt("gen: %s: no source or producer for %s", e.instance.Path.relString(), input.string())
					}

					input = info.OutputPath
				}

				e.emitGettextSource(input, pos.outs[0])
			} else {
				e.emitOneSource(meta)
			}
		case prodGoCgoCopy:
			e.emitGoCgoCopyStmt(e.d.srcs[pos.index])
		case prodGoCgo1:
			e.emitGoCgo1Stmt()
		case prodGoCodegen:
			e.emitGoCodegenStmt(e.d.goCodegens[pos.index])
		case prodListProto:
			e.emitListProto(e.d.listProtos[pos.index])
		case prodUserverProto:
			e.emitUserverProtos(e.d.userverProtos[pos.index])
		case prodEnum:
			e.emitEnumSrcStmt(e.d.enumSrcs[pos.index], pos)
		case prodLj21:
			e.emitLuaJit21()
		case prodArchive:
			e.emitArchiveStmt(e.d.archives[pos.index])
		case prodCheckConfigH:
			e.emitCheckConfigHStmt(e.d.checkConfigHeaders[pos.index].Value)
		case prodRagel6:
			e.emitRagel6Build(e.d.ragel6Builds[pos.index])
		case prodCython:
			e.emitCythonCppPlanned(cythonPlans[pos.index : pos.index+1])
		case prodSwigAll:
			e.emitSwigC()
		case prodJoinSrcs:
			e.emitJoinSrcsStmt(e.d.joinSrcs[pos.index])
		case prodSproto:
			e.emitYmapsSprotoStmt(e.d.ymapsSprotoSrcs[pos.index].Value)
		case prodLlvmBc:
			e.emitLlvmBcStmt(e.d.llvmBc[pos.index])
		case prodPchFile:
			e.emitPchFile(e.d.pchFiles[pos.index])

		case prodLlvmCompile:
			e.emitLlvmCompile(e.d.llvmCompile[pos.index])
		case prodLuaCompile:
			e.emitLuaCompile(e.d.luaCompile[pos.index])
		}

		if len(e.actionArchiveInputs) != 0 {
			e.collectActionArchiveInputs()
		}
	}

	e.archiveAction = false
}
