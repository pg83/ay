package main

import (
	"slices"
	"strings"
)

const (
	pyAssertRewriteMacro = "_PY3_ASSERT_REWRITE"
	pyAssertRewriteExt   = ".yapyc3ar"
	pyTestNamespace      = "__tests__"
	pyTestModulePrefix   = pyTestNamespace + "."
)

var pyAssertRewriteKV = KV{P: pkAR, PC: pcYellow}

func (s PyScope) isPytestSource(module, src string) bool {
	switch {
	case s.ModuleName != nil:
		return strings.HasPrefix(s.ModuleName.string(), pyTestModulePrefix)
	case s.TopLevel:
		name := relStem(src)

		return strings.HasPrefix(name, pyTestModulePrefix) || strings.HasPrefix(name, pyTestNamespace+"/")
	case s.Namespace != nil:
		namespace := s.Namespace.string()

		return namespace == pyTestNamespace || strings.HasPrefix(namespace, pyTestModulePrefix)
	default:
		return module == pyTestNamespace || strings.HasPrefix(module, pyTestModulePrefix) || strings.HasPrefix(module, pyTestNamespace+"/")
	}
}

func (e *EmitContext) emitPyAssertRewrites(items []PyResfsItem) {
	if len(items) == 0 {
		return
	}

	size := pyResfsGroupSize(e.d.pyResfs.groupSize)
	ref, tool := e.tool(argToolsPy3AssertRewrite)
	toolRefs := e.ctx.na.refList(ref)
	resources := e.resItems[:0]
	checkInputs := false

	for group := range pyResfsGroups(items, size) {
		var checkGroupInputs bool
		resources, checkGroupInputs = e.emitPyAssertRewriteGroup(group, tool, toolRefs, resources)
		checkInputs = checkInputs || checkGroupInputs
	}

	// Match the plugin's RESOURCE_FILES batches, with a path record for each file.
	for batch := range slices.Chunk(resources, 2*1024) {
		batch = e.uniquePyRewriteResources(batch)

		if !checkInputs || !e.deferPyRewriteResources(batch) {
			e.packResources(ResourcePack{Tag: e.d.unit.HashTag, DontCompress: true, Items: batch})
		}
	}

	e.resItems = retainMaxLen(e.resItems, resources)
}

