package main

var (
	evExtraProtobufDirectives = quotedDirectives(evExtraProtobufHeaders)
	evAbseilCleanupDirectives = quotedDirectives(evAbseilCleanupHeaders)
	evKV                      = KV{P: pkEV, PC: pcYellow}
)

var evExtraProtobufHeaders = []VFS{
	source(pbRuntimeBase, "google/protobuf/io/printer.h"),
	source(pbRuntimeBase, "google/protobuf/io/zero_copy_sink.h"),
	source(pbRuntimeBase, "google/protobuf/stubs/hash.h"),
	source(pbRuntimeBase, "google/protobuf/stubs/stringpiece.h"),
	source(pbRuntimeBase, "google/protobuf/stubs/strutil.h"),
}

var evAbseilCleanupHeaders = []VFS{
	source("contrib/restricted/abseil-cpp-tstring/y_absl/cleanup/cleanup.h"),
	source("contrib/restricted/abseil-cpp-tstring/y_absl/cleanup/internal/cleanup.h"),
}

var evGenCCExtras = []IncludeDirective{
	{kind: includeQuoted, target: includeTarget(internStr(source(pbRuntimeBase, "google/protobuf/wire_format.h").relString()).any())},
}

func evWitnessExtrasBound() int {
	return len(pbDescriptorImporterDirectives) + len(evExtraProtobufDirectives) + len(evAbseilCleanupDirectives)
}

func appendEvWitnessExtras(dst []IncludeDirective, evRel STR) []IncludeDirective {
	dst = append(dst, pbDescriptorImporterDirectives...)
	dst = append(dst, evExtraProtobufDirectives...)
	dst = append(dst, evAbseilCleanupDirectives...)

	return dst
}

func (e *EmitContext) emitLibraryEvSource(meta SrcMeta) {
	src := meta.Source
	ctx, d := e.ctx, e.d
	event2cppLDRef, _ := e.tool(argToolsEvent2cpp)
	evRel := e.protoSourceRel(e.moduleSourceNameANY(src))
	evRelPath := evRel.string()
	evSource := e.sourceForEmission(meta)

	var directImports []IncludeDirective

	if evSource.isBuild() {
		parsed := e.codegen.buildParsedFor(evSource)
		imports := protoInducedPbH(ctx.parsers, parsed.bucket(parsedIncludesLocal), e.dirScratch[:0])

		directImports = protoMappedPbHIncludes(imports, protoCPPOutRoot(d), imports[:0])
	} else {
		directImports = protoDirectPbHIncludes(ctx.parsers, evRelPath, protoCPPOutRoot(d), e.dirScratch[:0])
	}

	e.dirScratch = directImports

	evHParsed := ctx.na.dirs.alloc(len(directImports) + len(protobufRuntimeDirectives) + evWitnessExtrasBound())[:0]

	evHParsed = append(evHParsed, directImports...)
	evHParsed = append(evHParsed, protobufRuntimeDirectives...)
	evHParsed = appendEvWitnessExtras(evHParsed, evRel)
	ctx.na.dirs.commit(len(evHParsed))
	evHParsed = evHParsed[:len(evHParsed):len(evHParsed)]

	// _CPP_EVLOG_CMD (build/conf/proto.conf) ends with $CPP_EV_OPTS: event2cpp, and the
	// plugins CPP_EV_PROTO_PLUGIN appends.
	e.emitCppProtoFamilySource(meta, &ProtoSpec{
		kv:           &evKV,
		outs:         strCppEvOuts,
		eventPlugins: true,
		opts:         strCppEvOpts,
		genRefs:      ctx.na.refList(event2cppLDRef),
		genHParsed:   evHParsed,
		genCCExtras:  evGenCCExtras,
	})
}
