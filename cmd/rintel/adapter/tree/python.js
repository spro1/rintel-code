// Python for the tree-sitter adapter (grammar tree-sitter-python): the reader used when python3 is not on PATH.
// IDs and attrs follow adapter/py_adapter.py, so results do not change with the toolchain.
"use strict";
const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const vis = name => [name.startsWith("_") && !name.startsWith("__") ? "private" : "public"];
const ROUTE_VERBS = { get: "GET", post: "POST", put: "PUT", delete: "DELETE", patch: "PATCH", head: "HEAD", options: "OPTIONS", route: "ANY", api_route: "ANY", websocket: "WS" };
const STD = new Set(("abc annotationlib argparse array ast asyncio atexit base64 bdb binascii bisect builtins bz2 cProfile calendar cmath cmd code codecs codeop " +
  "collections colorsys compileall compression concurrent configparser contextlib contextvars copy copyreg csv ctypes curses dataclasses datetime dbm decimal difflib " +
  "dis doctest email encodings ensurepip enum errno faulthandler fcntl filecmp fileinput fnmatch fractions ftplib functools gc genericpath getopt getpass gettext glob " +
  "graphlib grp gzip hashlib heapq hmac html http idlelib imaplib importlib inspect io ipaddress itertools json keyword linecache locale logging lzma mailbox marshal " +
  "math mimetypes mmap modulefinder msvcrt multiprocessing netrc nt ntpath nturl2path numbers opcode operator optparse os pathlib pdb pickle pickletools pkgutil " +
  "platform plistlib poplib posix posixpath pprint profile pstats pty pwd py_compile pyclbr pydoc pydoc_data pyexpat queue quopri random re readline reprlib " +
  "resource rlcompleter runpy sched secrets select selectors shelve shlex shutil signal site smtplib socket socketserver sqlite3 ssl stat statistics string " +
  "stringprep struct subprocess symtable sys sysconfig syslog tabnanny tarfile tempfile termios textwrap threading time timeit tkinter token tokenize tomllib trace " +
  "traceback tracemalloc tty turtle types typing unicodedata unittest urllib uuid venv warnings wave weakref webbrowser winreg winsound wsgiref xml xmlrpc zipapp " +
  "zipfile zipimport zlib zoneinfo").split(" "));
// methods of the built-in containers: with an unknown receiver these almost never mean repository code (py_adapter COMMON)
const COMMON = new Set(("add append capitalize casefold center clear close copy count decode difference difference_update discard encode endswith expandtabs " +
  "extend find format format_map fromhex fromkeys get hex index insert intersection intersection_update isalnum isalpha isascii isdecimal isdigit isdisjoint " +
  "isidentifier islower isnumeric isprintable isspace issubset issuperset istitle isupper items join keys ljust lower lstrip maketrans open partition pop popitem " +
  "read remove removeprefix removesuffix replace reverse rfind rindex rjust rpartition rsplit rstrip run send setdefault sort split splitlines start startswith " +
  "stop strip swapcase symmetric_difference symmetric_difference_update title translate union update upper values write zfill constructor").split(" "));

