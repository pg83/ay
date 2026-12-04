package main

import (
	"path"
	"strings"
)

var rosCppDeps = []string{
	"sdg/sdc/ros/misc/message_serialization_dictionary",
	"sdg/sdc/bros/common",
	"sdg/sdc/bros/serialization/yamakes/libroscpp_serialization",
	"sdg/sdc/bros/traits/yamakes/roscpp_traits",
}

var (
	envRosSplitGeneration = internEnv("_ROS_SPLIT_GENERATION")
	envRosDir             = internEnv("_ROS_DIR")
)

type RosModule struct {
	Package  string
	Partial  string
	Language Language
}

func rosModuleUnit(language Language) ModuleUnit {
	switch language {
	case LangRosBindings:
		return ModuleUnit{Type: tokLibrary, Tag: strPy3CppRos, CCTag: strPy3CppRos2, ARPrefix: "libpy3_cpp_", GlobalARTag: strPy3CppRosGlobal, SbomLang: unitSbomCpp}
	case LangPy:
		return ModuleUnit{Type: tokPy3Library, Tag: strPy3Ros, CCTag: strPy3Ros2, ARPrefix: "libpy3", GlobalARTag: strPy3RosGlobal, SbomLang: unitSbomCpp}
	case LangGo:
		return resolveModuleUnitBare(tokGoLibrary, KindLib, language)
	}

	return ModuleUnit{Type: tokLibrary, Tag: strCppRos, CCTag: strCppRos2, ARPrefix: "lib", GlobalARTag: strCppRosGlobal, SbomLang: unitSbomCpp}
}

func setupRosModule(stmt *ModuleStmt, module string, language Language, env Environment, d *ModuleData) {
	if stmt.Name != tokRosLibrary {
		return
	}

	pkg := realPrjName(module)

	if len(stmt.Args) > 0 {
		pkg = stmt.Args[0].string()
	}

	d.multimodule = stmt.Name
	d.ros = &RosModule{Package: pkg, Language: language}
	d.moduleVariants = 1<<LangCPP | 1<<LangRosBindings | 1<<LangPy | 1<<LangGo

	switch language {
	case LangGo:
		env.setBool(envGoRos, true)
		env.setString(envMODULE_TAG, "GO")
	case LangPy:
		d.peerdirs = append(d.peerdirs, strSdgSdcThirdPartyRosGenpyYamakesPylib.any())
		d.usePython3 = true
		env.setBool(envPy3Ros, true)
	case LangRosBindings:

		d.peerdirs = append(d.peerdirs, internAnys([]string{
			"contrib/python/numpy/py3",
			"sdg/sdc/ros/misc/ros_msg_generator/yamakes/py_cpp_bindings_support_lib",
			"sdg/sdc/ros/misc/python_utils/yamakes/ros_converters",
		})...)

		env.setBool(envPy3CppRos, true)
	default:
		d.rosInclude = append(d.rosInclude, source(pkg, ":", module))
		d.peerdirs = append(d.peerdirs, internAnys(rosCppDeps)...)
		d.cFlags = append(d.cFlags, strDsdcAlwayslinkOptionIsSet.any())
		env.setBool(envCppRos, true)
	}

	if language != LangGo {
		env.setStringID(envMODULE_TAG, d.unit.Tag)
	}
}

type rosSourceFlags uint8

const (
	rosZeroCopy rosSourceFlags = 1 << iota
	rosIncludeConverter
	rosSplitOutput
	rosPluginSource
)

