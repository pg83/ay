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

var rosCppIncludes = internStrs([]string{
	"sdg/sdc/core/rtb/inplace_vector.h",
	"sdg/sdc/core/rtb/optional.h",
	"sdg/sdc/core/rtb/optional_io.h",
	"sdg/sdc/ros/misc/message_serialization_dictionary/registrator.h",
	"sdg/sdc/bros/serialization/include/ros/serialization.h",
	"sdg/sdc/bros/serialization/include/ros/serialization_streams.h",
	"sdg/sdc/bros/serialization/include/ros/serializer.h",
	"sdg/sdc/bros/traits/include/ros/builtin_message_traits.h",
	"sdg/sdc/bros/traits/include/ros/message_operations.h",
	"sdg/sdc/bros/time/include/ros/duration.h",
	"sdg/sdc/bros/time/include/ros/time.h",
})

var rosZeroCopyIncludes = internStrs([]string{
	"sdg/sdc/core/rtb/inplace_str.h",
	"sdg/sdc/ros/proto/rosmsg/common_msgs/Duration_ros_converter.h",
	"sdg/sdc/ros/proto/rosmsg/common_msgs/Duration_zero_copy.h",
	"sdg/sdc/ros/proto/rosmsg/common_msgs/Time_ros_converter.h",
	"sdg/sdc/ros/proto/rosmsg/common_msgs/Time_zero_copy.h",
})

var rosBindingsIncludes = internStrs([]string{
	"sdg/sdc/ros/misc/python_utils/numpy_wrapper.h",
	"sdg/sdc/ros/misc/ros_msg_generator/py_cpp/bindings_support_lib/export.h",
	"sdg/sdc/ros/misc/ros_msg_generator/py_cpp/bindings_support_lib/export_arrays.h",
	"sdg/sdc/ros/misc/ros_msg_generator/py_cpp/bindings_support_lib/export_enum.h",
})

var argRosGenerator = internArg(rosGenerator)

const rosGenerator = "sdg/sdc/ros/misc/ros_msg_generator/yamakes/generator"

