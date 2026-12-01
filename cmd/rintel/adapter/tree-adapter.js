// rintel tree-sitter adapter (protocol 1): the languages without a compiler adapter, read through web-tree-sitter and
// prebuilt grammars. Reads one JSON request on stdin, writes JSON Lines IR on stdout. Nothing from the repository is
// compiled, imported or run.
//
// Syntax only, so every reference gets the strongest evidence that can be justified, as in the Python adapter:
//   resolved   the name is bound by a declaration in scope, an import, or the declared type of the receiver
//   heuristic  the receiver's type is unknown but only a few repository classes define a method of that name
//              (rule "method-name"), or only a few repository functions carry the name (rule "function-name")
//   unresolved too many candidates ("dynamic-call")
// A name nothing in the repository declares (a library or the standard library) is not recorded.
//
// Each language is a module in langs/: how its declarations, calls and control flow look in its grammar.
"use strict";
const fs = require("fs");
const path = require("path");

const DIR = __dirname;
const { Parser, Language } = require(path.join(DIR, "tree-sitter", "web-tree-sitter.cjs"));
const req = JSON.parse(fs.readFileSync(0, "utf8"));
const root = req.root;
const emitSet = new Set(req.emit);
const out = [];
const put = o => out.push(JSON.stringify(o));
const lib = (L, p) => (L.lib ? L.lib(p) : L.prefix + ":lib/" + p); // the id of a name outside the repository; "" drops it
const LANGS = fs.readdirSync(path.join(DIR, "langs")).filter(f => f.endsWith(".js")).sort().map(f => require(path.join(DIR, "langs", f)));
const byExt = new Map();
for (const L of LANGS) for (const e of L.exts) byExt.set(e, L);
// `.h` is C unless it reads like C++: the C grammar loses every class in a C++ header
const CPP_HEADER = /^\s*(class|namespace|template\s*<)\b|\b(public|private|protected)\s*:|::/m;
const langOf = (rel, src) => (path.extname(rel).toLowerCase() === ".h" && CPP_HEADER.test(src) && byExt.get(".hpp")) || byExt.get(path.extname(rel).toLowerCase());

const FLOW_CAP = 400;
const JUMPS = new Set(["return", "throw", "break", "continue"]);
// names so common on unrelated types that a method-name guess would mostly be wrong
const COMMON = new Set(["get", "set", "add", "put", "remove", "contains", "size", "length", "count", "isEmpty", "empty", "clear", "toString",
  "to_s", "equals", "hashCode", "hash", "compareTo", "close", "open", "read", "write", "run", "call", "apply", "map", "filter", "each", "new",
  "init", "update", "delete", "find", "first", "last", "push", "pop", "append", "insert", "keys", "values", "join", "split", "format", "parse",
  "clone", "copy", "iter", "next", "len", "unwrap", "expect", "into", "from", "as_str", "to_string", "Equals", "ToString", "GetHashCode", "Dispose"]);

