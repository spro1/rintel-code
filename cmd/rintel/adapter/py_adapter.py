# rintel Python adapter (protocol 1). Reads one JSON request on stdin, writes JSON Lines IR on stdout.
# Standard library only (ast); nothing from the repository is imported or executed.
#
# Python has no static types, so every reference gets the strongest evidence that can be justified:
#   resolved   the name is bound by a def, class or import, or the receiver's class is known from a type hint,
#              a constructor call, or self
#   heuristic  the receiver is unknown but only a few classes in the repository define a method of that name
#              (rule "method-name")
#   unresolved a call through a parameter or variable holding a function, or too many candidates ("dynamic-call")
import ast
import builtins
import json
import os
import re
import sys

req = json.load(sys.stdin)
ROOT, EMIT = req["root"], set(req["emit"])
out = []


def put(**o):
    out.append(json.dumps(o, ensure_ascii=False))


put(kind="header", protocol=1, adapter="python", version="%d.%d" % sys.version_info[:2])

BUILTINS = set(dir(builtins))
STDLIB = set(getattr(sys, "stdlib_module_names", ())) | {"os", "sys", "re", "json", "typing", "collections", "itertools", "functools", "pathlib", "datetime", "logging", "subprocess", "asyncio", "abc", "dataclasses", "enum", "math", "time", "io", "unittest"}
# method names of the built-in containers: with an unknown receiver these almost never mean repository code
COMMON = set(dir(str)) | set(dir(list)) | set(dir(dict)) | set(dir(set)) | set(dir(bytes)) | {"get", "close", "read", "write", "open", "send", "run", "start", "stop"}
ROUTE_VERBS = {"get": "GET", "post": "POST", "put": "PUT", "delete": "DELETE", "patch": "PATCH", "head": "HEAD", "options": "OPTIONS", "route": "ANY", "api_route": "ANY", "websocket": "WS"}


def noext(rel):
    return re.sub(r"\.py$", "", rel)


def assign_targets(n, single):
    """The targets of an Assign, or of a node of type single (AnnAssign, AugAssign) with one target."""
    return n.targets if isinstance(n, ast.Assign) else [n.target] if isinstance(n, single) else []


def cls_of(t):
    return t[1] if t and t[0] == "class" else None


def class_env(env):
    return {k: v for k, v in env.items() if v[0] == "class"}


class Cls:
    def __init__(self, cid, node, mod):
        self.id, self.node, self.mod = cid, node, mod
        self.methods, self.fields, self.ftypes = {}, {}, {}  # name -> id; field name -> annotation/constructor expr

    def add_self_fields(self, m):
        for n in ast.walk(m):  # self.x = ... declares a field
            for t in assign_targets(n, (ast.AnnAssign, ast.AugAssign)):
                if isinstance(t, ast.Attribute) and isinstance(t.value, ast.Name) and t.value.id == "self":
                    self.fields.setdefault(t.attr, self.id + "#" + t.attr)
                    v = n.annotation if isinstance(n, ast.AnnAssign) else getattr(n, "value", None)
                    if v is not None:
                        self.ftypes.setdefault(t.attr, (v, m))

    def add_class_fields(self, m):
        for t in assign_targets(m, ast.AnnAssign):
            if isinstance(t, ast.Name):
                self.fields.setdefault(t.id, self.id + "#" + t.id)
                if isinstance(m, ast.AnnAssign):
                    self.ftypes.setdefault(t.id, (m.annotation, None))

    def bases(self):
        res = []
        for b in self.node.bases:
            t = self.mod.resolve_expr(b)
            if t and t[0] == "class":
                res.append(t[1])
        return res

    def mro(self, seen=None):
        seen = seen if seen is not None else set()
        if self.id in seen:
            return []
        seen.add(self.id)
        res = [self]
        for b in self.bases():
            res += b.mro(seen)
        return res

    def method(self, name, skip_self=False):
        for c in self.mro()[1 if skip_self else 0:]:
            if name in c.methods:
                return c.methods[name]
        return None

    def field(self, name):
        for c in self.mro():
            if name in c.fields:
                return c.fields[name], c
        return None, None

    def member(self, name):
        mid = self.method(name)
        if mid:
            return ("func", mid, None)
        fid, _ = self.field(name)
        return ("var", fid) if fid else None

    def ftype(self, name):
        """The repository class field name holds, when that can be justified."""
        for c in self.mro():
            if name in c.ftypes:
                return c.field_class(*c.ftypes[name])
        return None

    def field_class(self, v, meth):
        if isinstance(v, ast.Call):
            return cls_of(self.mod.resolve_expr(v.func))
        t = self.mod.resolve_expr(v)
        if t and t[0] == "class":
            return t[1]
        if isinstance(v, ast.Name) and meth is not None:  # self.repo = repo, where repo: Repo is a parameter
            return self.param_class(v.id, meth)
        return None

    def param_class(self, name, meth):
        for p in meth.args.args + meth.args.kwonlyargs:
            if p.arg == name and p.annotation is not None:
                return cls_of(self.mod.resolve_expr(p.annotation))
        return None


