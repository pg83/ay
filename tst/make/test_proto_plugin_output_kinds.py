import re

from tst.make.lib import MakeTest, PROJECT


CONF = "build/conf/proto.conf"


class ProtoPluginOutputKindsTest(MakeTest):
    def plugin(self, name="plugin", declarations=""):
        self.write(f"{name}/ya.make", f"PY3_PROGRAM({name})\nPY_SRCS(MAIN main.py)\n{declarations}\nEND()\n")
        self.write(f"{name}/main.py", "import sys\nsys.stdin.buffer.read()\n")

    def event_wrapper(self, event_actions="", sources=""):
        conf = (self.root / CONF).read_text()
        conf, count = re.subn(
            r"(?ms)(^macro CPP_EV_PROTO_PLUGIN\([^\n]*\) \{\n).*?^\}",
            lambda match: match[1] + "    CPP_PROTO_PLUGIN($NAME $TOOL $SUF)\n" + event_actions + "}",
            conf,
        )
        self.assertEqual(count, 1)
        self.write_tree(CONF, conf)
        self.plugin()
        self.write("ya.make", f"""\
PROTO_LIBRARY()
ONLY_TAGS(CPP_PROTO)
ADDINCL(${{ARCADIA_BUILD_ROOT}}/{PROJECT})
CPP_EV_PROTO_PLUGIN(extra {PROJECT}/plugin .extra.h EXTRA_OUT_FLAG requested=true)
SRCS(answer.proto record.ev {sources})
END()
""")
        for source in ("answer.proto", "record.ev"):
            self.write(source, 'syntax = "proto2";\nmessage Answer {}\n')

    @staticmethod
    def args(node):
        return [
            arg.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")
            for command in node["cmds"] for arg in command["cmd_args"]
        ]

    def test_binary_plugin_outputs_are_preserved(self):
        self.plugin()
        self.write("ya.make", f"PROTO_LIBRARY()\nCPP_PROTO_PLUGIN(extra {PROJECT}/plugin .extra.bin)\nSRCS(answer.proto)\nEND()\n")
        self.write("answer.proto", 'syntax = "proto3";\nmessage Answer { int32 value = 1; }\n')
        node = self.node(self.graph(), "answer.extra.bin")
        self.assertIn(f"$(S)/{PROJECT}/answer.proto", node["inputs"])

    def test_regular_proto_plugins_do_not_apply_to_events(self):
        self.plugin()
        self.write("ya.make", f"LIBRARY()\nCPP_PROTO_PLUGIN(extra {PROJECT}/plugin .extra.h)\nSRCS(answer.ev)\nEND()\n")
        self.write("answer.ev", 'syntax = "proto2";\nmessage Answer { optional int32 value = 1; }\n')
        graph = self.graph()
        generated = self.node(graph, "answer.ev.pb.cc")
        self.assertFalse(any(out.endswith(".extra.h") for node in graph["graph"] for out in node["outputs"]))
        self.assertFalse(any("protoc-gen-extra" in arg for command in generated["cmds"] for arg in command["cmd_args"]))

    def test_event_wrapper_can_select_only_proto(self):
        self.event_wrapper()
        graph = self.graph()
        proto = self.node(graph, "answer.extra.h")
        event = self.node(graph, "record.ev.pb.cc")
        tool = f"$(B)/{PROJECT}/plugin/plugin"

        self.assertIn(f"--plugin=protoc-gen-extra={tool}", self.args(proto))
        self.assertIn(tool, proto["inputs"])
        self.assertNotIn(tool, event["inputs"])
        self.assertFalse(any(arg.startswith(("--plugin=protoc-gen-extra=", "--extra_")) for arg in self.args(event)))

    def test_event_wrapper_selects_its_own_action_and_output(self):
        self.event_wrapper(f"""\
    SET_APPEND(CPP_EV_OPTS $_PROTO_PLUGIN_ARGS_BASE(record_writer {PROJECT}/event_tool mode=event))
    SET_APPEND(CPP_EV_OUTS \\${{norel;output;suf=.event.h:File}})
""", "use.cpp")
        self.plugin("event_tool", f"INDUCED_DEPS(h+cpp ${{ARCADIA_ROOT}}/{PROJECT}/top.h)")
        self.write("top.h", '#include "leaf.h"\n')
        self.write("leaf.h", "#pragma once\n")
        self.write("use.cpp", '#include "record.ev.event.h"\n')
        graph = self.graph()
        proto = self.node(graph, "answer.extra.h")
        event = self.node(graph, "record.ev.pb.cc")
        event_tool = f"$(B)/{PROJECT}/event_tool/event_tool"
        proto_tool = f"$(B)/{PROJECT}/plugin/plugin"

        self.assertIn(f"--plugin=protoc-gen-extra={proto_tool}", self.args(proto))
        self.assertNotIn(event_tool, proto["inputs"])
        self.assertIn(f"--plugin=protoc-gen-record_writer={event_tool}", self.args(event))
        self.assertIn("--record_writer_opt=mode=event", self.args(event))
        self.assertIn(event_tool, event["inputs"])
        self.assertIn(self.node(graph, "event_tool/event_tool")["uid"], event["deps"])
        self.assertNotIn(proto_tool, event["inputs"])
        self.assertIn(f"$(B)/{PROJECT}/record.ev.event.h", event["outputs"])
        includes = {f"$(S)/{PROJECT}/{header}" for header in ("top.h", "leaf.h")}
        for output in ("record.ev.pb.cc.o", "use.cpp.o"):
            with self.subTest(output=output):
                consumer = self.node(graph, output)
                self.assertIn(event["uid"], consumer["deps"])
                self.assertTrue(includes.issubset(consumer["inputs"]), sorted(includes - set(consumer["inputs"])))
        self.assertTrue(includes.isdisjoint(self.node(graph, "answer.pb.cc.o")["inputs"]))