type RosModule struct {
	Package  string
	Dir      STR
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
	d.ros = &RosModule{Package: pkg, Dir: d.pathID, Language: language}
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

func (d *ModuleData) rosCall(source ANY, macro string, args ...string) {
	d.srcs = append(d.srcs, SrcMeta{Source: source, Prio: stmtPrioDefault, Seq: d.nextDeclSeq(), Conf: &ConfCall{macro: internStr(macro), args: internAnys(args)}})
}

func (d *ModuleData) rosFile(env Environment, token ANY, source, language, name, includeVar string, includes []string, global bool, options ...string) {
	dir := "${ARCADIA_BUILD_ROOT}/" + env.string(envRosDir) + "/"
	args := []string{source, language, dir + name, "Includes"}

	if includeVar != "" {
		args = append(args, "$"+includeVar)
	}

	for _, include := range includes {
		args = append(args, dir+include)
	}

	args = append(append(args, "Options"), options...)

	macro := "_ROS_GENERATE_FILE"

	if global {
		macro = "_ROS_GENERATE_GLOBAL_FILE"
	}

	d.rosCall(token, macro, args...)
}

func (d *ModuleData) rosSeparateFiles(env Environment, token ANY, source string, bindings, zero, converter bool) {
	name := path.Base(source[:len(source)-len(".msg")])

	if bindings {
		d.rosFile(env, token, source, "python_cpp_bindings", name+".py.h", "", nil, false)
		d.rosFile(env, token, source, "python_cpp_bindings", name+".py.cc", "_ROS_PY_CPP_INCLUDES", []string{name + ".h", name + ".py.h"}, false)

		return
	}

	var peer, header, own []string

	convert := name + "_ros_converter.h"

	own = []string{name + ".h"}

	if zero {
		peer, own = []string{"--has-zero-copy-peer"}, append(own, convert)
	}

	var headerOptions []string

	if converter {
		header, headerOptions = []string{convert}, []string{"--include-ros-converter"}
	}

	d.rosFile(env, token, source, "cpp", name+".h", "_ROS_HEADER_INCLUDES", header, false, headerOptions...)
	d.rosFile(env, token, source, "cpp", name+".cc", "_ROS_SOURCE_INCLUDES", own, true, peer...)

	if zero {
		d.rosFile(env, token, source, "cpp_zero_copy", name+"_zero_copy.h", "_ROS_ZERO_COPY_HEADER_INCLUDES", nil, false)
		d.rosFile(env, token, source, "cpp_zero_copy", name+"_zero_copy.cc", "_ROS_SOURCE_INCLUDES", []string{name + "_zero_copy.h", convert}, true)
		d.rosFile(env, token, source, "cpp_zero_copy", convert, "_ROS_CONVERTER_INCLUDES", []string{name + ".h", name + "_zero_copy.h"}, false)
	}
}

func applyRosSrcs(module string, stmt UnknownStmt, env Environment, d *ModuleData, onWarn func(Warn)) {
	report := func(msg string) {
		onWarn(Warn{Kind: WarnMisconfiguration, Where: makeFileWhere(module), Error: msg})
	}

	args := anyStrs(stmt.Args)
	python, bindings, golang := env.string(envPy3Ros) != "", env.string(envPy3CppRos) != "", env.string(envGoRos) != ""
	split := env.string(envRosSplitGeneration) == "yes"

	var msgs, partials []string

	zero, converter := false, false

	for i := 0; i < len(args); i++ {
		arg := args[i]

		switch arg {
		case "PARTIAL":
			if i+1 == len(args) {
				report("Expected library name after PARTIAL")

				return
			}

			i++
			partials = append(partials, args[i])

			continue
		case "ZERO_COPY":
			zero = true

			continue
		case "INCLUDE_CONVERTER":
			converter = true

			continue
		}

		if !strings.HasSuffix(arg, ".msg") {
			report("Unsupported ROS file: " + arg)

			continue
		}

		msgs = append(msgs, path.Base(arg[:len(arg)-len(".msg")]))

		if converter && !zero {
			report("INCLUDE_CONVERTER requires ZERO_COPY for the same .msg file")

			return
		}

		token := stmt.Args[i].textSTR().any()

		switch {
		case python:
			d.rosCall(token, "_PY_ROS_MSG_CMD", arg)
		case golang:
			d.rosCall(token, "_GO_ROS_MSG_CMD", arg)
		case split:
			d.rosSeparateFiles(env, token, arg, bindings, zero, converter)
		case zero:
			if converter && !bindings {
				d.rosCall(token, "ROS_ZERO_COPY_MSG_CMD", arg, "--include-ros-converter")
			} else {
				d.rosCall(token, "ROS_ZERO_COPY_MSG_CMD", arg)
			}
		default:
			d.srcs = append(d.srcs, SrcMeta{Source: token, Prio: stmtPrioDefault, Seq: d.nextDeclSeq()})
		}

		zero, converter = false, false
	}

	if converter {
		report("Expected a .msg file after INCLUDE_CONVERTER")

		return
	}

	finishRosSources(d, env, python, bindings, msgs, partials)
}

func applyRosStmt(module string, stmt UnknownStmt, env Environment, d *ModuleData, onWarn func(Warn)) {
	args := anyStrs(stmt.Args)

	switch stmt.Name {
	case tokRosDir:
		if d.ros == nil {
			return
		}

		if len(args) != 1 {
			throwFmt("ROS_DIR expects one directory")
		}

		dir := stmt.Args[0].textSTR()

		if !dir.cleanPath() {
			dir = internStr(path.Clean(dir.string()))
		}

		d.ros.Dir = dir
		env.setString(envRosDir, dir.string())
		d.addInclGlobal = append(d.addInclGlobal, dir.build(), build(path.Dir(dir.string())))

		for _, suffix := range []string{"", "/msg"} {
			d.rosInclude = append(d.rosInclude, source(d.ros.Package, ":", dir.string(), suffix))
		}
	case tokRosPartial:
		if d.ros == nil {
			return
		}

		if len(args) != 1 {
			throwFmt("ROS_PARTIAL expects one name")
		}

		d.ros.Partial = args[0]
	case tokRosMsgCmd, tokRosZeroCopyMsgCmd:
		if len(args) == 0 {
			throwFmt("%s expects a source", stmt.Name.string())
		}

		d.rosCall(stmt.Args[0].textSTR().any(), stmt.Name.string(), args...)
	default:
		applyRosSrcs(module, stmt, env, d, onWarn)
	}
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

func finishRosSources(d *ModuleData, env Environment, python, bindings bool, msgs, partials []string) {
	pkg := env.string(envREALPRJNAME)
	namespace := env.string(envRosPartial)

	if d.ros != nil {
		pkg = d.ros.Package

		if d.ros.Partial != "" {
			namespace = d.ros.Partial
		}
	}

	if namespace == "" {
		namespace = pkg
	}

	if python {
		out := strMsgInitPy.any()
		pure := env.string(envRosPurePy) == "yes"

		var args []string

		if pure {
			for _, msg := range msgs {
				args = append(args, "--from-import=._"+msg)
			}
		} else {
			args = append(args, "--from-import=..cpp_msg")
		}

		for _, partial := range partials {
			args = append(args, "--from-import="+partial+".msg")
		}

		d.runPrograms = append(d.runPrograms, &RunProgramStmt{ToolPath: strSdgTier0ToolsGenerateProxyImportFile.any(), Args: internAnys(args), StdoutFile: ptr(out), StdoutNoAuto: true, DeclSeq: d.nextDeclSeq()})

		pys := []ANY{out}

		if pure {
			for _, msg := range msgs {
				pys = append(pys, internStr("msg/_"+msg+".py").any())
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

	if bindings {
		out := internStr(namespace + "_py_cpp_bindings.cpp").any()
		args := []string{"--pkg-name=" + pkg, "--partial-name=" + namespace}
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
