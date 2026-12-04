from tst.make.lib import MakeTest, PROJECT


class CowRuntimeTest(MakeTest):
    def assert_cow_link(self, graph, output, variant):
        link = self.node(graph, output)
        inputs = [path for path in link["inputs"] if path.startswith("$(B)/build/cow/")]
        if variant is None:
            self.assertEqual(inputs, [])
            return

        archive = f"build/cow/{variant}/libbuild-cow-{variant}.a"
        self.assertEqual(inputs, [f"$(B)/{archive}"])
        args = [arg for cmd in link["cmds"] for arg in cmd["cmd_args"]]
        self.assertIn(archive, args)

    def test_native_link_uses_the_configured_cow_runtime_and_its_producers(self):
        config = "build/ymake.core.conf"
        self.write_tree(config, (self.root / config).read_text() + '\n@import "${CONF_ROOT}/conf/ay_e2e_cow.conf"\n')
        self.write("ya.make", "DLL(answer)\nSRCS(answer.cpp)\nEND()\n")
        self.write("answer.cpp", 'extern "C" int answer() { return 42; }\n')

        for value, variant in (("no", "off"), ("yes", "on"), ("", None)):
            with self.subTest(value=value):
                self.write_tree("build/conf/ay_e2e_cow.conf", f"USE_COW = {value}\n")
                graph = self.graph()
                self.assert_cow_link(graph, "libanswer.so", variant)
                producers = {path: node for node in graph["graph"] for path in node["outputs"] if path.startswith("$(B)/build/cow/")}
                if variant is None:
                    self.assertEqual(producers, {})
                    continue

                runtime = f"build/cow/{variant}"
                obj = f"$(B)/{runtime}/lib.c.pic.o"
                archive = f"$(B)/{runtime}/libbuild-cow-{variant}.a"
                self.assertEqual(set(producers), {obj, archive})
                self.assertIn(f"$(S)/{runtime}/lib.c", producers[obj]["inputs"])
                self.assertIn(obj, producers[archive]["inputs"])
                self.assertIn(producers[obj]["uid"], producers[archive]["deps"])
                self.assertIn(producers[archive]["uid"], self.node(graph, "libanswer.so")["deps"])

    def test_cow_flags_apply_to_the_configured_platform(self):
        self.write("ya.make", f"DLL(answer)\nRUN_PROGRAM({PROJECT}/tool OUT generated.cpp)\nSRCS(answer.cpp)\nEND()\n")
        self.write("answer.cpp", 'extern "C" int answer() { return 42; }\n')
        self.write("tool/ya.make", "PROGRAM(generator)\nSRCS(main.cpp)\nEND()\n")
        self.write("tool/main.cpp", "int main() { return 0; }\n")

        for target, host, target_variant, host_variant in (("yes", "no", "on", "off"), ("no", "yes", "off", "on"), ("", "no", None, "off")):
            with self.subTest(target=target, host=host):
                graph = self.graph(f"-DUSE_COW={target}", f"--host-platform-flag=USE_COW={host}")
                self.assert_cow_link(graph, "libanswer.so", target_variant)
                self.assert_cow_link(graph, "tool/generator", host_variant)

    def test_module_cow_assignments_override_the_global_flag_in_order(self):
        modules = (
            ("disabled", "SET(USE_COW yes)\nNO_COW()", "off"),
            ("enabled", "SET(USE_COW no)\nCOW()", "on"),
            ("overridden", "NO_COW()\nSET(USE_COW yes)", "on"),
            ("empty", "SET(USE_COW)", None),
            ("other", "SET(USE_COW true)", None),
        )
        self.write("ya.make", "RECURSE(" + " ".join(name for name, _, _ in modules) + ")\n")
        for name, macros, _ in modules:
            self.write(f"{name}/ya.make", f"PROGRAM(answer)\n{macros}\nSRCS(main.cpp)\nEND()\n")
            self.write(f"{name}/main.cpp", "int main() { return 0; }\n")

        graph = self.graph("-DUSE_COW=yes")
        for name, _, variant in modules:
            with self.subTest(module=name):
                self.assert_cow_link(graph, f"{name}/answer", variant)
