from tst.make.lib import MakeTest, PROJECT


class DocumentationPeerValidationTest(MakeTest):
    def test_docs_reports_unresolved_peers(self):
        self.write(".yfm", "title: Answer\n")
        self.write("file.txt", "not a directory\n")
        self.write("moduleless/ya.make", "RECURSE()\n")
        self.write("resources/ya.make", "RESOURCES_LIBRARY()\nEND()\n")
        self.write("schema/ya.make", "PROTO_LIBRARY()\nSRCS(answer.proto)\nEND()\n")
        self.write("schema/answer.proto", 'syntax = "proto3";\nmessage Answer {}\n')
        for peer, diagnostic in (
            (f"{PROJECT}/missing", "PEERDIR to missing directory"),
            (f"{PROJECT}/moduleless", "No modules for PEERDIR"),
            (f"{PROJECT}/file.txt", "PEERDIR to non-directory"),
            (PROJECT, "has PEERDIR to its own dir"),
            (f"{PROJECT}/schema", "prohibited by incompatible tags and skipped"),
            (f"{PROJECT}/resources", "prohibited by incompatible tags and skipped"),
        ):
            with self.subTest(peer=peer):
                self.write("ya.make", f"DOCS()\nPEERDIR({peer})\nEND()\n")
                result = self.make()
                self.assertNotEqual(result.returncode, 0, result.stderr)
                self.assertIn(peer, result.stderr)
                self.assertIn(diagnostic, result.stderr)
                if peer in (f"{PROJECT}/schema", f"{PROJECT}/resources"):
                    self.assertIn("PEERDIR from module tagged DOCSLIB_INTERNAL", result.stderr)

    def test_proto_docs_peer_requires_the_documentation_variant(self):
        self.write("ya.make", f"PROTO_LIBRARY()\nONLY_TAGS(DOCS_PROTO)\nSRCS(answer.proto)\nPEERDIR({PROJECT}/schema)\nEND()\n")
        self.write("schema/ya.make", "PROTO_LIBRARY()\nSRCS(answer.proto)\nEND()\n")
        for directory in ("", "schema/"):
            self.write(f"{directory}answer.proto", 'syntax = "proto3";\nmessage Answer {}\n')
        result = self.make()
        self.assertNotEqual(result.returncode, 0, result.stderr)
        self.assertIn("PEERDIR from module tagged DOCS_PROTO", result.stderr)
        self.assertIn(f"{PROJECT}/schema", result.stderr)
        self.assertIn("prohibited by incompatible tags and skipped", result.stderr)

    def test_native_libraries_cannot_supply_documentation_peer_variants(self):
        self.write("ya.make", f"DOCS_LIBRARY(answer)\nPEERDIR({self.project_name}/native)\nSRCS(index.md)\nEND()\n")
        self.write("index.md", "# Answer\n")
        self.write("native/ya.make", "LIBRARY()\nSRCS(answer.cpp)\nEND()\n")
        self.write("native/answer.cpp", "int answer() { return 42; }\n")
        self.assertNotEqual(self.make().returncode, 0)
