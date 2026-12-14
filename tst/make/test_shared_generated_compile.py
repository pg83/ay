from tst.make.lib import MakeTest, PROJECT, xfail_on_ay


# TDirParser (devtools/ymake/makefile_loader.cpp) reads the makefile of a multimodule for every
# submodule its tags allow, and a submodule the walk does not reach owns the outputs it shares when
# it comes later in the order. ay configures only the submodules the walk reaches: configuring the
# others costs a tenth of the work and memory of a large graph and changes none on Arcadia.
UNREACHED_SUBMODULES = "ay does not configure the submodules of a multimodule that the walk does not reach"


class SharedGeneratedCompileTest(MakeTest):
    def proto_peers(self):
        for variant in ("native", "other"):
            directory = f"{variant}_peer"
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
SRCS(peer.proto)
ADDINCL(GLOBAL ${{ARCADIA_ROOT}}/{PROJECT}/{directory}/include)
CFLAGS(GLOBAL -D{variant.upper()}_PEER)
END()
""")
            self.write(f"{directory}/peer.proto", 'syntax = "proto3"; message Peer {}\n')
            self.write(f"{directory}/include/peer.h", "#pragma once\n")

    def copy_sources(self, directory, tags, other_guard, settings="", other_only_source="other.tmpl"):
        self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
{tags}
{settings}
COPY_FILE(shared.tmpl shared.cpp AUTO)
COPY_FILE(explicit.tmpl explicit.cpp)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto handwritten.cpp explicit.cpp)
    COPY_FILE(native.tmpl native.cpp AUTO)
    PEERDIR({PROJECT}/native_peer)
    ADDINCL(${{ARCADIA_ROOT}}/{PROJECT}/{directory}/native_include)
    CFLAGS(-DNATIVE_LOCAL)
    CFLAGS(GLOBAL -DNATIVE_GLOBAL)
    CLANG_WARNINGS(-Wimplicit-fallthrough)
ENDIF()
IF ({other_guard})
    COPY_FILE({other_only_source} other.cpp AUTO)
    PEERDIR({PROJECT}/other_peer)
    ADDINCL(${{ARCADIA_ROOT}}/{PROJECT}/{directory}/other_include)
    CFLAGS(-DOTHER_LOCAL)
    CFLAGS(GLOBAL -DOTHER_GLOBAL)
    CLANG_WARNINGS(-Wcomma)
ENDIF()
END()
""")
        self.write(f"{directory}/answer.proto", 'syntax = "proto3"; message Answer {}\n')
        self.write(f"{directory}/handwritten.cpp", "int handwritten() { return 1; }\n")
        for source in ("shared", "native", "explicit", "other"):
            self.write(f"{directory}/{source}.tmpl", f"int {source}() {{ return 1; }}\n")
        for variant in ("native", "other"):
            self.write(f"{directory}/{variant}_include/local.h", "#pragma once\n")

    def assert_scope(self, graph, directory, output, other_owner):
        markers = {
            "-DNATIVE_LOCAL", "-DNATIVE_GLOBAL", "-DNATIVE_PEER", "-Wimplicit-fallthrough",
            "-DOTHER_LOCAL", "-DOTHER_GLOBAL", "-DOTHER_PEER", "-Wcomma",
        }
        node = self.node(graph, f"{directory}/{output}")
        args = [arg.replace("$(SOURCE_ROOT)", "$(S)") for cmd in node["cmds"] for arg in cmd["cmd_args"]]
        local = ["-Wcomma", "-DOTHER_LOCAL"] if other_owner else ["-Wimplicit-fallthrough", "-DNATIVE_LOCAL"]
        self.assertEqual([arg for arg in args if arg in markers], [*local, "-DNATIVE_PEER", "-DNATIVE_GLOBAL"], output)
        paths = (f"{directory}/native_include", "native_peer/include", f"{directory}/other_include", "other_peer/include")
        includes = [f"-I$(S)/{PROJECT}/{path}" for path in paths]
        self.assertEqual([arg for arg in args if arg in includes], includes[:2], output)
        return node

    def assert_copy_scope(self, graph, directory, other_owner):
        compiled = self.assert_scope(graph, directory, "shared.cpp.o", other_owner)
        copied = self.node(graph, f"{directory}/shared.cpp")
        self.assertIn(f"$(S)/{PROJECT}/{directory}/shared.tmpl", copied["inputs"])
        self.assertIn(copied["uid"], compiled["deps"])
        for output in ("native.cpp.o", "explicit.cpp.o", "handwritten.cpp.o", "answer.pb.cc.o"):
            self.assert_scope(graph, directory, output, False)
        other = f"$(B)/{PROJECT}/{directory}/other.cpp"
        self.assertFalse(any(other in node["outputs"] or other + ".o" in node["outputs"] for node in graph["graph"]))

    def test_shared_copy_from_enabled_variant_with_start_target_disabled(self):
        self.proto_peers()
        tags = "ONLY_TAGS(CPP_PROTO CPP_COW_PROTO)"
        guard = "MODULE_TAG == CPP_COW_PROTO"
        self.copy_sources("enabled", tags, guard)
        self.copy_sources("wrappers_disabled", tags, guard, "SET(DISABLE_APPHOST_COW_PROTO_GEN yes)")
        self.write("ya.make", "RECURSE(enabled wrappers_disabled)\n")
        graph = self.graph()
        for directory in ("enabled", "wrappers_disabled"):
            with self.subTest(directory=directory):
                self.assert_copy_scope(graph, directory, True)

    def test_excluded_variant_does_not_contribute_its_commands(self):
        self.proto_peers()
        tags = "ONLY_TAGS(CPP_PROTO CPP_COW_PROTO)\nEXCLUDE_TAGS(CPP_COW_PROTO)"
        self.copy_sources("excluded", tags, "MODULE_TAG == CPP_COW_PROTO", other_only_source="absent/missing.tmpl")
        self.write("ya.make", "RECURSE(excluded)\n")
        self.assert_copy_scope(self.graph(), "excluded", False)

    def test_rejected_action_does_not_own_the_shared_compile(self):
        self.write("ya.make", """\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO CPP_COW_PROTO)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto)
    COPY_FILE(source.tmpl shared.cpp AUTO)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == CPP_COW_PROTO)
    COPY_FILE(stamp.txt stamp.out)
    RUN_PYTHON3(generate.py OUT shared.cpp stamp.out)
    CFLAGS(-DCOW_OWNER)
ENDIF()
END()
""")
        self.write("answer.proto", 'syntax = "proto3"; message Answer {}\n')
        self.write("source.tmpl", "int answer() { return 42; }\n")
        self.write("stamp.txt", "stamp\n")
        self.write("generate.py", "raise AssertionError('the conflicting action must be skipped')\n")
        graph = self.graph("-k", "--ignore-nodes-exit-code")
        source = self.node(graph, "shared.cpp")
        compiled = self.node(graph, "shared.cpp.o")
        self.assertIn(source["uid"], compiled["deps"])
        owners = [arg for cmd in compiled["cmds"] for arg in cmd["cmd_args"]
                  if arg in {"-DNATIVE_OWNER", "-DCOW_OWNER"}]
        self.assertEqual(owners, ["-DNATIVE_OWNER"])

    def test_shared_compile_uses_the_declaring_variant_wrapper_and_hidden_input(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        content = (self.root / config).read_text()
        self.write_tree(config, content + f"""
E2E_CC_WRAPPER=$E2E_WRAP_OWNER($E2E_STAMP)
macro E2E_WRAP_OWNER(Stamp) {{
    .CMD=${{tool:"{PROJECT}/wrapper"}} ${{hide;input:Stamp}} --
}}
""")
        self.write("ya.make", rf"""PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO CPP_COW_PROTO)
COPY_FILE(source.tmpl shared.cpp AUTO)
COPY_FILE(stamp.txt wrapper.stamp)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto handwritten.cpp)
ENDIF()
IF (MODULE_TAG == CPP_COW_PROTO)
    SET(E2E_STAMP wrapper.stamp)
    SET(_C_CPP_WRAPPER \$E2E_CC_WRAPPER)
ENDIF()
END()
""")
        self.write("answer.proto", 'syntax = "proto3"; message Answer {}\n')
        self.write("handwritten.cpp", "int handwritten;\n")
        self.write("source.tmpl", "int shared;\n")
        self.write("stamp.txt", "wrapper stamp\n")
        self.write("wrapper/ya.make", "PROGRAM(wrap)\nSRCS(main.cpp)\nEND()\n")
        self.write("wrapper/main.cpp", "int main() { return 0; }\n")
        graph = self.graph()

        obj = self.node(graph, "shared.cpp.o")
        stamp = self.node(graph, "wrapper.stamp")
        tool = self.node(graph, "wrapper/wrap")
        command, = obj["cmds"]
        argv = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
        self.assertEqual(argv[:2], [tool["outputs"][0], "--"])
        self.assertNotIn(stamp["outputs"][0], argv)
        for producer in (stamp, tool, self.node(graph, "shared.cpp")):
            self.assertIn(producer["outputs"][0], obj["inputs"])
            self.assertIn(producer["uid"], obj["deps"])
        handwritten = self.node(graph, "handwritten.cpp.o")
        self.assertNotIn(stamp["outputs"][0], handwritten["inputs"])
        self.assertNotIn(tool["uid"], handwritten["deps"])

    def test_platform_exclusion_overrides_the_makefile_tags(self):
        self.proto_peers()
        self.copy_sources(
            "excluded", "ONLY_TAGS(CPP_PROTO CPP_COW_PROTO)", "MODULE_TAG == CPP_COW_PROTO",
            other_only_source="absent/missing.tmpl",
        )
        self.write("ya.make", "RECURSE(excluded)\n")
        self.assert_copy_scope(self.graph("-DEXCLUDE_SUBMODULES=CPP_COW_PROTO"), "excluded", False)

    def test_native_copy_scope_with_only_cpp_proto(self):
        self.proto_peers()
        self.copy_sources("native_only", "ONLY_TAGS(CPP_PROTO)", "MODULE_TAG == CPP_COW_PROTO")
        self.write("ya.make", "RECURSE(native_only)\n")
        self.assert_copy_scope(self.graph(), "native_only", False)

    @xfail_on_ay(UNREACHED_SUBMODULES)
    def test_configured_tag_order_and_opt_in_control_shared_compilation(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        content = (self.root / config).read_text()
        self.write_tree(config, content + """\

multimodule PROTO_LIBRARY {
    module AAA_SHARED_CPP: _CPP_PROTO {
        .ALIASES=SRCS=_APPHOST_COW_PROTO_SRCS
        SET(MODULE_LANG)
        MODULE_SUFFIX=.earlier$_CPP_PROTO_MODULE_SUFFIX
        DISABLE(START_TARGET)
    }
    module ZZZ_SHARED_CPP: _CPP_PROTO {
        .INCLUDE_TAG=no
        .ALIASES=SRCS=_APPHOST_COW_PROTO_SRCS
        SET(MODULE_LANG)
        MODULE_SUFFIX=.later$_CPP_PROTO_MODULE_SUFFIX
        DISABLE(START_TARGET)
    }
    module ZZZ_SEPARATE_CPP: _CPP_PROTO {
        .ALIASES=SRCS=_APPHOST_COW_PROTO_SRCS
        SET(MODULE_LANG)
        MODULE_SUFFIX=.separate$_CPP_PROTO_MODULE_SUFFIX
        OBJ_SUF=.separate
        DISABLE(START_TARGET)
    }
}
""")
        self.proto_peers()
        self.copy_sources("earlier", "ONLY_TAGS(AAA_SHARED_CPP CPP_PROTO)", "MODULE_TAG == AAA_SHARED_CPP")
        self.copy_sources("opted_in", "ONLY_TAGS(CPP_PROTO)\nINCLUDE_TAGS(ZZZ_SHARED_CPP)", "MODULE_TAG == ZZZ_SHARED_CPP")
        self.copy_sources("separate", "ONLY_TAGS(CPP_PROTO ZZZ_SEPARATE_CPP)", "MODULE_TAG == ZZZ_SEPARATE_CPP")
        self.copy_sources(
            "default", "EXCLUDE_TAGS(AAA_SHARED_CPP CPP_COW_PROTO DESC_PROTO GO_PROTO JAVA_PROTO PY_PROTO PY3_PROTO ZZZ_SEPARATE_CPP)",
            "MODULE_TAG == ZZZ_SHARED_CPP", other_only_source="absent/missing.tmpl",
        )
        self.write("ya.make", "RECURSE(earlier opted_in separate default)\n")
        graph = self.graph()
        for directory, other_owner in (("earlier", False), ("opted_in", True), ("separate", False), ("default", False)):
            with self.subTest(directory=directory):
                self.assert_copy_scope(graph, directory, other_owner)

    def test_other_language_variants_can_submit_a_shared_native_object(self):
        cases = {"go": "GO_PROTO", "java": "JAVA_PROTO", "descriptor": "DESC_PROTO"}
        self.write("ya.make", "RECURSE(" + " ".join(cases) + ")\n")
        for directory, tag in cases.items():
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO {tag})
SRCS(answer.proto)
COPY_FILE(source.tmpl shared.cpp AUTO)
IF (MODULE_TAG == CPP_PROTO)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == {tag})
    CFLAGS(-DOTHER_OWNER=${{MODULE_TAG}})
