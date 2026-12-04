import re

from tst.make.lib import MakeTest, PROJECT


NUMPY_INCLUDE = "-I$(S)/contrib/python/numpy/include/numpy/core/include"
PEER_INCLUDE = f"-I$(S)/{PROJECT}/peer"
CORE_CONF = "build/ymake.core.conf"


class CythonRegistrationIncludesTest(MakeTest):
    def python_graph(self):
        return self.graph("--target-platform=default-linux-x86_64", env={"AY_DEBUG_OWNERSHIP": "1"})

    def write_library(self, version, actions, directory=""):
        self.write(f"{directory}ya.make", f"""PY{version}_LIBRARY(extension)
NO_PYTHON_INCLUDES()
ADDINCL({PROJECT}/{directory}local)
PEERDIR({PROJECT}/peer)
{actions}
SRCS(native.cpp)
END()
""")
        self.write(f"{directory}native.cpp", "int native() { return 42; }\n")
        self.write(f"{directory}local/header.h", "#pragma once\n")
        self.write("peer/ya.make", f"LIBRARY()\nADDINCL(GLOBAL {PROJECT}/peer)\nEND()\n")

    def write_pyx(self, *sources):
        for source in sources:
            self.write(f"{source}.pyx", "def answer(): return 42\n")

    def command_args(self, node):
        return [arg for cmd in node["cmds"] for arg in cmd["cmd_args"]]

    def includes(self, node):
        return [arg.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")
                for arg in self.command_args(node) if arg.startswith("-I")]

    def assert_compile(self, graph, source, includes):
        generated = self.node(graph, source)
        compiled = self.node(graph, f"{source}.o")
        self.assertIn(generated["uid"], compiled["deps"])
        self.assertEqual(self.includes(compiled), includes, source)
        return compiled

    def assert_default_include_order(self, includes):
        self.assertLess(includes.index(f"-I$(S)/{PROJECT}/local"), includes.index(PEER_INCLUDE))
        self.assertEqual(includes.count(NUMPY_INCLUDE), 1)
        if "RUN_CYTHON_SCRIPT=$YMAKE_PYTHON3" in (self.root / CORE_CONF).read_text():
            self.assertLess(includes.index(NUMPY_INCLUDE), includes.index(PEER_INCLUDE))
        else:
            self.assertLess(includes.index(PEER_INCLUDE), includes.index(NUMPY_INCLUDE))

    def test_python2_registration_uses_the_same_includes_as_cython_and_native_sources(self):
        self.write_library(2, "PY_SRCS(TOP_LEVEL alpha.pyx beta.pyx)")
        self.write_pyx("alpha", "beta")
        graph = self.python_graph()
        includes = self.includes(self.node(graph, "native.cpp.o"))
        self.assert_default_include_order(includes)
        archive = self.node(graph, "libpyextension.a")
        global_archive = self.node(graph, "libpyextension.global.a")
        for name in ("alpha", "beta"):
            with self.subTest(module=name):
                cython = self.assert_compile(graph, f"{name}.pyx.py2.cpp", includes)
                registration = self.assert_compile(graph, f"{name}.reg.cpp", includes)
                self.assertIn(cython["uid"], archive["deps"])
                self.assertIn(registration["uid"], global_archive["deps"])
                self.assertNotIn(registration["uid"], archive["deps"])

    def test_python3_explicit_registration_keeps_its_init_define_order(self):
        self.write_library(3, """PY_REGISTER(package.first)
PY_SRCS(TOP_LEVEL binding.pyx)
PY_REGISTER(package.second)""")
        self.write_pyx("binding")
        graph = self.python_graph()
        includes = self.includes(self.node(graph, "native.cpp.o"))
        self.assert_default_include_order(includes)
        self.assert_compile(graph, "binding.pyx.cpp", includes)
        first = self.assert_compile(graph, "package.first.reg3.cpp", includes)
        second = self.assert_compile(graph, "package.second.reg3.cpp", includes)
        implicit = self.assert_compile(graph, "binding.reg3.cpp", includes)
        first_define = "-DPyInit_first=PyInit_7package5first"
        second_define = "-DPyInit_second=PyInit_7package6second"
        self.assertNotIn(first_define, self.command_args(first))
        self.assertIn(first_define, self.command_args(second))
        self.assertNotIn(second_define, self.command_args(second))
        args = self.command_args(implicit)
        self.assertLess(args.index(first_define), args.index(second_define))

    def configure_action_includes(self, declaration, body_include):
        core = (self.root / CORE_CONF).read_text()
        start = core.index(declaration) + len(declaration)
        end = core.index("\n}", start)
        command_include = "$CYTHON_COMMAND_INCLUDE"
        body, properties = re.subn(
            r"^([ \t]*\.ADDINCL[ \t]*=[ \t]*)",
            rf"\g<1>{command_include} ",
            core[start:end],
            flags=re.MULTILINE,
        )
        if not properties:
            body = f"    .ADDINCL={command_include}\n" + body
        self.write_tree(CORE_CONF, core[:start] + f"    ADDINCL({body_include})\n" + body + core[end:])

    def test_py_srcs_applies_each_configured_action_include_in_order(self):
        self.configure_action_includes("macro _BUILDWITH_CYTHON_CPP_DEP(Src, Dep, Options...) {\n",
                                       f"{PROJECT}/includes/$Src")
        self.write_library(2, f"""SET(CYTHON_COMMAND_INCLUDE {PROJECT}/earlier)
PY_SRCS(TOP_LEVEL alpha.pyx beta.pyx)
SET(CYTHON_COMMAND_INCLUDE {PROJECT}/command)
""")
        self.write_pyx("alpha", "beta")
        for directory in ("earlier", "command", "includes/alpha.pyx", "includes/beta.pyx"):
            self.write(f"{directory}/header.h", "#pragma once\n")

        graph = self.python_graph()
        includes = self.includes(self.node(graph, "native.cpp.o"))
        prefix = f"-I$(S)/{PROJECT}/"
        self.assertEqual([arg.removeprefix(prefix) for arg in includes if arg.startswith(prefix)],
                         ["local", "includes/alpha.pyx", "command", "includes/beta.pyx", "peer"])
        for name in ("alpha", "beta"):
            self.assert_compile(graph, f"{name}.pyx.py2.cpp", includes)
            self.assert_compile(graph, f"{name}.reg.cpp", includes)

    def test_src_expands_the_specialization_body_and_srcs_uses_its_command_properties(self):
        self.configure_action_includes('macro _SRC("pyx", SRC, SRCFLAGS...) {\n', "$CYTHON_BODY_INCLUDE")
        self.write("ya.make", "RECURSE(single multiple)\n")
        for module, macro in (("single", "SRC"), ("multiple", "SRCS")):
            self.write_library(2, f"""SET(CYTHON_BODY_INCLUDE {PROJECT}/at_declaration)
SET(CYTHON_COMMAND_INCLUDE {PROJECT}/at_declaration)
{macro}(binding.pyx)
SET(CYTHON_BODY_INCLUDE {PROJECT}/after_declaration)
SET(CYTHON_COMMAND_INCLUDE {PROJECT}/after_declaration)
PY_REGISTER(binding)
""", f"{module}/")
            self.write_pyx(f"{module}/binding")
        for directory in ("at_declaration", "after_declaration"):
            self.write(f"{directory}/header.h", "#pragma once\n")

        graph = self.python_graph()
        prefix = f"-I$(S)/{PROJECT}/"
        for module, body in (("single", ["at_declaration"]), ("multiple", [])):
            with self.subTest(module=module):
                includes = self.includes(self.node(graph, f"{module}/native.cpp.o"))
                self.assertEqual([arg.removeprefix(prefix) for arg in includes if arg.startswith(prefix)],
                                 [f"{module}/local", *body, "after_declaration", "peer"])
                self.assert_compile(graph, f"{module}/binding.pyx.py2.cpp", includes)
                self.assert_compile(graph, f"{module}/binding.reg.cpp", includes)

    def test_legacy_script_registration_keeps_configured_local_includes(self):
        core = (self.root / CORE_CONF).read_text()
        if "_USE_RESOURCE_CYTHON=yes" in core:
            self.write_tree(CORE_CONF, core.replace("_USE_RESOURCE_CYTHON=yes", "_USE_RESOURCE_CYTHON=no", 1))
        elif "RUN_CYTHON_SCRIPT=$YMAKE_PYTHON3" not in core:
            self.skipTest("the build configuration has no legacy Cython script")
        self.write_library(2, "PY_SRCS(TOP_LEVEL binding.pyx)")
        self.write_pyx("binding")
        graph = self.python_graph()
        includes = self.includes(self.node(graph, "native.cpp.o"))
        self.assertLess(includes.index(NUMPY_INCLUDE), includes.index(PEER_INCLUDE))
        self.assertEqual(includes.count(NUMPY_INCLUDE), 1)
        self.assert_compile(graph, "binding.pyx.py2.cpp", includes)
        self.assert_compile(graph, "binding.reg.cpp", includes)
