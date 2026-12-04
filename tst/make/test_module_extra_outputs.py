from tst.make.lib import MakeTest, PROJECT


class ModuleExtraOutputsTest(MakeTest):
    def test_module_output_group_adds_its_producer_to_the_link(self):
        self.write("ya.make", """\
DLL(named)
SRCS(answer.swg)
RUN_PYTHON3(generate.py OUT plain.cpp OUT_NOAUTO plain.py)
END()
""")
        self.write("answer.swg", "%module answer\n")
        self.write("generate.py", "# Graph-only generator\n")

        graph = self.graph("--target-platform=default-linux-x86_64")
        root = f"$(B)/{PROJECT}"
        wrapper, asset = f"{root}/answer_wrap.swg.cpp", f"{root}/named.py"
        generated = self.node(graph, "answer_wrap.swg.cpp")
        self.assertEqual(generated["outputs"], [wrapper, asset])
        plain = self.node(graph, "plain.cpp")
        self.assertEqual(plain["outputs"], [f"{root}/plain.cpp", f"{root}/plain.py"])

        compiled = self.node(graph, "answer_wrap.swg.cpp.pic.o")
        self.assertIn(wrapper, compiled["inputs"])
        self.assertIn(generated["uid"], compiled["deps"])
        link = self.node(graph, "libnamed.so")
        self.assertEqual(link["outputs"], [f"{root}/libnamed.so", asset])
        self.assertIn(compiled["uid"], link["deps"])
        self.assertNotIn(f"{root}/plain.cpp", link["inputs"])
        self.assertNotIn(plain["uid"], link["deps"])
        self.assertNotIn(asset, link["inputs"])
        self.assertIn(wrapper, link["inputs"])
        self.assertIn(generated["uid"], link["deps"])
        for command in link["cmds"]:
            args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
            self.assertNotIn(wrapper, args)
