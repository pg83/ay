import ast
import json
import re

from tst.make.arcmount import ArcMount
from tst.make.lib import MakeTest, PROJECT, plain_stderr, xfail_on_ay


CONF = "build/internal/conf/project_specific/uservices.conf"
PLUGIN = "build/internal/plugins/uservices.py"
LINUX = "--target-platform=default-linux-x86_64"


class UsrvBuildActionsTest(MakeTest):
    def paths(self, *files):
        return [f"$(B)/{PROJECT}/{file}" for file in files]

    def library(self, body):
        self.write("ya.make", f"""\
LIBRARY()
NO_PLATFORM()
ADDINCL(${{ARCADIA_ROOT}}/{PROJECT} ${{ARCADIA_BUILD_ROOT}}/{PROJECT})
{body}
END()
""")

    def configure_callback(self, body, *, wrap=False):
        source = (self.root / PLUGIN).read_text()
        callback = next(node for node in ast.parse(source).body
                        if isinstance(node, ast.FunctionDef) and node.name == "_PROCESS_USRV_FILES")
        lines = source.splitlines(keepends=True)
        if wrap:
            original = lines[callback.lineno - 1:callback.end_lineno]
            lines += ["\n\n", original[0].replace("_PROCESS_USRV_FILES", "_original_usrv_callback"), *original[1:]]
        lines[callback.lineno - 1:callback.end_lineno] = [
            "def _PROCESS_USRV_FILES(unit: ymake.Unit, *args: str):\n", body,
        ]
        self.write_tree(PLUGIN, "".join(lines))

        if not wrap:
            conf = (self.root / CONF).read_text()
            self.write_tree(CONF, conf.replace('OUT="", OUT_NOAUTO=""', "OUT[], OUT_NOAUTO[]", 1))

    def assert_unpack(self, graph, archive, outputs, inputs):
        unpack = self.node(graph, outputs[0])
        self.assertEqual(unpack["kv"]["p"], "UT")
        self.assertEqual(unpack["outputs"], self.paths(*outputs))
        self.assertEqual(unpack["inputs"], inputs)
        args = [arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
                for arg in unpack["cmds"][0]["cmd_args"]]
        self.assertEqual(args[1:], ["--source", archive, "--target", f"$(B)/{PROJECT}", *unpack["outputs"]])
        return unpack

    def configure_mixed_batch(self, *, temporary=False, members=False):
        self.configure_callback("    unit.on_usrv_unpack_tar([args[1], 'OUT', *args[2:]])\n")
        if temporary:
            conf = (self.root / CONF).read_text()
            output = "${output:OUT} ${noauto;output:OUT_NOAUTO}"
            self.assertIn(output, conf)
            self.write_tree(CONF, conf.replace(output, "${noauto;output:OUT_NOAUTO} ${tmp:OUT}", 1))
        if members:
            core = "build/ymake.core.conf"
            conf = (self.root / core).read_text()
            library = "module LIBRARY: _LIBRARY {"
            self.assertIn(library, conf)
            self.write_tree(core, conf.replace(library, library + "\n    .EXTS=.a .o .member", 1))

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_partial_overlap_with_copy_leaves_outputs_for_later_run(self):
        self.configure_mixed_batch()
        self.library("""\
COPY_FILE(seed.in reserved.hpp)
USRV_BUILD(FROM rejected.tar recovered.cpp OUT_NOAUTO reserved.hpp)
RUN_PYTHON3(generate.py OUT recovered.cpp)
SRCS(consumer.cpp)
""")
        self.write("seed.in", "#pragma once\n")
        self.write("rejected.tar", "")
        self.write("generate.py", 'from pathlib import Path\nPath("recovered.cpp").write_text("int recovered;\\n")\n')
        self.write("consumer.cpp", '#include "reserved.hpp"\nint consume() { return 1; }\n')

        result = self.make(LINUX, "-k")
        duplicates = re.findall(r"\$B/[^\s]+ was already added in this project", plain_stderr(result))
        self.assertEqual(duplicates, [f"$B/{PROJECT}/reserved.hpp was already added in this project"])
        graph = self.read_graph(result)
        copied = self.node(graph, "reserved.hpp")
        self.assertEqual(copied["outputs"], self.paths("reserved.hpp"))
        self.assertIn(f"$(S)/{PROJECT}/seed.in", copied["inputs"])
        self.assertIn(copied["uid"], self.node(graph, "consumer.cpp.o")["deps"])
        recovered = self.node(graph, "recovered.cpp")
        self.assertEqual(recovered["outputs"], self.paths("recovered.cpp"))
        self.assertIn(f"$(S)/{PROJECT}/generate.py", recovered["inputs"])
        self.assertIn(recovered["uid"], self.node(graph, "recovered.cpp.o")["deps"])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_temporary_outputs_are_claimed_but_only_real_members_are_archived(self):
        self.configure_mixed_batch(temporary=True, members=True)
        self.library("""\
COPY_FILE(seed.in first.member)
USRV_BUILD(FROM batch.tar scratch.member OUT_NOAUTO z.member a.member)
USRV_BUILD(FROM single.tar OUT_NOAUTO lone.member)
COPY_FILE(seed.in scratch.member)
COPY_FILE(seed.in a.member)
COPY_FILE(a.member last.member)
""")
        self.write("seed.in", "member\n")
        self.write("batch.tar", "")
        self.write("single.tar", "")

        result = self.make(LINUX, "-k")
        duplicates = re.findall(r"\$B/([^\s]+) was already added in this project", plain_stderr(result))
        self.assertCountEqual(duplicates, [f"{PROJECT}/scratch.member", f"{PROJECT}/a.member"])
        graph = self.read_graph(result)
        batch_archive = f"$(S)/{PROJECT}/batch.tar"
        batch = self.assert_unpack(graph, batch_archive, ("z.member", "a.member", "scratch.member"), [batch_archive])
        single_archive = f"$(S)/{PROJECT}/single.tar"
        single = self.assert_unpack(graph, single_archive, ("lone.member",), [single_archive])
        copied = self.node(graph, "last.member")
        self.assertIn(self.paths("a.member")[0], copied["inputs"])
        self.assertIn(batch["uid"], copied["deps"])
        archive = self.node(graph, f"lib{PROJECT}.a")
        args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in archive["cmds"][0]["cmd_args"]]
        self.assertEqual(args[-5:], self.paths("first.member", "z.member", "a.member", "lone.member", "last.member"))
        self.assertIn(batch["uid"], archive["deps"])
        self.assertIn(single["uid"], archive["deps"])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_temporary_only_batch_leaves_outputs_for_later_copy(self):
        self.configure_mixed_batch(temporary=True)
        self.library("""\
USRV_BUILD(FROM rejected.tar recovered.cpp also_unused.hpp OUT_NOAUTO recovered.cpp)
COPY_FILE(seed.in recovered.cpp AUTO)
""")
        self.write("rejected.tar", "")
        self.write("seed.in", "int recovered;\n")

        result = self.make(LINUX, "-k")
        stderr = plain_stderr(result)
        self.assertIn("resulted in no outputs, can't add to graph", stderr)
        self.assertNotIn("was already added in this project", stderr)
        graph = self.read_graph(result)
        copied = self.node(graph, "recovered.cpp")
        self.assertEqual(copied["outputs"], self.paths("recovered.cpp"))
        self.assertIn(f"$(S)/{PROJECT}/seed.in", copied["inputs"])
        self.assertIn(copied["uid"], self.node(graph, "recovered.cpp.o")["deps"])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_submitted_batches_keep_archive_edges_and_induced_includes(self):
        self.configure_callback(f"""\
    dep_file, archive, *files = args
    with open(unit.resolve(unit.resolve_arc_path(dep_file))) as stream:
        deps = json.load(stream)
    boundary = files.index('OUT_NOAUTO')
    if unit.path().endswith('/{PROJECT}'):
        for mode, group in zip(('OUT', 'OUT_NOAUTO'), (files[:boundary], files[boundary + 1:])):
            if group:
                includes = dict.fromkeys(dep for name in group for dep in deps[name])
                unit.on_usrv_unpack_tar([archive, mode, *reversed(group), 'CPP_DEPS', *includes])
""")
        self.library("""\
RUN_PYTHON3(generate.py OUT_NOAUTO a-ticket.txt generated.tar)
USRV_BUILD(FROM generated.tar DEPS_FILE first.json item.cpp item.hpp OUT_NOAUTO quiet.cpp quiet.hpp)
USRV_BUILD(FROM generated.tar DEPS_FILE second.json extra.cpp extra.hpp)
USRV_BUILD(FROM other.tar DEPS_FILE other.json remote.cpp remote.hpp)
SRCS(consumer.cpp)
""")
        self.write("generate.py", "")
        self.write("other.tar", "")
        self.write("first.json", json.dumps({
            "item.cpp": ["item.hpp"], "item.hpp": ["only_item.h"],
            "quiet.cpp": ["quiet.hpp"], "quiet.hpp": ["only_quiet.h"],
        }))
        self.write("second.json", json.dumps({"extra.cpp": [], "extra.hpp": ["only_extra.h"]}))
        self.write("other.json", json.dumps({"remote.cpp": [], "remote.hpp": ["only_remote.h"]}))
        for name in ("item", "quiet", "extra", "remote"):
            self.write(f"only_{name}.h", "#pragma once\n")
        self.write("consumer.cpp", '#include "quiet.hpp"\nint consume() { return 1; }\n')

        graph = self.graph(LINUX)
        marker, archive = self.paths("a-ticket.txt", "generated.tar")
        generator = self.node(graph, "a-ticket.txt")
        for header, implementation, consumer in (("item.hpp", "item.cpp", "item.cpp"),
                                                  ("quiet.hpp", "quiet.cpp", "consumer.cpp"),
                                                  ("extra.hpp", "extra.cpp", "extra.cpp"),
                                                  ("remote.hpp", "remote.cpp", "remote.cpp")):
            with self.subTest(header=header):
                if header == "remote.hpp":
                    source = f"$(S)/{PROJECT}/other.tar"
                    unpack = self.assert_unpack(graph, source, (header, implementation), [source])
                else:
                    unpack = self.assert_unpack(graph, archive, (header, implementation), [marker, archive])
                    self.assertIn(generator["uid"], unpack["deps"])
                compiled = self.node(graph, consumer + ".o")
                self.assertIn(unpack["uid"], compiled["deps"])
                helper = f"$(S)/{PROJECT}/only_{header.removesuffix('.hpp')}.h"
                self.assertIn(helper, compiled["inputs"])

        self.assertFalse(any(self.paths("quiet.cpp.o")[0] in node["outputs"] for node in graph["graph"]))

    def test_default_callback_keeps_unbatched_outputs_separate(self):
        self.library("""\
USRV_BUILD(FROM plain.tar plain.cpp)
USRV_BUILD(FROM declared.tar DEPS_FILE deps.json second.cpp first.cpp)
""")
        self.write("plain.tar", "")
        self.write("declared.tar", "")
        self.write("deps.json", json.dumps({"first.cpp": [], "second.cpp": []}))

        graph = self.graph(LINUX)
        for output, tar in (("plain.cpp", "plain.tar"), ("first.cpp", "declared.tar"), ("second.cpp", "declared.tar")):
            with self.subTest(output=output):
                source = f"$(S)/{PROJECT}/{tar}"
                unpack = self.assert_unpack(graph, source, (output,), [source])
                self.assertIn(unpack["uid"], self.node(graph, output + ".o")["deps"])

    def test_document_headers_search_declared_include_roots(self):
        cases = {
            "none": (),
            "source": ("ARCADIA_ROOT",),
            "build": ("ARCADIA_BUILD_ROOT",),
            "both": ("ARCADIA_ROOT", "ARCADIA_BUILD_ROOT"),
        }
        self.write("ya.make", f"RECURSE({' '.join(cases)})\n")
        for directory, roots in cases.items():
            path = f"{PROJECT}/{directory}"
            includes = " ".join(f"${{{root}}}/{path}" for root in roots)
            self.write(f"{directory}/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
{f'ADDINCL({includes})' if roots else ''}
USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json output.cpp)
END()
""")
            self.write(f"{directory}/inputs.tar", "")
            self.write(f"{directory}/deps.json", '{"output.cpp": ["induced.h"]}')
            self.write(f"{directory}/induced.h", "#pragma once\n")

        graph = self.graph(LINUX, "-k")
        for directory, roots in cases.items():
            with self.subTest(directory=directory):
                compiled = self.node(graph, f"{directory}/output.cpp.o")
                header = f"$(S)/{PROJECT}/{directory}/induced.h"
                self.assertEqual(header in compiled["inputs"], "ARCADIA_ROOT" in roots)

    def test_document_headers_keep_root_order_and_generated_edges(self):
        cases = {
            "source_first": ("source build", "choice.h", "S", "src/choice.h"),
            "build_first": ("build source", "choice.h", "B", "out/choice.h"),
            "rooted_source": ("", "$S/{path}/src/choice.h", "S", "src/choice.h"),
            "rooted_build": ("", "$B/{path}/out/choice.h", "B", "out/choice.h"),
            "generated_sibling": ("source build", "sibling.h", "B", "sibling.h"),
        }
        self.write("ya.make", f"RECURSE({' '.join(cases)})\n")
        for directory, (order, operand, _, _) in cases.items():
            path = f"{PROJECT}/{directory}"
            roots = {"source": f"${{ARCADIA_ROOT}}/{path}/src", "build": f"${{ARCADIA_BUILD_ROOT}}/{path}/out"}
            includes = " ".join(roots[root] for root in order.split())
            self.write(f"{directory}/ya.make", f"""\
