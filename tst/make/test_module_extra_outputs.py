from tst.make.lib import MakeTest, PROJECT, xfail_on_ay

# A module node takes the main output of a node that adds an output to the module among its
# inputs, and that node among its dependencies. On a link that main output here is a generated
# source; the comparison with ya drops the generated headers and sources (h, hpp, inc, pch, cc,
# cpp) from the reference links along with the dependencies only they bring
# (refLinkPrunedExts, dev/norm/normalize.go), and ay leaves them out on purpose.
LINK_SOURCES = "ay leaves generated headers and sources off a link: the comparison with ya drops them"


class ModuleExtraOutputsTest(MakeTest):
    def module_output_group(self):
        self.write("ya.make", """\
DLL(named)
SRCS(answer.swg)
RUN_PYTHON3(generate.py OUT plain.cpp OUT_NOAUTO plain.py)
END()
""")
        self.write("answer.swg", "%module answer\n")
        self.write("generate.py", "# Graph-only generator\n")

        return self.graph("--target-platform=default-linux-x86_64")

    def used_extra_output(self):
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

        return self.graph("--target-platform=default-linux-x86_64")

    def test_module_output_group_adds_its_outputs_to_the_link(self):
        graph = self.module_output_group()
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
        for command in link["cmds"]:
            args = [arg.replace("$(BUILD_ROOT)", "$(B)") for arg in command["cmd_args"]]
            self.assertNotIn(wrapper, args)

    @xfail_on_ay(LINK_SOURCES)
    def test_module_output_group_adds_its_producer_to_the_link(self):
        graph = self.module_output_group()
        generated = self.node(graph, "answer_wrap.swg.cpp")
        link = self.node(graph, "libnamed.so")
        self.assertIn(f"$(B)/{PROJECT}/answer_wrap.swg.cpp", link["inputs"])
        self.assertIn(generated["uid"], link["deps"])

    def test_used_extra_output_precedes_unused_sibling(self):
        graph = self.used_extra_output()
        root = f"$(B)/{PROJECT}"
        generated = self.node(graph, "made.cpp")
        copied = self.node(graph, "used.cpp")
        self.assertEqual(generated["outputs"], [f"{root}/made.cpp", f"{root}/unused.dat", f"{root}/used.dat"])
        self.assertEqual(copied["outputs"], [f"{root}/used.cpp"])
        self.assertIn(generated["uid"], copied["deps"])
        link = self.node(graph, "libnamed.so")
        self.assertEqual(link["outputs"], [f"{root}/libnamed.so", f"{root}/used.dat", f"{root}/unused.dat"])

    @xfail_on_ay(LINK_SOURCES)
    def test_extra_outputs_add_their_producer_to_the_link(self):
        graph = self.used_extra_output()
        generated = self.node(graph, "made.cpp")
        link = self.node(graph, "libnamed.so")
        self.assertIn(f"$(B)/{PROJECT}/made.cpp", link["inputs"])
        self.assertIn(generated["uid"], link["deps"])
