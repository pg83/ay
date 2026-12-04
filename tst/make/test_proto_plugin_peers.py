import re

from tst.make.lib import MakeTest, PROJECT


CONF = "build/conf/proto.conf"


class ProtoPluginPeersTest(MakeTest):
    def write_peers(self):
        for tool in ("alpha", "beta"):
            self.write(f"tools/{tool}/ya.make", f"PROGRAM({tool})\nSRCS(main.cpp)\nEND()\n")
            self.write(f"tools/{tool}/main.cpp", "int main() { return 0; }\n")

        for name, peers in (
            ("alpha", ("leaf", "shared")), ("beta", ()), ("direct", ("shared",)),
            ("leaf", ()), ("shared", ()),
        ):
            directory = f"peers/{name}"
            peerdirs = " ".join(f"{PROJECT}/peers/{peer}" for peer in peers)
            self.write(f"{directory}/ya.make", f"""\
PROTO_LIBRARY({name})
ONLY_TAGS(CPP_PROTO)
PEERDIR({peerdirs})
ADDINCL(GLOBAL ${{ARCADIA_BUILD_ROOT}}/${{MODDIR}}/include)
CFLAGS(GLOBAL -DPEER_{name.upper()})
COPY_FILE(chosen.h include/chosen.h)
SRCS(anchor.cpp)
END()
""")
            self.write(f"{directory}/chosen.h", "#pragma once\n")
            self.write(f"{directory}/anchor.cpp", f"int anchor_{name}() {{ return 1; }}\n")

    def proto(self, name, declarations, module="PROTO_LIBRARY()\nONLY_TAGS(CPP_PROTO)", *, program=False):
        self.write(f"{name}/answer.proto", 'syntax = "proto3"; message Answer {}\n')
        self.write(f"{name}/use.cpp", '#include "chosen.h"\nint ' + ("main" if program else "use") + "() { return 0; }\n")
        self.write(f"{name}/ya.make", f"{module}\n{declarations}\nSRCS(answer.proto use.cpp)\nEND()\n")

    @staticmethod
    def args(node):
        return [
            arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
            for command in node["cmds"] for arg in command["cmd_args"]
        ]

    @staticmethod
    def paths(paths, root="B"):
        return [f"$({root})/{PROJECT}/{path}" for path in paths]

    def check_inputs(self, node, expected):
        prefix = (f"$(B)/{PROJECT}/", f"$(S)/{PROJECT}/")
        self.assertCountEqual([path for path in node["inputs"] if path.startswith(prefix)], expected)

    def check_compile(self, graph, name, includes, flags, generated=()):
        pb = self.node(graph, f"{name}/answer.pb.h")
        for filename in ("answer.pb.cc", "use.cpp", *generated):
            with self.subTest(source=filename):
                compile_node = self.node(graph, f"{name}/{filename}.o")
                args = self.args(compile_node)
                self.assertEqual(
                    [arg for arg in args if arg.startswith(f"-I$(B)/{PROJECT}/peers/")],
                    [f"-I$(B)/{PROJECT}/peers/{peer}/include" for peer in includes],
                )
                self.assertEqual(
                    [arg for arg in args if arg.startswith("-DPEER_")],
                    [f"-DPEER_{peer.upper()}" for peer in flags],
                )
                if filename == "use.cpp":
                    header = f"peers/{includes[0]}/include/chosen.h"
                    self.check_inputs(compile_node, self.paths([header]) + self.paths([f"{name}/use.cpp"], root="S"))
                    self.assertIn(self.node(graph, header)["uid"], compile_node["deps"])
                else:
                    self.check_inputs(compile_node, self.paths([f"{name}/{filename}", f"{name}/answer.pb.h"]))
                    self.assertIn(pb["uid"], compile_node["deps"])
        return pb

    def check_plugins(self, graph, pb, name, plugins):
        plugin_args = []
        inputs = self.paths([f"{name}/answer.proto"], root="S")
        for plugin, tool, option in plugins:
            path = f"tools/{tool}/{tool}"
            binary, = self.paths([path])
            plugin_args.extend([
                f"--plugin=protoc-gen-{plugin}={binary}",
                f"--{plugin}_out=$(B)/",
                f"--{plugin}_opt={option}",
            ])
            inputs.append(binary)
            self.assertIn(self.node(graph, path)["uid"], pb["deps"])
        names = tuple(prefix for plugin, _, _ in plugins for prefix in (f"--plugin=protoc-gen-{plugin}=", f"--{plugin}_"))
        self.assertEqual([arg for arg in self.args(pb) if arg.startswith(names)], plugin_args)
        self.check_inputs(pb, inputs)

    def check_archive(self, graph, name, sources):
        archive = self.node(graph, f"{name}/lib{PROJECT}-{name}.a")
        objects = self.paths([f"{name}/{source}.o" for source in sources])
        self.check_inputs(archive, objects)
        self.assertEqual([arg for arg in self.args(archive) if arg in objects], objects)
        for source in sources:
            self.assertIn(self.node(graph, f"{name}/{source}.o")["uid"], archive["deps"])

    def test_plugin_dependency_order_under_specialization(self):
        self.write_peers()
        conf = (self.root / CONF).read_text()
        self.write_tree(CONF, conf + """
macro E2E_PROTO_ALPHA(Tool, DEPS[]) {
    _E2E_PROTO_ALPHA(enabled $Tool $DEPS)
}

macro _E2E_PROTO_ALPHA(Mode, Tool, Peers...) {
}

macro _E2E_PROTO_ALPHA("enabled", Tool, Peers...) {
    CPP_PROTO_PLUGIN2(alpha $Tool .alpha.h .alpha.cc DEPS $Peers EXTRA_OUT_FLAG alpha=true)
}
""")
        alpha = f"E2E_PROTO_ALPHA({PROJECT}/tools/alpha DEPS {PROJECT}/peers/alpha {PROJECT}/peers/shared)"
        beta = f"CPP_PROTO_PLUGIN0(beta {PROJECT}/tools/beta DEPS {PROJECT}/peers/beta {PROJECT}/peers/shared EXTRA_OUT_FLAG beta=true)"
        direct = f"PEERDIR({PROJECT}/peers/direct {PROJECT}/peers/beta)"
        for name, calls in (("forward", [alpha, beta]), ("reverse", [beta, alpha])):
            self.proto(name, "\n".join([direct, *calls]))
        self.write("ya.make", "RECURSE(forward reverse)\n")
        graph = self.graph()

        alpha_args = ("alpha", "alpha", "alpha=true")
        beta_args = ("beta", "beta", "beta=true")
        for name, plugins, includes, flags in (
            ("forward", (alpha_args, beta_args), ("alpha", "leaf", "shared", "beta", "direct"),
             ("leaf", "shared", "alpha", "beta", "direct")),
            ("reverse", (beta_args, alpha_args), ("beta", "shared", "alpha", "leaf", "direct"),
             ("beta", "shared", "leaf", "alpha", "direct")),
        ):
            with self.subTest(name=name):
                pb = self.check_compile(graph, name, includes, flags, ("answer.alpha.cc",))
                self.check_plugins(graph, pb, name, plugins)
                self.check_archive(graph, name, ("use.cpp", "answer.alpha.cc", "answer.pb.cc"))

    def test_plugin_dependencies_follow_module_inheritance(self):
        self.write_peers()
        calls = f"""\
PEERDIR({PROJECT}/peers/direct {PROJECT}/peers/beta)
CPP_PROTO_PLUGIN0(alpha {PROJECT}/tools/alpha DEPS {PROJECT}/peers/alpha EXTRA_OUT_FLAG alpha=true)
"""
        self.proto("library", calls, "LIBRARY()")
        self.proto("program", calls, "PROGRAM()", program=True)
        self.write("ya.make", "RECURSE(library program)\n")
        graph = self.graph()
        for name, includes, flags in (
            ("library", ("alpha", "leaf", "shared", "direct", "beta"), ("leaf", "shared", "alpha", "direct", "beta")),
            ("program", ("direct", "shared", "beta"), ("shared", "direct", "beta")),
        ):
            with self.subTest(name=name):
                pb = self.check_compile(graph, name, includes, flags)
                self.check_plugins(graph, pb, name, (("alpha", "alpha", "alpha=true"),))

    def test_active_plugin_macro_controls_runtime_peers(self):
        self.write_peers()
        conf = (self.root / CONF).read_text()
        original = "ENABLE(HAS_CPP_PROTOBUF_PEERS)\n    SET(CPP_PROTOBUF_PEERS $CPP_PROTOBUF_PEERS $DEPS)"
        self.assertEqual(conf.count(original), 1)
        self.write_tree(CONF, conf.replace(original, """\
SET(HAS_CPP_PROTOBUF_PEERS $PLUGIN_PEERS_ENABLED)
    SET(CPP_PROTOBUF_PEERS $CPP_PROTOBUF_PEERS $PLUGIN_RUNTIME_PEERS)""") + """
PLUGIN_PEERS_ENABLED=no
PLUGIN_RUNTIME_PEERS=
""")
        calls = f"""\
PEERDIR({PROJECT}/peers/direct)
CPP_PROTO_PLUGIN2(alpha {PROJECT}/tools/alpha .alpha.h .alpha.cc DEPS {PROJECT}/peers/alpha {PROJECT}/peers/shared {PROJECT}/peers/beta EXTRA_OUT_FLAG alpha=true)
IF (HAS_CPP_PROTOBUF_PEERS == "yes")
    CFLAGS(-DCONFIGURED_PLUGIN_PEERS)
ENDIF()
"""
        targets = (
            ("replaced", True, ("beta", "shared"), ("beta", "shared", "direct"), ("beta", "shared", "direct")),
            ("omitted", True, (), ("direct", "shared"), ("shared", "direct")),
            ("disabled", False, ("beta",), ("direct", "shared"), ("shared", "direct")),
        )
        for name, enabled, configured, _, _ in targets:
            peers = " ".join(f"{PROJECT}/peers/{peer}" for peer in configured)
            self.proto(name, f"SET(PLUGIN_PEERS_ENABLED {'yes' if enabled else 'no'})\n"
                       f"SET(PLUGIN_RUNTIME_PEERS {peers})\n" + calls, "LIBRARY()")
        self.write("ya.make", "RECURSE(" + " ".join(name for name, *_ in targets) + ")\n")
        graph = self.graph()
        for name, enabled, _, includes, flags in targets:
            with self.subTest(name=name):
                pb = self.check_compile(graph, name, includes, flags, ("answer.alpha.cc",))
                self.check_plugins(graph, pb, name, (("alpha", "alpha", "alpha=true"),))
                self.assertEqual("-DCONFIGURED_PLUGIN_PEERS" in self.args(self.node(graph, f"{name}/use.cpp.o")), enabled)

    def test_grpc_uses_configured_wrapper_and_module_alias(self):
        self.write_peers()
        conf = (self.root / CONF).read_text()
        conf, count = re.subn(r"(?m)^macro GRPC\(\) \{\n[^}]+\}", f"""macro GRPC() {{
    CPP_PROTO_PLUGIN2(custom {PROJECT}/tools/alpha .custom.h .custom.cc DEPS {PROJECT}/peers/alpha EXTRA_OUT_FLAG mode=custom)
}}""", conf)
        self.assertEqual(count, 1)
        declaration = "module CPP_PROTO: _CPP_PROTO {"
        self.assertIn(declaration, conf)
        conf = conf.replace(declaration, declaration + "\n        .ALIASES=GRPC=_E2E_ALT_GRPC", 1)
        self.write_tree(CONF, conf + f"""
macro _E2E_ALT_GRPC() {{
    CPP_PROTO_PLUGIN2(custom {PROJECT}/tools/beta .alias.h .alias.cc DEPS {PROJECT}/peers/beta EXTRA_OUT_FLAG mode=alias)
}}
""")
        calls = f"PEERDIR({PROJECT}/peers/direct)\nGRPC()"
        self.proto("configured", calls, "LIBRARY()")
        self.proto("aliased", calls)
        self.write("ya.make", "RECURSE(configured aliased)\n")
        graph = self.graph()
        for name, suffix, tool, includes, flags in (
            ("configured", "custom", "alpha", ("alpha", "leaf", "shared", "direct"), ("leaf", "shared", "alpha", "direct")),
            ("aliased", "alias", "beta", ("beta", "direct", "shared"), ("beta", "shared", "direct")),
        ):
            with self.subTest(name=name):
                pb = self.node(graph, f"{name}/answer.{suffix}.h")
                self.assertFalse(any(arg.startswith(("--plugin=protoc-gen-grpc_cpp=", "--grpc_cpp_")) for arg in self.args(pb)))
                self.assertFalse(any(path.endswith((".grpc.pb.h", ".grpc.pb.cc")) for path in pb["outputs"]))
                self.check_plugins(graph, pb, name, (("custom", tool, f"mode={suffix}"),))
                self.check_compile(graph, name, includes, flags, (f"answer.{suffix}.cc",))

    def test_grpc_and_gmock_follow_plugin_declaration_order(self):
        self.write_peers()
        self.write("ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
CPP_PROTO_PLUGIN0(alpha {PROJECT}/tools/alpha)
GRPC_WITH_GMOCK()
CPP_PROTO_PLUGIN0(beta {PROJECT}/tools/beta)
SRCS(answer.proto)
END()
""")
        self.write("answer.proto", 'syntax = "proto3"; message Answer {} service Answers { rpc Get(Answer) returns (Answer); }\n')
        graph = self.graph()
        pb = self.node(graph, "answer.grpc.pb.cc")
        self.assertIn(f"$(B)/{PROJECT}/answer.grpc.pb.h", pb["outputs"])
        self.assertIn(f"$(B)/{PROJECT}/answer_mock.grpc.pb.h", pb["outputs"])
        self.assertEqual(
            [arg.removeprefix("--plugin=protoc-gen-").partition("=")[0] for arg in self.args(pb) if arg.startswith(
                ("--plugin=protoc-gen-alpha=", "--plugin=protoc-gen-grpc_cpp=", "--plugin=protoc-gen-beta="),
            )], ["alpha", "grpc_cpp", "beta"],
        )
        self.assertEqual(
            [arg for arg in self.args(pb) if arg.startswith(("--alpha_", "--grpc_cpp_", "--beta_"))],
            ["--alpha_out=$(B)/", "--grpc_cpp_out=$(B)/", "--grpc_cpp_opt=generate_mock_code=true", "--beta_out=$(B)/"],
        )
        self.assertIn(pb["uid"], self.node(graph, "answer.grpc.pb.cc.o")["deps"])

    def test_project_proto_wrapper_uses_active_declaration(self):
        self.write_peers()
        path = "build/internal/conf/project_specific/alice.conf"
        conf = (self.root / path).read_text()
        conf, count = re.subn(r"(?m)^macro ALICE_CAPABILITY\(\) \{\n[^}]+\}", """macro ALICE_CAPABILITY() {
    _E2E_CAPABILITY(configured $CAPABILITY_TOOL $CAPABILITY_PEER)
}""", conf)
        self.assertEqual(count, 1)
        self.write_tree(path, conf + f"""
CAPABILITY_TOOL={PROJECT}/tools/alpha
CAPABILITY_PEER={PROJECT}/peers/alpha

macro _E2E_CAPABILITY(Mode, Tool, Peer) {{
}}

macro _E2E_CAPABILITY("configured", Tool, Peer) {{
    CPP_PROTO_PLUGIN(capability $Tool .configured.h DEPS $Peer EXTRA_OUT_FLAG mode=configured)
}}
""")
        self.proto("capability", f"PEERDIR({PROJECT}/peers/direct)\nALICE_CAPABILITY()")
        self.write("ya.make", "RECURSE(capability)\n")
        graph = self.graph()
        pb = self.node(graph, "capability/answer.configured.h")
        self.check_plugins(graph, pb, "capability", (("capability", "alpha", "mode=configured"),))
        self.check_compile(graph, "capability", ("alpha", "leaf", "shared", "direct"), ("leaf", "shared", "alpha", "direct"))

    def test_cpp_evlog_uses_configured_wrapper_and_module_alias(self):
        self.write_peers()
        conf = (self.root / CONF).read_text()
        conf, count = re.subn(r"(?m)^macro CPP_EVLOG\(\) \{\n[^}]+\}", """macro CPP_EVLOG() {
    _E2E_CPP_EVENT(wrapped $E2E_EVENT_TOOL .wrapped.h .wrapped.cc DEPS $E2E_EVENT_PEER)
    ENABLE(_BUILD_PROTO_AS_EVLOG)
}""", conf)
        self.assertEqual(count, 1)
        conf = conf.replace(
            "module CPP_PROTO: _CPP_PROTO {",
            "module CPP_PROTO: _CPP_PROTO {\n        .ALIASES=CPP_EVLOG=_E2E_ALT_EVENT", 1,
        )
        self.write_tree(CONF, conf + f"""
E2E_EVENT_TOOL={PROJECT}/tools/alpha
E2E_EVENT_PEER={PROJECT}/peers/alpha

macro _E2E_CPP_EVENT(NAME, TOOL, HEAD, SOURCE, DEPS[]) {{
    CPP_PROTO_PLUGIN2($NAME $TOOL $HEAD $SOURCE DEPS $DEPS EXTRA_OUT_FLAG mode=wrapped)
}}

macro _E2E_ALT_EVENT() {{
    _E2E_CPP_EVENT(wrapped {PROJECT}/tools/beta .alias.h .alias.cc DEPS {PROJECT}/peers/beta)
}}
""")
        calls = f"PEERDIR({PROJECT}/peers/direct)\nCPP_EVLOG()"
        self.proto("wrapped", calls + """
IF (_BUILD_PROTO_AS_EVLOG == "yes")
    CFLAGS(-DEVENT_PLUGIN_CONFIGURED)
ENDIF()
""", "LIBRARY()")
        self.proto("aliased", calls)
        self.write("ya.make", "RECURSE(wrapped aliased)\n")
        graph = self.graph()
        for name, suffix, tool, includes, flags in (
            ("wrapped", "wrapped", "alpha", ("alpha", "leaf", "shared", "direct"), ("leaf", "shared", "alpha", "direct")),
            ("aliased", "alias", "beta", ("beta", "direct", "shared"), ("beta", "shared", "direct")),
        ):
            with self.subTest(name=name):
                pb = self.node(graph, f"{name}/answer.{suffix}.h")
                self.assertIn(f"$(B)/{PROJECT}/{name}/answer.pb.cc", pb["outputs"])
                self.check_plugins(graph, pb, name, (("wrapped", tool, "mode=wrapped"),))
                self.check_compile(graph, name, includes, flags, (f"answer.{suffix}.cc",))
        compiled = self.node(graph, "wrapped/answer.pb.cc.o")
        self.assertIn("-DEVENT_PLUGIN_CONFIGURED", self.args(compiled))

    def test_yaff_and_cpp_evlog_declaration_order(self):
        self.write_peers()
        # Keep the actual declarations, with small graph-only tools and runtime peers.
        yaff_conf = "build/internal/conf/project_specific/yabs.conf"
        conf = (self.root / yaff_conf).read_text().replace(
            "YAFF_PLUGIN_PATH=library/cpp/yaff/tools/protoc_plugin", f"YAFF_PLUGIN_PATH={PROJECT}/tools/alpha",
        ).replace(
            "DEPS library/cpp/yaff/proto/well_known_types", f"DEPS {PROJECT}/peers/alpha",
        )
        self.write_tree(yaff_conf, conf)
        conf = (self.root / CONF).read_text().replace(
            "CPP_PROTO_PLUGIN0(event2cpp tools/event2cpp DEPS library/cpp/eventlog)",
            f"CPP_PROTO_PLUGIN0(event2cpp {PROJECT}/tools/beta DEPS {PROJECT}/peers/beta)",
        )
        self.write_tree(CONF, conf)
        self.proto("stock", """\
YAFF(FILES answer.proto)
CPP_EVLOG()
""")
        self.write("ya.make", "RECURSE(stock)\n")
        graph = self.graph()
        pb = self.check_compile(
            graph, "stock", ("alpha", "leaf", "shared", "beta"), ("leaf", "shared", "alpha", "beta"),
            ("answer.yaff.cpp",),
        )
        self.assertIn(f"$(B)/{PROJECT}/stock/answer.yaff.cpp", pb["outputs"])
        self.assertEqual(
            [arg for arg in self.args(pb) if arg.startswith(
                ("--plugin=protoc-gen-yaff=", "--yaff_", "--plugin=protoc-gen-event2cpp=", "--event2cpp_"),
            )],
            [
                f"--plugin=protoc-gen-yaff=$(B)/{PROJECT}/tools/alpha/alpha",
                "--yaff_out=$(B)/", "--yaff_opt=namespace=NProtoYaFF", "--yaff_opt=file=answer.proto",
                f"--plugin=protoc-gen-event2cpp=$(B)/{PROJECT}/tools/beta/beta",
                "--event2cpp_out=$(B)/",
            ],
        )