ENDIF()
END()
""")
            self.write(f"{directory}/answer.proto", 'syntax = "proto3"; message Answer {}\n')
            self.write(f"{directory}/source.tmpl", "int answer() { return 1; }\n")

        graph = self.graph()
        for directory, tag in cases.items():
            with self.subTest(tag=tag):
                for output, expected in (("shared.cpp.o", f"-DOTHER_OWNER={tag}"), ("answer.pb.cc.o", "-DNATIVE_OWNER")):
                    node = self.node(graph, f"{directory}/{output}")
                    flags = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"] if arg.startswith(("-DNATIVE_OWNER", "-DOTHER_OWNER"))]
                    self.assertEqual(flags, [expected], output)

    def test_other_language_variant_can_name_a_generated_native_source(self):
        self.explicit_generated_native_source("")
        self.assert_explicit_generated_native_source(self.graph(), "")

    def test_go_event_registration_keeps_the_native_compile_in_cpp_scope(self):
        self.write("ya.make", """\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO GO_PROTO)
SRCS(answer.ev)
IF (MODULE_TAG == CPP_PROTO)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == GO_PROTO)
    CFLAGS(-DOTHER_OWNER)
ENDIF()
END()
""")
        self.write("answer.ev", 'syntax = "proto2"; message Answer { optional int32 value = 1; }\n')
        graph = self.graph()
        generated = self.node(graph, "answer.ev.pb.cc")
        compiled = self.node(graph, "answer.ev.pb.cc.o")
        self.assertIn(generated["uid"], compiled["deps"])
        flags = [arg for cmd in compiled["cmds"] for arg in cmd["cmd_args"]
                 if arg in {"-DNATIVE_OWNER", "-DOTHER_OWNER"}]
        self.assertEqual(flags, ["-DNATIVE_OWNER"])

    @xfail_on_ay(UNREACHED_SUBMODULES)
    def test_other_language_variant_can_name_a_generated_native_source_of_a_peer(self):
        self.explicit_generated_native_source("proto/")
        self.write("ya.make", f"PROGRAM()\nPEERDIR({PROJECT}/proto)\nSRCS(main.cpp)\nEND()\n")
        self.write("main.cpp", "int main() { return 0; }\n")
        self.assert_explicit_generated_native_source(self.graph(), "proto/")

    def test_inherited_srcs_alias_can_submit_a_registered_source_through_a_specialization(self):
        config = "build/conf/proto.conf"
        prefix, descriptor = (self.root / config).read_text().split("module _DESC_PROTO:", 1)
        old_alias = ".ALIASES=SRCS=_SRCS_NO_GLOBAL"
        self.assertIn(old_alias, descriptor)
        self.write_tree(config, prefix + "module _DESC_PROTO:" + descriptor.replace(
            old_alias, ".ALIASES=SRCS=_FORWARD_SCHEMA_SOURCES", 1,
        ) + """

