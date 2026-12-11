from tst.make.lib import MakeTest


YQL_CONFIG = "build/conf/project_specific/yql_udf.conf"


class YqlConfiguredResourcesTest(MakeTest):
    def graph(self, *flags, build_type="relwithdebinfo", arch="x86_64"):
        return super().graph(
            "--dist", "--no-yt-store", "--build=release",
            f"--target-platform=default-linux-{arch}", f"--target-platform-build-type={build_type}",
            "--host-platform=default-linux-x86_64",
            *flags,
        )

    def program(self, directory="", settings=(), statements=()):
        self.write(f"{directory}ya.make", "\n".join((
            "YQL_PREBUILT_PROGRAM(answer)", *settings, "SRCS(main.cpp)", *statements, "END()", "",
        )))
        self.write(f"{directory}main.cpp", "int main() { return 0; }\n")

    def assert_fetch(self, graph, output, resource, *, executable=True):
        fetch = self.node(graph, output)
        args, = (command["cmd_args"] for command in fetch["cmds"])
        self.assertEqual(args[args.index("--resource-id") + 1], resource)
        self.assertEqual(args[args.index("--resource-file") + 1], f"$(RESOURCE_ROOT)/sbr/{resource}/resource")
        self.assertEqual(args[args.index("--rename") + 1], "RESOURCE")
        self.assertEqual("--executable" in args, executable)
        return fetch

    def assert_copy(self, graph, output, prebuilt, fetch):
        copy = self.node(graph, output)
        self.assertIn(f"$(B)/{self.project_name}/{prebuilt}", copy["inputs"])
        self.assertIn(fetch["uid"], copy["deps"])

    def assert_source(self, graph, directory=""):
        self.node(graph, directory + "main.cpp.o")
        self.assertNotIn(f"$(B)/{self.project_name}/{directory}answer.prebuilt", self.outputs(graph))

    @staticmethod
    def outputs(graph):
        return {output for node in graph["graph"] for output in node["outputs"]}

    def test_relwithdebinfo_resource_producer_and_validator(self):
        self.program(settings=(
            "SET(ANSWER_RESOURCE_DEFAULT 123456781)",
            "SET(ANSWER_RESOURCE_RELWITHDEBINFO 123456782)",
        ))
        with self.subTest(node="fetch"):
            graph = self.graph()
            fetch = self.assert_fetch(graph, "answer.prebuilt", "123456782")
            self.assert_copy(graph, "answer", "answer.prebuilt", fetch)
            self.assertNotIn(f"$(B)/{self.project_name}/main.cpp.o", self.outputs(graph))
        with self.subTest(node="validate_resource"):
            graph = self.graph("--target-platform-tests", "-DAUTOCHECK=yes", "-t")
            suite = self.node(graph, "test-results/validate_resource/meta.json")
            self.assertCountEqual(suite["inputs"], [f"$(S)/{self.project_name}", "123456782"])
            args = [arg for command in suite["cmds"] for arg in command["cmd_args"]]
            self.assertIn("123456782", args)
            self.assertNotIn("123456781", args)

    def test_default_fallback_and_missing_resources(self):
        self.write("ya.make", "RECURSE(empty none absent)\n")
        self.program("empty/", ("SET(ANSWER_RESOURCE_DEFAULT 123456781)", "SET(ANSWER_RESOURCE_RELWITHDEBINFO)"))
        self.program("none/", ("SET(ANSWER_RESOURCE_DEFAULT 123456783)", "SET(ANSWER_RESOURCE_RELWITHDEBINFO None)"))
        self.program("absent/", ("SET(ANSWER_RESOURCE_DEFAULT None)", "SET(ANSWER_RESOURCE_RELWITHDEBINFO None)"))
        graph = self.graph()
        self.assert_fetch(graph, "empty/answer.prebuilt", "123456781")
        self.assert_fetch(graph, "none/answer.prebuilt", "123456783")
        self.assert_source(graph, "absent/")

    def test_source_flags_require_yes(self):
        self.write("ya.make", "RECURSE(open_no open_yes build_other build_yes)\n")
        for directory, setting in (
            ("open_no", "SET(OPENSOURCE no)"), ("open_yes", "SET(OPENSOURCE yes)"),
            ("build_other", "SET(BUILD_YQL_FROM_SOURCES local)"), ("build_yes", "SET(BUILD_YQL_FROM_SOURCES yes)"),
        ):
            self.program(directory + "/", ("SET(ANSWER_RESOURCE_DEFAULT 123456781)", setting, "NO_PLATFORM()"))
        graph = self.graph()
        for directory in ("open_no", "build_other"):
            with self.subTest(directory=directory):
                self.assert_fetch(graph, directory + "/answer.prebuilt", "123456781")
        for directory in ("open_yes", "build_yes"):
            with self.subTest(directory=directory):
                self.assert_source(graph, directory + "/")

    def test_ineligible_platform_and_analysis_use_sources(self):
        self.program(settings=("SET(ANSWER_RESOURCE_DEFAULT 123456781)",))
        with self.subTest(platform="linux-aarch64"):
            self.assert_source(self.graph(arch="aarch64"))
        with self.subTest(platform="analysis"):
            self.assert_source(self.graph("--target-platform-flag=CPP_ANALYSIS_MODE=yes"))

    def test_host_tool_and_target_use_their_own_build_types(self):
        settings = ("SET(ANSWER_RESOURCE_DEFAULT 123456781)", "SET(ANSWER_RESOURCE_RELWITHDEBINFO 123456782)")
        self.program("host/", settings)
        self.program("target/", settings)
        self.write("ya.make", f"""PROGRAM(driver)
SRCS(driver.cpp)
RUN_PROGRAM({self.project_name}/host OUT generated.cpp)
END()
RECURSE(target)
""")
        self.write("driver.cpp", "int main() { return 0; }\n")
        graph = self.graph()
        self.assert_fetch(graph, "host/answer.prebuilt", "123456781")
        self.assert_fetch(graph, "target/answer.prebuilt", "123456782")

    def test_resource_prefix_is_module_local(self):
        self.write("ya.make", "RECURSE(custom ordinary)\n")
        self.program("custom/", (
            "SET(_YQL_PREBUILT_RESOURCE_PREFIX CUSTOM_SKU)",
            "SET(CUSTOM_SKU_DEFAULT 123456784)",
            "SET(ANSWER_RESOURCE_DEFAULT 123456781)",
        ))
        self.program("ordinary/", ("SET(ANSWER_RESOURCE_DEFAULT 123456783)",))
        graph = self.graph(build_type="release")
        self.assert_fetch(graph, "custom/answer.prebuilt", "123456784")
        self.assert_fetch(graph, "ordinary/answer.prebuilt", "123456783")

    def test_last_configured_rule_wins(self):
        source = (self.root / YQL_CONFIG).read_text()
        binding = "macro _YQL_PREBUILT_RESOURCES(Prefix) {"
        self.assertIn(binding, source)
        source = source.replace(binding, binding + "\n    SET(_YQL_RESOURCE_LOCAL ${${Prefix}_LOCAL})")
        self.write_tree(YQL_CONFIG, source + """
@import "${CONF_ROOT}/conf/project_specific/yql_resource_rule.conf"
""")
        self.write_tree("build/conf/project_specific/yql_resource_rule.conf", """
when ($USE_LOCAL_SKU == "yes" && $_YQL_RESOURCE_LOCAL != "") {
    _YQL_HAVE_RESOURCE=yes
    _YQL_SELECTED_RESOURCE=$_YQL_RESOURCE_LOCAL
}
""")
        self.write("ya.make", "RECURSE(override ordinary)\n")
        settings = ("SET(ANSWER_RESOURCE_DEFAULT 123456781)", "SET(ANSWER_RESOURCE_LOCAL 123456785)")
        self.program("override/", (*settings, "SET(USE_LOCAL_SKU yes)"))
        self.program("ordinary/", settings)
        graph = self.graph(build_type="release")
        self.assert_fetch(graph, "override/answer.prebuilt", "123456785")
        self.assert_fetch(graph, "ordinary/answer.prebuilt", "123456781")

    def test_source_fallback_executes_the_configured_alias(self):
        source = (self.root / YQL_CONFIG).read_text()
        declaration = "module YQL_PREBUILT_PROGRAM: PROGRAM {"
        head, sep, body = source.partition(declaration)
        self.assertTrue(sep)
        self.assertIn("SRCS=_YQL_PREBUILT_SRCS", body)
        body = body.replace("SRCS=_YQL_PREBUILT_SRCS", "SRCS=_YQL_WITH_EXTRA_SOURCE", 1)
        self.write_tree(YQL_CONFIG, head + sep + body + """
macro _YQL_WITH_EXTRA_SOURCE(Args...) {
    _YQL_PREBUILT_SRCS($Args configured.cpp)
}
""")
        self.program(statements=(f"PEERDIR({self.project_name}/peer)",))
        self.write("configured.cpp", "int configured() { return 42; }\n")
        self.write("peer/ya.make", "LIBRARY()\nSRCS(peer.cpp)\nEND()\n")
        self.write("peer/peer.cpp", "int peer() { return 42; }\n")
        graph = self.graph()
        self.assert_source(graph)
        self.node(graph, "configured.cpp.o")
        self.node(graph, "peer/peer.cpp.o")

    def udf_consumer(self, settings, *, current=False):
        abi = "YQL_CURRENT_ABI_VERSION()" if current else ""
        self.write("ya.make", f"""PROGRAM(driver)
SRCS(driver.cpp)
{abi}
PEERDIR({self.project_name}/udf)
END()
RECURSE(udf)
""")
        self.write("driver.cpp", "int main() { return 0; }\n")
        self.write("udf/ya.make", "\n".join(("YQL_UDF_CONTRIB(answer_udf)", *settings, "SRCS(answer.cpp)", "END()", "")))
        self.write("udf/answer.cpp", "int answer() { return 42; }\n")

    def test_shared_and_static_udf_resources(self):
        for current, archive in ((False, "libanswer_udf.a"), (True, "yql-abi-current-answer_udf.a")):
            self.udf_consumer((
                "SET(ANSWER_UDF_RESOURCE_DEFAULT 123456781)",
                "SET(ANSWER_UDF_RESOURCE_RELWITHDEBINFO 123456782)",
                "SET(ANSWER_UDF_RESOURCE_DEFAULT_STATIC 123456783)",
                "SET(ANSWER_UDF_RESOURCE_RELWITHDEBINFO_STATIC 123456784)",
            ), current=current)
            graph = self.graph()
            with self.subTest(current=current, variant="shared"):
                fetch = self.assert_fetch(graph, "udf/libanswer_udf.so.prebuilt", "123456782")
                self.assert_copy(graph, "udf/libanswer_udf.so", "udf/libanswer_udf.so.prebuilt", fetch)
            with self.subTest(current=current, variant="static"):
                fetch = self.assert_fetch(graph, "udf/answer_udf.prebuilt.a", "123456784", executable=False)
                self.assert_copy(graph, f"udf/{archive}", "udf/answer_udf.prebuilt.a", fetch)
                self.assertIn(f"$(B)/{self.project_name}/udf/{archive}", self.node(graph, "driver")["inputs"])
                self.assertTrue(any("udf_cached_registrator.cpp" in output for output in self.outputs(graph)))
                self.assertFalse(any("/udf/answer.cpp." in output for output in self.outputs(graph)))
                # The registrator is a GLOBAL_SRCS of the prebuilt branch
                # (_YQL_STATIC_PREBUILT_SELECT): it reaches the link in the global archive.
                global_archive = archive.removesuffix(".a") + ".global.a"
                registrator = self.node(graph, f"udf/{global_archive}")
                self.assertTrue(any("udf_cached_registrator.cpp" in path for path in registrator["inputs"]))
                self.assertIn(registrator["outputs"][0], self.node(graph, "driver")["inputs"])
                # The PEERDIR the prebuilt branch appends is a peer of the archive whatever
                # command makes it: its closure precedes the archive in the link.
                args = [arg for command in self.node(graph, "driver")["cmds"] for arg in command["cmd_args"]]
                peer = next(index for index, arg in enumerate(args) if arg.startswith("yql/essentials/public/udf/") and arg.endswith("public-udf.a"))
                self.assertLess(peer, args.index(f"{self.project_name}/udf/{archive}"))

    def test_unavailable_static_sku_restores_sources_for_the_static_peer(self):
        self.udf_consumer(("SET(ANSWER_UDF_RESOURCE_DEFAULT 123456781)", "SET(ANSWER_UDF_RESOURCE_DEFAULT_STATIC None)"))
        graph = self.graph()
        self.assert_fetch(graph, "udf/libanswer_udf.so.prebuilt", "123456781")
        self.node(graph, "udf/answer.cpp.udfs.o")
        self.assertNotIn(f"$(B)/{self.project_name}/udf/answer_udf.prebuilt.a", self.outputs(graph))

    def test_source_fallback_restores_sanitizer_suppressions(self):
        self.write("ya.make", "RECURSE(source cached)\n")
        self.program("source/", ("SET(ANSWER_RESOURCE_ASAN None)",), ("SUPPRESSIONS(asan.supp)",))
        self.program("cached/", ("SET(ANSWER_RESOURCE_ASAN 123456786)",), ("SUPPRESSIONS(asan.supp)",))
        for directory in ("source", "cached"):
            self.write(f"{directory}/asan.supp", "interceptor_via_fun:answer\n")
        graph = self.graph("--target-platform-flag=SANITIZER_TYPE=address")
        self.assert_source(graph, "source/")
        self.assertIn(f"$(S)/{self.project_name}/source/asan.supp", self.node(graph, "source/answer")["inputs"])
        self.assert_fetch(graph, "cached/answer.prebuilt", "123456786")
        self.assertNotIn(f"$(S)/{self.project_name}/cached/asan.supp", self.node(graph, "cached/answer")["inputs"])

    def test_configured_assertion_rejects_a_static_ubsan_archive(self):
        self.udf_consumer(("SET(ANSWER_UDF_RESOURCE_UBSAN_STATIC 123456787)",))
        result = self.make("-DSANITIZER_TYPE=undefined")
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("UBSan is incompatible with internalized UDF archives", result.stderr)