def member(b, attr):
    """What attribute attr of a bound name is bound to, or None."""
    if b[0] == "mod":
        return b[1].names.get(attr) or ("var", b[1].base + "." + attr)
    if b[0] in ("extmod", "pkg"):
        return ("extmod", b[1] + "." + attr)
    if b[0] == "ext":
        return ("ext", b[1] + "." + attr)
    if b[0] == "class":
        return b[1].member(attr)
    return None


def from_binding(m, sub, dotted, name):
    """What `from dotted import name` binds, given the module m and the submodule sub it may name."""
    if sub:
        return ("mod", sub)
    if m and name in m.names:
        return m.names[name]
    if m:
        return ("var", m.base + "." + name)
    return ("ext", ext_id(dotted, name))


def from_dotted(rel, st):
    """The module a `from ... import` in file rel names."""
    if not st.level:
        return st.module or ""
    # relative import: resolve against this file's directory
    parts = os.path.dirname(rel).split("/") if os.path.dirname(rel) else []
    parts = parts[: len(parts) - (st.level - 1)] if st.level > 1 else parts
    return ".".join([p for p in parts if p] + ([st.module] if st.module else []))


class Mod:
    def __init__(self, rel, tree, src):
        self.rel, self.tree, self.src = rel, tree, src
        self.base = "py:" + noext(rel)
        self.container = self.base + ".py"
        self.names = {}  # top-level name -> ("func", id, node) | ("class", Cls) | ("var", id) | ("mod", Mod) | ("ext", id) | ("extmod", dotted)
        self.imports = []

    def collect(self):
        for st in self.tree.body:
            if isinstance(st, (ast.FunctionDef, ast.AsyncFunctionDef)):
                self.names[st.name] = ("func", self.base + "." + st.name, st)
            elif isinstance(st, ast.ClassDef):
                self.collect_class(st)
            elif isinstance(st, (ast.Assign, ast.AnnAssign)):
                self.collect_var(st)

    def collect_class(self, st):
        c = Cls(self.base + "." + st.name, st, self)
        self.names[st.name] = ("class", c)
        for m in st.body:
            if isinstance(m, (ast.FunctionDef, ast.AsyncFunctionDef)):
                c.methods[m.name] = c.id + "#" + m.name
                c.add_self_fields(m)
            else:
                c.add_class_fields(m)

    def collect_var(self, st):
        for t in assign_targets(st, ast.AnnAssign):
            if isinstance(t, ast.Name):
                self.names.setdefault(t.id, ("var", self.base + "." + t.id))
                v = st.annotation if isinstance(st, ast.AnnAssign) else st.value
                VTYPES.setdefault(self.base + "." + t.id, (v, self))  # service = UserService(...) at module level

    def bind_imports(self):
        for st in ast.walk(self.tree):
            if isinstance(st, ast.Import):
                for a in st.names:
                    self.bind_import(a)
            elif isinstance(st, ast.ImportFrom):
                self.bind_from(st)

    def bind_import(self, a):
        m = find_module(a.name)
        if a.asname:
            self.names.setdefault(a.asname, ("mod", m) if m else ("extmod", a.name))
            return
        top = a.name.split(".")[0]
        tm = find_module(top)
        self.names.setdefault(top, ("mod", tm) if tm and "." not in a.name else ("extmod", top) if not m else ("pkg", top))

    def bind_from(self, st):
        dotted = from_dotted(self.rel, st)
        m = find_module(dotted, exact=bool(st.level))
        for a in st.names:
            sub = find_module((dotted + "." if dotted else "") + a.name, exact=bool(st.level))
            self.names.setdefault(a.asname or a.name, from_binding(m, sub, dotted, a.name))

    def resolve_expr(self, e, env=None):
        """What a Name or dotted attribute chain is bound to, or None."""
        if isinstance(e, ast.Name):
            if env and e.id in env:
                return env[e.id]
            return self.names.get(e.id)
        if isinstance(e, ast.Attribute):
            b = self.resolve_expr(e.value, env)
            return member(b, e.attr) if b else None
        if isinstance(e, ast.Subscript):
            return self.resolve_slice(e, env)
        if isinstance(e, ast.Constant) and isinstance(e.value, str):  # a quoted annotation
            try:
                return self.resolve_expr(ast.parse(e.value, mode="eval").body, env)
            except SyntaxError:
                return None
        return None

    def resolve_slice(self, e, env):  # Optional[X], list[X]: take the first class mentioned
        for n in ast.walk(e.slice):
            t = self.resolve_expr(n, env) if isinstance(n, (ast.Name, ast.Attribute)) else None
            if t and t[0] == "class":
                return t
        return None


