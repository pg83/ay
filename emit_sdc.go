package main

import (
	"path"
	"slices"
	"strings"
)

var sdcMetaKV = KV{P: pkSM, PC: pcCyan}

type SdcMetaEntry struct {
	Name       string
	Args       []string
	CopyGlobal bool
}

func parseSdcMeta(macro TOK, args []string) SdcMetaEntry {
	value := "false"
	pos := args

	if macro == tokSdcResourceInfo || macro == tokSdcSbResourceInfo {
		pos = slices.DeleteFunc(slices.Clone(args), func(a string) bool { return a == "UNPACK" })

		if len(pos) < len(args) {
			value = "true"
		}
	}

	switch macro {
	case tokSdcResourceInfo:
		if len(pos) < 2 || len(pos) > 3 {
			throwFmt("SDC_RESOURCE_INFO expects category, name and URL")
		}

		url := ""

		if len(pos) == 3 {
			url = pos[2]
		}

		return SdcMetaEntry{Name: pos[1], CopyGlobal: true, Args: []string{"resource", "--key=" + pos[0] + "/" + pos[1], "--url=" + url, "--destination=" + pos[1], "--unpack=" + value}}
	case tokSdcSbResourceInfo:
		if len(pos) != 2 {
			throwFmt("SDC_SB_RESOURCE_INFO expects id and name")
		}

		return SdcMetaEntry{Name: pos[1], CopyGlobal: true, Args: []string{"sb-resource", "--sb-id=" + pos[0], "--name=" + pos[1], "--unpack=" + value}}
	case tokSdcRosnodeInfo:
		if len(args) != 1 {
			throwFmt("SDC_ROSNODE_INFO expects one node path")
		}

		return SdcMetaEntry{Name: "rosnode", Args: []string{"rosnode", "--node-path=" + args[0]}}
	default:
		if len(args) != 1 {
			throwFmt("SDC_SOLIB_INFO expects one URL")
		}

		return SdcMetaEntry{Name: "solib", Args: []string{"dynamic-library", "--url=" + args[0]}}
	}
}

func (e *EmitContext) sdcMetaPaths(entry SdcMetaEntry) (out, global VFS) {
	out = build(e.instance.Path.relString(), "/", entry.Name, ".sdcmeta")

	if !entry.CopyGlobal {
		return out, out
	}

	return out, build(e.instance.Path.relString(), "/", entry.Name, ".global.sdcmeta")
}

func (e *EmitContext) emitSdcMetas(archived bool) []VFS {
	if len(e.d.sdcMetas) == 0 {
		return nil
	}

	toolRef, tool := e.tool(argSdgTier0ToolsBipWriter)
	na := e.ctx.na

	var globals []VFS

	for _, entry := range e.d.sdcMetas {
		out, global := e.sdcMetaPaths(entry)
		outputs := []VFS{out}
		cmds := []Cmd{{CmdArgs: na.chunkList(appendInternAnys([]ANY{tool.any()}, entry.Args)), Stdout: out, Env: envVarsVCS}}

		var scripts []VFS

		if entry.CopyGlobal {
			outputs = append(outputs, global)
			cmds = append(cmds, Cmd{CmdArgs: na.chunkList(na.anyList(e.d.tc.Python3, copyFsToolsVFS.any(), strCopy.any(), out.any(), global.any())), Env: envVarsVCS})
			scripts = e.ctx.scripts[copyFsToolsVFS.rel()]
		}

		ref := e.ctx.emit.reserve()

		node := NodeSpec{Node: Node{Platform: e.instance.Platform, Cmds: cmds, Env: envVarsVCS, Inputs: na.inputList(na.vfsList(tool), scripts), Outputs: outputs,
			KV: &sdcMetaKV, Resources: usesPython3, DepRefs: na.refList(toolRef)}, input: InputSpec{roots: na.inputList(scripts)},
		}

		pending := e.pendingEmit(func() { e.emitReservedNode(node, ref) })

		for _, output := range outputs {
			e.register(GeneratedFileSpec{OutputPath: output, ProducerRef: ref, ProducerMainOut: out, GeneratorRefs: na.refList(toolRef), OnUse: pending})
		}

		if archived && entry.CopyGlobal {
			e.collectObj(ref, out, SrcMeta{Source: out.any(), Prio: stmtPrioDefault})
		}

		globals = append(globals, global)
	}

	return globals
}

func (e *EmitContext) appendSdcMeta(node *NodeSpec, name string) bool {
	if e.d.setVars.get(strUSE_SDC_META) != strYes {
		return false
	}

	na := e.ctx.na
	script := buildInternalScriptsMergeSdcmetaPy
	out := build(e.instance.Path.relString(), "/", name, ".sdcmeta")
	args := []ANY{e.d.tc.Python3, script.any(), bldRootDirVFS.any(), out.any()}

	var inputs []VFS

	for _, input := range e.globalSources {
		if strings.HasSuffix(input.relString(), ".sdcmeta") && !e.ownSdcGlobal(input) {
			args = append(args, input.any())
			inputs = append(inputs, input)
		}
	}

	node.Cmds = append(append([]Cmd(nil), node.Cmds...), Cmd{CmdArgs: na.chunkList(args), Env: envVarsVCS})
	node.Inputs = append(append(InputChunks(nil), node.Inputs...), na.vfsList(script), inputs)
	node.Outputs = append(append([]VFS(nil), node.Outputs...), out)
	e.resolveNodeCodegenDeps(node)

	return true
}

