package main

import (
	"slices"
	"strings"
)

var runtimeAncestorCxxConsumers = map[STR]bool{
	internStr("library/cpp/malloc/api"): true,
}

func (e *EmitContext) confSelfPeerInstances() []ModuleInstance {
	d, instance := e.d, e.instance

	if d.confModule == nil || len(d.confModule.selfPeers) == 0 {
		return nil
	}

	shapes := instance.Platform.conf.portedShapes(d.confModule.owner)
	ignored := strings.Fields(Environment{s: &e.frame.ifEnv}.string(envIgnorePeerdirSelf))
	variants := instance.Platform.conf.peerVariants(d.confModule.owner)

	var out []ModuleInstance

	for _, sub := range d.confModule.selfPeers {
		at := slices.IndexFunc(variants, func(v confPeerVariant) bool { return v.sub == sub })

		if at < 0 || slices.Contains(ignored, variants[at].tag.string()) {
			continue
		}

		shape, ok := shapes[sub]

		if !ok {
			throwFmt("gen: %s: .PEERDIRSELF names %s of %s, which ay does not model", instance.Path.relString(), sub.string(), d.confModule.owner.string())
		}

		self := instance

		self.Kind, self.Language, self.Alt = shape.kind, shape.language, shape.alt
		out = append(out, self)
	}

	return out
}

func (e *EmitContext) confSelfPeers() []ResolvedPeer {
	var out []ResolvedPeer

	for _, self := range e.confSelfPeerInstances() {
		if result := e.genPeerModule(self); !result.excluded {
			out = append(out, ResolvedPeer{path: e.instance.Path.rel(), result: result, kind: peerKindImplicit})
		}
	}

	return out
}

func effectiveNoPlatform(f FlagSet) bool {
	if f.NoPlatform {
		return true
	}

	return f.NoLibc && f.NoRuntime && f.NoUtil
}

func peerYaMakeExists(fs *Tree, peerDir VFS) bool {
	return fs.isFileID(peerDir.rel(), strYaMake)
}