def ext_id(module, name=None):
    top = (module or "").split(".")[0]
    return "py:%s/%s%s" % ("std" if top in STDLIB else "lib", module or "unknown", "." + name if name else "")


MODS, BY_DOTTED, VTYPES = {}, {}, {}
for rel in req["files"]:
    try:
        with open(os.path.join(ROOT, rel), encoding="utf-8", errors="replace") as fh:
            src = fh.read()
        MODS[rel] = Mod(rel, ast.parse(src, filename=rel), src)
    except (SyntaxError, ValueError, OSError) as e:
        sys.stderr.write("%s: %s\n" % (rel, e))
for rel, m in MODS.items():
    parts = noext(rel).split("/")
    if parts[-1] == "__init__":
        parts = parts[:-1]
    for i in range(len(parts)):  # a file is importable by every suffix of its path, shortest prefix-stripping last
        BY_DOTTED.setdefault(".".join(parts[i:]), []).append((i, m))


def find_module(dotted, exact=False):
    c = BY_DOTTED.get(dotted)
    if not c:
        return None
    c = sorted(c, key=lambda x: x[0])
    return c[0][1] if not exact or c[0][0] == 0 else None


for m in MODS.values():
    m.collect()
for m in MODS.values():
    m.bind_imports()
METHODS = {}  # method name -> ids across the repository, for the method-name rule
for m in MODS.values():
    for b in m.names.values():
        if b[0] == "class" and b[1].mod is m:
            for name, mid in b[1].methods.items():
                METHODS.setdefault(name, []).append(mid)


def complexity(fn):
    st = {"cc": 1, "max": 0, "stmts": 0}
    for c in fn.body:
        cx_walk(c, 0, st)
    return {"cc": st["cc"], "nest": st["max"], "stmts": st["stmts"]}


def cx_walk(n, depth, st):
    st["max"] = max(st["max"], depth)
    if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef, ast.Lambda)):
        add, kids = 0, cx_nested(n, depth)
    else:
        st["stmts"] += 1 if isinstance(n, ast.stmt) else 0
        add, kids = cx_branch(n, depth)
    st["cc"] += add
    for c, d in kids:
        cx_walk(c, d, st)


def cx_nested(n, depth):
    """A nested def or lambda adds nothing but its body, one level deeper; a nested class is not walked."""
    if isinstance(n, ast.ClassDef):
        return []
    return [(c, depth + 1) for c in (n.body if isinstance(n.body, list) else [n.body])]


def cx_branch(n, depth):
    """What node n adds to the cyclomatic complexity, and its children to walk with their nesting depth."""
    c = n.__class__.__name__
    if isinstance(n, ast.If):
        return 1, cx_if(n, depth)
    if isinstance(n, (ast.For, ast.AsyncFor, ast.While)):
        return 1, cx_kids(n, depth, lambda k: isinstance(k, ast.stmt))
    if isinstance(n, (ast.With, ast.AsyncWith, ast.Try)) or c in ("TryStar", "Match"):
        return 0, cx_kids(n, depth, lambda k: isinstance(k, (ast.stmt, ast.ExceptHandler)) or k.__class__.__name__ == "match_case")
    if isinstance(n, ast.ExceptHandler) or c == "match_case":
        return 1, cx_kids(n, depth, None)
    return cx_expr(n), cx_kids(n, depth, None)