CLAIM_GENERATED_SOURCE=no

macro _FORWARD_SCHEMA_SOURCES(GLOBAL[], Files...) {
    SRCS($GLOBAL $Files)
    _SELECT_SHARED_SOURCE($CLAIM_GENERATED_SOURCE $Files)
}

macro _SELECT_SHARED_SOURCE(Enabled, Files...) {
}

macro _SELECT_SHARED_SOURCE("no", Files...) {
    SET(_SHARED_SOURCE_SKIPPED yes)
}

macro _SELECT_SHARED_SOURCE("yes", Files...) {
    _REGISTER_SHARED_SOURCE(${suf=.pb.cc;noext:Files})
}

macro _REGISTER_SHARED_SOURCE(Files...) {
    SRCS(${pre=${ARCADIA_BUILD_ROOT}/${MODDIR}/:Files})
}
""")
        self.write("ya.make", "RECURSE(claim ignore)\n")
        for directory, enabled in (("claim", "yes"), ("ignore", "no")):
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO DESC_PROTO)
SET(CLAIM_GENERATED_SOURCE {enabled})
IF (OS_LINUX)
    IF (MODULE_TAG == CPP_PROTO)
        CFLAGS(-DNATIVE_OWNER)
    ELSEIF (MODULE_TAG == DESC_PROTO)
        CFLAGS(-DOTHER_OWNER)
    ENDIF()
    SRCS(answer.proto)
ENDIF()
END()
""")
            self.write(f"{directory}/answer.proto", 'syntax = "proto3"; message Answer {}\n')

        graph = self.graph()
        for directory, owner in (("claim", "-DOTHER_OWNER"), ("ignore", "-DNATIVE_OWNER")):
            with self.subTest(directory=directory):
                self.assert_explicit_generated_native_source(graph, f"{directory}/", owner=owner)

    def test_selected_extension_command_can_submit_a_registered_source_in_another_variant(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        self.write_tree(config, (self.root / config).read_text() + """

macro _COPY_SCHEMA_FOR_COMPILATION(File) {
    .CMD=$COPY_CMD ${input=TEXT:File} ${norel;output;suf=.pb.cc;nopath;noext:File} ${hide;kv:"p CP"} ${hide;kv:"pc light-cyan"}
}

_COPY_SCHEMA_FOR_COMPILATION_CMD=$_COPY_SCHEMA_FOR_COMPILATION($SRC)
""")
        self.write("ya.make", "RECURSE(copy descriptor)\n")
        for directory in ("copy", "descriptor"):
            command = "    SET(_PROTO_CMDLINE $_COPY_SCHEMA_FOR_COMPILATION_CMD)" if directory == "copy" else ""
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO DESC_PROTO)
SRCS(answer.proto)
IF (MODULE_TAG == CPP_PROTO)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == DESC_PROTO)
    CFLAGS(-DOTHER_OWNER)
{command}
ENDIF()
END()
""")
            self.write(f"{directory}/answer.proto", 'syntax = "proto3"; message Answer {}\n')

        graph = self.graph()
        for directory, owner in (("copy", "-DOTHER_OWNER"), ("descriptor", "-DNATIVE_OWNER")):
            with self.subTest(directory=directory):
                self.assert_explicit_generated_native_source(graph, f"{directory}/", owner=owner)

    @xfail_on_ay(UNREACHED_SUBMODULES)
    def test_explicit_generated_source_uses_the_same_owner_in_pic_and_non_pic(self):
        self.explicit_generated_native_source("proto/")
        self.write("ya.make", "RECURSE(proto shared)\n")
        self.write("shared/ya.make", f"DLL(consumer)\nPEERDIR({PROJECT}/proto)\nSRCS(consumer.cpp)\nEND()\n")
        self.write("shared/consumer.cpp", "int consumer() { return 0; }\n")
        graph = self.graph("--target-platform=default-linux-x86_64")
        for suffix in (".o", ".pic.o"):
            with self.subTest(suffix=suffix):
                self.assert_explicit_generated_native_source(graph, "proto/", suffix)

    def test_variant_object_suffix_controls_shared_compile_ownership(self):
        self.write("ya.make", "RECURSE(separate shared)\n")
        for directory in ("separate", "shared"):
            override = "    SET(OBJ_SUF)\n" if directory == "shared" else ""
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO PY3_PROTO)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto)
    COPY_FILE(overlap.tmpl overlap.cpp AUTO)
    COPY_FILE(native.tmpl native.cpp AUTO)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == PY3_PROTO)
{override}    SRC(${{ARCADIA_BUILD_ROOT}}/${{MODDIR}}/overlap.cpp -DSOURCE_FLAG)
    CFLAGS(-DOTHER_OWNER)
ENDIF()
END()
""")
            self.write(f"{directory}/answer.proto", 'syntax = "proto3"; message Answer {}\n')
            for name in ("overlap", "native"):
                self.write(f"{directory}/{name}.tmpl", f"int {name}() {{ return 1; }}\n")

        graph = self.graph()
        markers = {"-DNATIVE_OWNER", "-DOTHER_OWNER", "-DSOURCE_FLAG"}
        for directory in ("separate", "shared"):
            for name in ("overlap", "native"):
                with self.subTest(directory=directory, source=name):
                    obj = self.node(graph, f"{directory}/{name}.cpp.o")
                    copied = self.node(graph, f"{directory}/{name}.cpp")
                    self.assertIn(copied["outputs"][0], obj["inputs"])
                    self.assertIn(copied["uid"], obj["deps"])
                    flags = [arg for cmd in obj["cmds"] for arg in cmd["cmd_args"] if arg in markers]
                    shared = directory == "shared" and name == "overlap"
                    expected = ["-DOTHER_OWNER", "-DSOURCE_FLAG"] if shared else ["-DNATIVE_OWNER"]
                    self.assertEqual(flags, expected)

    def explicit_generated_native_source(self, directory):
        self.write(directory + "ya.make", """\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO GO_PROTO)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == GO_PROTO)
    SRCS(${ARCADIA_BUILD_ROOT}/${MODDIR}/answer.pb.cc)
    CFLAGS(-DOTHER_OWNER)
ENDIF()
END()
""")
        self.write(directory + "answer.proto", 'syntax = "proto3"; message Answer {}\n')

    def assert_explicit_generated_native_source(self, graph, directory, suffix=".o", *, owner="-DOTHER_OWNER"):
        compiled = self.node(graph, directory + "answer.pb.cc" + suffix)
        source = f"$(B)/{PROJECT}/{directory}answer.pb.cc"
        generators = [node for node in graph["graph"]
                      if source in node["outputs"] and node["uid"] in compiled["deps"]]
        self.assertEqual(len(generators), 1, source)
        flags = {
            arg for cmd in compiled["cmds"] for arg in cmd["cmd_args"]
            if arg in {"-DNATIVE_OWNER", "-DOTHER_OWNER"}
        }
        self.assertEqual(flags, {owner})

    def test_configured_module_input_does_not_submit_an_extension_command(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        self.write_tree(config, (self.root / config).read_text() + """\

multimodule PROTO_LIBRARY {
    module ZZZ_INPUT_PROTO: _CPP_PROTO {
        .EXTS=.cpp
        MODULE_SUFFIX=.input$_CPP_PROTO_MODULE_SUFFIX
        DISABLE(START_TARGET)
    }
}
""")
        self.write("ya.make", """\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO ZZZ_INPUT_PROTO)
COPY_FILE(source.tmpl shared.cpp AUTO)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == ZZZ_INPUT_PROTO)
    CFLAGS(-DOTHER_OWNER)
ENDIF()
END()
""")
        self.write("source.tmpl", "int answer() { return 1; }\n")
        self.write("answer.proto", 'syntax = "proto3"; message Answer {}\n')
        graph = self.graph()
        generated = self.node(graph, "shared.cpp")
        compiled = self.node(graph, "shared.cpp.o")
        self.assertIn(generated["uid"], compiled["deps"])
        flags = [arg for cmd in compiled["cmds"] for arg in cmd["cmd_args"]
                 if arg in {"-DNATIVE_OWNER", "-DOTHER_OWNER"}]
        self.assertEqual(flags, ["-DNATIVE_OWNER"])

    @xfail_on_ay(UNREACHED_SUBMODULES)
    def test_explicit_src_processes_a_file_accepted_as_module_input(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        self.write_tree(config, (self.root / config).read_text() + """\

multimodule PROTO_LIBRARY {
    module ZZZ_INPUT_PROTO: _CPP_PROTO {
        .EXTS=.cpp
        MODULE_SUFFIX=.input$_CPP_PROTO_MODULE_SUFFIX
        DISABLE(START_TARGET)
    }
}
""")
        self.write("ya.make", """\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO ZZZ_INPUT_PROTO)
COPY_FILE(source.tmpl shared.cpp AUTO)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto)
ENDIF()
IF (MODULE_TAG == ZZZ_INPUT_PROTO)
    SRC(${ARCADIA_BUILD_ROOT}/${MODDIR}/shared.cpp -DEXPLICIT_ENTRY)
ENDIF()
END()
""")
        self.write("source.tmpl", "int answer() { return 1; }\n")
        self.write("answer.proto", 'syntax = "proto3"; message Answer {}\n')
        graph = self.graph()
        generated = self.node(graph, "shared.cpp")
        compiled = self.node(graph, "shared.cpp.o")
        self.assertIn(generated["uid"], compiled["deps"])
        self.assertIn("-DEXPLICIT_ENTRY", [arg for cmd in compiled["cmds"] for arg in cmd["cmd_args"]])

    @xfail_on_ay(UNREACHED_SUBMODULES)
    def test_shared_source_rule_uses_the_declaring_variant(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        content = (self.root / config).read_text()
        self.write_tree(config, content + """\

multimodule PROTO_LIBRARY {
    module ZZZ_TEMPLATE_CPP: _CPP_PROTO {
        SET(MODULE_SUFFIX .template.a)
        DISABLE(START_TARGET)
    }
}
""")
        self.write("ya.make", """\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO ZZZ_TEMPLATE_CPP)
SRCS(shared.cpp.in)
IF (MODULE_TAG == CPP_PROTO)
    SRCS(answer.proto)
    CFLAGS(-DNATIVE_OWNER)
ENDIF()
IF (MODULE_TAG == ZZZ_TEMPLATE_CPP)
    CFLAGS(-DTEMPLATE_OWNER)
ENDIF()
END()
""")
        self.write("shared.cpp.in", "int answer() { return 1; }\n")
        self.write("answer.proto", 'syntax = "proto3"; message Answer {}\n')
        graph = self.graph()
        generated = self.node(graph, "shared.cpp")
        shared = self.node(graph, "shared.cpp.o")
        self.assertIn(generated["uid"], shared["deps"])
        for node, expected in ((shared, "-DTEMPLATE_OWNER"), (self.node(graph, "answer.pb.cc.o"), "-DNATIVE_OWNER")):
            flags = [arg for cmd in node["cmds"] for arg in cmd["cmd_args"] if arg in {"-DNATIVE_OWNER", "-DTEMPLATE_OWNER"}]
            self.assertEqual(flags, [expected], node["outputs"])

    @xfail_on_ay(UNREACHED_SUBMODULES)
    def test_configured_source_command_controls_automatic_compilation(self):
        config = "build/internal/conf/project_specific/apphost.conf"
        self.write_tree(config, (self.root / config).read_text() + """\

macro _COPY_PROTO_AS_TEXT(File) {
    .CMD=$COPY_CMD ${input=TEXT:File} ${noauto;norel;output;suf=.view.cpp;nopath;noext:File}
}

_COPY_PROTO_AS_TEXT_CMD=$_COPY_PROTO_AS_TEXT($SRC)
multimodule PROTO_LIBRARY {
    module ZZZ_VIEW_PROTO: _CPP_PROTO {
        .PEERDIRSELF=CPP_PROTO
        SET(MODULE_LANG)
        MODULE_SUFFIX=.view$_CPP_PROTO_MODULE_SUFFIX
        DISABLE(START_TARGET)
    }
}
""")
        self.write("ya.make", "RECURSE(text automatic)\n")
        self.write("tool/ya.make", "PROGRAM()\nSRCS(main.cpp)\nEND()\n")
        self.write("tool/main.cpp", "int main() { return 0; }\n")
        for directory in ("text", "automatic"):
            command = "    SET(_PROTO_CMDLINE $_COPY_PROTO_AS_TEXT_CMD)" if directory == "text" else ""
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO ZZZ_VIEW_PROTO)
CPP_PROTO_PLUGIN(view {PROJECT}/tool .view.cpp)
SRCS(answer.proto)
COPY_FILE(copy.tmpl shared.cpp AUTO)
IF (MODULE_TAG == CPP_PROTO)
    CLANG_WARNINGS(-Wimplicit-fallthrough)
ENDIF()
IF (MODULE_TAG == ZZZ_VIEW_PROTO)
    CLANG_WARNINGS(-Wcomma)
{command}
ENDIF()
END()
""")
            self.write(f"{directory}/answer.proto", 'syntax = "proto3"; message Answer {}\n')
            self.write(f"{directory}/copy.tmpl", "int shared() { return 0; }\n")

        graph = self.graph()
        for directory, expected in (("text", "-Wimplicit-fallthrough"), ("automatic", "-Wcomma")):
            for source, warning in (("answer.view.cpp", expected), ("shared.cpp", "-Wcomma")):
                with self.subTest(directory=directory, source=source):
                    producer = self.node(graph, f"{directory}/{source}")
                    compiled = self.node(graph, f"{directory}/{source}.o")
                    self.assertIn(producer["uid"], compiled["deps"])
                    flags = [arg for cmd in compiled["cmds"] for arg in cmd["cmd_args"]
                             if arg in {"-Wimplicit-fallthrough", "-Wcomma"}]
                    self.assertEqual(flags, [warning])