func (e *EmitContext) emitPyAssertRewriteGroup(group []PyResfsItem, tool VFS, toolRefs []NodeRef, resources []ResourceItem) ([]ResourceItem, bool) {
	na := e.ctx.na
	module := e.instance.Path.relString()
	count := len(group)
	argCount := 3 + 3*count
	args := na.anys.alloc(argCount)[:argCount:argCount]
	committed := false
	defer func() {
		if !committed {
			na.anys.commit(0)
		}
	}()
	names := args[2 : 2+count]
	sources := args[2+count : 2+2*count]
	archives := args[2+2*count : argCount-1]
	outputs := vfsScratches.get()
	defer func() { vfsScratches.put(outputs) }()
	buf := e.resStrBuf
	checkInputs := false

	// The macro renders every operand. Its graph file lists keep the first occurrence of each path.
	dedupers.with(func(seen *DeDuper) {
		for i, item := range group {
			arg := item.arg.string()
			if strings.Contains(arg, "/") {
				if e.d.pyYapycSuffix == "" {
					e.d.pyYapycSuffix = pySrcYapycSuffix(module)
				}

				arg += "." + e.d.pyYapycSuffix
			}

			token := arg + pyAssertRewriteExt
			input, rooted := moduleRootedVFS(module, token)
			if !rooted {
				input = buildJoinClean(module, token)
			}
			output := input.rel().build()
			key := "resfs/file/" + item.dest.string() + pyAssertRewriteExt

			resources, buf = appendPyResfsFile(resources, buf, key, token, input)
			checkInputs = checkInputs || input.isSource()
			names[i], archives[i] = item.srcx.any(), output.any()

			if seen.add(output.strID()) {
				outputs = append(outputs, output)
			}
		}
	})

	e.resStrBuf = buf

	if !e.checkActionOutputs(pyAssertRewriteMacro, outputs, true) {
		return resources, true
	}

	args[0], args[1], args[len(args)-1] = tool.any(), argYaStartCommandFile.any(), argYaEndCommandFile.any()

	inputs := na.vfs.alloc(1 + count)[:0]
	inputs = append(inputs, tool)
	dedupers.with(func(seen *DeDuper) {
		seen.addStable(tool.strID())

		for i, item := range group {
			sources[i] = item.path.any()

			if seen.addStable(item.path.strID()) {
				inputs = append(inputs, item.path)
			}
		}
	})

	na.anys.commit(len(args))
	committed = true
	na.vfs.commit(len(inputs))
	inputs = inputs[:len(inputs):len(inputs)]

	env := envVarsVCSPyHash
	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(args), Env: env}), Env: env,
		Inputs: na.rootInputList(inputs), Outputs: na.vfsList(outputs...),
		ForeignDepRefs: toolRefs, KV: &pyAssertRewriteKV,
	}}

	// All inputs are declared by the macro. Bind generated files through their existing producers.
	e.resolveNodeCodegenRefs(&node)
	ref := e.ctx.emit.emitNodePtr(&node.Node)

	for _, output := range outputs {
		info := e.registerActionOutput(GeneratedFileSpec{
			OutputPath:      output,
			ProducerRef:     ref,
			ProducerMainOut: outputs[0],
			GeneratorRefs:   toolRefs,
			OutputFlags:     outputNoAuto,
		})
		if !e.commandQueueActive && e.archiveInputExts.accepts(output) {
			e.collectStandaloneActionOutput(info)
		}
	}

	return resources, checkInputs
}

func (e *EmitContext) uniquePyRewriteResources(batch []ResourceItem) []ResourceItem {
	// The rewrite groups already sorted the destinations. RESOURCE_FILES keeps its first entry per key.
	kept := 2

	for i := 2; i < len(batch); i += 2 {
		file := &batch[i+1]

		if file.Key == batch[kept-1].Key {
			e.ctx.onWarn(Warn{Kind: WarnPlugin, Message: "Duplicated resource file " + file.Path + " in RESOURCE_FILES() macro. Skipped it."})

			continue
		}

		if kept != i {
			copy(batch[kept:kept+2], batch[i:i+2])
		}

		kept += 2
	}

	clear(batch[kept:])
	return batch[:kept]
}

func (e *EmitContext) deferPyRewriteResources(batch []ResourceItem) bool {
	for i := 1; i < len(batch); i += 2 {
		if !e.pyRewriteResourceReady(&batch[i]) {
			// RESOURCE_FILES is submitted independently and can find an archive from a later command.
			items := slices.Clone(batch)
			e.filePending = append(e.filePending, func() {
				e.resolvePyRewriteResources(items)
				e.archiveAction = e.archiveInputExts.declared()
				e.packResources(ResourcePack{Tag: e.d.unit.HashTag, DontCompress: true, Items: items})
				e.collectActionArchiveInputs()
				e.archiveAction = false
			})

			return true
		}
	}

	return false
}

func (e *EmitContext) pyRewriteResourceReady(item *ResourceItem) bool {
	if item.BuildInput != 0 {
		return e.codegen.lookup(item.BuildInput) != nil
	}
	return e.ctx.fs.isFileVFS(item.SourceInput)
}

func (e *EmitContext) resolvePyRewriteResources(items []ResourceItem) {
	for i := 1; i < len(items); i += 2 {
		file, record := &items[i], &items[i-1]

		if e.pyRewriteResourceReady(file) {
			continue
		}

		input := e.resourceSourceLastTry(file.Path)
		file.BuildInput, record.BuildInput = 0, 0
		file.SourceInput, record.SourceInput = 0, 0
		file.setInput(input)
		record.setInput(input)
		record.Cmd = internV("resfs/src/", file.Key, "=", input.relString())
	}
}