// ---- small helpers
const clean = t => { t = t.replace(/\s+/g, " ").trim(); return t.length > 120 ? t.slice(0, 120) + "…" : t; };
const rng = n => [n.startPosition.row + 1, n.startPosition.column + 1, n.endPosition.row + 1, n.endPosition.column + 1];
const noExt = rel => rel.replace(/\.[^./]+$/, "");
/** The module name a file stands for: its base name, or its directory for Rust mod.rs / JS index / Python __init__. */
const modName = rel => { const p = noExt(rel).split("/"), b = p.pop(); return /^(mod|index|__init__)$/.test(b) && p.length ? p.pop() : b; };
/** The plain name inside a written type: `List<User>?` → List, `&mut Repo` → Repo, `com.acme.User` → User. */
function simpleType(t) {
  if (!t) return "";
  t = t.replace(/<.*$/s, "").replace(/\[.*$/s, "").replace(/[?*&!]/g, " ").replace(/\b(mut|const|dyn|impl|ref|out|in|readonly|volatile|struct|class|enum|unsigned|signed)\b/g, " ").trim();
  const parts = t.split(/::|\.|\\|\s+/).filter(Boolean);
  return parts.length ? parts[parts.length - 1] : "";
}

// ---- the index of every declaration in the analyzed files
class Cls {
  constructor(file, name, decl, outer) {
    this.file = file; this.name = name; this.decl = decl; this.outer = outer;
    this.id = outer ? outer.id + "." + name : file.base + (file.base.endsWith(":") ? "" : ".") + name; // `java:` + Name in the default package
    this.methods = new Map(); // name -> [Fn]
    this.fields = new Map();  // name -> {id, type}
    this.supers = [];          // [{cls, rel, evidence, rule, node}]
    this.libSupers = [];       // [{id, rel, node}]: supertypes outside the repository, for languages that can name them
  }
  method(name, arity) { // own or inherited from a repository supertype
    for (const c of this.chain()) {
      const fs = c.methods.get(name);
      if (fs && fs.length) return byArity(fs, arity);
    }
    return null;
  }
  field(name) { for (const c of this.chain()) { const f = c.fields.get(name); if (f) return f; } return null; }
  chain() {
    const seen = new Set(), order = [];
    const walk = c => { if (seen.has(c)) return; seen.add(c); order.push(c); for (const s of c.supers) walk(s.cls); };
    walk(this);
    return order;
  }
}
/** Overloads: keep those that take this many arguments when that narrows it down. */
function byArity(fns, arity) {
  if (fns.length < 2 || arity == null) return fns;
  const fit = fns.filter(f => f.arity === arity || f.variadic);
  return fit.length ? fit : fns;
}

const files = [];
const classesByName = new Map(); // simple name -> [Cls]
const fnsByName = new Map();     // free function name -> [Fn]
const methodsByName = new Map(); // method name -> [Fn]
const extensions = new Map();    // functions declared on a type outside the repository (Kotlin `fun Int.label()`) -> [Fn]
const push = (m, k, v) => { if (!m.has(k)) m.set(k, []); m.get(k).push(v); };

async function load() {
  await Parser.init({ locateFile: f => path.join(DIR, "tree-sitter", f) });
  const parsers = new Map();
  for (const rel of req.files) {
    if (!byExt.has(path.extname(rel).toLowerCase())) continue;
    let src;
    try { src = fs.readFileSync(path.join(root, rel), "utf8"); } catch { continue; }
    const L = langOf(rel, src);
    if (!parsers.has(L)) {
      const p = new Parser();
      p.setLanguage(await Language.load(path.join(DIR, "tree-sitter", "grammars", L.grammar + ".wasm")));
      parsers.set(L, p);
    }
    const tree = parsers.get(L).parse(src);
    const r = tree.rootNode;
    const pkg = L.package ? L.package(r, rel) : "";
    // file-scoped IDs by default (TypeScript, Python style); a module may name them after the package instead (Java, Go)
    const ids = L.fileIds ? L.fileIds(rel, pkg, root) : { base: L.prefix + ":" + noExt(rel), container: L.prefix + ":" + rel };
    const file = { rel, L, tree, root: r, base: ids.base, container: ids.container, pkg: ids.pkg || pkg,
      imports: new Map(), wild: [], classes: [], fns: [], free: new Map(), vars: new Map(), stmts: [] };
    // name "*": every type of that namespace or package (C# `using A.B;`, Kotlin and Scala `import a.b.*`)
    for (const im of L.imports ? L.imports(r) : []) if (im.name === "*") file.wild.push(im.path); else file.imports.set(im.name, im.path);
    files.push(file);
    collect(file, r, null);
  }
}

/** Declarations under node: classes, their members, free functions; nothing inside a function body. */
function collect(file, node, cls) {
  const todo = [[node, cls]]; // a stack, not recursion: deep expressions at file level must not overflow
  while (todo.length) {
    const [parent, owner] = todo.pop();
    const later = [];
    for (const n of parent.namedChildren) {
      const d = file.L.declare(n, owner ? "class" : "file");
      if (!d) { if (owner == null && file.L.statement && file.L.statement(n)) file.stmts.push(n); later.push([n, owner]); continue; }
      if (d.class) {
        const c = new Cls(file, d.class.name, { ...d.class, node: n }, owner);
        file.classes.push(c);
        push(classesByName, c.name, c);
        for (const f of d.class.fields || []) addField(c, f);
        if (d.class.body) later.push([d.class.body, c]);
        for (const m of d.class.members || []) { const dm = file.L.declare(m, "class"); if (dm && dm.function) addFn(file, dm.function, m, c); }
      } else if (d.function) {
        addFn(file, d.function, n, owner);
      } else if (d.fields) {
        if (owner) for (const f of d.fields) addField(owner, f);
        else if (file.L.fileFields) { // module-level variables (Python, Go): fields of the file, their initializers run as script code
          for (const f of d.fields) file.vars.set(f.name, { id: file.base + "." + f.name, type: simpleType(f.type), decl: f });
          if (file.L.statement && file.L.statement(n)) file.stmts.push(n);
        }
      } else if (d.namespace) {
        later.push([d.namespace, owner]);
      }
    }
    for (let i = later.length - 1; i >= 0; i--) todo.push(later[i]);
  }
}
function addField(cls, f) { cls.fields.set(f.name, { id: cls.id + "#" + f.name, type: simpleType(f.type), decl: f }); }
function addFn(file, d, node, cls) {
  const fn = { name: d.name, kind: d.kind || "method", file, node, d, cls, owner: d.owner || "", arity: (d.params || []).length,
    variadic: !!d.variadic, params: (d.params || []).map(p => ({ name: p.name || "", type: p.type || "" })) };
  file.fns.push(fn);
  if (!cls && !fn.owner) { push(fnsByName, fn.name, fn); push(file.free, fn.name, fn); }
}

/** After every file is read: attach out-of-class methods to their type, give ids, resolve supertypes. */
function link() {
  for (const file of files) for (const fn of file.fns) {
    if (!fn.cls && fn.owner) fn.cls = typeIn(file, fn.owner).cls || null; // Rust impl blocks, C++ A::f
    if (fn.cls) push(fn.cls.methods, fn.name, fn);
    else if (fn.owner) push(extensions, fn.name, fn);
  }
  for (const file of files) for (const fn of file.fns) {
    const holder = fn.cls ? fn.cls.id + "#" : file.base + ".";
    const many = (fn.cls ? fn.cls.methods.get(fn.name) : file.free.get(fn.name) || []).length > 1;
    const name = fn.kind === "constructor" ? file.L.ctorName || "constructor" : fn.name;
    // overloads tell apart by parameter types; Java writes them on every method, as javac does: f(), f(String)
    const sig = file.L.signatures === "always" || (many && file.L.overloads);
    const sigType = file.L.sigType || simpleType; // Java keeps arrays in the signature: f(String[])
    fn.id = holder + name + (sig ? "(" + fn.params.map(p => sigType(p.type)).join(",") + ")" : "");
    if (file.L.packageScope && !fn.cls && !fn.owner && fn.name === "init") fn.id = file.container + "#init"; // Go: a package has many
    if (fn.cls) push(methodsByName, fn.name, fn);
  }
  for (const file of files) for (const c of file.classes) for (const s of c.decl.supers || []) {
    const t = typeIn(file, s.name, c);
    if (t.cls && t.cls !== c) c.supers.push({ cls: t.cls, rel: s.rel || (t.cls.decl.kind === "interface" || t.cls.decl.kind === "trait" ? "implements" : "extends"), evidence: t.evidence, rule: t.rule, node: s.node });
    else if (!t.cls && file.L.externalType) c.libSupers.push({ id: file.L.externalType(s.name, s.node), rel: s.rel || "extends", node: s.node }); // Spring Data: `extends JpaRepository<User, Long>`
  }
  // Go: a type implements every repository interface whose methods it has; nothing declares it
  for (const file of files) if (file.L.packageScope) for (const c of file.classes) if (c.decl.kind !== "interface")
    for (const i of files.flatMap(f => f.classes).filter(i => i.decl.kind === "interface" && i.methods.size))
      if (!c.supers.some(s => s.cls === i) && i.chain().every(x => [...x.methods.keys()].every(m => c.method(m)))) c.supers.push({ cls: i, rel: "implements", evidence: "resolved", implied: true });
  // a field's type is read where the field is declared, with that file's imports (C++ members defined in another file)
  for (const file of files) for (const f of [...file.classes.flatMap(c => [...c.fields.values()].map(f => [f, c])), ...[...file.vars.values()].map(v => [v, null])]) {
    const t = typeIn(file, f[0].decl.type, f[1]);
    if (t.cls && t.evidence === "resolved") f[0].type = t.cls;
  }
}

/** The repository class a written type name means in this file: nested or same file, imported, same package, unique. */
function typeIn(file, written, from) {
  if (written instanceof Cls) return { cls: written, evidence: "resolved" }; // already resolved where it was declared
  if (file.L.packageScope && /\//.test(written || "")) return { external: written }; // a library type envType named by its import path
  const q = file.L.packageScope && /^[*&\s]*(\w+)\.(\w+)$/.exec(written || ""); // Go `store.User`: a type of the imported package
  if (q && file.imports.has(q[1])) {
    const hit = (classesByName.get(q[2]) || []).filter(c => c.file.pkg === file.imports.get(q[1]));
    return hit.length === 1 ? { cls: hit[0], evidence: "resolved" } : { external: q[2] };
  }
  let name = simpleType(written);
  if (!name) return {};
  const imp = file.imports.get(name);
  if (imp != null && simpleType(imp) !== name && !(classesByName.get(name) || []).some(c => c.file === file)) name = simpleType(imp); // an alias: `use A\B as C`, `import a.B as C`
  for (let c = from; c; c = c.outer) for (const x of file.classes) if (x.outer === c && x.name === name) return { cls: x, evidence: "resolved" };
  const all = classesByName.get(name) || [];
  if (!all.length) return { external: name };
  const local = all.filter(c => c.file === file);
  if (local.length) return { cls: local[0], evidence: "resolved" };
  if (imp != null) {
    const hit = all.filter(c => (c.file.pkg ? c.file.pkg + "." + c.name : c.name) === imp || imp.endsWith("." + c.name) || imp.endsWith("::" + c.name) || imp.endsWith("\\" + c.name));
    if (hit.length === 1) return { cls: hit[0], evidence: "resolved" };
  }
  const pkg = all.filter(c => c.file.pkg && c.file.pkg === file.pkg);
  if (pkg.length === 1) return { cls: pkg[0], evidence: "resolved" };
  const wild = all.filter(c => c.file.pkg && file.wild.includes(c.file.pkg));
  if (wild.length === 1) return { cls: wild[0], evidence: "resolved" };
  if (all.length === 1) return { cls: all[0], evidence: file.L.packages === false ? "resolved" : "heuristic", rule: "type-name" };
  return {};
}

// ---- output for one file
let cur; // { file, used: Set }
function symbol(id, type, parent, node, attrs) { put({ kind: "symbol", id, type, parent, file: cur.file.rel, range: rng(node), attrs }); }
function ref(from, to, relation, node, evidence, rule, via) {
  if (!from || !to || from === to) return;
  if (relation === "uses") { const k = from + "|" + to; if (cur.used.has(k)) return; cur.used.add(k); }
  put({ kind: "ref", from, to, via, relation, evidence, rule, file: cur.file.rel, range: rng(node) });
}
/** Go: the import path a receiver like `store` in `store.NewMemory()` names, when it is an imported package. */
const pkgOf = (rid, env) => (cur.file.L.packageScope && rid && !env.has(rid) && cur.file.imports.has(rid) ? cur.file.imports.get(rid) : null);
const pkgFns = (p, name) => (fnsByName.get(name) || []).filter(f => f.file.pkg === p);
const pkgVar = (p, name) => { for (const f of files) if (f.pkg === p && f.vars.has(name)) return f.vars.get(name); return null; };
/** The type a variable holds, for the environment; Go resolves `store.User` here, where the file's imports are known. */
function envType(written, cls) {
  if (written instanceof Cls) return written;
  if (cur.file.L.packageScope && written) {
    const t = typeIn(cur.file, written, cls);
    if (t.cls) return t.cls;
    const q = /^[*&\s]*(\w+)\.(\w+)$/.exec(written);
    if (q && cur.file.imports.has(q[1])) return cur.file.imports.get(q[1]) + "." + q[2]; // a library type, named as the compiler adapter does: net/http.Request
  }
  return simpleType(written);
}
function unresolved(from, node, reason) { put({ kind: "unresolved", from, text: clean(node.text), reason, file: cur.file.rel, range: rng(node) }); }

function emitFile(file) {
  cur = { file, used: new Set() };
  const L = file.L, counts = lineCounts(file.root);
  put({ kind: "file", file: file.rel, ...counts });
  if (file.container) symbol(file.container, "class", "", file.root, { kind: "file", modifiers: [] }); // Java has no file symbol
  for (const c of file.classes) emitClass(c);
  for (const v of file.vars.values()) symbol(v.id, "field", file.container, v.decl.node || file.root, { kind: v.decl.kind || "var", type: v.decl.type || "", modifiers: v.decl.modifiers || [] });
  for (const fn of file.fns) emitFn(fn);
  const env = new Map();
  for (const st of file.stmts) body(st, file.container, null, env); // script-level code: Ruby, PHP, Kotlin scripts
  for (const [, p] of file.imports) if (!classesByName.has(simpleType(p)) && L.importUses !== false) ref(file.container, lib(L, p), "uses", file.root, "declared");
  for (const p of file.wild) if (!files.some(f => f.pkg === p) && L.importUses !== false) ref(file.container, lib(L, p), "uses", file.root, "declared");
}
function emitClass(c) {
  const d = c.decl;
  symbol(c.id, "class", c.outer ? c.outer.id : "", d.node, { kind: d.kind || "class", modifiers: d.modifiers || [], ...(d.annotations ? { annotations: d.annotations } : {}), ...d.attrs });
  for (const s of c.supers) ref(c.id, s.cls.id, s.rel, s.node || d.node, s.evidence === "heuristic" ? "heuristic" : s.implied ? "resolved" : "declared", s.rule);
  for (const s of c.libSupers) if (s.id) ref(c.id, s.id, s.rel, s.node || d.node, "declared");
  for (const [name, f] of c.fields) {
    symbol(f.id, "field", c.id, f.decl.node || d.node, { type: f.decl.type || "", modifiers: f.decl.modifiers || [], ...f.decl.attrs });
    typeUse(c.id, f.decl.type, f.decl.node || d.node, c);
  }
}
function emitFn(fn) {
  const L = fn.file.L, d = fn.d, parent = fn.cls ? fn.cls.id : fn.file.container;
  const attrs = { modifiers: d.modifiers || [], params: fn.params, ...(d.annotations ? { annotations: d.annotations } : {}), ...(d.returns ? { returns: d.returns } : {}) };
  Object.assign(attrs, d.attrs); // what the language knows better: qualified types, `synthetic`, parameter annotations
  if (d.body) { attrs.m = measure(L, d.body); attrs.flow = flow(L, d.body, d.expr); }
  symbol(fn.id, fn.kind === "constructor" ? "constructor" : "method", parent, fn.node, attrs);
  for (const r of d.routes || []) ref(fn.file.container, fn.id, "routes", r.node, r.evidence || "heuristic", r.rule, r.via); // via: "GET /path"
  if (fn.cls) overrides(fn);
  const env = new Map(fn.params.map(p => [p.name, envType(p.type, fn.cls)]));
  for (const p of fn.params) typeUse(fn.id, p.type, fn.node, fn.cls);
  typeUse(fn.id, d.returns, fn.node, fn.cls);
  if (d.body) body(d.body, fn.id, fn.cls, env);
}
function overrides(fn) {
  for (const s of fn.cls.supers) {
    const hit = s.cls.method(fn.name, fn.arity);
    if (hit) { for (const h of hit) ref(fn.id, h.id, "overrides", fn.node, "resolved"); return; }
  }
}
function typeUse(from, written, node, cls) {
  if (!written) return;
  const t = typeIn(cur.file, written, cls);
  if (t.cls) ref(from, t.cls.id, "uses", node, t.evidence, t.rule);
}

// ---- function bodies: calls and type uses
function body(node, from, cls, env) {
  const L = cur.file.L;
  const stack = [node];
  while (stack.length) {
    const n = stack.pop();
    if (n !== node && L.declare(n, "body")) { const d = L.declare(n, "body"); if (d.function || d.class) continue; } // nested declarations are emitted on their own
    const loc = L.locals ? L.locals(n) : null;
    if (loc) for (const v of loc) { const t = v.type ? envType(v.type, cls) : v.init ? exprType(v.init, cls, env) : ""; env.set(v.name, t); if (v.type) typeUse(from, v.type, n, cls); }
    const c = L.call(n);
    if (c) call(c, n, from, cls, env);
    else fieldUse(n, from, cls, env);
    for (let i = n.namedChildCount - 1; i >= 0; i--) stack.push(n.namedChild(i));
  }
}
/** A member of cls, or (Java inner and nested classes) of a class it is declared in. */
function inScope(L, cls, get) {
  for (let c = cls; c; c = L.outerMembers ? c.outer : null) { const x = get(c); if (x) return x; }
  return null;
}
/** A field read or written: a bare name that is a field of this class, or `receiver.name` on a known type. */
function fieldUse(n, from, cls, env) {
  const L = cur.file.L;
  const id = L.ident ? L.ident(n) : (n.type === "identifier" ? n.text : "");
  if (id) {
    const f = cls && !env.has(id) && inScope(L, cls, k => k.field(id));
    const v = !f && !env.has(id) && (cur.file.vars.get(id) || (L.packageScope && pkgVar(cur.file.pkg, id))); // Go: any file of the package
    if (f || v) ref(from, (f || v).id, "uses", n, "resolved");
    else if (L.uniformAccess && cls && !env.has(id)) parenless(cls, id, from, n, "resolved");
    return;
  }
  const m = L.member && L.member(n);
  if (!m) return;
  const p = pkgOf(L.ident ? L.ident(m.receiver) : "", env); // Go `store.ErrNotFound`, `http.StatusNotFound`
  if (p != null) { const v = pkgVar(p, m.name); if (v) ref(from, v.id, "uses", n, "resolved"); else if (!files.some(f => f.pkg === p)) ref(from, lib(L, p + "." + m.name), "uses", n, "resolved"); return; }
  const rid = L.ident ? L.ident(m.receiver) : "", bare = rid && !env.has(rid) && !(cls && cls.field(rid)) && !cur.file.vars.has(rid);
  const mod = bare && moduleOf(cur.file, rid);
  if (mod) { const v = mod.vars.get(m.name); if (v) ref(from, v.id, "uses", n, "resolved"); return; } // module.VAR
  const t = typeIn(cur.file, exprType(m.receiver, cls, env) || (bare ? rid : ""), cls); // or a static field: Type.FIELD
  const f = t.cls && t.cls.field(m.name);
  if (f) ref(from, f.id, "uses", n, t.evidence === "heuristic" ? "heuristic" : "resolved", t.rule);
  else if (L.uniformAccess && t.cls) parenless(t.cls, m.name, from, n, t.evidence === "heuristic" ? "heuristic" : "resolved", t.rule);
}
/** Scala's uniform access: `x.total` or a bare `total` calls a method declared without parameters. */
function parenless(cls, name, from, n, evidence, rule) {
  for (const f of (cls.method(name, 0) || []).filter(f => f.arity === 0)) ref(from, f.id, "calls", n, evidence, rule);
}
/** The type an expression has when it can be read off the syntax: `this`, a typed variable, `new T()`, `T(...)`. */
function exprType(e, cls, env) {
  const L = cur.file.L;
  if (!e) return "";
  if (L.isSelf && L.isSelf(e)) return cls ? cls.name : "";
  if (L.isSuper && L.isSuper(e)) { const s = cls && (cls.supers.find(x => x.rel === "extends") || cls.supers[0]); return s ? s.cls : ""; } // `base.M()`, `super.m()`
  const id = L.ident ? L.ident(e) : (e.type === "identifier" ? e.text : "");
  if (id) {
    if (env.has(id)) return env.get(id);
    const f = cls && cls.field(id);
    if (f) return f.type;
    if (cur.file.vars.has(id)) return cur.file.vars.get(id).type;
    if (classesByName.has(id)) return "";
  }
  if (L.exprType) { const t = L.exprType(e); if (t) return envType(t, cls); }
  const m = L.member && L.member(e); // `this.repo`, `order.user`: the declared type of a repository field
  if (m) { const t = typeIn(cur.file, exprType(m.receiver, cls, env), cls); const f = t.cls && t.cls.field(m.name); return f ? f.type : ""; }
  const c = L.call(e);
  if (!c) return "";
  if (c.isNew) return envType(c.name, cls);
  if (!c.receiver && classesByName.has(c.name)) return c.name; // Kotlin/Scala/Rust-style constructor call
  return returnType(c, cls, env);
}
/** The declared return type of the repository function a call reaches, when there is exactly one. */
function returnType(c, cls, env) {
  let fns = null;
  if (c.receiver) {
    const L = cur.file.L, rid = L.ident ? L.ident(c.receiver) : "", p = pkgOf(rid, env);
    if (p != null) fns = pkgFns(p, c.name);
    else { const t = typeIn(cur.file, exprType(c.receiver, cls, env) || (rid && !env.has(rid) ? rid : ""), cls); // or a static call: Type::f()
    fns = t.cls ? t.cls.method(c.name, c.args) : null; }
  } else fns = (cls && cls.method(c.name, c.args)) || cur.file.free.get(c.name) || (cur.file.L.packageScope && pkgFns(cur.file.pkg, c.name)) || null;
  if (!fns || fns.length !== 1 || !fns[0].d.returns) return "";
  const t = typeIn(fns[0].file, fns[0].d.returns, fns[0].cls); // read where the function is declared, with its imports
  return t.cls || simpleType(fns[0].d.returns);
}
function call(c, n, from, cls, env) {
  const L = cur.file.L, file = cur.file, arity = c.args;
  const toFn = (fns, ev, rule) => { for (const f of fns) ref(from, f.id, "calls", n, ev, rule); };
  if (c.isNew) { const t = typeIn(file, c.name, cls); if (t.cls) newCall(t, from, n, arity); return; }
  if (!c.receiver) {
    if (env.has(c.name) && !(cls && cls.method(c.name, arity))) return; // a local variable or parameter holding a function
    const m = cls && inScope(L, cls, k => k.method(c.name, arity));
    if (m) return toFn(m, "resolved");
    const free = file.free.get(c.name);
    if (free) return toFn(byArity(free, arity), "resolved");
    const t = typeIn(file, c.name, cls);
    if (t.cls) return newCall(t, from, n, arity); // Kotlin, Scala, Rust tuple structs, C++ temporaries: Type(...)
    const imp = file.imports.get(c.name);
    const glob = (fnsByName.get(c.name) || []);
    if (imp != null) {
      const owner = typeIn(file, imp.slice(0, imp.lastIndexOf(".")), cls).cls; // a static import: `import static a.B.f`
      const sm = owner && owner.method(c.name, arity);
      if (sm) return toFn(sm, "resolved");
      const hit = glob.filter(f => imp.endsWith(c.name) && (imp.includes(modName(f.file.rel)) || (f.file.pkg && imp.startsWith(f.file.pkg))));
      return hit.length ? toFn(hit, "resolved") : ref(from, lib(L, imp), "calls", n, "resolved");
    }
    const pkg = glob.filter(f => f.file.pkg && f.file.pkg === file.pkg);
    if (pkg.length) return toFn(byArity(pkg, arity), "resolved");
    if (glob.length && glob.length <= 3 && !COMMON.has(c.name)) return toFn(glob, "heuristic", "function-name");
    if (glob.length > 3) unresolved(from, n, "dynamic-call");
    return;
  }
  const rid = L.ident ? L.ident(c.receiver) : (c.receiver.type === "identifier" ? c.receiver.text : "");
  const p = pkgOf(rid, env);
  if (p != null) { // Go `store.NewMemory()`, `store.User(x)`, `fmt.Println()`
    const fns = pkgFns(p, c.name);
    if (fns.length) return toFn(fns, "resolved");
    const t = typeIn(file, rid + "." + c.name, cls);
    if (t.cls) return newCall(t, from, n, arity);
    if (!files.some(f => f.pkg === p)) ref(from, lib(L, p + "." + c.name), "calls", n, "resolved");
    return;
  }
  let type = exprType(c.receiver, cls, env), statik = false;
  if (!type && rid && !env.has(rid) && !(cls && cls.field(rid))) {
    const t = typeIn(file, rid, cls);
    if (t.cls) { type = t.cls.name; statik = true; } // a static or companion call: Type.method()
  }
  const mod = !type && rid && !env.has(rid) ? moduleOf(file, rid) : null;
  if (mod) { // `module.f()`, `module.Cls()` through an imported module (Python `from app import repo`, `import a.b as c`)
    const free = mod.free.get(c.name), k = mod.classes.find(x => !x.outer && x.name === c.name);
    if (free) toFn(byArity(free, arity), "resolved");
    else if (k) newCall({ cls: k, evidence: "resolved" }, from, n, arity);
    return;
  }
  const ext = extensions.get(c.name);
  if (ext && !(type && typeIn(file, type, cls).cls)) { // an extension of a library type, declared in the repository
    const fit = ext.filter(f => !type || simpleType(f.owner) === (type instanceof Cls ? type.name : type));
    if (fit.length) return toFn(fit, fit.length === 1 ? "resolved" : "heuristic", fit.length === 1 ? undefined : "function-name");
  }
  if (type) {
    const t = typeIn(file, type, cls);
    if (t.cls) { const m = t.cls.method(c.name, arity); if (m) toFn(m, t.evidence === "heuristic" ? "heuristic" : "resolved", t.rule); return; }
    if (!statik && !classesByName.has(type)) ref(from, lib(L, type + "#" + c.name), "calls", n, "resolved");
    return; // else inherited from a supertype outside the repository
  }
  const cands = methodsByName.get(c.name) || [];
  if (!cands.length || COMMON.has(c.name) || (L.common && L.common.has(c.name))) return;
  const owners = new Set(cands.map(f => f.cls));
  if (owners.size <= 3) toFn(byArity(cands, arity), "heuristic", "method-name");
  else unresolved(from, n, "dynamic-call");
}
/** The repository file an imported name stands for, when the import names a module (its package) and not a type. */
function moduleOf(file, name) {
  const imp = file.imports.get(name);
  if (imp == null || !file.L.modules) return null; // a language whose imports can name a module
  const hit = files.filter(f => f.L === file.L && f.pkg && (f.pkg === imp || f.pkg.endsWith("." + imp)));
  return hit.length === 1 ? hit[0] : null;
}
function newCall(t, from, n, arity) {
  const ctor = t.cls.methods.get("constructor") || (t.cls.methods.get(t.cls.name) || []).filter(f => f.kind === "constructor");
  const fns = (ctor || []).filter(f => f.kind === "constructor");
  if (fns.length) for (const f of byArity(fns, arity)) ref(from, f.id, "calls", n, t.evidence === "heuristic" ? "heuristic" : "resolved", t.rule);
  else ref(from, t.cls.id, "uses", n, t.evidence === "heuristic" ? "heuristic" : "resolved", t.rule);
}

// ---- metrics: cyclomatic complexity, deepest nesting, statements
function measure(L, b) {
  const m = { cc: 1, nest: 0, stmts: 0 };
  const todo = [[b, 0]]; // a stack, not recursion: generated code nests expressions thousands deep
  while (todo.length) {
    const [n, depth] = todo.pop();
    const d = L.control(n);
    if (d && JUMPS.has(d.k)) { m.stmts++; for (const c of n.namedChildren) todo.push([c, depth]); continue; } // `return when {…}` still branches
    if (d) {
      m.stmts++;
      m.cc += d.k === "switch" ? (d.cases || []).filter(c => !c.isDefault).length : d.k === "try" ? (d.catches || []).length : d.k === "if" || d.k === "loop" ? 1 : 0;
      m.nest = Math.max(m.nest, depth + 1);
      for (const x of [d.cond, d.head]) if (x) todo.push([x, depth]);
      for (const x of [d.then, d.else, d.body, d.finally, ...(d.cases || []).map(c => c.body), ...(d.catches || []).map(c => c.body)]) {
        if (!x) continue;
        if (x.id === n.id) for (const c of n.namedChildren) todo.push([c, depth + 1]); // a bare `{ }` block is its own body
        else todo.push([x, depth + 1]);
      }
      continue;
    }
    if (L.logical && L.logical(n)) m.cc++;
    const st = L.block(n);
    if (st) m.stmts += st.filter(s => !L.control(s)).length;
    for (const c of n.namedChildren) todo.push([c, depth]);
  }
  return m;
}

// ---- control-flow outline (the "flow" attribute; see the report's flowchart)
function flow(L, b, expr) {
  let count = 0;
  const node = (k, n, t) => { count++; const o = { k, l: n.startPosition.row + 1 }; if (t) o.t = clean(t); return o; };
  const list = n => {
    if (!n) return [];
    const st = L.block(n);
    const items = st || [n];
    const res = [];
    for (const s of items) {
      if (count >= FLOW_CAP) { res.push({ k: "s", t: "…" }); count++; break; }
      const o = one(s);
      if (o) res.push(o);
    }
    return res;
  };
  const put2 = (o, k, v) => { if (v && v.length) o[k] = v; };
  const one = s => {
    const d = L.control(s);
    if (!d) {
      const decl = L.declare(s, "body");
      if (decl && (decl.function || decl.class)) return node("s", s, s.text.split("\n")[0]);
      return node("s", s, s.text.replace(/;\s*$/, ""));
    }
    switch (d.k) {
      case "if": { const o = node("if", s, d.cond ? d.cond.text.replace(/^\((.*)\)$/s, "$1") : ""); put2(o, "b", list(d.then)); put2(o, "e", d.elseIf ? [one(d.else)].filter(Boolean) : list(d.else)); return o; }
      case "loop": { const o = node("loop", s, d.headText || (d.body ? s.text.slice(0, d.body.startIndex - s.startIndex) : s.text)); put2(o, "b", list(d.body)); return o; }
      case "switch": {
        const o = node("switch", s, d.subject ? d.subject.text.replace(/^\((.*)\)$/s, "$1") : "");
        const cs = [];
        for (const c of d.cases || []) { if (count >= FLOW_CAP) break; count++; const e = { t: clean(c.label || "case"), l: c.node.startPosition.row + 1 }; put2(e, "b", list(c.body)); cs.push(e); }
        put2(o, "c", cs); return o;
      }
      case "try": {
        const o = node("try", s, "");
        put2(o, "b", list(d.body));
        const cs = [];
        for (const c of d.catches || []) { count++; const e = { t: clean(c.label || "catch"), l: c.node.startPosition.row + 1 }; put2(e, "b", list(c.body)); cs.push(e); }
        put2(o, "c", cs); put2(o, "f", list(d.finally)); return o;
      }
      case "block": { const o = node("block", s, d.label || ""); put2(o, "b", list(d.body)); return o; }
      default: return node(d.k, s, s.text.replace(/;\s*$/, "")); // return, throw, break, continue
    }
  };
  if (expr) return [node("return", b, b.text)];
  return list(b);
}

// ---- line counts: a line with code is code, else a line with a comment is a comment
function lineCounts(r) {
  const total = r.endPosition.row + (r.endPosition.column > 0 ? 1 : 0);
  const code = new Set(), comment = new Set();
  const todo = [r];
  while (todo.length) {
    const n = todo.pop();
    if (/comment/.test(n.type)) { for (let i = n.startPosition.row; i <= n.endPosition.row; i++) comment.add(i); continue; }
    if (n.childCount === 0) { if (n.text.trim()) for (let i = n.startPosition.row; i <= n.endPosition.row; i++) code.add(i); continue; }
    for (let i = 0; i < n.childCount; i++) todo.push(n.child(i));
  }
  let c = 0, k = 0;
  for (let i = 0; i < total; i++) { if (code.has(i)) c++; else if (comment.has(i)) k++; }
  return { lines: total, code: c, comment: k, blank: total - c - k };
}

(async () => {
  await load();
  link();
  put({ kind: "header", protocol: 1, adapter: "tree-sitter", version: "0.27.2" });
  for (const file of files) if (emitSet.has(file.rel)) emitFile(file);
  process.stdout.write(out.join("\n") + "\n");
})().catch(e => { process.stderr.write(String(e && e.stack || e) + "\n"); process.exit(1); });
