package main

import (
	"path/filepath"
	"strings"
)

var (
	bisonCppSkeletonDirectives = quotedDirectives(bisonCppSkeletonInputs)
	bisonYKV                   = KV{P: pkYC, PC: pcLightGreen}
)

var bisonCppSkeletonInputs = []VFS{
	source("contrib/tools/bison/data/m4sugar/foreach.m4"),
	source("contrib/tools/bison/data/m4sugar/m4sugar.m4"),
	source("contrib/tools/bison/data/skeletons/bison.m4"),
	source("contrib/tools/bison/data/skeletons/c++-skel.m4"),
	source("contrib/tools/bison/data/skeletons/c++.m4"),
	source("contrib/tools/bison/data/skeletons/c-like.m4"),
	source("contrib/tools/bison/data/skeletons/c-skel.m4"),
	source("contrib/tools/bison/data/skeletons/c.m4"),
	source("contrib/tools/bison/data/skeletons/glr.cc"),
	source("contrib/tools/bison/data/skeletons/lalr1.cc"),
	source("contrib/tools/bison/data/skeletons/location.cc"),
	source("contrib/tools/bison/data/skeletons/stack.hh"),
	source("contrib/tools/bison/data/skeletons/variant.hh"),
	source("contrib/tools/bison/data/skeletons/yacc.c"),
}

func bisonGeneratedRel(srcRel, genExt string) string {
	if strings.Contains(srcRel, "/") {
		return "_/" + srcRel + genExt
	}

	return srcRel + genExt
}

func (e *EmitContext) bisonSourceOutput(src ANY) VFS {
	return build(e.instance.Path.relString(), "/", bisonGeneratedRel(e.moduleSourceRel(src), e.d.cc.BisonGenExt))
}

func (e *EmitContext) emitBisonProducer(meta SrcMeta) {
	src := meta.Source
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	srcRel := e.moduleSourceRel(src)
	genExt := d.cc.BisonGenExt
	bisonRef, bisonBin := bisonTool(ctx, instance)
	m4Ref, m4Bin := m4Tool(ctx, instance)
	preprocessHeader := genExt != ".c"
	baseNoExt := strings.TrimSuffix(srcRel, filepath.Ext(srcRel))
	headerRel := baseNoExt + ".h"
	headerVFS := build(instance.Path.relString(), "/", headerRel)
	generatedVFS := e.bisonSourceOutput(src)
	srcVFS := e.sourceForEmission(meta)
	localBucket := e.scanner.parsedBucketForInput(srcVFS, parsedIncludesHeader, nil)
	ycRef := ctx.emit.reserve()
	env := na.envList(EnvVar{Name: envARCADIA_ROOT_DISTBUILD, Value: strS.any()}, EnvVar{Name: envBISON_PKGDATADIR, Value: strBisonPkgData.any()}, EnvVar{Name: envM4, Value: m4Bin.any()})
	preprocessEnv := envVarsVCS
	python3 := d.cc.TC.Python3
	scanner := e.scanner
	scanCtx := d.scanCtx
	flags := commandVariableArgs(d.cc.CompilerEnv, envBisonFlags)
	head := na.anys.alloc(5 + len(flags))[:0]

	head = append(head, bisonBin.any())
	head = append(head, flags...)

	head = append(head,
		internV("--defines=", headerVFS.prefix(), headerVFS.relString()).any(),
		argDashO.any(),
		generatedVFS.any(),
		srcVFS.any())

	na.anys.commit(len(head))

	head = head[:len(head):len(head)]

	pe := func() {
		var views []Closure
		inputCount := 2

		if preprocessHeader {
			inputCount++

			for _, sk := range bisonCppSkeletonInputs {
				view := scanner.walkClosure(sk, scanCtx, scanDomainCC)
				views = append(views, view)
				inputCount += len(view.bucketList())
			}
		}

		inputs := na.inputs.alloc(inputCount)[:0]

		dedupers.with(func(deduper *DeDuper) {
			tools := na.vfsList(bldContribToolsBisonBison, bldContribToolsM4M4)
			source := na.vfsList(srcVFS)

			for _, v := range tools {
				deduper.add(v.strID())
			}

			deduper.add(srcVFS.strID())
			inputs = append(inputs, tools, source)

			if !preprocessHeader {
				return
			}

			scripts := na.vfs.alloc(1 + len(bisonCppSkeletonInputs))[:0]

			scripts = append(scripts, bisonPreprocessPyVFS)
			scripts = append(scripts, bisonCppSkeletonInputs...)
			na.vfs.commit(len(scripts))
			scripts = scripts[:len(scripts):len(scripts)]

			for _, v := range scripts {
				deduper.add(v.strID())
			}

			inputs = append(inputs, scripts)

			for _, skCV := range views {
				for _, bucket := range skCV.bucketList() {
					if filtered := na.filterSeen(deduper, bucket); len(filtered) > 0 {
						inputs = append(inputs, filtered)
					}
				}
			}
		})

		na.inputs.commit(len(inputs))
		inputs = inputs[:len(inputs):len(inputs)]

		cmds := na.cmds.alloc(2)[:0]

		cmds = append(cmds, Cmd{CmdArgs: na.chunkList(head), Env: env})

		if preprocessHeader {
			cmds = append(cmds, Cmd{
				CmdArgs: na.chunkList(na.anyList(python3,
					bisonPreprocessPyVFS.any(),
					headerVFS.any())),
				Env: preprocessEnv,
			})
		}

		na.cmds.commit(len(cmds))

		cmds = cmds[:len(cmds):len(cmds)]

		e.emitReservedNode(NodeSpec{Node: Node{Platform: instance.Platform,
			Cmds:    cmds,
			DepRefs: na.refList(bisonRef, m4Ref),
			Env:     env, Inputs: inputs, Outputs: na.vfsList(headerVFS, generatedVFS),
			KV:        &bisonYKV,
			Resources: usesPython3}, input: InputSpec{roots: inputs[1:]},
		}, ycRef)
	}

	pending := e.pendingEmit(pe)

	e.register(GeneratedFileSpec{
		OutputPath:     headerVFS,
		ProducerRef:    ycRef,
		GeneratorRefs:  e.ctx.na.refList(bisonRef, m4Ref),
		ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: localBucket},
		OnUse:          pending,
	})

	generatedParsed := na.dirList(append([]IncludeDirective{{kind: includeQuoted, target: includeTarget(headerVFS.rel().any())}}, localBucket...)...)

	e.register(GeneratedFileSpec{
		OutputPath:     generatedVFS,
		ProducerRef:    ycRef,
		GeneratorRefs:  e.ctx.na.refList(bisonRef, m4Ref),
		ParsedIncludes: ParsedIncludeSet{parsedIncludesLocal: generatedParsed},
		OnUse:          pending,
	})
}

func (e *EmitContext) emitBisonY(meta SrcMeta) {
	e.emitBisonProducer(meta)

	meta.Source = e.bisonSourceOutput(meta.Source).any()
	e.enqueueSrc(meta)
}

func bisonTool(ctx *GenCtx, instance ModuleInstance) (NodeRef, VFS) {
	return ctx.toolRef(instance.Platform, argContribToolsBison)
}

func m4Tool(ctx *GenCtx, instance ModuleInstance) (NodeRef, VFS) {
	return ctx.toolRef(instance.Platform, argContribToolsM4)
}