func (plugin rosPlugin) parseSources(args []ANY, file func(ANY, bool, rosSourceFlags), report func(string)) ([]string, bool) {
	var partials []string
	var flags rosSourceFlags

	for i := 0; i < len(args); i++ {
		arg := args[i].string()

		switch {
		case arg == "PARTIAL":
			i++

			if i >= len(args) {
				report("Expected library name after PARTIAL")

				return nil, false
			}

			partials = append(partials, args[i].string())
			continue
		case arg == "ZERO_COPY":
			flags |= rosZeroCopy
			continue
		case arg != "" && args[i].textSTR() == plugin.converter:
			flags |= rosIncludeConverter
			continue
		}

		msg := strings.HasSuffix(arg, ".msg")

		switch {
		case msg:
			if flags == rosIncludeConverter {
				report(plugin.converterNeedsZeroCopy)

				return nil, false
			}
		case !plugin.services || !strings.HasSuffix(arg, ".srv"):
			report("Unsupported ROS file: " + arg)
			continue
		case flags&rosZeroCopy != 0 && plugin.serviceError != "":
			report(plugin.serviceError)
			continue
		}

		file(args[i], msg, flags)
		flags = 0
	}

	if flags&rosIncludeConverter != 0 {
		report(plugin.converterNeedsSource)

		return nil, false
	}

	return partials, true
}

func rosSplitGeneration(env Environment) bool {
	return env.expandVariableView(env.string(envRosSplitGeneration)) == "yes"
}

func applyRosStmt(fs *Tree, module string, stmt UnknownStmt, env Environment, d *ModuleData, onWarn func(Warn)) {
	if d.ros == nil && stmt.Name != tokRosSrcs {
		return
	}

	args := stmt.Args

	report := func(msg string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(module), Error: msg})
	}

	switch stmt.Name {
	case tokRosDir:
		if len(args) != 1 {
			throwFmt("ROS_DIR expects one directory")
		}

		dir := stmt.Args[0].textSTR()

		if !dir.cleanPath() {
			dir = internStr(path.Clean(dir.string()))
		}

		env.setStrID(envRosDir, dir)
		d.setVars.set(envRosDir.str(), dir)
		d.addInclGlobal = append(d.addInclGlobal, dir.build(), build(path.Dir(dir.string())))
		pkgDir := internV(d.ros.Package, ":", dir.string()).string()
		d.rosInclude = append(d.rosInclude, source(pkgDir), source(pkgDir, "/msg"))

		if configuredRosPlugin(fs).services {
			d.rosInclude = append(d.rosInclude, source(pkgDir, "/srv"))
		}
	case tokRosPartial:
		if len(args) != 1 {
			throwFmt("ROS_PARTIAL expects one name")
		}

		d.ros.Partial = args[0].string()
	case tokRosSrcs:
		plugin := configuredRosPlugin(fs)

		if !plugin.registered {
			warnUnmodelledMacro(onWarn, module, stmt.Name)

			return
		}

		var msgs, srvs []string

		split := d.ros != nil && (d.ros.Language == LangCPP || d.ros.Language == LangRosBindings) &&
			plugin.splitVariable != 0 && env.expandVariableView(env.string(plugin.splitVariable)) == plugin.splitValue.string()

		partials, complete := plugin.parseSources(args, func(src ANY, msg bool, flags rosSourceFlags) {
			if d.ros == nil {
				return
			}

			switch d.ros.Language {
			case LangRosBindings, LangGo:
				if !msg {
					return
				}
			}

			if d.ros.Language == LangPy || d.ros.Language == LangRosBindings {
				name := path.Base(src.string())

				if msg {
					msgs = append(msgs, strings.TrimSuffix(name, ".msg"))
				} else {
					srvs = append(srvs, strings.TrimSuffix(name, ".srv"))
				}
			}

			if split {
				flags |= rosSplitOutput
			}

			d.srcs = append(d.srcs, SrcMeta{Source: src, Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), RosFlags: flags | rosPluginSource})
		}, report)

		if complete && d.ros != nil {
			finishRosSources(d, env, msgs, srvs, partials, plugin.services)
		}
	}
}

func (d *ModuleData) addRosCommand(conf *Conf, module string, stmt UnknownStmt, onWarn func(Warn)) bool {
	switch stmt.Name {
	case tokRosMsgCmd, tokRosZeroCopyMsgCmd, tokRosSrvCmd:
	default:
		return false
	}
	recordHandledMacro(stmt.Name, stmt.Args)
	if d.ros == nil {
		return true
	}

	report := func(msg string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(module), Error: msg})
	}
	if conf.alias(stmt.Name.str()) == nil {
		report(stmt.Name.string() + " is not configured")
		return true
	}
	if len(stmt.Args) == 0 {
		report(stmt.Name.string() + " requires a source")
		return true
	}

	var options STR
	if len(stmt.Args) > 1 {
		options = joinAnysSTR(stmt.Args[1:], "\x00")
	}
	d.srcs = append(d.srcs, SrcMeta{Source: stmt.Args[0], Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), RosCommand: stmt.Name, RosOptions: options})
	return true
}

