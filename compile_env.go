package main

import "strings"

// What the peers of a module give its compile: the global variables and include directories it
// renders its compile commands with.
type moduleCompileScope struct {
	cFlagValues, cxxFlagValues, cOnlyFlagValues                []CompilerFlagValue
	resourceGlobals                                            []ResourceDecl
	pchFlagsGlobal                                             []ANY
	addIncl, peerAddIncl                                       []VFS
	protoInclude, protoIncludePeer, swigInclude                []VFS
	peerCFlagsGlobal, peerCXXFlagsGlobal, peerCOnlyFlagsGlobal []ANY
	moduleTag                                                  STR
}

// The variables the compile commands of the module render with: its own local ones, and the
// scope its peers give.
func (e *EmitContext) moduleCompileEnv(s moduleCompileScope) ModuleCompileEnv {
	ctx, instance, d := e.ctx, e.instance, e.d
	env := Environment{s: &e.frame.ifEnv}

	cc := ModuleCompileEnv{
		CompilerEnv: env,
		CFlagValues: s.cFlagValues, CXXFlagValues: s.cxxFlagValues, COnlyFlagValues: s.cOnlyFlagValues,
		FlagResourceUses:     [3][]STR{d.compilerFlagUses[compilerFlagsCommon].Private, d.compilerFlagUses[compilerFlagsCxx].Private, d.compilerFlagUses[compilerFlagsCOnly].Private},
		StaticAnalyzer:       e.cppStaticAnalyzer(s.resourceGlobals),
		PchFlagsGlobal:       s.pchFlagsGlobal,
		InclArgs:             ctx.inclArgs,
		Flags:                d.flags,
		AddIncl:              s.addIncl,
		PeerAddInclGlobal:    s.peerAddIncl,
		ProtoInclude:         s.protoInclude,
		ProtoIncludePeers:    s.protoIncludePeer,
		SwigInclude:          s.swigInclude,
		CFlags:               d.cFlags,
		CXXFlags:             d.cxxFlags,
		CXXFlagsVar:          d.cxxFlagsVar,
		COnlyFlags:           d.cOnlyFlags,
		ClangWarnings:        userWarnings(env, d.clangWarnings),
		OwnCFlagsGlobal:      ownCompilerFlagArgs(s.cFlagValues, d.cFlagsGlobal),
		OwnCXXFlagsGlobal:    ownCompilerFlagArgs(s.cxxFlagValues, d.cxxFlagsGlobal),
		OwnCOnlyFlagsGlobal:  ownCompilerFlagArgs(s.cOnlyFlagValues, d.cOnlyFlagsGlobal),
		PeerCFlagsGlobal:     s.peerCFlagsGlobal,
		PeerCXXFlagsGlobal:   s.peerCXXFlagsGlobal,
		PeerCOnlyFlagsGlobal: s.peerCOnlyFlagsGlobal,
		ModuleScopeCFlags:    d.moduleScopeCFlags,
		NoBaseUnit:           instance.Language == LangFbsJavaNative,
		SFlags:               d.sFlags,
		SrcDirs:              d.srcDirs,
		FS:                   ctx.fs,
		ObjSuf:               d.unit.ObjSuf,
		ObjectSuffixStem: func() *string {
			if d.unit.ObjectSuffixStem != "" {
				return &d.unit.ObjectSuffixStem
			}

			if isYqlUdfStaticModule(d.moduleStmt.Name) {
				return ptr("udfs")
			}

			return nil
		}(),
		ModuleTag:   s.moduleTag,
		Ragel6Flags: d.ragel6Flags,
		BisonGenExt: d.bisonGenExt.string(),
		NoOptimize:  d.noOptimize,
		TC:          d.tc,

		ForceConsistentDebug: isGoModuleType(d.moduleStmt.Name),
	}

	cc.CCBlocks = composeCCModuleArgBlocks(ctx.na, instance.Platform, &cc)

	return cc
}

// GEN_PCH_FILE puts the flag of the header it generates in $_PCH_FLAGS with
// SET_APPEND_WITH_GLOBAL (build/internal/conf/project_specific/sdc/sdc.conf) and $_C_CPP_WRAPPER
// passes $_PCH_FLAGS_GLOBAL to the compiler wrapper (build/conf/compilers/gnu_compiler.conf), so
// the flags of the module come from that variable, rendered as the wrapper renders it, and a
// module that clears the variable compiles without them.
func (e *EmitContext) modulePchFlags(flags []ANY) []ANY {
	if value := (Environment{s: &e.frame.ifEnv}).str(envPchFlagsGlobal); value != 0 && value != strEmpty {
		flags = append(flags, e.renderFragment(envPchFlagsGlobal.str(), value).args...)
	}

	return e.ctx.argSlices.internCopy(dedup(flags))
}

// The files of a submodule only the configuration declares are named from its configuration: the
// archive as TModuleDef::InitFromConf (devtools/ymake/module_loader.cpp) names a module, by
// MODULE_SUFFIX, and the objects by the OBJ_SUF the compile commands put before .o
// (${output;suf=${OBJ_SUF}.o:SRC}, build/ymake.core.conf). A makefile that sets OBJ_SUF names
// the objects of its module so, an empty value included.
func (e *EmitContext) applyObjSuf() {
	d := e.d

	if set := d.setVars.has(envOBJ_SUF.str()); d.confSubmodule || set {
		env := Environment{s: &e.frame.ifEnv}

		if suffix := strings.TrimPrefix(env.expand(env.string(envOBJ_SUF)), "."); suffix != "" {
			d.unit.ObjSuf = internStr(suffix)
		} else if set {
			d.unit.ObjSuf = 0
		}
	}
}

// The compile variables of the module with the scope of its own makefile only: those of a
// submodule whose compiles another module renders (sharedCompile).
func (e *EmitContext) ownCompileEnv(protoInclude []VFS) ModuleCompileEnv {
	d := e.d

	e.applyObjSuf()

	scope := moduleCompileScope{
		pchFlagsGlobal: e.modulePchFlags(nil),
		addIncl:        e.ctx.na.vfsList(dedup(d.addIncl, d.addInclGlobal)...),
		protoInclude:   protoInclude,
		moduleTag:      d.unit.CCTag,
	}

	if e.peers != nil {
		scope.resourceGlobals = e.peers.ResourceGlobals
	}

	dedupers.with(func(deduper *DeDuper) {
		scope.cFlagValues, _ = e.compilerFlagExports(deduper, nil, compilerFlagsCommon, 0, d.cFlagsGlobal, nil)
		scope.cxxFlagValues, _ = e.compilerFlagExports(deduper, nil, compilerFlagsCxx, 0, d.cxxFlagsGlobal, nil)
		scope.cOnlyFlagValues, _ = e.compilerFlagExports(deduper, nil, compilerFlagsCOnly, 0, d.cOnlyFlagsGlobal, nil)
	})

	return e.moduleCompileEnv(scope)
}