LIBRARY()
NO_PLATFORM()
{f'ADDINCL({includes})' if includes else ''}
COPY_FILE(seed.in out/choice.h)
COPY_FILE(seed.in sibling.h)
USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json output.cpp)
END()
""")
            self.write(f"{directory}/inputs.tar", "")
            self.write(f"{directory}/seed.in", "#pragma once\n")
            self.write(f"{directory}/src/choice.h", "#pragma once\n")
            self.write(f"{directory}/src/sibling.h", "#pragma once\n")
            self.write(f"{directory}/deps.json", json.dumps({"output.cpp": [operand.format(path=path)]}))

        graph = self.graph(LINUX, "-k")
        for directory, (_, _, root, header) in cases.items():
            with self.subTest(directory=directory):
                compiled = self.node(graph, f"{directory}/output.cpp.o")
                expected = f"$({root})/{PROJECT}/{directory}/{header}"
                self.assertEqual([p for p in compiled["inputs"] if p.endswith(("choice.h", "sibling.h"))], [expected])
                if root == "B":
                    self.assertIn(self.node(graph, f"{directory}/{header}")["uid"], compiled["deps"])

    def test_wrapped_callback_uses_helper_and_dependency_document_order(self):
        self.configure_callback("""\
    _original_usrv_callback(unit, *_ordered_arguments(unit, args))


