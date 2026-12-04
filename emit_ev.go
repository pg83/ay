package main

var (
	evKV        = KV{P: pkEV, PC: pcYellow}
	evProtoSpec = &ProtoSpec{kv: &evKV, options: envCppEvOpts, outputs: envCppEvOuts}
)

func (e *EmitContext) emitLibraryEvSource(meta SrcMeta) {
	e.emitCppProtoFamilySource(meta, evProtoSpec)
}
