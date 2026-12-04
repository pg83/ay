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

	for group := range pyResfsGroups(items, size) {
		resources = e.emitPyAssertRewriteGroup(group, tool, toolRefs, resources)
	}

	// Match the plugin's RESOURCE_FILES batches, with a path record for each file.
	for batch := range slices.Chunk(resources, 2*1024) {
		e.packResources(ResourcePack{Tag: e.d.unit.HashTag, DontCompress: true, Items: batch})
	}

	e.resItems = retainMaxLen(e.resItems, resources)
}

func (e *EmitContext) emitPyAssertRewriteGroup(group []PyResfsItem, tool VFS, toolRefs []NodeRef, resources []ResourceItem) []ResourceItem {
	na := e.ctx.na
	module := e.instance.Path.relString()
	args := na.anys.alloc(3 + 3*len(group))[:0]
	inputs, outputs := vfsScratches.get(), vfsScratches.get()
	buf := e.resStrBuf

	args = append(args, tool.any(), argYaStartCommandFile.any())
	inputs = append(inputs, tool)

	dedupers.with(func(seen *DeDuper) {
		for _, item := range group {
			arg := item.arg.string()
			if strings.Contains(arg, "/") {
				if e.d.pyYapycSuffix == "" {
					e.d.pyYapycSuffix = pySrcYapycSuffix(module)
				}

				arg += "." + e.d.pyYapycSuffix
			}

			token := arg + pyAssertRewriteExt
			output := copyFileOutputVFS(module, token)
			key := "resfs/file/" + item.dest.string() + pyAssertRewriteExt

			resources, buf = appendPyResfsFile(resources, buf, key, token, output)

			if !seen.addStable(output.strID()) || e.codegen.lookup(output) != nil {
				continue
			}

			args = append(args, item.srcx.any())
			inputs = append(inputs, item.path)
			outputs = append(outputs, output)
		}
	})

	e.resStrBuf = buf

	if len(outputs) == 0 {
		na.anys.commit(0)
		vfsScratches.put(inputs)
		vfsScratches.put(outputs)

		return resources
	}

	for _, path := range inputs[1:] {
		args = append(args, path.any())
	}

	for _, output := range outputs {
		args = append(args, output.any())
	}

	args = append(args, argYaEndCommandFile.any())
	na.anys.commit(len(args))
	args = args[:len(args):len(args)]

	env := envVarsVCSPyHash
	node := NodeSpec{Node: Node{Platform: e.instance.Platform,
		Cmds: na.cmdList(Cmd{CmdArgs: na.chunkList(args), Env: env}), Env: env,
		Inputs: na.rootInputList(na.vfsList(inputs...)), Outputs: na.vfsList(outputs...),
		ForeignDepRefs: toolRefs, KV: &pyAssertRewriteKV,
	}}

	// All inputs are declared by the macro. Bind generated files through their existing producers.
	e.resolveNodeCodegenRefs(&node)
	ref := e.ctx.emit.emitNodePtr(&node.Node)

	for _, output := range outputs {
		e.register(GeneratedFileSpec{
			OutputPath:      output,
			ProducerRef:     ref,
			ProducerMainOut: outputs[0],
			GeneratorRefs:   toolRefs,
		})
	}

	vfsScratches.put(inputs)
	vfsScratches.put(outputs)

	return resources
}
