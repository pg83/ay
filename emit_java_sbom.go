package main

func (b *javaNodeBuilder) emitModule(jm *JavaModule) {
	if jm.unit.kind != juContrib {
		add := func(res *ModuleEmitResult) {
			if res.SbomComponentRef != nil {
				b.input(*res.SbomComponentPath)
				b.deps = append(b.deps, *res.SbomComponentRef)
			}

			b.input(res.PeerSbomClosurePaths...)
			b.deps = append(b.deps, res.PeerSbomClosureRefs...)
		}

		for _, peer := range jm.unmanageable {
			if output := moduleOutputPath(peer.res); output != 0 {
				b.modulePeers = append(b.modulePeers, output)
			}

			add(peer.res)
		}

		// The dependencies a peer brings along reach the module through a jar of the closure
		// only when that jar passes its peers on: TJSONVisitor::PrepareLeaving
		// (devtools/ymake/json_visitor.cpp) adds the included dependencies of a peer to those
		// of its parent module only under IsDirectPeerdirDep && PassPeers. A foreign entry of
		// the closure is an unmanageable peer of the module or of a jar of the closure
		// (javaManagedOf), so these loops decide what it brings.
		for entry := range b.ctx.javaManagedPeersClosure(jm) {
			if entry.java != nil {
				passes := entry.java.passPeers

				entry.java.eachUnmanageable(func(peer javaForeignPeer) {
					if output := moduleOutputPath(peer.res); output != 0 {
						b.modulePeers = append(b.modulePeers, output)
					}

					if passes {
						add(peer.res)
					}
				})
			}
		}
	}

	b.emitTo(jm.outRef)
}

func (b *javaNodeBuilder) javaSbom(jm *JavaModule, closure javaClosureSeq) {
	d := jm.data

	if !d.embedSbom {
		return
	}

	args := b.python(buildInternalScriptsLinkJavaSbomPy)

	b.script(linkSbomScriptVFS)
	b.script(source(sbomGenScriptRel))

	if d.needSbomInfo {
		peers := []string{"build/platform/java/jdk/jdk" + d.jdkReal}

		if d.withKotlin {
			peers = append(peers, "build/platform/java/kotlin")
		}

		for _, peer := range peers {
			component := build(peer, "/toolchain.component.sbom")

			args = append(args, strToolchain2.any(), component.any())
			b.input(component)
			b.deps = append(b.deps, b.use(component))
		}
	}

	args = append(args, strModPath.any(), jm.path.rel().any(), strO.any(),
		build(jm.dir, "/cls/META-INF/SBOM.json").any(), strVcsInfo.any(), bldVcsJson.any())

	for entry := range closure {
		args = append(args, entry.path.any())
	}

	b.cmd(args, 0)
}
