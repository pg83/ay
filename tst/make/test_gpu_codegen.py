import base64
import hashlib

from tst.make.arcmount import ArcMount
from tst.make.lib import MakeTest, PROJECT, plain_stderr, xfail_on_ay


GPU = "dict/mt/libs/nn/ynmt_backend/gpu"
CUTE = f"{GPU}/cute_dsl_kernels"
TOOL = f"$(B)/{CUTE}/build_tools/cute_dsl_codegen"
ENV_URI = "sbr:14222201505"
LINUX = "--target-platform=default-linux-x86_64"
CUTE_PLUGIN = "build/plugins/cute_dsl.py"
GPU_PLUGIN = "build/plugins/gpu_codegen.py"


def graph_path(path):
    return path.replace("$(SOURCE_ROOT)", "$(S)").replace("$(BUILD_ROOT)", "$(B)")


def resource_name(path):
    digest = base64.b32encode(hashlib.md5(path.encode()).digest()).decode().rstrip("=").lower()
    return f"GPU_CODEGEN_ENV_{digest}"


class GpuCodegenTest(MakeTest):
    def args_of(self, node):
        return [graph_path(arg) for arg in node["cmds"][0]["cmd_args"]]

    def gpu_actions(self, graph, directory):
        prefix = f"$(B)/{directory}/generated_cpp/"
        return [node for node in graph["graph"]
                if node.get("kv", {}).get("p") == "PR" and node["outputs"] and node["outputs"][0].startswith(prefix)]

    def environment_mount(self, graph, environment):
        name = resource_name(environment)
        pattern = f"{name}-{ENV_URI}"
        for resource in graph.get("conf", {}).get("resources", []):
            if resource.get("pattern") == pattern:
                self.assertEqual(resource["resource"], ENV_URI)
                return f"$({pattern})"
        mount = f"$(B)/resources/{name}"
        fetches = [node for node in graph["graph"] if mount in node["outputs"]]
        self.assertEqual(len(fetches), 1, mount)
        self.assertIn(ENV_URI, self.args_of(fetches[0]))
        return mount

    def assert_kernel(self, graph, directory, name, driver, environment, count, *, canonical=False):
        source = f"$(S)/{directory}"
        output = f"$(B)/{directory}/generated_cpp"
        private = f"{output}/_codegen"
        archive_paths = [f"{private}/{name}_shard_{i}_of_{count}.tar" for i in range(count)] if count > 1 else []
        actions = self.gpu_actions(graph, directory)
        self.assertEqual(len(actions), len(archive_paths) + 2, directory)
        by_output = {node["outputs"][0]: node for node in actions}
        generate = by_output[f"{private}/{name}.hpp"]
        publish = by_output[f"{output}/{name}.cpp"]
        binding = self.environment_mount(graph, environment)
        render = f"$(S)/{CUTE}/build_tools/cpp_generator/templates/cute_dsl.cpp.j2"
        guard = f"$(S)/{GPU}/codegen_tools/import_guard.py"
        for node in actions:
            self.assertEqual(node["kv"], {"p": "PR", "pc": "yellow", "show_out": "yes"})
            self.assertEqual(node["env"], node["cmds"][0]["env"])
        self.assertEqual(generate["outputs"], [f"{private}/{file}" for file in (
            f"{name}.hpp", f"{name}.cpp", f"{name}_kernels.o", "cute_dsl_runtime_static.a",
            f"{name}_stub.cpp", f"bindings/{name}.cpp", f"{name}_generated_sources.tar",
        )])
        self.assertEqual(publish["outputs"], [f"{output}/{file}" for file in (
            f"{name}.cpp", f"{name}_kernels.o", "cute_dsl_runtime_static.a", f"{name}.hpp",
            f"bindings/{name}.cpp", f"{name}_generated_sources.tar",
        )])
        for node in [generate, *(by_output[path] for path in archive_paths)]:
            command = node["cmds"][0]
            self.assertEqual(graph_path(command["cwd"]), source)
            self.assertTrue(command["env"]["LD"].endswith("/bin/ld.lld"))
            self.assertEqual(self.args_of(node)[:8], [TOOL, "generate", binding, source,
                f"$(S)/{CUTE}/build_tools/cpp_generator", driver, private, name])
            self.assertIn(TOOL, node["inputs"])
            self.assertIn(guard, node["inputs"])
        generate_args = self.args_of(generate)
        self.assertIn(render, generate["inputs"])
        if archive_paths:
            self.assertEqual(generate_args[8:11], ["--shard-count", str(count), "--shards"])
            self.assertEqual(generate_args[11:11 + count], archive_paths)
            for index, path in enumerate(archive_paths):
                shard = by_output[path]
                self.assertEqual(self.args_of(shard)[8:14], ["--shard-index", str(index), "--shard-count",
                                                          str(count), "--shard-archive", path])
                self.assertIn(path, generate["inputs"])
                self.assertIn(shard["uid"], generate["deps"])
                self.assertNotIn(render, shard["inputs"])
        else:
            self.assertNotIn("--shard-count", generate_args)
        self.assertIn(generate["uid"], publish["deps"])
        self.assertTrue(set(generate["outputs"]).issubset(publish["inputs"]))
        publish_prefix = [TOOL, "publish", private, output, name, "--source-root", "$(S)"]
        if canonical:
            publish_prefix += ["--canonical-dir", f"{source}/generated_cpp"]
            self.assertIn(f"{source}/generated_cpp/{name}.hpp", publish["inputs"])
            self.assertIn(f"{source}/generated_cpp/{name}_stub.cpp", publish["inputs"])
        self.assertEqual(self.args_of(publish), publish_prefix)
        compiled = [node for node in graph["graph"] if node.get("kv", {}).get("p") == "CC"
                    and any(path.startswith(f"$(B)/{directory}/_/generated_cpp/") for path in node["outputs"])]
        self.assertEqual([node["outputs"][0] for node in compiled], [f"$(B)/{directory}/_/generated_cpp/{name}.cpp.o"])
        self.assertIn(f"{output}/{name}.cpp", compiled[0]["inputs"])
        self.assertIn(publish["uid"], compiled[0]["deps"])
        archive = next(node for node in graph["graph"] if node.get("kv", {}).get("p") == "AR"
                       and compiled[0]["outputs"][0] in node["inputs"])
        for folder in (private, output):
            self.assertIn(f"{folder}/{name}_kernels.o", archive["inputs"])
            self.assertIn(f"{folder}/cute_dsl_runtime_static.a", archive["inputs"])
        return generate

    def test_default_shards_publish_and_export_environment_to_test(self):
        directory = f"{CUTE}/flashinfer_fp4"
        environment = f"{CUTE}/environments/torch_quack_cu13"
        self.write("ya.make", f"UNITTEST()\nSRCS(probe.cpp)\nPEERDIR({directory})\nEND()\n")
        self.write("probe.cpp", "int probe() { return 0; }\n")
        graph = self.graph(LINUX, "--dist", "-DAUTOCHECK=yes", "-t")
        self.assert_kernel(graph, directory, "TCuteFlashInferFp4GroupedGemm", "fp4_moe2cpp.py", environment, 32,
                           canonical=True)
        compiled = self.node(graph, "probe.cpp.o")
        self.assertIn("-I$(S)/contrib/libs/nvidia/cutlass/include", self.args_of(compiled))
        suite = self.node(graph, "test-results/unittest/meta.json")
        name = resource_name(environment)
        self.assertIn(f"{name}_RESOURCE_GLOBAL::{self.environment_mount(graph, environment)}", self.args_of(suite))

    def test_small_shards_collect_ordered_python_source_directories(self):
        env = f"{PROJECT}/environment"
        self.write("environment/ya.make", f"RESOURCES_LIBRARY()\nGPU_CODEGEN_ENVIRONMENT({ENV_URI})\nEND()\n")
        self.write("flags/ya.make", """\
LIBRARY()
CFLAGS(GLOBAL -DE2E_GPU_C_GLOBAL)
CXXFLAGS(GLOBAL -DE2E_GPU_CXX_GLOBAL)
END()
""")
        directory = f"{PROJECT}/kernel"
        self.write("ya.make", "RECURSE(kernel)\n")
        self.write("kernel/ya.make", f"""\
LIBRARY()
PEERDIR({PROJECT}/flags)
CFLAGS(-DE2E_GPU_C)
CXXFLAGS(-DE2E_GPU_CXX)
CUTE_DSL_KERNEL(driver.py TSmall {env} PY_DIRS {PROJECT}/shared {directory} SHARDS 2)
END()
""")
        for file in ("kernel/driver.py", "kernel/local/extra.py", "kernel/z_local.py", "shared/util.py",
                     "shared/subdir/excluded.py"):
            self.write(file, "")
        graph = self.graph(LINUX, "--dist")
        generate = self.assert_kernel(graph, directory, "TSmall", "driver.py", env, 2)
        args = self.args_of(generate)
        inputs = args[args.index("--source-inputs") + 1:args.index("--host-compiler")]
        self.assertEqual([file for file in inputs if file.startswith(f"$(S)/{PROJECT}/")],
                         [f"$(S)/{PROJECT}/{file}" for file in (
                             "kernel/driver.py", "kernel/local/extra.py", "kernel/z_local.py",
                             "shared/util.py", "kernel/driver.py", "kernel/z_local.py",
                         )])
        self.assertEqual(generate["inputs"].count(f"$(S)/{PROJECT}/kernel/driver.py"), 1)
        self.assertEqual([arg for arg in args if arg.startswith("-DE2E_GPU_")],
                         ["-DE2E_GPU_C", "-DE2E_GPU_C_GLOBAL", "-DE2E_GPU_CXX", "-DE2E_GPU_CXX_GLOBAL"])

    def test_single_disabled_and_stub(self):
        environment = f"{CUTE}/environments/torch_quack_cu13"
        self.write("ya.make", "RECURSE(single disabled stub)\n")
        for directory, name, count, setting in (("single", "TSingle", 1, ""),
                                               ("disabled", "TDisabled", 3, "SET(CUTE_DSL_NO_SHARDING yes)")):
            self.write(f"{directory}/driver.py", "")
            self.write(f"{directory}/ya.make", f"""\
LIBRARY()
{setting}
CUTE_DSL_KERNEL(driver.py {name} {environment} SHARDS {count})
END()
""")
        self.write("stub/ya.make", "LIBRARY()\nCUTE_DSL_KERNEL_STUB(TStub)\nEND()\n")
        self.write("stub/generated_cpp/TStub_stub.cpp", "int stub() { return 0; }\n")
        graph = self.graph(LINUX, "--dist")
        self.assert_kernel(graph, f"{PROJECT}/single", "TSingle", "driver.py", environment, 1)
        self.assert_kernel(graph, f"{PROJECT}/disabled", "TDisabled", "driver.py", environment, 1)
        self.assertEqual(self.gpu_actions(graph, f"{PROJECT}/stub"), [])
        self.assertIn("-I$(S)/contrib/libs/nvidia/cutlass/include",
                      self.args_of(self.node(graph, "stub/_/generated_cpp/TStub_stub.cpp.o")))

    def write_import_kernel(self, options=""):
        environment = f"{CUTE}/environments/torch_quack_cu13"
        self.write("driver.py", "")
        self.write("ya.make", f"LIBRARY()\nCUTE_DSL_KERNEL(driver.py TImported {environment}{options})\nEND()\n")
        return environment

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/cute_dsl.py, build/plugins/gpu_codegen.py at run time")
    def test_renamed_environment_resource_helper(self):
        environment = self.write_import_kernel(" SHARDS 1")
        for path in (CUTE_PLUGIN, GPU_PLUGIN):
            source = (self.root / path).read_text()
            self.assertIn("environment_resource_name", source)
            self.write_tree(path, source.replace("environment_resource_name", "resource_for_environment"))
        self.assert_kernel(self.graph(LINUX, "--dist"), PROJECT, "TImported", "driver.py", environment, 1)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/gpu_codegen.py at run time")
    def test_normpath_in_qualified_explicit_and_star_imports(self):
        environment = self.write_import_kernel(" SHARDS 1")
        source = (self.root / GPU_PLUGIN).read_text()
        self.assertIn("import posixpath\n", source)
        self.assertIn("posixpath.normpath(", source)

        imports = [("import posixpath", "posixpath.normpath"),
                   ("from posixpath import normpath", "normpath"), ("from posixpath import *", "normpath")]
        for statement, normpath in imports:
            with self.subTest(statement=statement):
                modified = source.replace("import posixpath\n", statement + "\n", 1)
                self.write_tree(GPU_PLUGIN, modified.replace("posixpath.normpath(", normpath + "(", 1))
                self.assert_kernel(self.graph(LINUX, "--dist"), PROJECT, "TImported", "driver.py", environment, 1)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/cute_dsl.py, build/plugins/gpu_codegen.py at run time")
    def test_gpu_callbacks_follow_discovered_modules(self):
        resource_module = "ay_e2e_gpu_environment"
        moved = f"build/plugins/{resource_module}.py"
        self.assertFalse((self.root / moved).exists())
        self.write_tree(moved, (self.root / GPU_PLUGIN).read_text())
        self.write_tree(GPU_PLUGIN, '"""The environment plugin moved."""\n')

        moved = "build/internal/plugins/ay_e2e_cute_kernel.py"
        self.assertFalse((self.root / moved).exists())
        source = (self.root / CUTE_PLUGIN).read_text()
        self.assertIn("from gpu_codegen import environment_resource_name", source)
        self.write_tree(moved, source.replace("from gpu_codegen import", f"from {resource_module} import"))
        self.write_tree(CUTE_PLUGIN, '"""The kernel plugin moved."""\n')
        environment = f"{PROJECT}/environment"
        self.write("environment/ya.make", f"RESOURCES_LIBRARY()\nGPU_CODEGEN_ENVIRONMENT({ENV_URI})\nEND()\n")
        self.write("driver.py", "")
        self.write("ya.make", f"LIBRARY()\nCUTE_DSL_KERNEL(driver.py TMoved {environment} SHARDS 2)\nEND()\n")
        self.assert_kernel(self.graph(LINUX, "--dist"), PROJECT, "TMoved", "driver.py", environment, 2)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/_cute_resource_helpers.py, build/plugins/cute_dsl.py at run time")
    def test_imported_aliases_follow_module_edits(self):
        environment = self.write_import_kernel()
        helpers = "build/internal/plugins/_cute_resource_helpers.py"
        source = (self.root / CUTE_PLUGIN).read_text()
        source = source.replace("from gpu_codegen import environment_resource_name", """\
import _cute_resource_helpers as helpers
from _cute_resource_helpers import kernel_environment as get_environment, unused
""").replace("environment_resource_name(unit, args[2])", "get_environment(unit, args[2])")
        self.write_tree(CUTE_PLUGIN, source.replace("count = 32 if shards is None",
                                                   "count = helpers.shard_count() if shards is None"))

        self.tree_index_compared = False
        mount = None
        if self.backend == "ay":
            mount = ArcMount(self.root, self.work)
            mount.commit(self.project)
            mount.edit(self.root, self.root / CUTE_PLUGIN)

        for count in (2, 3):
            self.write_tree(helpers, f"""\
from gpu_codegen import environment_resource_name

def unused():
    raise RuntimeError("unused helper")

def shard_count():
    return {count}

def kernel_environment(unit, path):
    return environment_resource_name(unit, path)
""")
            if mount is not None:
                mount.edit(self.root, self.root / helpers)
            plain = self.make(LINUX, "--dist")
            self.assert_kernel(self.read_graph(plain), PROJECT, "TImported", "driver.py", environment, count)
            if mount is None:
                continue

            for warm in (False, True):
                indexed = self.make(LINUX, "--dist", "--tree-index", str(self.work / "tree-index"),
                                    env={**mount.environment, "AY_TREE_READS": "1"})
                reads = indexed.stderr.splitlines()
                self.assertEqual(indexed.returncode, plain.returncode, indexed.stderr)
                self.assertEqual([line for line in reads if not line.startswith("tree:")], plain.stderr.splitlines())
                self.assertEqual(self.unordered_inputs(indexed.stdout), self.unordered_inputs(plain.stdout))
                self.assertEqual(f"tree: read {helpers}" in reads, not warm)
                self.assertEqual(f"tree: read {CUTE_PLUGIN}" in reads, count == 2 and not warm)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/plugins/cute_dsl.py at run time")
    def test_registered_callback_follows_plugin_root_precedence(self):
        environment = self.write_import_kernel()
        source = (self.root / CUTE_PLUGIN).read_text()
        default = "count = 32 if shards is None"
        self.assertIn(default, source)
        shadow = self.root / "build/internal/plugins/cute_dsl.py"
        self.assertFalse(shadow.exists())
        self.addCleanup(shadow.unlink, missing_ok=True)

        self.tree_index_compared = False
        mount = None
        if self.backend == "ay":
            self.write_tree(CUTE_PLUGIN, source)
            self.private_directory(shadow.parent.relative_to(self.root))
            mount = ArcMount(self.root, self.work)
            mount.commit(self.project)
            mount.edit(self.root, self.root / CUTE_PLUGIN)

        for state, count in (("absent", 32), ("added", 3), ("edited", 2), ("removed", 32)):
            if state in ("added", "edited"):
                shadow.write_text(source.replace(default, f"count = {count} if shards is None"))
                if mount is not None:
                    mount.edit(self.root, shadow)
            if state == "removed":
                shadow.unlink()
                if mount is not None:
                    mount.edit(self.root, shadow.parent)

            plain = self.make(LINUX, "--dist")
            with self.subTest(state=state, index="off"):
                self.assert_kernel(self.read_graph(plain), PROJECT, "TImported", "driver.py", environment, count)
            if mount is None:
                continue

            indexes = [("recording", "tree-index"), ("warm", "tree-index")]
            if state == "added":
                indexes.insert(0, ("cold", "cold-shadow-index"))
            for mode, index in indexes:
                with self.subTest(state=state, index=mode):
                    indexed = self.make(LINUX, "--dist", "--tree-index", str(self.work / index),
                                        env={**mount.environment, "AY_TREE_READS": "1"})
                    reads = indexed.stderr.splitlines()
                    self.assert_kernel(self.read_graph(indexed), PROJECT, "TImported", "driver.py", environment, count)
                    self.assertEqual([line for line in reads if not line.startswith("tree:")], plain.stderr.splitlines())
                    self.assertEqual(self.unordered_inputs(indexed.stdout), self.unordered_inputs(plain.stdout))
                    self.assertEqual(f"tree: read {CUTE_PLUGIN}" in reads, state == "absent" and mode != "warm")
                    shadow_read = f"tree: read {shadow.relative_to(self.root)}"
                    self.assertEqual(shadow_read in reads, state in ("added", "edited") and mode != "warm")

    def test_invalid_options_are_rejected_before_codegen(self):
        environment = f"{CUTE}/environments/torch_quack_cu13"
        self.write("ya.make", f"""\
LIBRARY()
SRCS(probe.cpp)
CUTE_DSL_KERNEL(SHARDS TInvalid {environment})
CUTE_DSL_KERNEL(driver.py TInvalid {environment} unexpected)
CUTE_DSL_KERNEL(driver.py TInvalid {environment} SHARDS 2 SHARDS 3)
CUTE_DSL_KERNEL(driver.py TInvalid {environment} SHARDS 0)
END()
""")
        self.write("probe.cpp", "int probe() { return 0; }\n")
        result = self.make(LINUX, "-k")
        for diagnostic in ("CUTE_DSL_KERNEL requires Driver ClassName Environment",
                           "Unexpected CUTE_DSL_KERNEL argument: unexpected", "Duplicate CUTE_DSL_KERNEL option: SHARDS",
                           "CUTE_DSL_KERNEL SHARDS requires exactly one positive integer"):
            self.assertIn(diagnostic, plain_stderr(result))
        self.assertEqual(self.gpu_actions(self.read_graph(result), PROJECT), [])

    def test_later_call_keeps_first_kernel_settings(self):
        environment = f"{CUTE}/environments/torch_quack_cu13"
        self.write("ya.make", f"""\
LIBRARY()
CUTE_DSL_KERNEL(first.py TFirst {environment} SHARDS 2)
CUTE_DSL_KERNEL(second.py TSecond {environment} SHARDS 3)
END()
""")
        self.write("first.py", "")
        self.write("second.py", "")
        result = self.make(LINUX, "--dist", "-k")
        self.assertIn(f"$B/{PROJECT}/generated_cpp/_codegen/cute_dsl_runtime_static.a was already added",
                      plain_stderr(result))
        self.assert_kernel(self.read_graph(result), PROJECT, "TFirst", "first.py", environment, 2)
