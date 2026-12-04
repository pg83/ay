from tst.make.lib import MakeTest, PROJECT


class JavaRootedDependenciesTest(MakeTest):
    def test_source_root_external_dependencies_are_jar_inputs(self):
        self.write("ya.make", f"JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\nJAVA_EXTERNAL_DEPENDENCIES(${{ARCADIA_ROOT}}/{PROJECT}/value.txt)\nEND()\n")
        self.write("Answer.java", "public class Answer {}\n")
        self.write("value.txt", "42\n")
        node = self.node(self.graph(), "answer.jar")
        self.assertIn(f"$(S)/{PROJECT}/value.txt", node["inputs"])

    def test_external_dependencies_resolve_generated_resources(self):
        resource = "generated/data/value.bin"
        cases = (
            ("packaged", "${BINDIR}/" + resource, True, "B"),
            ("hidden", f"${{ARCADIA_BUILD_ROOT}}/{PROJECT}/hidden/{resource}", False, "B"),
            ("relative", resource, False, "B"),
            ("glob_only", "", True, ""),
            ("source", resource, False, "S"),
        )
        self.write("ya.make", "RECURSE(" + " ".join(name for name, *_ in cases) + ")\n")
        self.write("generate.py", """from pathlib import Path
import sys

output = Path(sys.argv[1])
output.parent.mkdir(parents=True, exist_ok=True)
output.write_bytes(b"generated")
""")
        self.write(f"source/{resource}", "source\n")
        for name, operand, resources, _ in cases:
            resource_srcs = "JAVA_SRCS(RESOURCES SRCDIR ${BINDIR}/generated data/value.bin)\n" if resources else ""
            dependency = f"JAVA_EXTERNAL_DEPENDENCIES({operand})\n" if operand else ""
            self.write(f"{name}/Answer.java", "public class Answer {}\n")
            self.write(f"{name}/ya.make", (
                "JAVA_LIBRARY(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Answer.java)\n"
                f"RUN_PYTHON3(${{ARCADIA_ROOT}}/{PROJECT}/generate.py ${{BINDIR}}/{resource} OUT_NOAUTO ${{BINDIR}}/{resource})\n"
                f"{resource_srcs}{dependency}END()\n"
            ))

        graph = self.graph()
        for name, _, resources, root in cases:
            with self.subTest(module=name):
                jar = self.node(graph, f"{name}/answer.jar")
                path = f"{PROJECT}/{name}/{resource}"
                inputs = [p for p in jar["inputs"] if p.endswith(f"/{path}")]
                self.assertEqual(inputs, [f"$({root})/{path}"] if root else [])
                if resources:
                    args = [arg for cmd in jar["cmds"] for arg in cmd["cmd_args"]]
                    self.assertIn("data/value.bin", args)
                if root == "B":
                    producer = self.node(graph, f"{name}/{resource}")
                    self.assertIn(f"$(S)/{PROJECT}/generate.py", producer["inputs"])
                    self.assertEqual(jar["deps"].count(producer["uid"]), 1)
                else:
                    self.assertFalse(any(node["uid"] in jar["deps"] for node in graph["graph"]
                                         if f"$(B)/{path}" in node["outputs"]))