def _ordered_arguments(unit, args):
    deps_file, archive, *_ = args
    with open(unit.resolve(unit.resolve_arc_path(deps_file))) as stream:
        first, second = json.load(stream)
    return deps_file, archive, second, 'OUT_NOAUTO', first
""", wrap=True)
        self.library("""\
USRV_BUILD(FROM wrapped.tar DEPS_FILE deps.json a_second.cpp z_first.hpp)
SRCS(consumer.cpp)
""")
        self.write("wrapped.tar", "")
        self.write("deps.json", '{"z_first.hpp": ["old.h"], "a_second.cpp": [], "z_first.hpp": ["latest.h"]}')
        self.write("latest.h", "#pragma once\n")
        self.write("old.h", "#pragma once\n")
        self.write("consumer.cpp", '#include "z_first.hpp"\nint consume() { return 1; }\n')

        graph = self.graph(LINUX)
        archive = f"$(S)/{PROJECT}/wrapped.tar"
        header = self.assert_unpack(graph, archive, ("z_first.hpp",), [archive])
        source = self.assert_unpack(graph, archive, ("a_second.cpp",), [archive])
        self.assertIn(source["uid"], self.node(graph, "a_second.cpp.o")["deps"])
        consumer = self.node(graph, "consumer.cpp.o")
        self.assertIn(header["uid"], consumer["deps"])
        self.assertIn(f"$(S)/{PROJECT}/latest.h", consumer["inputs"])
        self.assertNotIn(f"$(S)/{PROJECT}/old.h", consumer["inputs"])

    def assert_document_mutation(self, document, helpers):
        self.configure_callback(f"""\
    dep_file, archive, output, *_ = args
    path = unit.resolve(unit.resolve_arc_path(dep_file))
    with open(path) as stream:
        doc = json.load(stream)
    if len(_includes(doc)) != 1:
        ymake.report_configure_error('A previous callback changed the document')
        return
    _add_include(doc, output + '.h')
    with open(path) as stream:
        fresh = json.load(stream)
    if len(_includes(fresh)) != 1:
        ymake.report_configure_error('A previous read changed the document')
        return
    unit.on_usrv_unpack_tar([archive, 'OUT', output, 'CPP_DEPS', *_includes(doc)])