def cx_kids(n, depth, deeper):
    """The children of n, one level deeper where deeper(child) holds."""
    return [(c, depth + 1 if deeper and deeper(c) else depth) for c in ast.iter_child_nodes(n)]


def cx_if(n, depth):
    kids = [(n.test, depth)] + [(c, depth + 1) for c in n.body]
    if len(n.orelse) == 1 and isinstance(n.orelse[0], ast.If):  # elif: a sibling branch
        return kids + [(n.orelse[0], depth)]
    return kids + [(c, depth + 1) for c in n.orelse]


def cx_expr(n):
    if isinstance(n, ast.BoolOp):
        return len(n.values) - 1
    if isinstance(n, ast.IfExp):
        return 1
    if isinstance(n, ast.comprehension):
        return 1 + len(n.ifs)
    return 0


LINE = re.compile(r"[^\r\n]*(?:\r\n|\r|\n)|[^\r\n]+")  # a form feed does not end a line for ast, so not str.splitlines


class Flow:
    """The body as a statement tree for the report's flowchart (k: s/if/loop/switch/try/block/return/throw/break/continue)."""

    def __init__(self, mod):
        if not hasattr(mod, "lines"):  # split once per file, not once per function or per expression
            mod.lines = mod.src.split("\n")
            mod.raw = [l.encode() for l in LINE.findall(mod.src)]  # the lines as ast counts them, in the bytes its columns count
        self.src, self.lines, self.raw, self.cnt = mod.src, mod.lines, mod.raw, 0

    @staticmethod
    def cut(s):
        s = " ".join(s.split())
        return s[:120] + "…" if len(s) > 120 else s

    @staticmethod
    def clean(o):
        return {k: v for k, v in o.items() if v != "" and v != []}

    def seg(self, n):
        try:  # as ast.get_source_segment, which splits the whole source again on every call
            ls, a, b = self.raw, n.lineno - 1, n.end_lineno - 1
            if a == b:
                return ls[a][n.col_offset:n.end_col_offset].decode()
            return (ls[a][n.col_offset:] + b"".join(ls[a + 1:b]) + ls[b][:n.end_col_offset]).decode()
        except Exception:
            return ""

    def kw(self, a, b, word):  # the line of an `else:`/`finally:` keyword, which the tree does not record
        for i in range(a, b + 1):
            if self.lines[i - 1].lstrip().startswith(word):
                return i
        return b

    def room(self, lst):  # at most 400 nodes; the first one over the cap becomes a single "…"
        self.cnt += 1
        if self.cnt == 401:
            lst.append({"k": "s", "t": "…"})
        return self.cnt <= 400

    def seq(self, stmts):
        res = []
        for n in stmts:
            if not self.room(res):
                break
            res.append(self.clean(self.one(n)))
            if isinstance(n, (ast.For, ast.AsyncFor, ast.While)) and n.orelse and self.room(res):
                res.append(self.clean({"k": "block", "l": self.kw(n.body[-1].end_lineno, n.orelse[0].lineno, "else"), "t": "else (no break)", "b": self.seq(n.orelse)}))
        return res

    def one(self, n):
        c, o = n.__class__.__name__, {"l": n.lineno}
        if isinstance(n, ast.If):
            o.update(k="if", t=self.cut(self.seg(n.test)), b=self.seq(n.body), e=self.seq(n.orelse))
        elif isinstance(n, (ast.For, ast.AsyncFor)):
            o.update(k="loop", t=self.cut(("async " if c == "AsyncFor" else "") + "for %s in %s" % (self.seg(n.target), self.seg(n.iter))), b=self.seq(n.body))
        elif isinstance(n, ast.While):
            o.update(k="loop", t=self.cut("while " + self.seg(n.test)), b=self.seq(n.body))
        elif isinstance(n, (ast.With, ast.AsyncWith)):
            o.update(self.with_(n, c))
        elif isinstance(n, ast.Try) or c == "TryStar":
            o.update(self.try_(n, c))
        elif c == "Match":
            o.update(self.match(n))
        elif isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)):  # not expanded: its first line only
            o.update(k="s", t=self.cut(self.lines[n.lineno - 1][n.col_offset:]))
        else:
            o.update(k={"Raise": "throw", "Return": "return", "Break": "break", "Continue": "continue"}.get(c, "s"), t=self.cut(self.seg(n)))
        return o

    def with_(self, n, c):
        items = ", ".join(self.seg(i.context_expr) + (" as " + self.seg(i.optional_vars) if i.optional_vars else "") for i in n.items)
        return dict(k="block", t=self.cut(("async " if c == "AsyncWith" else "") + "with " + items), b=self.seq(n.body))

    def try_(self, n, c):
        b, cs = self.seq(n.body), []
        for h in n.handlers:
            if not self.room(cs):
                break
            ht = "except" + ("*" if c == "TryStar" else "") + (" " + self.seg(h.type) if h.type else "") + (" as " + h.name if h.name else "")
            cs.append(self.clean({"t": self.cut(ht), "l": h.lineno, "b": self.seq(h.body)}))
        if n.orelse and self.room(cs):
            cs.append(self.clean({"t": "else", "l": self.kw((n.handlers[-1].end_lineno if n.handlers else n.body[-1].end_lineno), n.orelse[0].lineno, "else"), "b": self.seq(n.orelse)}))
        return dict(k="try", b=b, c=cs, f=self.seq(n.finalbody))

    def match(self, n):
        cs = []
        for mc in n.cases:
            if not self.room(cs):
                break
            cs.append(self.clean({"t": self.cut("case " + self.seg(mc.pattern) + (" if " + self.seg(mc.guard) if mc.guard else "")), "l": mc.pattern.lineno, "b": self.seq(mc.body)}))
        return dict(k="switch", t=self.cut(self.seg(n.subject)), c=cs)


