from tst.make.lib import MakeTest


GENERATOR = "$(S)/build/scripts/gen_yql_python_udf.py"
RUNTIME = "$(B)/library/python/runtime"
REGISTRATION_HEADERS = {
    "$(S)/yql/essentials/udfs/common/python/python_udf/python_udf.h",
    "$(S)/yql/essentials/public/udf/udf_registrator.h",
}


class YqlPythonRegistrationTest(MakeTest):
    maxDiff = None

    def assert_registration(self, graph, directory, name, flavor, resource, obj_suffix):
        source = f"{directory}{name}.yql_python_udf.cpp"
        producer = self.node(graph, source)
        compile_node = self.node(graph, source + obj_suffix)
        generated = f"$(B)/{self.project_name}/{source}"
        self.assertIn(GENERATOR, producer["inputs"])
        commands = [
            [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)") for arg in cmd["cmd_args"]]
            for cmd in producer["cmds"]
        ]
        args = next(args for args in commands if GENERATOR in args)
        self.assertEqual(args[args.index(GENERATOR) + 1:], [flavor, name, resource, generated, "0"])
        self.assertLessEqual({generated, *REGISTRATION_HEADERS}, set(compile_node["inputs"]))
        self.assertIn(producer["uid"], compile_node["deps"])
        return compile_node

    def assert_runtime(self, link, version):
        runtimes = {
            version for version, prefix in ((2, RUNTIME + "/"), (3, RUNTIME + "_py3/"))
            if any(path.startswith(prefix) and path.endswith(".a") for path in link["inputs"])
        }
        self.assertEqual(runtimes, {version} if version else set())

    def test_registration_reads_the_module_python_settings(self):
        cases = (
            ("default", "DLL(answer)", "", "Arcadia", 2),
            ("py3", "YQL_PYTHON3_UDF(answer)", "UDF_NO_PROBE()\n", "Arcadia", 3),
            ("version", "DLL(answer)", "SET(PYTHON3 true)\n", "Arcadia", 2),
            ("flavor", "DLL(answer)", "SET(USE_ARCADIA_PYTHON true)\n", "System", None),
        )
        self.write("ya.make", "RECURSE(default py3 version flavor)\n")
        for directory, declaration, settings, _, _ in cases:
            self.write(f"{directory}/ya.make", f"{declaration}\n{settings}REGISTER_YQL_PYTHON_UDF()\nEND()\n")

        graph = self.graph()
        for directory, _, _, flavor, version in cases:
            with self.subTest(directory=directory):
                obj = self.assert_registration(graph, directory + "/", "CustomPython", flavor, "CustomPython", ".pic.o")
                link = self.node(graph, f"{directory}/libanswer.so")
                self.assertIn(link["uid"], graph["result"])
                self.assertIn(obj["uid"], link["deps"])
                self.assertIn(obj["outputs"][0], link["inputs"])
                self.assert_runtime(link, version)

    def test_configured_system_python_selects_system_flavor(self):
        self.write("ya.make", "LIBRARY()\nREGISTER_YQL_PYTHON_UDF(NAME SystemPython3_12)\nEND()\n")
        graph = self.graph("-DUSE_SYSTEM_PYTHON=3.12")
        self.assert_registration(graph, "", "SystemPython3_12", "System", "SystemPython3_12", ".o")

    def test_prebuilt_registration_runs_only_with_sources(self):
        self.write("ya.make", "RECURSE(py2 py3)\n")
        self.write("support/ya.make", "LIBRARY()\nSRCS(support.cpp)\nEND()\n")
        self.write("support/support.cpp", "int helper() { return 42; }\n")
        for version, macro in ((2, "PREBUILT_YQL_PYTHON_UDF"), (3, "PREBUILT_YQL_PYTHON3_UDF")):
            self.write(f"py{version}/value.cpp", "int value() { return 42; }\n")
            self.write(f"py{version}/ya.make", f"""{macro}(answer)
SET(_YQL_PREBUILT_RESOURCE_PREFIX CUSTOM_RESOURCE)
SET(CUSTOM_RESOURCE_DEFAULT 123456789)
SET(CUSTOM_RESOURCE_RELWITHDEBINFO 123456790)
REGISTER_YQL_PYTHON_UDF(NAME CustomPython)
SET(PACKAGE_NAME custom_package)
REGISTER_YQL_PYTHON_UDF(NAME CustomPythonOther RESOURCE_NAME ${{PACKAGE_NAME}})
PEERDIR({self.project_name}/support)
SRCS(value.cpp)
UDF_NO_PROBE()
END()
""")

        graph = self.graph("--build=relwithdebinfo")
        outputs = {out for node in graph["graph"] for out in node["outputs"]}
        for directory in ("py2", "py3"):
            with self.subTest(directory=directory, sources=False):
                library = self.node(graph, f"{directory}/libanswer.so")
                prebuilt = self.node(graph, f"{directory}/libanswer.so.prebuilt")
                self.assertIn(library["uid"], graph["result"])
                self.assertIn(prebuilt["uid"], library["deps"])
                self.assertIn(prebuilt["outputs"][0], library["inputs"])
                self.assertIn("123456790", [arg for cmd in prebuilt["cmds"] for arg in cmd["cmd_args"]])
                prefix = f"$(B)/{self.project_name}/{directory}/"
                for file in ("value.cpp.pic.o", "CustomPython.yql_python_udf.cpp", "CustomPythonOther.yql_python_udf.cpp"):
                    self.assertNotIn(prefix + file, outputs)
        self.assertNotIn(f"$(B)/{self.project_name}/support/support.cpp.pic.o", outputs)

        graph = self.graph("--build=relwithdebinfo", "-DBUILD_YQL_FROM_SOURCES=yes")
        support = self.node(graph, f"support/lib{self.project_name}-support.a")
        for version in (2, 3):
            with self.subTest(version=version, sources=True):
                directory = f"py{version}/"
                library = self.node(graph, directory + "libanswer.so")
                value = self.node(graph, directory + "value.cpp.pic.o")
                self.assertIn(library["uid"], graph["result"])
                self.assertIn(value["uid"], library["deps"])
                self.assertIn(support["uid"], library["deps"])
                self.assertNotIn(f"$(B)/{self.project_name}/{directory}libanswer.so.prebuilt", library["inputs"])
                self.assert_runtime(library, version)
                for name, resource in (("CustomPython", "CustomPython"), ("CustomPythonOther", "custom_package")):
                    obj = self.assert_registration(graph, directory, name, "Arcadia", resource, ".pic.o")
                    self.assertIn(obj["uid"], library["deps"])
                    self.assertIn(obj["outputs"][0], library["inputs"])

    def test_prebuilt_checks_names_and_source_fallback_checks_libra(self):
        for directory, resource in (("cached", "123456789"), ("sources", "None")):
            self.write(f"{directory}/ya.make", f"""PREBUILT_YQL_PYTHON3_UDF(answer)
SET(ANSWER_RESOURCE_DEFAULT {resource})
SET(OPENSOURCE no)
REGISTER_YQL_PYTHON_UDF(NAME Invalid ADD_LIBRA_MODULES yes)
UDF_NO_PROBE()
END()
""")
        cached, sources = (f"{self.project_name}/{directory}" for directory in ("cached", "sources"))
        self.assertEqual(self.autocheck_configure(cached, sources), {
            "configure_errors": {
                cached: [["Invalid python UDF module name", 0, 0]],
                sources: [
                    ["Invalid python UDF module name", 0, 0],
                    ["Libra modules are not supported in opensource python UDFs", 0, 0],
                ],
            },
            "make_files": {f"$S/{cached}": None, f"$S/{sources}": None},
        })

    def test_registering_grants_the_configured_runtime_peer(self):
        peer = "library/python/runtime_py3"
        cases = ("implicit", "allowed", "denied")
        for directory in cases:
            explicit = f"PEERDIR({peer})\n" if directory != "implicit" else ""
            registration = "REGISTER_YQL_PYTHON_UDF(NAME Python3)\n" if directory != "denied" else ""
            self.write(f"{directory}/ya.make", f"PY3_LIBRARY()\n{explicit}{registration}END()\n")
        self.write("fallback/ya.make", f"""PREBUILT_YQL_PYTHON3_UDF(answer)
PEERDIR({peer})
REGISTER_YQL_PYTHON_UDF(NAME Python3)
UDF_NO_PROBE()
END()
""")
        targets = {directory: f"{self.project_name}/{directory}" for directory in (*cases, "fallback")}
        if (self.root / peer / "peerdir_policy.inc").is_file():
            rejected = ("denied",)
            suffix = "."
        else:
            rejected = ("allowed", "denied")
            suffix = " and skipped.\nSee https://docs.yandex-team.ru/ya-make/manual/common/peerdir_rules#policy for details"
        self.assertEqual(self.autocheck_configure(*targets.values()), {
            "configure_errors": {
                targets[directory]: [[
                    f"[[alt1]]PEERDIR[[rst]] from [[imp]]$S/{targets[directory]}[[rst]] to "
                    f"[[imp]]$S/{peer}[[rst]] is prohibited by peerdir policy{suffix}", 0, 0,
                ]]
                for directory in rejected
            },
            "make_files": {f"$S/{target}": None for target in targets.values()},
        })