{helpers}
""")
        self.library("""\
USRV_BUILD(FROM first.tar DEPS_FILE deps.json first.cpp)
USRV_BUILD(FROM second.tar DEPS_FILE deps.json second.cpp)
""")
        self.write("deps.json", json.dumps(document))
        for header in ("base.h", "first.cpp.h", "second.cpp.h"):
            self.write(header, "#pragma once\n")
        for archive in ("first.tar", "second.tar"):
            self.write(archive, "")

        graph = self.graph(LINUX)
        for name, other in (("first", "second"), ("second", "first")):
            with self.subTest(output=name):
                archive = f"$(S)/{PROJECT}/{name}.tar"
                unpack = self.assert_unpack(graph, archive, (f"{name}.cpp",), [archive])
                compiled = self.node(graph, f"{name}.cpp.o")
                self.assertIn(unpack["uid"], compiled["deps"])
                self.assertIn(f"$(S)/{PROJECT}/base.h", compiled["inputs"])
                self.assertIn(f"$(S)/{PROJECT}/{name}.cpp.h", compiled["inputs"])
                self.assertNotIn(f"$(S)/{PROJECT}/{other}.cpp.h", compiled["inputs"])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_dependency_document_string_list_can_be_appended_through_an_alias(self):
        self.assert_document_mutation({"nested": {"includes": ["base.h"]}}, """\