def flow(mod, fn):
    body = fn.body
    if body and isinstance(body[0], ast.Expr) and isinstance(body[0].value, ast.Constant) and isinstance(body[0].value.value, str):
        body = body[1:]  # docstring
    return Flow(mod).seq(body)


def rng(n):
    start = min([n.lineno] + [d.lineno for d in getattr(n, "decorator_list", [])])
    return [start, n.col_offset + 1, getattr(n, "end_lineno", n.lineno) or n.lineno, (getattr(n, "end_col_offset", 0) or 0) + 1]


def text(mod, n):
    try:
        s = ast.get_source_segment(mod.src, n) or ""
    except Exception:
        s = ""
    return " ".join(s.split())[:120]


def dname(d):
    while isinstance(d, ast.Call):
        d = d.func
    parts = []
    while isinstance(d, ast.Attribute):
        parts.append(d.attr)
        d = d.value
    if isinstance(d, ast.Name):
        parts.append(d.id)
    return ".".join(reversed(parts))


def base_id(t):
    """The id a class base refers to, or None."""
    if not t:
        return None
    if t[0] == "class":
        return t[1].id
    if t[0] in ("ext", "var"):
        return t[1]
    if t[0] == "extmod" and "." in t[1]:
        return ext_id(*t[1].rsplit(".", 1))
    return None


def is_route(d):  # @app.get("/path"), @router.post("/x"), @app.route("/x", methods=[...])
    return isinstance(d, ast.Call) and isinstance(d.func, ast.Attribute) and d.func.attr in ROUTE_VERBS and d.args and isinstance(d.args[0], ast.Constant) and isinstance(d.args[0].value, str) and d.args[0].value.startswith("/")


def route_verbs(d):
    verbs = [ROUTE_VERBS[d.func.attr]]
    for kw in d.keywords:
        if kw.arg == "methods" and isinstance(kw.value, (ast.List, ast.Tuple)):
            verbs = [str(e.value).upper() for e in kw.value.elts if isinstance(e, ast.Constant)] or verbs
    return verbs


def local_name(n, stmts):
    """The name n binds locally: an assignment target, nested def, loop or with variable."""
    if isinstance(n, (ast.FunctionDef, ast.AsyncFunctionDef, ast.ClassDef)) and n not in stmts:
        return n.name
    if isinstance(n, ast.Name) and isinstance(n.ctx, ast.Store):
        return n.id
    return None


def receiver(node, cls):
    """What the first parameter of a method of cls is bound to: the instance, the class, or nothing for a staticmethod."""
    decs = [dname(d) for d in node.decorator_list]
    if "staticmethod" in decs:
        return None
    return ("class", cls) if "classmethod" in decs else ("inst", cls)


