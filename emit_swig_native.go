package main

import (
	"path"
	"slices"
	"strings"
)

func (e *EmitContext) emitNativeSwigSource(meta SrcMeta, python bool) {
	ctx, instance, d := e.ctx, e.instance, e.d
	na := ctx.na
	src := e.sourceForEmission(meta)
	srcRel := composeSrcDirOutputRel(instance.Path.relString(), src.relString())
	cpp := build(instance.Path.relString(), "/", strings.TrimSuffix(srcRel, path.Ext(srcRel)), "_wrap.swg.cpp")
	name, module := e.nativeSwigModuleNames()
	extension := ".pm"

	if python {
		extension = ".py"
	}

	moduleOutput := build(instance.Path.relString(), "/", name, extension)
	outputs := na.vfsList(cpp, moduleOutput)
	var flags [2]actionOutputFlags

	if command := instance.Platform.conf.program.commands["_SRC:swg"]; command != nil && command.cmd != "" {
		locals := [...]confMacroBinding{
			nativeCommandLocal("SRC", []ANY{internAny(srcRel)}),
			nativeCommandLocal("REALPRJNAME", []ANY{internAny(name)}),
		}
		e.visitConfiguredOutputs(command, locals[:], func(output VFS, declared macroFlags) {
			if i := slices.Index(outputs, output); i >= 0 {
				flags[i] |= actionOutputModifiers(declared)
			}
		})
	}

	swigRef, swigBin := e.tool(argContribToolsSwig)
	ref := ctx.emit.reserve()

	meta.Source = cpp.any()
	e.enqueueSrc(meta)

	var cppInfo *GeneratedFileInfo

	pending := e.pendingEmit(func() {
		cv := e.scanner.walkClosure(src, d.scanCtx, scanDomainSwig)
		buckets := cv.bucketList()
		closure := collectBucketVFS(na, buckets, func(VFS) bool { return true })

		cppInfo.attributes.parsedIncludes.put(cppInfo.id, ParsedIncludeSet{parsedIncludesLocal: collectSwigInducedIncludes(e.scanner, src, closure)})

		var args []ANY

		if python {
			args = []ANY{swigBin.any(), strModule.any(), internStr(name).any(), strCpperraswarn.any(),
				strC5.any(), argPython.any(), argInterface.any(), internStr(module).any(),
				argDashO.any(), cpp.any(), strOutdir2.any(), instance.Path.rel().build().any()}
		} else {
			args = []ANY{swigBin.any(), strC5.any(), strCpperraswarn.any(),
				strModule.any(), internStr(name).any(), strShadow.any(), strPerl.any(),
				argDashO.any(), cpp.any(), strOutdir2.any(), instance.Path.rel().build().any()}
		}

		args = append(args, swigJNIIncludeArgs(d.cc.SwigInclude)[1:]...)
		args = append(args, src.any())

		roots := na.inputList(na.vfsList(src))
		inputs := na.inputList(na.vfsList(swigBin), roots...)

		e.emitReservedNode(NodeSpec{Node: Node{Platform: instance.Platform,
			Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(na.anyList(args...)), Env: envVarsVCS}),
			Env:  envVarsVCS, Inputs: inputs, Outputs: outputs,
			KV:             &swigJNIKV,
			ForeignDepRefs: na.refList(swigRef)}, input: InputSpec{roots: roots},
		}, ref)
	})

	cppInfo = e.register(GeneratedFileSpec{
		OutputPath:    cpp,
		ProducerRef:   ref,
		GeneratorRefs: na.refList(swigRef),
		OutputFlags:   flags[0],
		OnUse:         pending,
	})

	e.register(GeneratedFileSpec{
		OutputPath:      moduleOutput,
		ProducerRef:     ref,
		ProducerMainOut: cpp,
		GeneratorRefs:   na.refList(swigRef),
		OutputFlags:     flags[1],
		OnUse:           pending,
	})
}

func (e *EmitContext) nativeSwigModuleNames() (string, string) {
	stmt := e.d.moduleStmt
	dir := e.instance.Path.relString()

	if isDllModuleType(stmt.Name) {
		name := javaRealPrjName(dir, javaNameTwoDirs)
		args := parseDllModuleArgs(stmt.Args)

		if args.hasName {
			name = args.name.string()
		}

		return name, strings.TrimSuffix(dllOutputName(e.instance, stmt), ".so")
	}

	if isProgramModuleType(stmt.Name) {
		module := programBinaryName(e.instance, stmt)

		return strings.TrimPrefix(module, stmt.Prefix), module
	}

	name := javaRealPrjName(dir, javaNameThreeDirs)

	if len(stmt.Args) > 0 {
		name = stmt.Args[0].string()
	}

	return name, e.d.unit.ARPrefix + name
}

func (d *ModuleData) finishNativeSwigConfig(env Environment) {
	if d.unit.SwigLang == 0 {
		value, bound := env.lookupSTR(envSwigLang)

		if !bound {
			value = strPython2
		}

		d.unit.SwigLang = value
	}
}