def _includes(doc):
    return doc['nested']['includes']


def _add_include(doc, include):
    alias = doc['nested'].get('includes')
    alias.append(include)
""")

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_dependency_document_mixed_list_can_be_extended_through_an_alias(self):
        self.assert_document_mutation({"nested": [42, ["base.h"]]}, """\
def _includes(doc):
    return [include for group in doc['nested'][1:] for include in group]


def _add_include(doc, include):
    alias = doc.get('nested')
    alias.extend([[include]])
""")

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_dependency_document_setdefault_inserts_a_shared_value(self):
        self.assert_document_mutation({"nested": {}}, """\
def _includes(doc):
    return doc['nested'].get('includes', ('base.h',))


def _add_include(doc, include):
    alias = doc['nested']
    alias.setdefault('includes', ['base.h'])
    includes = alias.setdefault('includes', [])
    includes.append(include)
""")

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/_usrv_document_helpers.py, build/internal/plugins/uservices.py at run time")
    def test_imported_helper_can_mutate_the_callback_document(self):
        self.write_tree("build/internal/plugins/_usrv_document_helpers.py", """\
def includes(doc):
    return doc['nested']['includes']


def add_include(doc, *new_includes):
    nested = doc['nested']
    nested.pop('stale')
    nested.get('includes').extend(new_includes)
""")
        self.assert_document_mutation(
            {"nested": {"stale": ["stale.h"], "includes": ["base.h"]}},
            "from _usrv_document_helpers import add_include as _add_include, includes as _includes\n",
        )

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py, build/plugins/uservices.py at run time")
    def test_registered_callback_falls_back_to_the_public_plugin_root(self):
        internal = self.root / PLUGIN
        public = "build/plugins/uservices.py"
        self.assertFalse((self.root / public).exists())
        self.write_tree(public, internal.read_text())
        self.configure_callback("    unit.on_usrv_unpack_tar([args[1], 'OUT', args[2], 'CPP_DEPS', 'internal.h'])\n")
        self.library("USRV_BUILD(FROM files.tar DEPS_FILE deps.json generated.cpp)")
        self.write("files.tar", "")
        self.write("deps.json", '{"generated.cpp": ["public.h"]}')
        for header in ("internal.h", "public.h"):
            self.write(header, "#pragma once\n")

        for expected, absent in (("internal.h", "public.h"), ("public.h", "internal.h")):
            with self.subTest(header=expected):
                graph = self.graph(LINUX)
                archive = f"$(S)/{PROJECT}/files.tar"
                unpack = self.assert_unpack(graph, archive, ("generated.cpp",), [archive])
                compiled = self.node(graph, "generated.cpp.o")
                self.assertIn(unpack["uid"], compiled["deps"])
                self.assertIn(f"$(S)/{PROJECT}/{expected}", compiled["inputs"])
                self.assertNotIn(f"$(S)/{PROJECT}/{absent}", compiled["inputs"])
            if expected == "internal.h":
                internal.unlink()

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_discovered_callback_rename_updates_warm_index(self):
        source = (self.root / PLUGIN).read_text()
        self.write_tree(PLUGIN, '"""The callback lives in another module."""\n')
        first = self.root / "build/internal/plugins/ay_e2e_usrv.py"
        hidden = first.with_name("_ay_e2e_usrv.py")
        renamed = first.with_name("ay_e2e_renamed_usrv.py")
        for path in (first, hidden, renamed):
            self.assertFalse(path.exists())
            self.addCleanup(path.unlink, missing_ok=True)
        first.write_text(source)

        self.library("SRCS(anchor.cpp)\nUSRV_BUILD(FROM inputs.tar output.cpp)")
        self.write("anchor.cpp", "int anchor;\n")
        self.write("inputs.tar", "")
        self.tree_index_compared = False
        mount = None
        if self.backend == "ay":
            mount = ArcMount(self.root, self.work)
            mount.commit(self.project)
            mount.edit(self.root, self.root / PLUGIN)

        current = first
        for path, active in ((first, True), (hidden, False), (renamed, True)):
            if path != current:
                current.rename(path)
                current = path
            if mount is not None:
                mount.edit(self.root, path)
            with self.subTest(module=path.name):
                plain = self.make(LINUX, "-k")
                graph = self.read_graph(plain)
                if active:
                    self.assert_unpack(graph, f"$(S)/{PROJECT}/inputs.tar", ("output.cpp",),
                                       [f"$(S)/{PROJECT}/inputs.tar"])
                else:
                    self.assertFalse(any(self.paths("output.cpp")[0] in n["outputs"] for n in graph["graph"]))

                if mount is not None:
                    for warm in (False, True):
                        indexed = self.make(LINUX, "-k", "--tree-index", str(self.work / "tree-index"),
                                            env={**mount.environment, "AY_TREE_READS": "1"})
                        reads = indexed.stderr.splitlines()
                        self.assertEqual(indexed.returncode, plain.returncode, indexed.stderr)
                        self.assertEqual(self.unordered_inputs(indexed.stdout), self.unordered_inputs(plain.stdout))
                        self.assertEqual([line for line in reads if not line.startswith("tree:")], plain.stderr.splitlines())
                        self.assertEqual(f"tree: read {path.relative_to(self.root)}" in reads, path == first and not warm)

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_first_registration_wins_in_import_order(self):
        def callback(header):
            return f"""\