class Types:
    """The repository class an expression of one module is an instance of, when that can be justified."""

    def __init__(self, mod):
        self.m, self.local = mod, set()  # local: names bound in the body being scanned, which hide module-level ones

    def params(self, node, cls):
        """The environment a function body starts with: its parameters, typed by annotation, and self or cls."""
        a, env = node.args, {}
        for p in a.posonlyargs + a.args + a.kwonlyargs + ([a.vararg] if a.vararg else []) + ([a.kwarg] if a.kwarg else []):
            t = self.m.resolve_expr(p.annotation) if p.annotation else None
            env[p.arg] = ("inst", t[1]) if t and t[0] == "class" else ("param",)
        r = receiver(node, cls) if cls and a.args else None
        if r:
            env[a.args[0].arg] = r
        return env

    def typeof(self, e, env, cls):
        """The repository class an expression is an instance of, when that can be justified."""
        if isinstance(e, ast.Name):
            return self.name_type(e.id, env)
        if isinstance(e, ast.Call):
            return self.call_type(e, env, cls)
        if isinstance(e, ast.Attribute):
            owner = self.typeof(e.value, env, cls)
            return owner.ftype(e.attr) if owner else None
        return None

    def name_type(self, name, env):
        b = env.get(name)
        if b:
            return b[1] if b[0] == "inst" else None
        b = self.m.names.get(name) if name not in self.local else None
        if b and b[0] == "var" and b[1] in VTYPES:  # a module-level object: its class is what it was constructed from
            v, vm = VTYPES[b[1]]
            return cls_of(vm.resolve_expr(v.func if isinstance(v, ast.Call) else v))
        return None

    def call_type(self, e, env, cls):
        if isinstance(e.func, ast.Name) and e.func.id == "super" and cls:
            return next(iter(cls.bases()), None)
        t = self.m.resolve_expr(e.func, class_env(env))
        if t and t[0] == "class":
            return t[1]
        if t and t[0] == "func" and t[2] is not None and t[2].returns is not None:  # the callee's return annotation
            return cls_of(self.m.resolve_expr(t[2].returns))
        return None

    def bind(self, n, env, cls):
        """Record in env the class a local variable is assigned or annotated with."""
        if isinstance(n, ast.Assign) and len(n.targets) == 1 and isinstance(n.targets[0], ast.Name):
            t = self.typeof(n.value, env, cls)
            if t:
                env[n.targets[0].id] = ("inst", t)
        elif isinstance(n, ast.AnnAssign) and isinstance(n.target, ast.Name):
            t = cls_of(self.m.resolve_expr(n.annotation))
            if t:
                env[n.target.id] = ("inst", t)


def func_attrs(mod, node):
    a = node.args
    ps = [{"name": p.arg, "type": text(mod, p.annotation) if p.annotation else ""} for p in a.posonlyargs + a.args + a.kwonlyargs if p.arg not in ("self", "cls")]
    anns = [{"name": dname(d), "args": {}} for d in node.decorator_list]
    attrs = {"modifiers": vis(node.name), "annotations": anns, "params": ps, "m": complexity(node)}
    fl = flow(mod, node)
    if fl:
        attrs["flow"] = fl
    return attrs


class Out:
    """The IR records of one file: its line counts, symbols, references and unresolved calls."""

    def __init__(self, mod):
        self.m, self.rel, self.used = mod, mod.rel, set()

    def file_stats(self):
        src = self.m.src
        lines = src.split("\n")
        n = len(lines) - (1 if src.endswith("\n") else 0)
        blank = sum(1 for l in lines[:n] if not l.strip())
        comment = sum(1 for l in lines[:n] if l.strip().startswith("#"))
        put(kind="file", file=self.rel, lines=n, code=n - blank - comment, comment=comment, blank=blank)
        return n

    def symbol(self, sid, typ, parent, node, attrs):
        put(kind="symbol", id=sid, type=typ, parent=parent, file=self.rel, range=rng(node) if node is not None else [1, 1, 1, 1], attrs=attrs)

    def ref(self, frm, to, relation, node, **opt):  # opt: evidence (default "resolved"), rule, via
        if frm and to:
            o = dict(kind="ref", to=to, relation=relation, evidence=opt.get("evidence", "resolved"), file=self.rel, range=rng(node))
            o["from"] = frm
            for k in ("rule", "via"):
                if opt.get(k):
                    o[k] = opt[k]
            out.append(json.dumps(o, ensure_ascii=False))

    def use(self, frm, to, node):
        if to and to != frm and not to.startswith(frm + "#") and (frm, to) not in self.used:
            self.used.add((frm, to))
            self.ref(frm, to, "uses", node)

    def unresolved(self, frm, node, reason):
        put(**{"kind": "unresolved", "from": frm, "text": text(self.m, node), "reason": reason, "file": self.rel, "range": rng(node)})