func (e *EmitContext) ownSdcGlobal(input VFS) bool {
	if name := e.d.moduleStmt.Name; !isLinkingModuleType(name) && !isGoModuleType(name) {
		return false
	}

	for _, entry := range e.d.sdcMetas {
		if _, global := e.sdcMetaPaths(entry); global == input {
			return true
		}
	}

	return false
}

func sdcInstallLocation(packageName, kind, file string) string {
	var dir string

	switch kind {
	case "COMMON_BIN":
		dir = "common_bin"
	case "COMMON_LIB":
		dir = "common_lib"
	case "ETC_ROS":
		dir = "etc/ros"
	case "INSTALL_ROOT":
		dir = "."
	case "PROFILE_HOOKS":
		dir = "etc/catkin/profile.d"
	case "LAUNCH", "SHARE":
		return path.Join("$(B)/sdc_install/share", packageName, file)
	case "LIB":
		return path.Join("$(B)/sdc_install/lib", packageName, file)
	case "PYTHON":
		return path.Join("$(B)/sdc_install/lib/python3.6/dist-packages", packageName, file)
	case "TS":
		return path.Join("$(B)/sdc_install/share/launcher/ui/ros_type_gen/output", packageName, file)
	default:
		return ""
	}

	return path.Join("$(B)/sdc_install", dir, path.Base(file))
}

// The submodules of SDC_UNION (build/internal/conf/project_specific/sdc/sdc.conf) set their
// MODULE_SUFFIX and SDC_INSTALL_KINDS in their bodies, which TModuleConf::Inherit
// (devtools/ymake/config/config.cpp) applies on top of the body of UNION (Conf.initModule).
// Every one of them is a module of the directory (TDirParser, devtools/ymake/makefile_loader.cpp),
// so a start directory and a DEPENDS start all (TYMake::AddModulesToStartTargets).
func setupSdcUnionModule(stmt *ModuleStmt, d *ModuleData) {
	if stmt.Name != tokSdcUnion {
		return
	}

	d.multimodule = tokSdcUnion
	d.moduleVariants = 1<<LangCPP | 1<<LangPackage
}

func applySdcInstall(module string, tokens []ANY, d *ModuleData, env Environment, onWarn func(Warn)) {
	packageName := env.string(envSdcPackageName)

	if packageName == "" {
		packageName = realPrjName(module)

		if len(d.moduleStmt.Args) > 0 {
			packageName = d.moduleStmt.Args[0].string()
		}
	}

	allowed := strings.Fields(env.string(envSdcInstallKinds))
	supernode := env.is(envSdcUseSupernode, strYes)
	args := anyStrs(tokens)
	kind := ""
	report := func(msg string) { onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(module), Error: msg}) }

	take := func() string {
		result := args[0]

		args = args[1:]

		return result
	}

	for len(args) > 0 {
		arg := take()

		if sdcInstallLocation(packageName, arg, "file") != "" {
			kind = arg

			continue
		}

		if kind == "" {
			report("Unknown SDC_INSTALL kind: " + arg)

			return
		}

		enabled := len(allowed) == 0 || slices.Contains(allowed, kind)

		switch arg {
		case "TARGET", "NODE":
			if arg == "TARGET" && len(args) == 0 {
				report("Expected target path after TARGET")

				return
			}

			if arg == "NODE" && len(args) < 2 {
				report("Expected node name and target path after NODE")

				return
			}

			target := take()
			name := path.Base(target)

			if arg == "NODE" {
				name, target = target, take()
			} else if len(args) > 0 && args[0] == "AS" {
				take()

				if len(args) == 0 {
					report("Expected target name after AS")

					return
				}

				name = take()
			}

			out := sdcInstallLocation(packageName, kind, name)

			if !enabled {
				continue
			}

			if arg == "NODE" && supernode {
				d.runPython = append(d.runPython, &RunPythonStmt{ScriptPath: strSdgTier0ToolsGenerateSupernodeLinkPy.any(), Args: internAnys([]string{name, out}), OUTNoAutoFiles: internAnys([]string{out}), DeclSeq: d.nextDeclSeq()})
				d.sdcInstallOutputs = append(d.sdcInstallOutputs, copyFileOutputVFS(module, out))
			} else {
				d.bundles = append(d.bundles, BundleEntry{Target: target, Name: out, DeclSeq: d.nextDeclSeq()}, BundleEntry{Target: target, Name: out + ".sdcmeta", Suffix: ".sdcmeta", DeclSeq: d.nextDeclSeq()})
				d.sdcInstallOutputs = append(d.sdcInstallOutputs, copyFileOutputVFS(module, out), copyFileOutputVFS(module, out+".sdcmeta"))
			}
		case "PROGRAM_STARTER":
			if len(args) < 2 {
				report("Expected target and starter names for PROGRAM_STARTER")

				return
			}

			src, name := take(), take()

			if enabled {
				out := sdcInstallLocation(packageName, kind, name)

				d.runPrograms = append(d.runPrograms, &RunProgramStmt{ToolPath: strSdgDevtoolsPyMonobinaryBuilderGenerateProgramStarter.any(), Args: internAnys([]string{src, out}), OUTNoAutoFiles: internAnys([]string{out}), DeclSeq: d.nextDeclSeq()})
				d.sdcInstallOutputs = append(d.sdcInstallOutputs, copyFileOutputVFS(module, out))
			}
		default:
			if enabled || arg == "package.xml" && slices.Contains(allowed, "SHARE") {
				out := sdcInstallLocation(packageName, kind, arg)

				d.copyFiles = append(d.copyFiles, CopyFileEntry{Src: arg, Dst: out, DeclSeq: d.nextDeclSeq()})
				d.sdcInstallOutputs = append(d.sdcInstallOutputs, copyFileOutputVFS(module, out))
			}
		}
	}
}