from ymake import macro as register, Unit as ConfigureUnit

@register
def _PROCESS_USRV_FILES(unit: ConfigureUnit, *args: str):
    unit.on_usrv_unpack_tar([args[1], 'OUT', args[2], 'CPP_DEPS', '{header}'])
"""

        self.write_tree("build/plugins/000_ay_e2e_import.py", "import _ay_e2e_callbacks as callbacks\n")
        self.write_tree("build/plugins/001_ay_e2e_duplicate.py", callback("later.h"))
        self.write_tree("build/plugins/_ay_e2e_callbacks.py", callback("public.h"))
        package = "build/internal/plugins/_ay_e2e_callbacks"
        self.write_tree(f"{package}/__init__.py", "from .registrations import _PROCESS_USRV_FILES as selected\n")
        self.write_tree(f"{package}/registrations.py", callback("internal.h"))
        self.write_tree(PLUGIN, callback("original.h"))
        self.library("USRV_BUILD(FROM inputs.tar output.cpp)")
        self.write("inputs.tar", "")
        for header in ("internal.h", "public.h", "later.h", "original.h"):
            self.write(header, "#pragma once\n")

        compiled = self.node(self.graph(LINUX), "output.cpp.o")
        headers = [path for path in compiled["inputs"] if path.startswith(f"$(S)/{PROJECT}/") and path.endswith(".h")]
        self.assertEqual(headers, [f"$(S)/{PROJECT}/internal.h"])

    def test_registration_keeps_function_after_rebinding_its_name(self):
        self.write_tree(PLUGIN, """\
from ymake import macro as register, Unit

@register
def _PROCESS_USRV_FILES(unit: Unit, *args: str):
    submit(unit, args[1], args[2])

def _PROCESS_USRV_FILES(unit, *args):
    pass

def submit(unit, archive, output):
    pass

def unpack(unit, archive, output):
    unit.on_usrv_unpack_tar([archive, 'OUT', output])

submit = unpack
""")
        self.library("USRV_BUILD(FROM inputs.tar output.cpp)")
        self.write("inputs.tar", "")
        self.assert_unpack(self.graph(LINUX), f"$(S)/{PROJECT}/inputs.tar", ("output.cpp",),
                           [f"$(S)/{PROJECT}/inputs.tar"])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_import_loads_the_registered_module_once(self):
        package = "build/internal/plugins/_ay_e2e_registration_package"
        self.write_tree("build/plugins/000_ay_e2e_import.py",
                        "import _ay_e2e_registration_package.registrations as registrations\n")
        self.write_tree(f"{package}/__init__.py", "from .registrations import record_header\n")
        self.write_tree(f"{package}/registrations.py", """\
import _ay_e2e_registration_package as package
from ymake import macro, Unit

headers = []

def record_header():
    headers.append('shared.h')

@macro
def _PROCESS_USRV_FILES(unit: Unit, *args: str):
    package.registrations.record_header()
    unit.on_usrv_unpack_tar([args[1], 'OUT', args[2], 'CPP_DEPS', *headers])