/** Split at top-level separators (not inside brackets). */
function splitTop(s, sep) {
  const out = []; let depth = 0, start = 0;
  for (let i = 0; i < s.length; i++) {
    const ch = s[i];
    if ("[(".includes(ch)) depth++; else if ("])".includes(ch)) depth--;
    else if (ch === sep && depth === 0) { out.push(s.slice(start, i).trim()); start = i + 1; }
  }
  out.push(s.slice(start).trim());
  return out;
}
/** The class an annotation names: `Optional[User]`, `User | None`, `"User"` → User; `list[User]` stays list. */
function typeText(t) {
  if (!t) return "";
  t = (t.text || t).trim().replace(/^(["'])(.*)\1$/s, "$2");
  for (let m; (m = /^(?:typing\.)?(?:Optional|Union|ClassVar|Final|Annotated|Required|NotRequired|ReadOnly)\[(.*)\]$/s.exec(t));) t = splitTop(m[1], ",")[0];
  return splitTop(t, "|").filter(p => p !== "None")[0] || "";
}
/** The dotted name a decorator or callee expression names, calls stripped: `@app.get("/x")` → app.get (py_adapter dname). */
function dname(e) {
  while (e && e.type === "call") e = e.childForFieldName("function");
  return e && (e.type === "identifier" || e.type === "attribute") ? e.text.replace(/\s+/g, "") : "";
}
function stringValue(s) {
  if (!s || s.type !== "string" || first(s, "interpolation")) return null;
  const st = first(s, "string_start");
  if (st && /[fFbB]/.test(st.text)) return null;
  return named(s, "string_content").map(c => c.text).join("");
}
/** `@app.get("/users/{id}")`, `@bp.route("/x", methods=["GET", "POST"])`: what the endpoint detection reads. */
function routes(decs) {
  const res = [];
  for (const d of decs) {
    const e = d.namedChildren[0];
    const f = e && e.type === "call" ? e.childForFieldName("function") : null;
    const verb = f && f.type === "attribute" ? ROUTE_VERBS[f.childForFieldName("attribute").text] : null;
    const args = verb ? e.childForFieldName("arguments") : null;
    const path = args && args.namedChildren.length ? stringValue(args.namedChildren[0]) : null;
    if (!verb || path == null || !path.startsWith("/")) continue;
    let verbs = [verb];
    for (const kw of named(args, "keyword_argument")) {
      const v = kw.childForFieldName("value");
      if (kw.childForFieldName("name").text === "methods" && v && (v.type === "list" || v.type === "tuple")) {
        const vs = v.namedChildren.map(stringValue).filter(x => x != null).map(x => x.toUpperCase());
        if (vs.length) verbs = vs;
      }
    }
    for (const v of verbs) res.push({ via: v + " " + path, node: d, rule: "route-decorator", evidence: "heuristic" });
  }
  return res;
}
function params(list) {
  const res = [];
  let variadic = false;
  for (const p of list ? list.namedChildren : []) {
    if (p.type === "list_splat_pattern" || p.type === "dictionary_splat_pattern") { variadic = true; continue; }
    const name = p.type === "identifier" ? p : p.childForFieldName("name") || first(p, "identifier");
    if (!name || (p.type === "typed_parameter" && first(p, "list_splat_pattern"))) { variadic = variadic || p.type === "typed_parameter"; continue; } // *args: T
    if (name.text === "self" || name.text === "cls") continue;
    res.push({ name: name.text, type: typeText(p.childForFieldName("type")) });
  }
  return { params: res, variadic };
}
/** A def or class at module level or directly in a class body; nested ones belong to the body that holds them. */
const topLevel = n => { const p = n.parent; return !!p && (p.type === "module" || (p.type === "block" && !!p.parent && p.parent.type === "class_definition")); };

function fn(n, decs, outer) {
  const name = n.childForFieldName("name").text;
  const ctor = name === "__init__" && outer.parent && outer.parent.type === "block";
  const ps = params(n.childForFieldName("parameters"));
  return { function: { name: ctor ? "constructor" : name, kind: ctor ? "constructor" : "method", params: ps.params, variadic: ps.variadic,
    returns: typeText(n.childForFieldName("return_type")), body: n.childForFieldName("body"), modifiers: vis(name),
    annotations: decs.map(d => ({ name: dname(d.namedChildren[0]), args: {} })), routes: routes(decs) } };
}
/** The class a value assigned to a field reads as: `Repo()` → Repo, a parameter annotated `repo: Repo` → Repo. */
function valueType(v, method) {
  if (!v) return "";
  if (v.type === "call") return dname(v.childForFieldName("function"));
  if (v.type === "identifier" && method) {
    const p = (method.childForFieldName("parameters") || { namedChildren: [] }).namedChildren
      .find(p => (p.childForFieldName("name") || first(p, "identifier") || {}).text === v.text && p.childForFieldName("type"));
    return p ? typeText(p.childForFieldName("type")) : "";
  }
  return "";
}
function defOf(n) { return n.type === "decorated_definition" ? n.childForFieldName("definition") : n; }
/** Fields: class-level `x: T` / `x = v`, and `self.x = ...` anywhere in its methods (py_adapter add_class_fields, add_self_fields). */
function classFields(body) {
  const fields = new Map(), methods = new Set();
  const add = (name, type, node) => { if (!fields.has(name)) fields.set(name, { name, type, node, modifiers: vis(name) }); };
  const stmts = body ? body.namedChildren : [];
  for (const s of stmts) {
    const d = defOf(s);
    if (d && d.type === "function_definition") methods.add(d.childForFieldName("name").text);
    const a = s.type === "expression_statement" && s.namedChildren[0];
    if (a && a.type === "assignment" && a.childForFieldName("left").type === "identifier")
      add(a.childForFieldName("left").text, typeText(a.childForFieldName("type")) || valueType(a.childForFieldName("right")), s);
  }
  for (const s of stmts) {
    const m = defOf(s);
    if (!m || m.type !== "function_definition") continue;
    for (const a of m.descendantsOfType(["assignment", "augmented_assignment"])) {
      const t = a.childForFieldName("left"), o = t && t.type === "attribute" && t.childForFieldName("object");
      if (o && o.type === "identifier" && o.text === "self")
        add(t.childForFieldName("attribute").text, typeText(a.childForFieldName("type")) || (a.type === "assignment" ? valueType(a.childForFieldName("right"), m) : ""), a);
    }
  }
  return [...fields.values()].filter(f => !methods.has(f.name)); // a method wins over a field of its name
}

let dir = []; // shortcut: package() runs right before imports() for the same file (tree-adapter load order); relative imports need the file's directory
module.exports = {
  name: "python", grammar: "python", prefix: "py", exts: [".py"], overloads: false, ctorName: "__init__",
  fileFields: true, modules: true, importUses: false, common: COMMON,
  package(r, rel) {
    const p = rel.replace(/\.py$/, "").split("/");
    dir = p.slice(0, -1);
    if (p[p.length - 1] === "__init__" && p.length > 1) p.pop();
    return p.join(".");
  },
  imports(r) {
    const res = [];
    for (const st of r.descendantsOfType(["import_statement", "import_from_statement"])) {
      if (st.type === "import_statement") {
        for (const x of st.namedChildren) {
          if (x.type === "aliased_import") res.push({ name: x.childForFieldName("alias").text, path: x.childForFieldName("name").text });
          else if (x.type === "dotted_name") { const top = x.text.split(".")[0]; res.push({ name: top, path: top }); } // `import a.b` binds a
        }
        continue;
      }
      const m = st.childForFieldName("module_name");
      let from = m ? m.text : "";
      if (m && m.type === "relative_import") { // `from ..x import y`: against this file's directory
        const dots = (first(m, "import_prefix") || { text: "" }).text.length, rest = first(m, "dotted_name");
        from = [...dir.slice(0, Math.max(0, dir.length - (dots - 1))), ...(rest ? [rest.text] : [])].join(".");
      }
      if (first(st, "wildcard_import")) { res.push({ name: "*", path: from }); continue; }
      for (const x of st.namedChildren) {
        if (m && same(x, m)) continue;
        const nm = x.type === "aliased_import" ? x.childForFieldName("name") : x;
        if (nm.type !== "dotted_name") continue;
        res.push({ name: x.type === "aliased_import" ? x.childForFieldName("alias").text : nm.text, path: (from ? from + "." : "") + nm.text });
      }
    }
    return res;
  },
  lib(p) { // py_adapter ext_id: py:std/ for the standard library, py:lib/ for the rest; nothing for methods of library types
    if (p.includes("#")) return "";
    return "py:" + (STD.has(p.split(".")[0]) ? "std" : "lib") + "/" + p;
  },
  declare(n, ctx) {
    if (ctx === "body") return null; // nested defs and classes are part of the body that holds them, as in py_adapter
    const decs = n.type === "decorated_definition" ? named(n, "decorator") : [];
    const d = defOf(n);
    if (!d || !topLevel(n)) return null;
    if (d.type === "function_definition") return fn(d, decs, n);
    if (d.type === "class_definition") {
      const sc = d.childForFieldName("superclasses");
      const supers = (sc ? sc.namedChildren : []).filter(c => c.type === "identifier" || c.type === "attribute").map(c => ({ name: c.text, rel: "extends", node: c }));
      const name = d.childForFieldName("name").text, body = d.childForFieldName("body");
      return { class: { name, kind: "class", supers, fields: classFields(body), body, modifiers: vis(name),
        annotations: decs.map(x => ({ name: dname(x.namedChildren[0]), args: {} })) } };
    }
    if (n.type === "expression_statement" && n.parent.type === "module") { // module-level variables
      const a = n.namedChildren[0];
      const left = a && a.type === "assignment" ? a.childForFieldName("left") : null;
      if (left && left.type === "identifier")
        return { fields: [{ name: left.text, type: typeText(a.childForFieldName("type")) || valueType(a.childForFieldName("right")), node: n, modifiers: vis(left.text) }] };
    }
    return null;
  },
  statement: n => n.parent && n.parent.type === "module" && !/^(function_definition|class_definition|decorated_definition|import_statement|import_from_statement|future_import_statement|comment)$/.test(n.type),
  call(n) {
    if (n.type !== "call") return null;
    const f = n.childForFieldName("function"), a = n.childForFieldName("arguments");
    const args = a ? a.namedChildren.filter(c => c.type !== "comment").length : 0;
    if (f.type === "identifier") return { name: f.text, receiver: null, args, isNew: false };
    if (f.type === "attribute") {
      const name = f.childForFieldName("attribute").text;
      return { name: name === "__init__" ? "constructor" : name, receiver: f.childForFieldName("object"), args, isNew: false }; // super().__init__()
    }
    return null;
  },
  locals(n) {
    if (n.type === "assignment") {
      const l = n.childForFieldName("left");
      return l && l.type === "identifier" ? [{ name: l.text, type: typeText(n.childForFieldName("type")), init: n.childForFieldName("right") }] : null;
    }
    if (n.type === "for_statement" || n.type === "for_in_clause") { // loop variables hide module names
      const l = n.childForFieldName("left");
      return l ? (l.type === "identifier" ? [l] : l.descendantsOfType("identifier")).map(i => ({ name: i.text, type: "" })) : null;
    }
    if (n.type === "as_pattern_target") return n.descendantsOfType("identifier").map(i => ({ name: i.text, type: "" }));
    return null;
  },
  member(n) { // receiver.attr, when it is not the callee of a call
    if (n.type !== "attribute" || (n.parent && n.parent.type === "call" && same(n.parent.childForFieldName("function"), n))) return null;
    return { receiver: n.childForFieldName("object"), name: n.childForFieldName("attribute").text };
  },
  isSelf: n => n.type === "identifier" && (n.text === "self" || n.text === "cls"),
  isSuper: n => n.type === "call" && n.childForFieldName("function").type === "identifier" && n.childForFieldName("function").text === "super",
  ident(n) { // a bare name; not the attr of `x.attr` nor the name of a keyword argument
    if (n.type !== "identifier") return "";
    const p = n.parent;
    if (p && ((p.type === "attribute" && same(p.childForFieldName("attribute"), n)) || (p.type === "keyword_argument" && same(p.childForFieldName("name"), n)))) return "";
    return n.text;
  },
  logical: n => n.type === "boolean_operator" || n.type === "conditional_expression" || n.type === "for_in_clause" || n.type === "if_clause",
  block(n) {
    if (n.type !== "block") return null;
    const st = n.namedChildren.filter(c => !/comment/.test(c.type));
    const d = st[0], p = n.parent;
    if (d && p && p.type === "function_definition" && d.type === "expression_statement" && d.namedChildCount === 1 && d.namedChildren[0].type === "string") return st.slice(1); // docstring
    return st;
  },
  control(n) {
    switch (n.type) {
      case "if_statement": case "elif_clause": {
        // elif and else are siblings in this grammar: an elif's else is the clause after it
        const alt = n.type === "if_statement" ? n.namedChildren.find(c => c.type === "elif_clause" || c.type === "else_clause") : n.nextNamedSibling;
        const els = alt && (alt.type === "elif_clause" || alt.type === "else_clause") ? alt : null;
        return { k: "if", cond: n.childForFieldName("condition"), then: n.childForFieldName("consequence"),
          else: els && (els.type === "elif_clause" ? els : els.childForFieldName("body")), elseIf: !!els && els.type === "elif_clause" };
      }
      case "for_statement": case "while_statement": {
        const async = n.children.some(c => !c.isNamed && c.type === "async") ? "async " : "";
        const head = n.type === "for_statement" ? async + "for " + n.childForFieldName("left").text + " in " + n.childForFieldName("right").text : "while " + n.childForFieldName("condition").text;
        return { k: "loop", body: n.childForFieldName("body"), headText: head, cond: n.childForFieldName("condition") };
      }
      case "with_statement": {
        const async = n.children.some(c => !c.isNamed && c.type === "async") ? "async " : "";
        return { k: "block", label: async + "with " + (first(n, "with_clause") || { text: "" }).text, body: n.childForFieldName("body") };
      }
      case "try_statement": {
        const catches = n.namedChildren.filter(c => c.type === "except_clause" || c.type === "except_group_clause").map(c => {
          const b = first(c, "block");
          return { node: c, label: (b ? c.text.slice(0, b.startIndex - c.startIndex) : c.text).replace(/:\s*$/, "").trim(), body: b };
        });
        const els = first(n, "else_clause"), fin = first(n, "finally_clause");
        if (els) catches.push({ node: els, label: "else", body: els.childForFieldName("body") });
        return { k: "try", body: n.childForFieldName("body"), catches, finally: fin ? first(fin, "block") : null };
      }
      case "match_statement": {
        const b = n.childForFieldName("body");
        const cases = (b ? named(b, "case_clause") : []).map(c => {
          const body = c.childForFieldName("consequence");
          return { node: c, isDefault: false, label: (body ? c.text.slice(0, body.startIndex - c.startIndex) : c.text).replace(/:\s*$/, "").trim(), body };
        });
        return { k: "switch", subject: n.childForFieldName("subject"), cases }; // every case counts, as in py_adapter
      }
      case "return_statement": return { k: "return" };
      case "raise_statement": return { k: "throw" };
      case "break_statement": return { k: "break" };
      case "continue_statement": return { k: "continue" };
    }
    return null;
  },
};
