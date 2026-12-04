from tst.make.lib import MakeTest, PROJECT
from tst.make.test_python_resource_peers import RESOURCE_INCLUDE, command_args


EXTERNAL = "-DEXTERNAL_PY_FILES=yes"
LEGACY = "-DPY3_RESFS_STATIC=no"
NO_PAYLOAD = ("-DPYBUILD_NO_PY=yes", "-DPYBUILD_NO_PYC=yes")
FILE_RECORD = "resfs/src/resfs/file/py/"


def namespace_records(args):
    return [
        arg.split("/", maxsplit=3)[-1]
        for arg in args
        if arg.startswith(("py/namespace/", "--kv=py/namespace/"))
    ]


class PythonResourceEligibilityTest(MakeTest):
    def write_extension(self, target, sources, setup=""):
        self.write(f"{target}/ya.make", f"""PY23_LIBRARY()
NO_PYTHON_INCLUDES()
SRCS(extension.cpp)
{setup}PY_SRCS({sources})
END()
""")
        self.write(f"{target}/extension.cpp", "#include <Python.h>\n")

    def python_graph(self, *targets, flags=()):
        self.write("ya.make", f"RECURSE({' '.join(targets)})\n")
        return self.graph("--target-platform=default-linux-x86_64", *flags)

    def module_nodes(self, graph, target):
        prefix = f"$(B)/{PROJECT}/{target}/"
        return [node for node in graph["graph"] if any(path.startswith(prefix) for path in node["outputs"])]

    def assert_resource_include(self, graph, target, expected):
        args = command_args(self.node(graph, f"{target}/extension.cpp.py3.o"))
        self.assertIn("-I$(S)/contrib/libs/python/Include", args)
        self.assertEqual(RESOURCE_INCLUDE in args, expected, RESOURCE_INCLUDE)

    def assert_pack_input(self, nodes, source, destination):
        packs = [node for node in nodes if any(path.endswith(".pyres") for path in node["outputs"])]
        self.assertEqual(len(packs), 1)
        pack, = packs
        self.assertIn(source, pack["inputs"])
        self.assertIn(destination, command_args(pack))
        return pack

    def test_external_registration_respects_extended_search(self):
        self.write_extension("normal", "NAMESPACE example module.py")
        self.write_extension("suppressed", "NAMESPACE example module.py", "NO_EXTENDED_SOURCE_SEARCH()\n")
        for target in ("normal", "suppressed"):
            self.write(f"{target}/module.py", "VALUE = 42\n")

        graph = self.python_graph("normal", "suppressed", flags=(EXTERNAL,))
        with self.subTest(target="normal"):
            nodes = self.module_nodes(graph, "normal")
            args = [arg for node in nodes for arg in command_args(node)]
            self.assertIn(f"{FILE_RECORD}example/module.py={PROJECT}/normal/module.py", args)
            self.assertEqual(namespace_records(args), [f"{PROJECT}/normal=example."])
            self.assertFalse(any(path.endswith(".pyres") for node in nodes for path in node["outputs"]))
            self.assert_resource_include(graph, "normal", True)

        with self.subTest(target="suppressed"):
            nodes = self.module_nodes(graph, "suppressed")
            args = [arg for node in nodes for arg in command_args(node)]
            self.assertFalse(any(arg.startswith(FILE_RECORD) for arg in args))
            self.assertEqual(namespace_records(args), [])
            self.assert_pack_input(nodes, f"$(S)/{PROJECT}/suppressed/module.py", "py/example/module.py")
            self.assert_resource_include(graph, "suppressed", False)

        with self.subTest(target="suppressed", registration="legacy"):
            legacy = self.python_graph("suppressed", flags=(EXTERNAL, LEGACY))
            compiled = self.node(legacy, "suppressed/module.py.yapyc3")
            record = f"{FILE_RECORD}example/module.py={PROJECT}/suppressed/module.py"
            resources = [
                node for node in self.module_nodes(legacy, "suppressed") if record in command_args(node)
            ]
            self.assertEqual(len(resources), 1)
            self.assertIn(f"$(S)/{PROJECT}/suppressed/module.py", resources[0]["inputs"])
            self.assertIn(compiled["uid"], resources[0]["deps"])
            self.assert_resource_include(legacy, "suppressed", True)

    def test_external_registration_distinguishes_generated_sources(self):
        copy = "COPY_FILE(template.py generated.py)\n"
        self.write_extension("generated", "NAMESPACE example generated.py", copy)
        self.write_extension("mixed", "NAMESPACE example module.py generated.py", copy)
        self.write("mixed/module.py", "VALUE = 42\n")
        for target in ("generated", "mixed"):
            self.write(f"{target}/template.py", "VALUE = 17\n")

        graph = self.python_graph("generated", "mixed", flags=(EXTERNAL,))
        for target, has_source in (("generated", False), ("mixed", True)):
            with self.subTest(target=target):
                nodes = self.module_nodes(graph, target)
                copied = self.node(graph, f"{target}/generated.py")
                generated = f"$(B)/{PROJECT}/{target}/generated.py"
                pack = self.assert_pack_input(nodes, generated, "py/example/generated.py")
                self.assertIn(copied["uid"], pack["deps"])
                self.assertNotIn(f"$(S)/{PROJECT}/{target}/module.py", pack["inputs"])
                args = [arg for node in nodes for arg in command_args(node)]
                file_record = f"{FILE_RECORD}example/module.py={PROJECT}/{target}/module.py"
                self.assertEqual([arg for arg in args if arg.startswith(FILE_RECORD)], [file_record] if has_source else [])
                namespace = f"{PROJECT}/{target}=example."
                self.assertEqual(namespace_records(command_args(pack)), [namespace] if has_source else [])
                self.assert_resource_include(graph, target, has_source)

    def test_disabling_source_and_bytecode_keeps_namespace_resources(self):
        sources = {
            "normal": "NAMESPACE example module.py",
            "alias": "module.py=example.module",
            "test_alias": "module.py=__tests__.module",
        }
        for target, source in sources.items():
            self.write_extension(target, source)
            self.write(f"{target}/module.py", "VALUE = 42\n")

        for registration, flags in (("static", NO_PAYLOAD), ("legacy", (*NO_PAYLOAD, LEGACY))):
            graph = self.python_graph(*sources, flags=flags)
            for target in sources:
                with self.subTest(target=target, registration=registration):
                    nodes = self.module_nodes(graph, target)
                    self.assertFalse(any(
                        path.endswith((".pyres", ".yapyc3", ".yapyc3ar"))
                        for node in nodes
                        for path in node["outputs"]
                    ))
                    args = [arg for node in nodes for arg in command_args(node)]
                    self.assertFalse(any(arg.startswith(FILE_RECORD) for arg in args))
                    has_namespace = target == "normal"
                    self.assertEqual(namespace_records(args), [f"{PROJECT}/{target}=example."] if has_namespace else [])
                    self.assert_resource_include(graph, target, has_namespace)
