from tst.make.lib import MakeTest, PROJECT


def graph_path(path):
    return path.replace("$(BUILD_ROOT)", "$(B)").replace("$(SOURCE_ROOT)", "$(S)")


CORE_CONF = "build/ymake.core.conf"
PACK_MACRO = "macro _PY3_RESFS_PACK(OUT, FLAGS[], SRCX[], DEST[], SRC[], KV[]) {\n"


class ConfiguredPackCommandTest(MakeTest):
    def setUp(self):
        super().setUp()
        self.write("ya.make", "PY3_LIBRARY()\nPY_SRCS(TOP_LEVEL answer.py)\nEND()\n")
        self.write("answer.py", "ANSWER = 42\n")

    def pack(self):
        graph = self.graph("--target-platform=default-linux-x86_64")
        node, = [node for node in graph["graph"]
                 if any(output.startswith(f"$(B)/{PROJECT}/pyres_") for output in node["outputs"])]
        return node

    def edit_command(self, *replacements):
        conf = (self.root / CORE_CONF).read_text()
        start = conf.index(PACK_MACRO) + len(PACK_MACRO)
        end = conf.index("\n", start)
        command = conf[start:end]
        for old, new in replacements:
            self.assertIn(old, command)
            command = command.replace(old, new, 1)
        self.write_tree(CORE_CONF, conf[:start] + command + conf[end:])

    def test_pack_node_follows_the_configured_command(self):
        self.edit_command(
            ('${tool:"tools/pyres_pack"} --output', '${env:"E2E_PACK=1"} ${tool:"tools/pyres_pack"} --e2e-flag --output'),
            ('${hide;kv:"pc yellow"}', '${hide;kv:"pc red"}'),
            ("${pre=--kv=:KV}", "${pre=--e2e-kv=:KV}"),
        )
        node = self.pack()
        command, = node["cmds"]
        args = command["cmd_args"]
        self.assertTrue(args[0].endswith("/tools/pyres_pack/pyres_pack"), args[0])
        self.assertEqual(args[1:3], ["--e2e-flag", "--output"])
        self.assertEqual(command["env"]["E2E_PACK"], "1")
        self.assertEqual(node["kv"], {"p": "PR", "pc": "red"})
        records = [arg for arg in args if arg.startswith("--e2e-kv=py/namespace/")]
        self.assertEqual(len(records), 1, args)
        self.assertFalse(any(arg.startswith("--kv=") for arg in args))

    def test_dropped_operands_leave_the_command(self):
        self.edit_command(("--srcpath ${rootrel;input=TEXT:SRC} ", ""))
        args = [graph_path(arg) for arg in self.pack()["cmds"][0]["cmd_args"]]
        self.assertNotIn("--srcpath", args)
        self.assertEqual(args[args.index("--src") + 1], f"$(S)/{PROJECT}/answer.py")

    def test_configuration_variables_are_inlined(self):
        conf = (self.root / CORE_CONF).read_text()
        self.write_tree(CORE_CONF, conf + '\nE2E_PACK_FLAGS=--e2e-a --e2e-b\nE2E_PACK_ENV=${env:"E2E_VAR=2"}\n')
        self.edit_command(('${tool:"tools/pyres_pack"} --output',
                           '${tool:"tools/pyres_pack"} $E2E_PACK_FLAGS $E2E_PACK_ENV --e2e-out=$ARCADIA_BUILD_ROOT/e2e --output'))
        command, = self.pack()["cmds"]
        args = [graph_path(arg) for arg in command["cmd_args"]]
        self.assertEqual(args[1:5], ["--e2e-a", "--e2e-b", "--e2e-out=$(B)/e2e", "--output"])
        self.assertEqual(command["env"]["E2E_VAR"], "2")

    def test_macro_calls_bind_their_arguments(self):
        conf = (self.root / CORE_CONF).read_text()
        self.write_tree(CORE_CONF, conf + (
            '\nmacro _E2E_PACK_EXTRA(Name, FLAG?"--e2e-flag":"--e2e-noflag", Paths...) {\n'
            '    .CMD=--e2e-name=$Name $FLAG ${pre=--e2e-path=:Paths}\n}\n'
        ))
        self.edit_command(('${tool:"tools/pyres_pack"} --output',
                           '${tool:"tools/pyres_pack"} $_E2E_PACK_EXTRA(first FLAG a b) $_E2E_PACK_EXTRA(second)'
                           ' $_E2E_PACK_EXTRA($OUT) --output'))
        args = self.pack()["cmds"][0]["cmd_args"]
        end = args.index("--output")
        self.assertEqual(args[1:end - 2], [
            "--e2e-name=first", "--e2e-flag", "--e2e-path=a", "--e2e-path=b",
            "--e2e-name=second", "--e2e-noflag",
        ])
        self.assertRegex(args[end - 2], r"^--e2e-name=pyres_[0-9a-f]{16}\.pyres$")
        self.assertEqual(args[end - 1], "--e2e-noflag")

    def test_path_modifiers_and_named_inputs(self):
        self.edit_command(('${global;noauto;output:OUT} --ya-start-command-file', (
            '${global;noauto;output:OUT} ${cwd;rootdir;input:"build/scripts/tared_protoc.py"}'
            ' ${env:"E2E_OPTS=\'-a -b:c\'"}'
            ' ${env:"=x"} ${env:"E2E_LATE=1"} --e2e-script ${input:"build/scripts/tared_protoc.py"}'
            ' --e2e-out ${noauto;norel;output;suf=.e2e;nopath;noext:OUT} ${stdout;noauto;output;suf=.log;noext:OUT}'
            ' --e2e-ext ${lastext:OUT} ${nopath;noallext;ext=.py:SRC} --e2e-none ${ext=.txt:SRC}'
            ' --ya-start-command-file'
        )))
        node = self.pack()
        command, = node["cmds"]
        args = [graph_path(arg) for arg in command["cmd_args"]]
        pack = args[args.index("--output") + 1]
        stem = pack[:-len(".pyres")]
        self.assertEqual(graph_path(command["cwd"]), "$(S)")
        self.assertEqual(command["env"]["E2E_OPTS"], "-a -b:c")
        self.assertEqual(command["env"]["PYTHONHASHSEED"], "0")
        self.assertNotIn("E2E_LATE", command["env"])
        self.assertEqual(graph_path(command["stdout"]), stem + ".log")
        self.assertEqual(args[args.index("--output") + 2:args.index("--ya-start-command-file")], [
            "--e2e-script", "$(S)/build/scripts/tared_protoc.py", "--e2e-out", stem + ".e2e",
            "--e2e-ext", "pyres", "answer", "--e2e-none",
        ])
        self.assertTrue(stem.startswith(f"$(B)/{PROJECT}/pyres_"), stem)
        outputs = [graph_path(output) for output in node["outputs"]]
        self.assertIn(stem + ".e2e", outputs)
        self.assertIn(stem + ".log", outputs)
        self.assertIn("$(S)/build/scripts/tared_protoc.py", [graph_path(i) for i in node["inputs"]])

    def test_if_selects_a_branch(self):
        self.write("ya.make", (
            "PY3_LIBRARY()\nENABLE(E2E_ON)\nDISABLE(E2E_OFF)\nSET(E2E_LIST a b)\n"
            "PY_SRCS(TOP_LEVEL answer.py)\nEND()\n"
        ))
        self.edit_command(('${tool:"tools/pyres_pack"} --output', (
            '${tool:"tools/pyres_pack"} $IF(${parse_bool:E2E_ON} THEN --e2e-on $E2E_LIST ELSE --e2e-off)'
            ' $IF(${parse_bool:E2E_OFF} THEN ${input:"build/scripts/tared_protoc.py"} ELSE --e2e-else)'
            ' --e2e-mode=$IF(${parse_bool:E2E_OFF} THEN on ELSE off)'
            ' $IF(${not;empty:E2E_LIST} THEN --e2e-list)'
            ' $IF(${parse_bool:E2E_UNDEFINED} THEN --e2e-undefined)'
            ' --output'
        )))
        node = self.pack()
        args = node["cmds"][0]["cmd_args"]
        self.assertEqual(args[1:args.index("--output")], [
            "--e2e-on", "a", "b", "--e2e-else", "--e2e-mode=off", "--e2e-list", "--e2e-undefined",
        ])
        self.assertFalse(any(path.endswith("/build/scripts/tared_protoc.py") for path in node["inputs"]))

    def test_macro_calls_in_macro_bodies_are_expanded(self):
        conf = (self.root / CORE_CONF).read_text()
        self.write_tree(CORE_CONF, conf + (
            '\nmacro _E2E_PACK_SCRIPT(Name, Script) {\n'
            '    .CMD=--e2e-$Name=\\${input:"$Script"}\n}\n'
            'macro _E2E_PACK_ITEMS(Prefix, Items...) {\n'
            '    .CMD=${pre=$Prefix:Items}\n}\n'
            'macro E2E_PACK_OPTION(NAME, SCRIPT) {\n'
            '    SET_APPEND(E2E_PACK_OPTIONS $_E2E_PACK_SCRIPT($NAME $SCRIPT) $_E2E_PACK_ITEMS(--e2e-item= x y))\n}\n'
        ))
        self.write("ya.make", (
            "PY3_LIBRARY()\nE2E_PACK_OPTION(first build/scripts/tared_protoc.py)\nPY_SRCS(TOP_LEVEL answer.py)\nEND()\n"
        ))
        self.edit_command(('${tool:"tools/pyres_pack"} --output', '${tool:"tools/pyres_pack"} $E2E_PACK_OPTIONS --output'))
        node = self.pack()
        args = [graph_path(arg) for arg in node["cmds"][0]["cmd_args"]]
        self.assertEqual(args[1:args.index("--output")], [
            "--e2e-first=$(S)/build/scripts/tared_protoc.py", "--e2e-item=x", "--e2e-item=y",
        ])
        self.assertIn("$(S)/build/scripts/tared_protoc.py", [graph_path(path) for path in node["inputs"]])

    def test_join_hideempty_and_requirements(self):
        conf = (self.root / CORE_CONF).read_text()
        self.write_tree(CORE_CONF, conf + (
            '\nmacro _E2E_PACK_JOIN(Items...) {\n'
            '    .CMD=--e2e-join ${hideempty;join=,:Items} --e2e-glued=${join=,:Items}\n}\n'
        ))
        self.edit_command(('${tool:"tools/pyres_pack"} --output', (
            '${tool:"tools/pyres_pack"} $_E2E_PACK_JOIN(a b c) $_E2E_PACK_JOIN()'
            ' --e2e-a ${hideempty:""} --e2e-b ${join=,:""} ${hide;requirements:"cpu:4 ram:16"} --output'
        )))
        node = self.pack()
        args = node["cmds"][0]["cmd_args"]
        self.assertEqual(args[1:args.index("--output")], [
            "--e2e-join", "a,b,c", "--e2e-glued=a,b,c", "--e2e-join", "--e2e-glued=", "--e2e-a", "--e2e-b", "",
        ])
        self.assertEqual(node["requirements"], {"cpu": 4, "network": "restricted", "ram": 16})
