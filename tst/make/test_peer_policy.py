import json

from tst.make.lib import MakeTest, PROJECT


class PeerPolicyTest(MakeTest):
    def write_policies(self, *files):
        paths = []
        for i, contents in enumerate(files):
            name = f"rules-{i}.policy"
            self.write(name, contents)
            paths.append(f"{PROJECT}/{name}")
        self.write_tree("build/internal/conf/rules.conf", "PEERDIRS_RULES_PATH=" + " ".join(paths) + "\n")

    def policy_fixture(self, rule, peer="peer"):
        self.write("rules.txt", rule + "\n")
        self.write_tree("build/internal/conf/rules.conf", f"PEERDIRS_RULES_PATH={PROJECT}/rules.txt\n")
        self.write("ya.make", f"PROGRAM(answer)\nSRCS(answer.cpp)\nPEERDIR({PROJECT}/{peer})\nEND()\n")
        self.write("answer.cpp", "int main() { return 0; }\n")
        self.write(peer + "/ya.make", "LIBRARY(value)\nSRCS(value.cpp)\nEND()\n")
        self.write(peer + "/value.cpp", "int value() { return 17; }\n")

    def test_suffix_rules_match_complete_directory_suffixes(self):
        for peer, denied in (("peer", True), ("peer/child", False)):
            with self.subTest(peer=peer):
                self.policy_fixture("DENY .* -> .*peer$", peer)
                if denied:
                    result = self.make()
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("peerdir policy", result.stderr)
                else:
                    self.node(self.graph(), peer + "/libvalue.a")

    def assert_policy_match(self, rule, peer, denied):
        self.policy_fixture(rule, peer)
        result = self.make("-k")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual("prohibited by peerdir policy and skipped" in result.stderr, denied, result.stderr)
        outputs = {out for node in json.loads(result.stdout)["graph"] for out in node.get("outputs", [])}
        self.assertEqual(any(out.endswith(f"/{PROJECT}/{peer}/libvalue.a") for out in outputs), not denied)

    def test_policy_alternatives_keep_their_own_anchors(self):
        for peer, denied in (
            ("backend/child", True),
            ("nested/alternate17", True),
            ("nested/backend", False),
            ("nested/alternate17/child", False),
            ("nested/alternate_other", False),
        ):
            with self.subTest(peer=peer):
                # The omitted policy keyword is the legacy spelling of DENY.
                self.assert_policy_match(f".* -> ^{PROJECT}/(backend)|(alternate[0-9]+)$", peer, denied)

    def test_policy_alternatives_can_match_without_a_literal_prefix(self):
        for alternate, peer in (
            ("(?i:alternate)$", "nested/ALTERNATE"),
            ("(alternate)?[0-9]+$", "nested/17"),
        ):
            with self.subTest(alternate=alternate):
                self.assert_policy_match(f"DENY .* -> {PROJECT}/(backend)|{alternate}", peer, True)

    def test_malformed_policy_rules_are_configuration_errors(self):
        for rule in ("UNKNOWN .* -> .*", "ALLOW .* => .*", "ALLOW .*"):
            with self.subTest(rule=rule):
                self.policy_fixture(rule)
                self.assertNotEqual(self.make().returncode, 0)

    def test_restricted_peer_is_rejected_and_skipped(self):
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nPEERDIR(contrib/restricted/boost/hana)\nEND()\n")
        self.write("answer.cpp", "int answer() { return 42; }\n")
        result = self.make()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("peerdir policy", result.stderr)
        self.assertIn("contrib/restricted/boost/hana", result.stderr)
        graph = self.graph("-k")
        self.node(graph, "answer.cpp.o")
        self.assertFalse(any("/contrib/restricted/boost/" in p for n in graph["graph"] for p in n["outputs"]))

    def test_allow_rule_precedes_restricted_default(self):
        self.write("ya.make", "LIBRARY()\nSRCS(answer.cpp)\nPEERDIR(library/cpp/testing/gtest)\nEND()\n")
        self.write("answer.cpp", '#include <library/cpp/testing/gtest/gtest.h>\nint answer() { return 42; }\n')
        graph = self.graph()
        inputs = self.node(graph, "answer.cpp.o")["inputs"]
        self.assertIn("$(S)/contrib/restricted/googletest/googletest/include/gtest/gtest.h", inputs)
        self.assertIn("$(S)/contrib/restricted/googletest/googlemock/include/gmock/gmock.h", inputs)

    def test_global_and_local_tiers_preserve_rule_order(self):
        self.write_policies(
            f"FALLBACK_DENY .* -> {PROJECT}/(priority_allow|provider_allow|fallback_deny)$\n"
            f"FALLBACK_ALLOW {PROJECT}$ -> {PROJECT}/(priority_deny|fallback_allow|consumer_deny)$\n"
            f"ALLOW {PROJECT}$ -> {PROJECT}/priority_allow$\n",
            f"DEFAULT .* -> {PROJECT}/(priority_allow|priority_deny)$\n"
            f"ALLOW .* -> {PROJECT}/priority_deny$\n"
            f"FALLBACK_DENY .* -> {PROJECT}/fallback_allow$\n"
            f"FALLBACK_ALLOW .* -> {PROJECT}/fallback_deny$\n",
        )
        config = self.root / "build/ymake.core.conf"
        self.write_tree("build/ymake.core.conf", config.read_text() + """
macro E2E_PEER_OVERRIDE(ARGS...) {
    _PEERDIR_TO_POLICY_OVERRIDE($ARGS)
}
""")
        providers = {
            "priority_allow": "PEERDIR_FROM_POLICY(DENY .*)\n",
            "priority_deny": "PEERDIR_FROM_POLICY(ALLOW .*)\n",
            "provider_allow": f"PEERDIR_FROM_POLICY(ALLOW other$ {PROJECT}$)\nPEERDIR_FROM_POLICY(DENY .*)\n",
            "consumer_allow": "PEERDIR_FROM_POLICY(DENY .*)\n",
            "consumer_deny": "PEERDIR_FROM_POLICY(ALLOW .*)\n",
            "fallback_allow": "",
            "fallback_deny": "",
        }
        peers = " ".join(f"{PROJECT}/{name}" for name in providers)
        self.write("ya.make", f"PROGRAM(answer)\nSRCS(answer.cpp)\nPEERDIR({peers})\n"
                   f"E2E_PEER_OVERRIDE(DENY {PROJECT}/priority_allow$ {PROJECT}/consumer_deny$)\n"
                   f"E2E_PEER_OVERRIDE(ALLOW {PROJECT}/consumer_allow$ {PROJECT}/consumer_deny$)\nEND()\n")
        self.write("answer.cpp", "int main() { return 0; }\n")
        for name, rules in providers.items():
            self.write(f"{name}/ya.make", f"LIBRARY(value)\nSRCS(value.cpp)\n{rules}END()\n")
            self.write(f"{name}/value.cpp", f"int {name}() {{ return 17; }}\n")

        result = self.make("-k")
        self.assertEqual(result.returncode, 0, result.stderr)
        diagnostics = [line for line in result.stderr.splitlines() if "prohibited by peerdir policy" in line]
        self.assertEqual(len(diagnostics), 3, result.stderr)
        outputs = {out for node in json.loads(result.stdout)["graph"] for out in node.get("outputs", [])}
        for name in providers:
            with self.subTest(peer=name):
                messages = [line for line in diagnostics if f"{PROJECT}/{name}" in line]
                if name in ("priority_deny", "consumer_deny", "fallback_deny"):
                    self.assertEqual(len(messages), 1, result.stderr)
                    self.assertEqual("and skipped" in messages[0], name == "priority_deny")
                else:
                    self.assertEqual(messages, [])
                self.assertEqual(any(out.endswith(f"/{PROJECT}/{name}/libvalue.a") for out in outputs),
                                 name != "priority_deny")

    def test_provider_rules_check_implicit_direct_peers(self):
        self.write_policies("")
        config = self.root / "build/ymake.core.conf"
        self.write_tree("build/ymake.core.conf", config.read_text() + f"""
macro E2E_IMPLICIT_PEER() {{
    PEERDIR({PROJECT}/peer)
}}
""")
        self.write("ya.make", "PROGRAM(answer)\nSRCS(answer.cpp)\nE2E_IMPLICIT_PEER()\nEND()\n")
        self.write("answer.cpp", "int main() { return 0; }\n")
        self.write("peer/ya.make", f"LIBRARY(value)\nSRCS(value.cpp)\nPEERDIR_FROM_POLICY(DENY .*)\n"
                   f"PEERDIR_FROM_POLICY(ALLOW {PROJECT}$)\nEND()\n")
        self.write("peer/value.cpp", "int value() { return 17; }\n")

        denied = self.make()
        self.assertNotEqual(denied.returncode, 0, denied.stderr)
        self.assertIn("prohibited by peerdir policy", denied.stderr)
        self.assertNotIn("and skipped", denied.stderr)

        self.write_policies(f"DENY {PROJECT}$ -> {PROJECT}/peer$\n")
        self.node(self.graph(), "peer/libvalue.a")

    def test_only_priority_rules_check_managed_transitive_peers(self):
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({PROJECT}/middle)\nEND()\n")
        self.write("Main.java", "public class Main {}\n")
        self.write("middle/ya.make", f"JAVA_LIBRARY(middle)\nJDK_VERSION(17)\nJAVA_SRCS(Middle.java)\nPEERDIR({PROJECT}/leaf)\nEND()\n")
        self.write("middle/Middle.java", "public class Middle {}\n")
        self.write("leaf/ya.make", f"JAVA_LIBRARY(leaf)\nJDK_VERSION(17)\nJAVA_SRCS(Leaf.java)\nPEERDIR_FROM_POLICY(DENY {PROJECT}$)\nEND()\n")
        self.write("leaf/Leaf.java", "public class Leaf {}\n")

        for policy in ("FALLBACK_DENY", "DENY"):
            with self.subTest(policy=policy):
                self.write_policies(f"{policy} {PROJECT}$ -> {PROJECT}/leaf$\n")
                if policy == "FALLBACK_DENY":
                    self.node(self.graph(), "leaf/leaf.jar")
                else:
                    denied = self.make()
                    self.assertNotEqual(denied.returncode, 0, denied.stderr)
                    self.assertIn("prohibited by peerdir policy. Use EXCLUDE or DEPENDENCY_MANAGEMENT", denied.stderr)

    def test_managed_direct_policy_checks_the_selected_version(self):
        proxy = "contrib/java/org/apache/commons/commons-lang3"
        selected = f"{proxy}/3.12.0"
        self.write("ya.make", f"JAVA_PROGRAM(answer)\nJDK_VERSION(17)\nJAVA_SRCS(Main.java)\nPEERDIR({proxy})\n"
                   f"DEPENDENCY_MANAGEMENT({selected})\nEND()\n")
        self.write("Main.java", "public class Main {}\n")

        for path in (proxy, selected):
            with self.subTest(path=path):
                self.write_policies(f"FALLBACK_DENY {PROJECT}$ -> {path}$\n")
                result = self.make("-k")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertNotIn("Syntax error", result.stderr)
                self.assertEqual("prohibited by peerdir policy" in result.stderr, path == selected, result.stderr)
                outputs = {out for node in json.loads(result.stdout)["graph"] for out in node.get("outputs", [])}
                self.assertTrue(any(out.endswith(f"/{selected}/commons-lang3-3.12.0.jar") for out in outputs))

    def test_makefile_cannot_set_the_private_consumer_override(self):
        self.policy_fixture("ALLOW unrelated -> .*")
        self.write("peer/ya.make", "LIBRARY(value)\nSRCS(value.cpp)\nPEERDIR_FROM_POLICY(DENY .*)\nEND()\n")
        self.write("ya.make", f"PROGRAM(answer)\nSRCS(answer.cpp)\nPEERDIR({PROJECT}/peer)\n"
                   f"SET(_PEERDIR_TO_POLICY_OVERRIDE ALLOW {PROJECT}/peer$)\nEND()\n")
        result = self.make("-k")
        self.assertIn("cannot write private variable", result.stderr)
        self.assertIn("prohibited by peerdir policy", result.stderr)

    def test_extra_boolean_setter_argument_leaves_consumer_override_in_effect(self):
        self.policy_fixture("ALLOW unrelated -> .*")
        self.write("peer/ya.make", "LIBRARY(value)\nSRCS(value.cpp)\nPEERDIR_FROM_POLICY(DENY .*)\nEND()\n")
        config = self.root / "build/ymake.core.conf"
        self.write_tree("build/ymake.core.conf", config.read_text() + f"""
macro E2E_ALLOW_PEER() {{
    _PEERDIR_TO_POLICY_OVERRIDE(ALLOW {PROJECT}/peer$)
}}
""")

        for setter in ("ENABLE", "DISABLE"):
            with self.subTest(setter=setter):
                self.write("ya.make", f"PROGRAM(answer)\nSRCS(answer.cpp)\nPEERDIR({PROJECT}/peer)\n"
                           f"E2E_ALLOW_PEER()\n{setter}(E2E_FLAG _PEERDIR_TO_POLICY_OVERRIDE)\nEND()\n")
                self.node(self.graph(), "peer/libvalue.a")