""")
        self.write_tree(PLUGIN, '"""The callback lives in a package."""\n')
        self.library("USRV_BUILD(FROM inputs.tar output.cpp)")
        self.write("inputs.tar", "")
        self.write("shared.h", "#pragma once\n")
        compiled = self.node(self.graph(LINUX), "output.cpp.o")
        self.assertIn(f"$(S)/{PROJECT}/shared.h", compiled["inputs"])

    def test_json_load_in_qualified_explicit_and_star_imports(self):
        source = (self.root / PLUGIN).read_text()
        self.assertIn("import json\n", source)
        self.assertIn("json.load(", source)
        self.library("USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json output.cpp)")
        self.write("inputs.tar", "")
        self.write("deps.json", '{"output.cpp": ["from_document.h"]}')
        self.write("from_document.h", "#pragma once\n")
        archive = f"$(S)/{PROJECT}/inputs.tar"

        imports = [("import json", "json.load"), ("from json import load", "load"), ("from json import *", "load")]
        for statement, load in imports:
            with self.subTest(statement=statement):
                modified = source.replace("import json\n", statement + "\n", 1)
                self.write_tree(PLUGIN, modified.replace("json.load(", load + "(", 1))
                graph = self.graph(LINUX)
                unpack = self.assert_unpack(graph, archive, ("output.cpp",), [archive])
                compiled = self.node(graph, "output.cpp.o")
                self.assertIn(unpack["uid"], compiled["deps"])
                self.assertIn(f"$(S)/{PROJECT}/from_document.h", compiled["inputs"])

    def assert_callback_reads_document(self, imports, condition):
        source = (self.root / PLUGIN).read_text()
        load = next(ast.get_source_segment(source, node) for node in ast.walk(ast.parse(source))
                    if isinstance(node, ast.Call) and ast.unparse(node.func) == "json.load")
        self.assertIn("import json\n", source)
        source = source.replace("import json\n", f"import json\n{imports}\n", 1)
        source = source.replace(load, f'{load} if ({condition}) else {{"output.cpp": []}}', 1)
        self.write_tree(PLUGIN, source)
        self.library("USRV_BUILD(FROM inputs.tar DEPS_FILE deps.json output.cpp)")
        self.write("inputs.tar", "")
        self.write("deps.json", '{"output.cpp": ["from_document.h"]}')
        self.write("from_document.h", "#pragma once\n")
        compiled = self.node(self.graph(LINUX), "output.cpp.o")
        self.assertIn(f"$(S)/{PROJECT}/from_document.h", compiled["inputs"])

    def test_posix_normpath_keeps_two_leading_slashes(self):
        self.assert_callback_reads_document(
            "from posixpath import normpath",
            "normpath('//mount/dir/../data') == '//mount/data' and normpath('//./..') == '//' and "
            "normpath(b'//mount/../data').decode() == '//data'",
        )

    def test_posix_normpath_collapses_dot_components_and_other_slashes(self):
        self.assert_callback_reads_document(
            "from posixpath import normpath",
            "normpath('/mount/dir/../data') == '/mount/data' and "
            "normpath('///mount//./dir/../data') == '/mount/data' and "
            "normpath('') == '.' and normpath('./dir/..') == '.' and normpath('.././data') == '../data'",
        )

    def test_regex_star_import_shadows_name_with_pattern_error_class(self):
        self.assert_callback_reads_document(
            "import re\nPatternError = 'missing'\nfrom re import *",
            "PatternError != 'missing' and PatternError == re.error and PatternError == error and PatternError != Match",
        )

    def test_stdlib_star_import_uses_embedded_python_exports(self):
        self.assert_callback_reads_document(
            "import base64\nimport posixpath\n"
            "z85encode = isdevdrive = 'missing'\ntemplate = 'kept'\n"
            "from base64 import *\nfrom posixpath import *\nfrom re import *",
            "z85encode != 'missing' and z85encode == base64.z85encode and "
            "isdevdrive != 'missing' and isdevdrive == posixpath.isdevdrive and "
            "template == 'kept' and sep == '/' and altsep is None and not supports_unicode_filenames",
        )

    def test_star_import_registers_callback_with_empty_all(self):
        source = (self.root / PLUGIN).read_text()
        self.write_tree("build/internal/plugins/_ay_e2e_private_callbacks.py", source + "\n__all__ = []\n")
        self.write_tree(PLUGIN, "from _ay_e2e_private_callbacks import *\n")
        self.library("USRV_BUILD(FROM inputs.tar output.cpp)")
        self.write("inputs.tar", "")
        archive = f"$(S)/{PROJECT}/inputs.tar"
        self.assert_unpack(self.graph(LINUX), archive, ("output.cpp",), [archive])

    def test_star_import_binds_public_aliases(self):
        self.write_tree("build/internal/plugins/_ay_e2e_public_aliases.py", """\
from ymake import *

register = macro
ConfigureUnit = Unit

def _submit(unit, archive, output):
    pass
""")
        self.write_tree(PLUGIN, """\
def _submit(unit, archive, output):
    unit.on_usrv_unpack_tar([archive, 'OUT', output])

from _ay_e2e_public_aliases import *

@register
def _PROCESS_USRV_FILES(unit: ConfigureUnit, *args: str):
    _submit(unit, args[1], args[2])