class Refs:
    """The calls and name uses in a body of one module, resolved as far as the evidence allows."""

    def __init__(self, mod, ty, o):
        self.m, self.ty, self.o = mod, ty, o

    def use_node(self, n, frm, cls, env, local):
        if isinstance(n, ast.Name) and isinstance(n.ctx, ast.Load) and n.id not in env and n.id not in local:
            b = self.m.names.get(n.id)
            if b and b[0] in ("func", "var", "ext"):
                self.o.use(frm, b[1], n)
            elif b and b[0] == "class":
                self.o.use(frm, b[1].id, n)
        elif isinstance(n, ast.Attribute):
            self.use_attr(n, frm, cls, env)

    def use_attr(self, n, frm, cls, env):
        owner = self.ty.typeof(n.value, env, cls)
        if owner:
            fid, _ = owner.field(n.attr)
            self.o.use(frm, fid or owner.method(n.attr), n)
            return
        b = self.m.resolve_expr(n)
        if b and b[0] in ("func", "var"):
            self.o.use(frm, b[1], n)

    def call(self, n, frm, cls, env, local):
        if isinstance(n.func, ast.Name):
            self.call_name(n, frm, env, local)
        elif isinstance(n.func, ast.Attribute):
            self.call_attr(n, frm, cls, env)

    def call_name(self, n, frm, env, local):
        name = n.func.id
        if name in env:
            if env[name][0] == "param":
                self.o.unresolved(frm, n, "dynamic-call")  # a callback
            return
        if name in local:
            return  # a function defined or assigned inside this one: nothing is hidden
        b = self.m.names.get(name)
        if b:  # else a builtin, or a name we know nothing about
            self.call_bound(b, frm, n)

    def call_bound(self, b, frm, n):
        if b[0] == "func" or b[0] == "ext":
            self.o.ref(frm, b[1], "calls", n)
        elif b[0] == "class":
            init = b[1].method("__init__")
            self.o.ref(frm, init, "calls", n) if init else self.o.use(frm, b[1].id, n)
        elif b[0] == "var":
            self.o.unresolved(frm, n, "dynamic-call")  # a variable holding a callable

    def call_attr(self, n, frm, cls, env):
        f = n.func
        owner = self.ty.typeof(f.value, env, cls)
        if isinstance(f.value, ast.Name) and env.get(f.value.id, ("",))[0] == "class":
            owner = env[f.value.id][1]
        if owner:
            mid = owner.method(f.attr)
            if mid:
                self.o.ref(frm, mid, "calls", n)
            elif owner.field(f.attr)[0]:
                self.o.unresolved(frm, n, "dynamic-call")
            return  # else inherited from a base class outside the repository
        b = self.m.resolve_expr(f, class_env(env))
        if b and b[0] == "extmod":
            self.o.ref(frm, ext_id(*b[1].rsplit(".", 1)) if "." in b[1] else ext_id(b[1]), "calls", n)
        elif b:
            self.call_bound(b, frm, n)
        else:
            self.call_by_name(f.attr, frm, n)

    def call_by_name(self, attr, frm, n):
        # unknown receiver: only a method name to go on
        cands = METHODS.get(attr, [])
        if not cands or attr in COMMON or attr.startswith("__"):
            return  # no class here defines it, or the name is too common to mean anything
        if len(cands) <= 3:
            for c in cands:
                self.o.ref(frm, c, "calls", n, evidence="heuristic", rule="method-name")
        else:
            self.o.unresolved(frm, n, "dynamic-call")


