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

    def test_used_extra_output_precedes_unused_sibling(self):
        config = "build/ymake.core.conf"
        text = (self.root / config).read_text()
        start = text.index("macro RUN_PYTHON3(")
        end = text.index("\n}", start)
        recipe = text[start:end]
        marker = "${hide;noauto;output:OUT_NOAUTO}"
        self.assertEqual(recipe.count(marker), 1)
        recipe = recipe.replace(marker, "${hide;noauto;add_to_outs;output:OUT_NOAUTO}")
        self.write_tree(config, text[:start] + recipe + text[end:])
        self.write("ya.make", """\
DLL(named)
RUN_PYTHON3(generate.py made.cpp OUT made.cpp OUT_NOAUTO unused.dat used.dat)
COPY_FILE(used.dat used.cpp AUTO)
END()
""")
        self.write("generate.py", "# Graph-only generator\n")

        graph = self.graph("--target-platform=default-linux-x86_64")
        root = f"$(B)/{PROJECT}"
        generated = self.node(graph, "made.cpp")
        copied = self.node(graph, "used.cpp")
        self.assertEqual(generated["outputs"], [f"{root}/made.cpp", f"{root}/unused.dat", f"{root}/used.dat"])
        self.assertEqual(copied["outputs"], [f"{root}/used.cpp"])
        self.assertIn(generated["uid"], copied["deps"])
        link = self.node(graph, "libnamed.so")
        self.assertEqual(link["outputs"], [f"{root}/libnamed.so", f"{root}/used.dat", f"{root}/unused.dat"])
        self.assertIn(f"{root}/made.cpp", link["inputs"])
        self.assertIn(generated["uid"], link["deps"])
