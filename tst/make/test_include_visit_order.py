import shutil
from pathlib import PurePosixPath

from tst.make.lib import MakeTest


class IncludeVisitOrderTest(MakeTest):
    def project_inputs(self, graph, output):
        prefix = f"$(S)/{self.project_name}/"
        return [
            path.removeprefix(prefix)
            for path in self.node(graph, output)["inputs"]
            if path.startswith(prefix)
        ]

    def test_acyclic_includes_follow_first_visit_order(self):
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        chain = ["outer.h", "inner/z.h", "inner/a.h", "inner/y.h", "inner/b.h",
                 "inner/x.h", "inner/c.h", "inner/w.h", "inner/d.h", "inner/v.h"]
        self.write("main.cpp", '#include "outer.h"\n#include "outer.h"\n')
        for header, child in zip(chain, chain[1:]):
            include = PurePosixPath(child).relative_to(PurePosixPath(header).parent)
            self.write(header, f'#pragma once\n#include "{include}"\n')
        self.write(chain[-1], "#pragma once\n")

        self.assertEqual(self.project_inputs(self.graph(), "main.cpp.o"), ["main.cpp", *chain])

    def test_sibling_include_edges_are_ordered_before_visiting_their_children(self):
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(main.cpp)\nEND()\n")
        self.write("main.cpp", '#include "outer.h"\n#include "inner/a.h"\n#include "last.h"\n')
        self.write("outer.h", '#pragma once\n#include "inner/z.h"\n')
        self.write("last.h", '#pragma once\n#include "inner/b.h"\n')
        self.write("inner/a.h", '#pragma once\n#include "b.h"\n')
        self.write("inner/b.h", "#pragma once\n")
        self.write("inner/z.h", '#pragma once\n#include "a.h"\n')

        self.assertEqual(self.project_inputs(self.graph(), "main.cpp.o"),
                         ["main.cpp", "inner/a.h", "inner/b.h", "last.h", "outer.h", "inner/z.h"])

    def test_equal_include_sets_can_have_different_visit_orders(self):
        self.write("ya.make", "LIBRARY()\nNO_PLATFORM()\nSRCS(first.cpp second.cpp)\nEND()\n")
        self.write("first.cpp", '#include "z.h"\n')
        self.write("second.cpp", '#include "a.h"\n#include "z.h"\n')
        self.write("a.h", "#pragma once\n")
        self.write("z.h", '#pragma once\n#include "a.h"\n')

        graph = self.graph()
        self.assertEqual(self.project_inputs(graph, "first.cpp.o"), ["first.cpp", "z.h", "a.h"])
        self.assertEqual(self.project_inputs(graph, "second.cpp.o"), ["second.cpp", "a.h", "z.h"])

    def test_include_cycle_uses_first_root_visited(self):
        for module, source, header in (
            ("alpha", "main.cpp", "first.h"),
            ("beta", "other.cpp", "deep/second.h"),
        ):
            self.write(f"{module}/ya.make", f"LIBRARY()\nNO_PLATFORM()\nSRCS({source})\nEND()\n")
            self.write(f"{module}/{source}", f'#include "../{header}"\n')
        self.write("first.h", '#pragma once\n#include "deep/second.h"\n')
        self.write("deep/second.h", '#pragma once\n#include "../first.h"\n#include "../aaa.h"\n')
        self.write("aaa.h", "#pragma once\n")

        for roots, headers in (
            ("alpha beta", ["first.h", "deep/second.h", "aaa.h"]),
            ("beta alpha", ["deep/second.h", "aaa.h", "first.h"]),
        ):
            with self.subTest(roots=roots):
                self.write("ya.make", f"RECURSE({roots})\n")
                shutil.rmtree(self.work / "build", ignore_errors=True)
                graph = self.graph()
                for source in ("alpha/main.cpp", "beta/other.cpp"):
                    self.assertEqual(self.project_inputs(graph, f"{source}.o"), [source, *headers])
