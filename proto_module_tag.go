package main

// The MODULE_TAG of a submodule of PROTO_LIBRARY is its name in the multimodule; alt picks
// the second submodule of one kind and language (CPP_COW_PROTO next to CPP_PROTO).
func protoModuleTag(conf *Conf, language Language, schema bool, alt uint8) STR {
	owner := tokProtoLibrary.str()

	if schema {
		owner = strProtoSchema
	}

	// The native part of the Java submodule (LangJavaNative) is that submodule.
	if language == LangJavaNative {
		return conf.submoduleSub(owner, KindJavaMain, LangJava, alt)
	}

	return conf.submoduleSub(owner, KindLib, language, alt)
}
