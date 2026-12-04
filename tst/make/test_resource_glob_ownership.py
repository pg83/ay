from base64 import b64encode

from tst.make.lib import MakeTest, PROJECT


class ResourceGlobOwnershipTest(MakeTest):
    def test_globbed_resources_are_owned_by_the_python_program_library(self):
        self.write("ya.make", """PY3_PROGRAM(resource_app)
PY_SRCS(__main__.py)
RESOURCE_FILES(PREFIX direct/ config.txt)
ALL_RESOURCE_FILES(txt PREFIX datasets/ STRIP data/ data)
ALL_RESOURCE_FILES_FROM_DIRS(PREFIX bundled/ STRIP attachments/ attachments)
END()
""")
        self.write("__main__.py", "print(42)\n")
        keys = {
            "config.txt": "direct/config.txt",
            "data/primary.txt": "datasets/primary.txt",
            "attachments/package.json": "bundled/package.json",
        }
        for path in [*keys, "data/nested/ignored.txt", "attachments/nested/ignored.json"]:
            self.write(path, "{}\n")

        graph = self.graph("--target-platform=default-linux-x86_64", "--build=release")
        prefix = f"$(B)/{PROJECT}/"
        link = self.node(graph, "resource_app")
        archive, = [node for node in graph["graph"] if any(
            path.startswith(prefix) and path.endswith(".global.a") for path in node["outputs"]
        )]
        self.assertIn(archive["outputs"][0], link["inputs"])
        self.assertIn(archive["uid"], link["deps"])
        copies = [node for node in graph["graph"] if any(
            path.startswith(prefix + "objcopy_") for path in node["outputs"]
        )]
        for path, key in keys.items():
            with self.subTest(path=path):
                producers = [node for node in copies if f"$(S)/{PROJECT}/{path}" in node["inputs"]]
                self.assertEqual(len(producers), 1, [node["outputs"] for node in producers])
                producer, = producers
                obj, = producer["outputs"]
                args = [arg for cmd in producer["cmds"] for arg in cmd["cmd_args"]]
                self.assertIn(b64encode(f"resfs/file/{key}".encode()).decode(), args)
                self.assertIn(f"resfs/src/resfs/file/{key}={PROJECT}/{path}", args)
                self.assertIn(obj, archive["inputs"])
                self.assertIn(producer["uid"], archive["deps"])
                self.assertNotIn(obj, link["inputs"])
                self.assertNotIn(producer["uid"], link["deps"])

        inputs = {path for node in copies for path in node["inputs"]}
        self.assertNotIn(f"$(S)/{PROJECT}/data/nested/ignored.txt", inputs)
        self.assertNotIn(f"$(S)/{PROJECT}/attachments/nested/ignored.json", inputs)
