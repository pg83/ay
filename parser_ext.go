package main

var (
	cParser       = CIncludeDirectiveParser{}
	cLikeParser   = CIncludeDirectiveParser{inducedBucket: parsedIncludesCpp}
	cHeaderParser = CIncludeDirectiveParser{inducedBucket: parsedIncludesHeader}
	goCgoParser   = GoCgoIncludeDirectiveParser{}
	ragelParser   = RagelIncludeDirectiveParser{}
	fbsParser     = FlatbuffersIncludeDirectiveParser{}
	yasmParser    = YasmIncludeDirectiveParser{}
	cythonParser  = CythonIncludeDirectiveParser{}
	swigParser    = SwigIncludeDirectiveParser{}
	scParser      = ScIncludeDirectiveParser{}
	lexParser     = LexIncludeDirectiveParser{}
	tsParser      = TSIncludeDirectiveParser{}
)

func buildParserExtMatcher(proto ProtoIncludeDirectiveParser) *ExtMatcher[IncludeDirectiveParser] {
	return newExtMatcher([]ExtEntry[IncludeDirectiveParser]{
		{".msg", RosIncludeDirectiveParser{}},
		{".srv", RosIncludeDirectiveParser{}},
		{".rostopic", RosTopicIncludeDirectiveParser{}},
		{".y", lexParser},
		{".l", lexParser},
		{".a", nil},
		{".f", FortranIncludeDirectiveParser{}},
		{".m", cParser},
		{".C", cLikeParser},
		{".S", cParser},
		{".c", cLikeParser},
		{".s", cParser},
		{".H", cHeaderParser},
		{".h", cHeaderParser},
		{".go", goCgoParser},
		{".ts", tsParser},
		{".js", tsParser},
		{".tsx", tsParser},
		{".jsx", tsParser},
		{".g4", nil},
		{".mm", cParser},
		{".xh", cHeaderParser},
		{".hh", cHeaderParser},
		{".py", nil},
		{".sh", nil},
		{".rl", ragelParser},
		{".cc", cLikeParser},
		{".sc", scParser},
		{".m4", nil},
		{".cu", cParser},
		{".ev", proto},
		{".rh", ragelParser},
		{".fbs", fbsParser},
		{".asi", yasmParser},
		{".pyx", cythonParser},
		{".pyi", nil},
		{".fml", nil},
		{".pln", nil},
		{".lua", nil},
		{".bin", nil},
		{".stg", nil},
		{".swg", swigParser},
		{".nlg", NlgIncludeDirectiveParser{}},
		{".ypp", lexParser},
		{".rli", ragelParser},
		{".rl5", ragelParser},
		{".pxi", cythonParser},
		{".rl6", ragelParser},
		{".inl", cHeaderParser},
		{".gzt", proto},
		{".asm", yasmParser},
		{".lex", lexParser},
		{".pxd", cythonParser},
		{".cpp", cLikeParser},
		{".asp", lexParser},
		{".cxx", cLikeParser},
		{".hpp", cHeaderParser},
		{".ipp", cHeaderParser},
		{".hxx", cHeaderParser},
		{".ixx", cHeaderParser},
		{".lpp", lexParser},
		{".cuh", cHeaderParser},
		{".sfdl", cParser},
		{".fml2", nil},
		{".fml3", nil},
		{".info", nil},
		{".geom", cParser},
		{".tesc", cParser},
		{".comp", cParser},
		{".tese", cParser},
		{".frag", cParser},
		{".vert", cParser},
		{".ssqls", SsqlsIncludeDirectiveParser{}},
		{".proto", proto},
		{".fbs64", fbsParser},
		{".gperf", lexParser},
		{".pysrc", nil},
		{".auxcpp", cLikeParser},
		{".pxd.pxi", cythonParser},
		{".pyx.pxi", cythonParser},
		{".cfgproto", CfgProtoIncludeDirectiveParser{proto: proto}},
		{".gztproto", proto},
	})
}
