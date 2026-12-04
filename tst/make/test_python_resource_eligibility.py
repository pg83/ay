from tst.make import test_python_resfs as resfs, test_python_resource_peers as resource_peers
from tst.make.lib import PROJECT


EXTERNAL = "ENABLE(EXTERNAL_PY_FILES)\n"
LEGACY = "-DPY3_RESFS_STATIC=no"
NO_PAYLOAD = ("-DPYBUILD_NO_PY=yes", "-DPYBUILD_NO_PYC=yes")
PAYLOAD_SUFFIXES = (".pyres", ".yapyc3", ".yapyc3ar")
FILE_RECORD = "resfs/src/resfs/file/py/"


def file_record(target, filename):
    return f"{FILE_RECORD}example/{filename}={PROJECT}/{target}/{filename}"


def namespace_records(args):
    return [
        arg.split("/", maxsplit=3)[-1]
        for arg in args
        if arg.startswith(("py/namespace/", "--kv=py/namespace/"))
    ]


class PythonResourceEligibilityTest(resfs.PythonResfsGraphTest):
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

    def registration_modes(self):
        has_static_packs = resource_peers.PythonResourcePeersTest.has_static_packs(self)
        if has_static_packs:
            yield True, ()
        yield False, (LEGACY,) if has_static_packs else ()

    def module_nodes(self, graph, target):
        prefix = f"$(B)/{PROJECT}/{target}/"
        return [node for node in graph["graph"] if any(path.startswith(prefix) for path in node["outputs"])]

    def assert_resource_include(self, graph, target, expected):
        args = resource_peers.command_args(self.node(graph, f"{target}/extension.cpp.py3.o"))
        self.assertIn("-I$(S)/contrib/libs/python/Include", args)
        self.assertEqual(resource_peers.RESOURCE_INCLUDE in args, expected, resource_peers.RESOURCE_INCLUDE)

    def assert_pack_input(self, nodes, source, destination):
        packs = [node for node in nodes if any(path.endswith(".pyres") for path in node["outputs"])]
        self.assertEqual(len(packs), 1)
        pack, = packs
        self.assertIn(source, pack["inputs"])
        self.assertIn(destination, resource_peers.command_args(pack))
        return pack

    def assert_legacy_payload(self, graph, nodes, target, filename, source):
        compiled = self.node(graph, f"{target}/{filename}.yapyc3")
        self.assertIn(source, compiled["inputs"])
        record = file_record(target, filename)
        resources = [node for node in nodes if record in resource_peers.command_args(node)]
        self.assertEqual(len(resources), 1, record)
        resource, = resources
        self.assertIn(file_record(target, f"{filename}.yapyc3"), resource_peers.command_args(resource))
        self.assertIn(source, resource["inputs"])
        self.assertIn(f"$(B)/{PROJECT}/{target}/{filename}.yapyc3", resource["inputs"])
        self.assertIn(compiled["uid"], resource["deps"])
        self.assertFalse(any(path.endswith(".pyres") for node in nodes for path in node["outputs"]))
        return resource, compiled

    def test_external_registration_respects_extended_search(self):
        self.write_extension("normal", "NAMESPACE example module.py", EXTERNAL)
        self.write_extension("suppressed", "NAMESPACE example module.py", EXTERNAL + "NO_EXTENDED_SOURCE_SEARCH()\n")
        for target in ("normal", "suppressed"):
            self.write(f"{target}/module.py", "VALUE = 42\n")

        for static, flags in self.registration_modes():
            graph = self.python_graph("normal", "suppressed", flags=flags)
            with self.subTest(target="normal", static=static):
                nodes = self.module_nodes(graph, "normal")
                args = [arg for node in nodes for arg in resource_peers.command_args(node)]
                self.assertEqual([arg for arg in args if arg.startswith(FILE_RECORD)], [file_record("normal", "module.py")])
                self.assertEqual(namespace_records(args), [f"{PROJECT}/normal=example."])
                self.assertFalse(any(path.endswith(PAYLOAD_SUFFIXES) for node in nodes for path in node["outputs"]))
                self.assertFalse(any(f"$(S)/{PROJECT}/normal/module.py" in node["inputs"] for node in nodes))
                self.assert_resource_include(graph, "normal", True)

            with self.subTest(target="suppressed", static=static):
                nodes = self.module_nodes(graph, "suppressed")
                args = [arg for node in nodes for arg in resource_peers.command_args(node)]
                self.assertEqual(namespace_records(args), [])
                source = f"$(S)/{PROJECT}/suppressed/module.py"
                if static:
                    self.assertFalse(any(arg.startswith(FILE_RECORD) for arg in args))
                    self.assert_pack_input(nodes, source, "py/example/module.py")
                else:
                    self.assert_legacy_payload(graph, nodes, "suppressed", "module.py", source)
                self.assert_resource_include(graph, "suppressed", not static)

    def test_external_registration_distinguishes_generated_sources(self):
        copy = EXTERNAL + "COPY_FILE(template.py generated.py)\n"
        self.write_extension("generated", "NAMESPACE example generated.py", copy)
        self.write_extension("mixed", "NAMESPACE example module.py generated.py", copy)
        self.write("mixed/module.py", "VALUE = 42\n")
        for target in ("generated", "mixed"):
            self.write(f"{target}/template.py", "VALUE = 17\n")

        for static, flags in self.registration_modes():
            graph = self.python_graph("generated", "mixed", flags=flags)
            for target, has_source in (("generated", False), ("mixed", True)):
                with self.subTest(target=target, static=static):
                    nodes = self.module_nodes(graph, target)
                    copied = self.node(graph, f"{target}/generated.py")
                    generated = f"$(B)/{PROJECT}/{target}/generated.py"
                    records = [file_record(target, "module.py")] if has_source else []
                    if static:
                        module = f"{PROJECT}/{target}"
                        path = f"{module}/generated.py"
                        items = [(path + "-", "py/example/generated.py", "generated.py")]
                        pack_records = [self.namespace_record(module, "example.")] if has_source else []
                        payload = self.assert_pack_input(nodes, generated, "py/example/generated.py")
                        self.assert_pack(payload, self.pack_path([], items, pack_records, module),
                                         [], items, [generated], [path], pack_records)
                    else:
                        payload, compiled = self.assert_legacy_payload(graph, nodes, target, "generated.py", generated)
                        self.assertIn("generated.py-", self.command_args(compiled))
                        self.assertIn(copied["uid"], compiled["deps"])
                        records.extend(file_record(target, name) for name in ("generated.py", "generated.py.yapyc3"))
                    self.assertIn(copied["uid"], payload["deps"])
                    self.assertNotIn(f"$(S)/{PROJECT}/{target}/module.py", payload["inputs"])
                    args = [arg for node in nodes for arg in resource_peers.command_args(node)]
                    self.assertCountEqual([arg for arg in args if arg.startswith(FILE_RECORD)], records)
                    namespaces = [f"{PROJECT}/{target}=example."] if has_source else []
                    self.assertEqual(namespace_records(args), namespaces)
                    self.assertEqual(namespace_records(resource_peers.command_args(payload)), namespaces if static else [])
                    self.assert_resource_include(graph, target, has_source or not static)

    def test_disabling_source_and_bytecode_keeps_namespace_resources(self):
        sources = {
            "normal": "NAMESPACE example module.py",
            "alias": "module.py=example.module",
            "test_alias": "module.py=__tests__.module",
        }
        for target, source in sources.items():
            self.write_extension(target, source)
            self.write(f"{target}/module.py", "VALUE = 42\n")

        for static, flags in self.registration_modes():
            graph = self.python_graph(*sources, flags=(*NO_PAYLOAD, *flags))
            for target in sources:
                with self.subTest(target=target, static=static):
                    nodes = self.module_nodes(graph, target)
                    self.assertFalse(any(
                        path.endswith(PAYLOAD_SUFFIXES)
                        for node in nodes
                        for path in node["outputs"]
                    ))
                    args = [arg for node in nodes for arg in resource_peers.command_args(node)]
                    self.assertFalse(any(arg.startswith(FILE_RECORD) for arg in args))
                    has_namespace = target == "normal"
                    self.assertEqual(namespace_records(args), [f"{PROJECT}/{target}=example."] if has_namespace else [])
                    self.assert_resource_include(graph, target, has_namespace)
