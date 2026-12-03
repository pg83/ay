import re

from tst.make.lib import MakeTest, PROJECT


DOCS_CONF = "build/conf/docs.conf"
CACHE_MODIFIER = "${env:_DOCS_YFM_CACHE_ENV}"


def graph_path(path):
    path = path.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
    return re.sub(r"\$\((YFM_TOOL|JDK21)-\d+\)", r"$(B)/resources/\1", path)


class DocumentationRenderEnvironmentTest(MakeTest):
    def test_render_environment(self):
        config = (self.root / DOCS_CONF).read_text()
        cache = "$(B)/{module}/__pkg_cache" if CACHE_MODIFIER in config else None
        self.assert_render_environments(cache)

    def test_configured_render_environment(self):
        config = (self.root / DOCS_CONF).read_text()
        if CACHE_MODIFIER not in config:
            self.skipTest("the pinned docs.conf has no YFM cache environment declaration")
        cache = "_DOCS_YFM_CACHE_ENV=PKG_NATIVE_CACHE_PATH=$BINDIR/__pkg_cache"
        java = "_DOCS_PLANTUML_JAVA_PATH=JAVA_PATH=$JDK21_RESOURCE_GLOBAL/bin/java"
        self.assertIn(cache, config)
        self.assertIn(java, config)
        self.write_tree(DOCS_CONF, config.replace(
            cache, "_DOCS_YFM_CACHE_ENV=PKG_NATIVE_CACHE_PATH=${ARCADIA_BUILD_ROOT}/yfm-cache/$MODDIR",
        ).replace(java, "_DOCS_PLANTUML_JAVA_PATH=JAVA_PATH=${JDK21_RESOURCE_GLOBAL}/bin/e2e-java"))
        self.assert_render_environments("$(B)/yfm-cache/{module}", "bin/e2e-java")

    def test_indirect_render_environment(self):
        config = (self.root / DOCS_CONF).read_text()
        if CACHE_MODIFIER not in config:
            self.skipTest("docs.conf has no YFM cache environment declaration")
        cmdline = "_DOCS_YFM_CMDLINE=\\\n"
        self.assertIn(cmdline, config)
        config = config.replace(CACHE_MODIFIER, "$_AY_E2E_RENDER_ENV", 1)
        self.write_tree(DOCS_CONF, config.replace(
            cmdline, f"_AY_E2E_CACHE_ENV={CACHE_MODIFIER}\n_AY_E2E_RENDER_ENV=$_AY_E2E_CACHE_ENV\n{cmdline}", 1,
        ))
        self.assert_render_environments("$(B)/{module}/__pkg_cache")

    def test_quoted_command_separator_preserves_render_environment(self):
        config = (self.root / DOCS_CONF).read_text()
        cache = "$(B)/{module}/__pkg_cache" if CACHE_MODIFIER in config else None
        render_env = " $_DOCS_ENV "
        self.assertIn(render_env, config)
        self.write_tree(DOCS_CONF, config.replace(render_env, " --vars '{\"label\":\"left && right\"}'" + render_env, 1))
        self.assert_render_environments(cache)

    def assert_render_environments(self, cache, java="bin/java"):
        self.write("ya.make", "RECURSE(plain uml)\n")
        for directory, macros in (("plain", ""), ("uml", "USE_PLANTUML()\n")):
            self.write(f"{directory}/ya.make", f"DOCS(answer)\n{macros}END()\n")
            self.write(f"{directory}/.yfm", "title: Answer\n")
            self.write(f"{directory}/index.md", "# Answer\n")

        graph = self.graph("-k")
        common_env = {"ARCADIA_ROOT_DISTBUILD": "$(S)"}
        wrapper = "$(S)/build/scripts/stdout2stderr.py"
        for directory, output, fmt in (("plain", "answer.tar.gz", "html"),
                                       ("uml", "answer.tar.gz", "html"),
                                       ("uml", "_preprocessed.tar.gz", "md")):
            with self.subTest(directory=directory, output=output):
                node = self.node(graph, f"{directory}/{output}")
                if fmt == "html":
                    self.assertIn(node["uid"], graph["result"])
                renders = [cmd for cmd in node["cmds"] if wrapper in map(graph_path, cmd["cmd_args"])]
                self.assertEqual(len(renders), 1)
                render = renders[0]
                args = list(map(graph_path, render["cmd_args"]))
                module = f"{PROJECT}/{directory}"
                self.assertEqual(graph_path(render["cwd"]), "$(B)")
                self.assertEqual(args[1:3], [wrapper, "$(B)/resources/YFM_TOOL/yfm-docs"])
                self.assertEqual(args[args.index("-f") + 1], fmt)
                for flag, path in (("--input", f"$(B)/{module}/__s"),
                                   ("--output", f"$(B)/{module}/__docsbuild"),
                                   ("--config", f"$(S)/{module}/.yfm")):
                    self.assertEqual(args[args.index(flag) + 1], path)

                expected = common_env.copy()
                if cache is not None:
                    expected["PKG_NATIVE_CACHE_PATH"] = cache.format(module=module)
                if fmt == "md":
                    expected.update({
                        "JAVA_PATH": f"$(B)/resources/JDK21/{java}",
                        "PLANTUML_PATH": "contrib/tools/plantuml/plantuml.run.cp.jar",
                        "_JAVA_OPTIONS": "-Dsun.awt.fontconfig=contrib/java/openjdk-fontconfig/fontconfig.properties -Djava.awt.headless=true",
                        "LANG": "en_US.UTF-8",
                        "LC_ALL": "C.UTF-8",
                    })
                for cmd in node["cmds"]:
                    self.assertEqual({key: graph_path(value) for key, value in cmd["env"].items()},
                                     expected if cmd is render else common_env)
                self.assertEqual({key: graph_path(value) for key, value in node["env"].items()}, expected)