class Scan:
    def __init__(self, mod):
        self.m, self.rel, self.ty, self.o = mod, mod.rel, Types(mod), Out(mod)
        self.refs = Refs(mod, self.ty, self.o)

    def run(self):
        m = self.m
        n = self.o.file_stats()
        put(kind="symbol", id=m.container, type="class", parent="", file=self.rel, range=[1, 1, max(n, 1), 1], attrs={"kind": "file", "modifiers": []})
        for st in m.tree.body:
            if isinstance(st, (ast.FunctionDef, ast.AsyncFunctionDef)):
                self.func(st, m.base + "." + st.name, m.container, None)
            elif isinstance(st, ast.ClassDef):
                self.cls(st)
            else:
                self.module_vars(st)
                self.body([st], m.container, None, {})

    def module_vars(self, st):
        for t in assign_targets(st, ast.AnnAssign):
            if isinstance(t, ast.Name):
                self.o.symbol(self.m.base + "." + t.id, "field", self.m.container, t, {"kind": "var", "type": "", "modifiers": vis(t.id)})

    def cls(self, node):
        m = self.m
        b = m.names.get(node.name, ("",))
        c = b[1] if b[0] == "class" and b[1].node is node else Cls(m.base + "." + node.name, node, m)
        self.o.symbol(c.id, "class", "", node, {"kind": "class", "modifiers": vis(node.name), "annotations": [{"name": dname(d), "args": {}} for d in node.decorator_list]})
        for b in node.bases:
            to = base_id(m.resolve_expr(b))
            if to:
                self.o.ref(c.id, to, "extends", b, evidence="declared")
        self.fields(c, node)
        for st in node.body:
            if isinstance(st, (ast.FunctionDef, ast.AsyncFunctionDef)):
                self.method(st, c)
            elif not isinstance(st, ast.ClassDef):
                self.body([st], c.id, c, {})

    def fields(self, c, node):
        for name, fid in sorted(c.fields.items()):
            if not any(isinstance(x, (ast.FunctionDef, ast.AsyncFunctionDef)) and x.name == name for x in node.body):
                self.o.symbol(fid, "field", c.id, node, {"type": "", "modifiers": vis(name)})

    def method(self, st, c):
        mid = c.id + "#" + st.name
        self.func(st, mid, c.id, c)
        sup = c.method(st.name, skip_self=True)
        if sup:
            self.o.ref(mid, sup, "overrides", st)

    def func(self, node, fid, parent, cls):
        a = node.args
        self.o.symbol(fid, "constructor" if node.name == "__init__" and cls else "method", parent, node, func_attrs(self.m, node))
        for d in node.decorator_list:
            if is_route(d):
                for v in route_verbs(d):
                    self.o.ref(self.m.container, fid, "routes", d, evidence="heuristic", rule="route-decorator", via=v + " " + d.args[0].value)
        env = self.ty.params(node, cls)
        for ann in [p.annotation for p in a.posonlyargs + a.args + a.kwonlyargs if p.annotation] + ([node.returns] if node.returns else []):
            self.types(ann, fid)
        self.body(node.body, fid, cls, env)

    def types(self, ann, frm):
        for n in ast.walk(ann):
            if isinstance(n, (ast.Name, ast.Attribute)):
                t = self.m.resolve_expr(n)
                if t and t[0] == "class":
                    self.o.use(frm, t[1].id, n)

    def body(self, stmts, frm, cls, env):
        env = dict(env)
        local = set()
        nodes = [n for st in stmts for n in ast.walk(st)]  # walked once: the three passes below see the same nodes
        for n in nodes:
            name = local_name(n, stmts)
            if name:
                local.add(name)
            self.ty.bind(n, env, cls)
        outer, self.ty.local = self.ty.local, local
        callee = set()
        for n in nodes:
            if isinstance(n, ast.Call):
                callee.add(id(n.func))
                self.refs.call(n, frm, cls, env, local)
        for n in nodes:
            if id(n) not in callee:
                self.refs.use_node(n, frm, cls, env, local)
        self.ty.local = outer


def vis(name):
    return ["private"] if name.startswith("_") and not name.startswith("__") else ["public"]


for rel in sorted(EMIT):
    if rel in MODS:
        try:
            Scan(MODS[rel]).run()
        except RecursionError as e:
            sys.stderr.write("%s: %s\n" % (rel, e))
sys.stdout.write("\n".join(out) + "\n")
