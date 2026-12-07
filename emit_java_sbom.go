package main

func (b *javaNodeBuilder) emitModule(jm *JavaModule) {
	if jm.unit.kind != juContrib {
		add := func(res *ModuleEmitResult) {
			// These producers were registered in the peer's configured scope.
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

		for _, id := range b.ctx.javaManagedOf(jm).mods {
			module := b.ctx.jc.byID[id]

			module.eachUnmanageable(func(peer javaForeignPeer) {
				if output := moduleOutputPath(peer.res); output != 0 {
					b.modulePeers = append(b.modulePeers, output)
				}

				// A managed peer always supplies its jar. Its included
				// toolchain metadata crosses the edge only with PASS_PEERS.
				if module.passPeers {
					add(peer.res)
				}
			})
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
