# Unit test of py_adapter.py: runs a scan of a small inline module through the adapter, then its classes directly.
# Run: python3 -I cmd/rintel/adapter/test_py_adapter.py (adapter_py_test.go does this under go test).
import ast
import contextlib
import io
import json
import os
import sys
import tempfile
import unittest

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))  # -I leaves the script's directory off sys.path

SRC = '''class Base:
    def greet(self):
        return "hi"


class Child(Base):
    def __init__(self, repo: Base):
        self.repo = repo

    def greet(self):
        if self.repo:
            for i in range(3):
                pass
        return self.repo.greet()


def make() -> Child:
    return Child(Base())


@app.get("/x")
def handler(cb):
    cb()
'''
py_adapter = None
RECS = []


def setUpModule():
    global py_adapter
    tmp = tempfile.mkdtemp()
    with open(os.path.join(tmp, "m.py"), "w") as fh:
        fh.write(SRC)
    stdin, sys.stdin = sys.stdin, io.StringIO(json.dumps({"root": tmp, "files": ["m.py"], "emit": ["m.py"]}))
    buf = io.StringIO()
    try:
        with contextlib.redirect_stdout(buf):
            import py_adapter  # the adapter scans on import: stdin in, JSON Lines out
    finally:
        sys.stdin = stdin
    RECS.extend(json.loads(l) for l in buf.getvalue().splitlines() if l)


def refs(rel):
    return {(r["from"], r["to"], r.get("evidence")) for r in RECS if r["kind"] == "ref" and r["relation"] == rel}


class ScanOutput(unittest.TestCase):
    def test_relative_import_names_one_file(self):
        # a relative import gives the whole path: a file elsewhere that only ends the same way is not it
        py_adapter.BY_DOTTED["pkg.util"] = [(1, "third/pkg/util.py")]
        try:
            self.assertIsNone(py_adapter.find_module("pkg.util", exact=True))
            self.assertEqual(py_adapter.find_module("pkg.util"), "third/pkg/util.py")
        finally:
            del py_adapter.BY_DOTTED["pkg.util"]

    def test_header_and_symbols(self):
        self.assertEqual(RECS[0]["kind"], "header")
        self.assertEqual(RECS[0]["adapter"], "python")
        syms = {r["id"]: r for r in RECS if r["kind"] == "symbol"}
        for sid in ("py:m.py", "py:m.Base", "py:m.Child#__init__", "py:m.Child#greet", "py:m.Child#repo", "py:m.make"):
            self.assertIn(sid, syms)
        self.assertEqual(syms["py:m.Child#__init__"]["type"], "constructor")
        self.assertEqual(syms["py:m.Child#greet"]["attrs"]["m"], {"cc": 3, "nest": 2, "stmts": 4})

    def test_edges(self):
        self.assertIn(("py:m.Child", "py:m.Base", "declared"), refs("extends"))
        self.assertIn(("py:m.Child#greet", "py:m.Base#greet", "resolved"), refs("overrides"))
        # self.repo is a Base because the constructor parameter is annotated so
        self.assertIn(("py:m.Child#greet", "py:m.Base#greet", "resolved"), refs("calls"))
        self.assertIn(("py:m.make", "py:m.Child#__init__", "resolved"), refs("calls"))
        self.assertIn(("py:m.py", "py:m.handler", "heuristic"), refs("routes"))
        un = [r for r in RECS if r["kind"] == "unresolved"]
        self.assertEqual([(u["from"], u["text"], u["reason"]) for u in un], [("py:m.handler", "cb()", "dynamic-call")])

    def test_file_stats(self):
        f = next(r for r in RECS if r["kind"] == "file")
        self.assertEqual((f["lines"], f["blank"], f["comment"]), (23, 7, 0))


class Direct(unittest.TestCase):
    def setUp(self):
        self.mod = py_adapter.MODS["m.py"]

    def fn(self, name):
        return next(n for n in ast.walk(self.mod.tree) if isinstance(n, ast.FunctionDef) and n.name == name and n.lineno > 9)

    def test_mod_and_cls(self):
        m = py_adapter.Mod("m.py", ast.parse(SRC), SRC)
        m.collect()
        self.assertEqual(sorted(m.names), ["Base", "Child", "handler", "make"])
        child = m.names["Child"][1]
        self.assertEqual(child.method("greet", skip_self=True), "py:m.Base#greet")
        self.assertEqual(child.field("repo")[0], "py:m.Child#repo")

    def test_types(self):
        ty = py_adapter.Types(self.mod)
        self.assertEqual(ty.typeof(ast.parse("make()", mode="eval").body, {}, None).id, "py:m.Child")
        env = ty.params(self.fn("greet"), self.mod.names["Child"][1])
        self.assertEqual(env["self"][0], "inst")

    def test_flow(self):
        fl = py_adapter.Flow(self.mod).seq(self.fn("greet").body)
        self.assertEqual([n["k"] for n in fl], ["if", "return"])
        self.assertEqual(fl[0]["b"][0]["t"], "for i in range(3)")

    def test_scan_again(self):
        del py_adapter.out[:]
        py_adapter.Scan(self.mod).run()
        self.assertEqual([json.loads(l) for l in py_adapter.out], RECS[1:])  # same records as the scan on import


if __name__ == "__main__":
    unittest.main()
