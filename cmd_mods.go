package main

var cmdFuncByName = map[string]CmdFunc{
	"input": cmdFnInput, "output": cmdFnOutput, "tmp": cmdFnTmp, "tool": cmdFnTool, "hide": cmdFnHide,
	"clear": cmdFnClear, "pre": cmdFnPre, "suf": cmdFnSuf, "defext": cmdFnHasDefaultExt, "join": cmdFnJoin,
	"quo": cmdFnQuo, "qe": cmdFnQuoteEach, "toupper": cmdFnToUpper, "tolower": cmdFnToLower, "cwd": cmdFnCwd,
	"stdout": cmdFnAsStdout, "env": cmdFnSetEnv, "rootrel": cmdFnRootRel, "nopath": cmdFnCutPath, "noext": cmdFnCutExt,
	"lastext": cmdFnLastExt, "ext": cmdFnExtFilter, "kv": cmdFnKeyValue, "late_out": cmdFnLateOut,
	"tags_in": cmdFnTagsIn, "tags_out": cmdFnTagsOut, "tags_cut": cmdFnTagsCut, "glob": cmdFnGlob,
	"context": cmdFnContext, "noauto": cmdFnNoAutoSrc, "norel": cmdFnNoRel, "tobindir": cmdFnResolveToBinDir,
	"resource": cmdFnResourceURI, "requirements": cmdFnRequirements, "tared": cmdFnTared,
	"output_include": cmdFnOutputInclude, "hash": cmdFnHash, "hideempty": cmdFnHideEmpty, "empty": cmdFnEmpty,
	"not": cmdFnNot, "addincl": cmdFnAddToIncl, "dbgfail": cmdFnDbgFail, "global": cmdFnGlobal,
	"from_input": cmdFnOutInclsFromInput, "rootdir": cmdFnPrnOnlyRoot, "main": cmdFnMain,
	"parse_bool": cmdFnParseBool, "comma": cmdFnComma, "result": cmdFnResult, "induced_deps": cmdFnInducedDeps,
	"noallext": cmdFnCutAllExt, "notransformbuilddir": cmdFnNoTransformRelativeBuildDir,
	"add_to_outs": cmdFnAddToModOutputs, "dirallowed": cmdFnDirAllowed, "skip_by_ext": cmdFnSkipByExtFilter,
	"nobuildroot": cmdFnNoBuildRoot, "split": cmdFnSplit, "at": cmdFnAt, "trim": cmdFnTrim,
}

const (
	cmdFnInput CmdFunc = iota + 1
	cmdFnOutput
	cmdFnTmp
	cmdFnTool
	cmdFnHide
	cmdFnClear
	cmdFnPre
	cmdFnSuf
	cmdFnHasDefaultExt
	cmdFnJoin
	cmdFnQuo
	cmdFnQuoteEach
	cmdFnToUpper
	cmdFnToLower
	cmdFnCwd
	cmdFnAsStdout
	cmdFnSetEnv
	cmdFnRootRel
	cmdFnCutPath
	cmdFnCutExt
	cmdFnLastExt
	cmdFnExtFilter
	cmdFnKeyValue
	cmdFnLateOut
	cmdFnTagsIn
	cmdFnTagsOut
	cmdFnTagsCut
	cmdFnGlob
	cmdFnContext
	cmdFnNoAutoSrc
	cmdFnNoRel
	cmdFnResolveToBinDir
	cmdFnResourceURI
	cmdFnRequirements
	cmdFnTared
	cmdFnOutputInclude
	cmdFnHash
	cmdFnHideEmpty
	cmdFnEmpty
	cmdFnNot
	cmdFnAddToIncl
	cmdFnDbgFail
	cmdFnGlobal
	cmdFnOutInclsFromInput
	cmdFnPrnOnlyRoot
	cmdFnMain
	cmdFnParseBool
	cmdFnComma
	cmdFnResult
	cmdFnInducedDeps
	cmdFnCutAllExt
	cmdFnNoTransformRelativeBuildDir
	cmdFnAddToModOutputs
	cmdFnDirAllowed
	cmdFnSkipByExtFilter
	cmdFnNoBuildRoot
	cmdFnSplit
	cmdFnAt
	cmdFnTrim
)

type CmdFunc uint8

func (fn CmdFunc) name() string {
	for name, id := range cmdFuncByName {
		if id == fn {
			return name
		}
	}

	return "?"
}

// cmdFnMustPreevaluate tells the modifiers with MustPreevaluate
// (devtools/ymake/commands/mods/io.cpp).
func cmdFnMustPreevaluate(fn CmdFunc) bool {
	switch fn {
	case cmdFnTool, cmdFnResult, cmdFnInput, cmdFnOutput, cmdFnTmp, cmdFnOutputInclude, cmdFnOutInclsFromInput,
		cmdFnInducedDeps, cmdFnContext, cmdFnNoAutoSrc, cmdFnNoRel, cmdFnResolveToBinDir,
		cmdFnNoTransformRelativeBuildDir, cmdFnDirAllowed, cmdFnAddToIncl, cmdFnGlobal, cmdFnMain,
		cmdFnAddToModOutputs:
		return true
	}

	return false
}