""")
        self.library("USRV_BUILD(FROM inputs.tar output.cpp)")
        self.write("inputs.tar", "")
        archive = f"$(S)/{PROJECT}/inputs.tar"
        self.assert_unpack(self.graph(LINUX), archive, ("output.cpp",), [archive])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_star_import_uses_package_all_in_order(self):
        package = "build/internal/plugins/_ay_e2e_exported_callbacks"
        self.write_tree(PLUGIN, "from _ay_e2e_exported_callbacks import *\n")
        self.write_tree(f"{package}/__init__.py", "__all__ = ['second', 'first']\n")
        self.write_tree(f"{package}/aliases.py", """\
from ymake import macro as _register, Unit as _ConfigureUnit

def submit(unit, archive, output, header):
    pass

__all__ = ('_register', '_ConfigureUnit')
""")
        for module in ("first", "second"):
            self.write_tree(f"{package}/{module}.py", f"""\
def submit(unit, archive, output, header):
    unit.on_usrv_unpack_tar([archive, 'OUT', output, 'CPP_DEPS', header])

from .aliases import *

@_register
def _PROCESS_USRV_FILES(unit: _ConfigureUnit, *args: str):
    submit(unit, args[1], args[2], '{module}.h')
""")
            self.write(f"{module}.h", "#pragma once\n")

        self.library("USRV_BUILD(FROM inputs.tar output.cpp)")
        self.write("inputs.tar", "")
        graph = self.graph(LINUX)
        archive = f"$(S)/{PROJECT}/inputs.tar"
        self.assert_unpack(graph, archive, ("output.cpp",), [archive])
        compiled = self.node(graph, "output.cpp.o")
        self.assertIn(f"$(S)/{PROJECT}/second.h", compiled["inputs"])
        self.assertNotIn(f"$(S)/{PROJECT}/first.h", compiled["inputs"])

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_shadowed_decorator_does_not_register_callback(self):
        self.write_tree(PLUGIN, """\
from ymake import macro as register, Unit

def register(fn):
    return fn

@register
def _PROCESS_USRV_FILES(unit: Unit, *args: str):
    unit.on_usrv_unpack_tar([args[1], 'OUT', args[2]])
""")
        self.library("SRCS(anchor.cpp)\nUSRV_BUILD(FROM inputs.tar inactive.cpp)")
        self.write("anchor.cpp", "int anchor;\n")
        self.write("inputs.tar", "")
        graph = self.graph(LINUX)
        self.node(graph, "anchor.cpp.o")
        self.assertFalse(any(self.paths("inactive.cpp")[0] in n["outputs"] for n in graph["graph"]))

    @xfail_on_ay("ay ports the upstream plugins to Go by hand and does not read build/internal/plugins/uservices.py at run time")
    def test_registered_signature_binds_typed_keyword_arguments(self):
        self.write_tree("build/internal/plugins/_ay_e2e_decorator.py", """\
import ymake as configure

register = configure.macro
ConfigureUnit = configure.Unit
""")
        self.write_tree(PLUGIN, """\
from _ay_e2e_decorator import register as callback, ConfigureUnit

@callback()
def _PROCESS_USRV_FILES(unit: ConfigureUnit, archive: str, output: str, *,
                        EXTRA: bool = False, HEADER: str = 'default.h', DEPS: tuple[str, ...] = ()) -> None:
    headers = [HEADER, *DEPS]
    if EXTRA:
        headers.append('flag.h')
    unit.on_usrv_unpack_tar([archive, 'OUT', output, 'CPP_DEPS', *headers])
""")
        conf = (self.root / CONF).read_text()
        self.write_tree(CONF, conf + "\nmacro USRV_SIGNATURE_PROBE(Args...) {\n    _PROCESS_USRV_FILES($Args)\n}\n")
        self.library("""\
USRV_SIGNATURE_PROBE(inputs.tar first.cpp)
USRV_SIGNATURE_PROBE(EXTRA inputs.tar HEADER custom.h second.cpp DEPS one.h DEPS two.h)
""")
        self.write("inputs.tar", "")
        for header in ("default.h", "custom.h", "flag.h", "one.h", "two.h"):
            self.write(header, "#pragma once\n")
        graph = self.graph(LINUX)
        for output, expected in (("first.cpp.o", ("default.h",)),
                                 ("second.cpp.o", ("custom.h", "flag.h", "one.h", "two.h"))):
            compiled = self.node(graph, output)
            headers = [path for path in compiled["inputs"] if path.startswith(f"$(S)/{PROJECT}/") and path.endswith(".h")]
            self.assertCountEqual(headers, [f"$(S)/{PROJECT}/{header}" for header in expected])