func resolveRosInclude(fs *Tree, includes []VFS, name string) VFS {
	pkg, msg, qualified := strings.Cut(name, "/")

	if !qualified {
		msg = pkg

		if len(includes) == 0 {
			return 0
		}

		pkg, _, _ = strings.Cut(includes[0].relString(), ":")
	}

	for _, inc := range includes {
		p, dir, _ := strings.Cut(inc.relString(), ":")

		if p != pkg {
			continue
		}

		candidate := path.Join(dir, msg+".msg")

		if fs.isFilePathClean(candidate) {
			return source(candidate)
		}
	}

	return 0
}

func finishRosSources(d *ModuleData, env Environment, msgs, srvs, partials []string, services bool) {
	namespace := d.ros.Partial

	if namespace == "" {
		namespace = d.ros.Package
	}

	if d.ros.Language == LangPy {
		var pys []ANY

		for _, kind := range []string{"msg", "srv"} {
			if kind == "srv" && !services {
				continue
			}

			out := internStr(kind + "/__init__.py").any()
			args := []string{}
			names := srvs

			if kind == "msg" {
				names = msgs

				if !env.bool(envRosPurePy) {
					args = append(args, "--from-import=..cpp_msg")
					names = nil
				}
			}

			for _, name := range names {
				args = append(args, "--from-import=._"+name)
			}

			for _, partial := range partials {
				args = append(args, "--from-import="+partial+"."+kind)
			}

			d.runPrograms = append(d.runPrograms, &RunProgramStmt{ToolPath: strSdgTier0ToolsGenerateProxyImportFile.any(), Args: internAnys(args), StdoutFile: ptr(out), StdoutNoAuto: true, DeclSeq: d.nextDeclSeq()})
			pys = append(pys, out)

			for _, name := range names {
				pys = append(pys, internStr(kind+"/_"+name+".py").any())
			}
		}

		ns := internStr(namespace).any()

		d.pyNamespace = &ns
		d.pySrcs = append(d.pySrcs, pys...)

		scopes := make([]PyScope, len(pys))

		for i := range scopes {
			scopes[i] = PyScope{Namespace: &ns}
		}

		decls := make([]DeclaredSource, len(pys))

		for i, src := range pys {
			decls[i].Token = src
		}

		d.pySrcGroups = append(d.pySrcGroups, PySrcGroup{Srcs: decls, Scopes: scopes, DeclSeq: d.nextDeclSeq()})
	}

	if d.ros.Language == LangRosBindings {
		out := internStr(namespace + "_py_cpp_bindings.cpp").any()
		args := []string{"--pkg-name=" + d.ros.Package, "--partial-name=" + namespace}
		includes := []string{}

		for _, msg := range msgs {
			args = append(args, "--includes="+msg+".py.h")
			includes = append(includes, msg+".py.h")
		}

		for _, msg := range msgs {
			args = append(args, "--msg-names="+msg)
		}

		includes = append(includes, "sdg/sdc/ros/misc/python_utils/ros_converters.h", "sdg/sdc/ros/misc/python_utils/stl_converters.h", "sdg/sdc/ros/misc/ros_msg_generator/py_cpp/bindings_support_lib/helpers.h")
		d.runPrograms = append(d.runPrograms, &RunProgramStmt{ToolPath: strSdgTier0ToolsGenerateExportPyCppBindings.any(), Args: internAnys(args), StdoutFile: ptr(out), OutputIncludes: internAnys(includes), DeclSeq: d.nextDeclSeq()})
		appendPyRegister(d, namespace+".cpp_msg", true)
	}
}
