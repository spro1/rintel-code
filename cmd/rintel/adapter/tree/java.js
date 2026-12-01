// Java for the tree-sitter adapter (grammar tree-sitter-java): the reader used when no JDK is installed. Its IDs are the
// ones the javac adapter (Adapter.java) writes, so results and baselines do not change with the toolchain:
// java:<package>.<Outer>.<Inner>, members #name, methods and constructors #name(SimpleErasedType,...), #<init>(...).
// What javac adds without a declaration is added here too: the default constructor, record members, and the members
// Lombok generates (the same rules as AdapterLombokStubs in Adapter.java).
"use strict";
const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const field = (n, f) => (n && n.childForFieldName(f)) || null;
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const kw = (n, word) => n.children.some(c => !c.isNamed && c.type === word);
const comment = n => n.type === "line_comment" || n.type === "block_comment";

// ---- what every file declares, for qualifying type names the way javac does (types are written by simple name)
const fileOf = new Map(); // tree -> { pkg, imports: Map(simple -> fqn), wild: [pkg], local: Map(simple -> fqn) }
const declaredTypes = new Set(); // fqn of every type in the analyzed files
const declaredPkgs = new Set();  // and their packages
const TYPE_DECLS = new Set(["class_declaration", "interface_declaration", "enum_declaration", "record_declaration", "annotation_type_declaration"]);
const BODIES = new Set(["class_body", "interface_body", "enum_body", "enum_body_declarations", "annotation_type_body"]);
const PRIMITIVE = new Set(["int", "long", "short", "byte", "char", "boolean", "float", "double", "void"]);
const JAVA_LANG = new Set(["String", "Object", "Integer", "Long", "Short", "Byte", "Character", "Boolean", "Double", "Float", "Number", "Math",
  "System", "Thread", "Runnable", "Iterable", "Comparable", "CharSequence", "StringBuilder", "StringBuffer", "Throwable", "Exception", "Error",
  "RuntimeException", "IllegalArgumentException", "IllegalStateException", "NullPointerException", "UnsupportedOperationException",
  "IndexOutOfBoundsException", "ArithmeticException", "ClassCastException", "InterruptedException", "CloneNotSupportedException",
  "Class", "Enum", "Record", "Void", "Override", "Deprecated", "SuppressWarnings", "FunctionalInterface", "SafeVarargs", "AutoCloseable",
  "Cloneable", "Process", "Runtime", "ThreadLocal", "ClassLoader", "StackTraceElement", "SecurityException", "ReflectiveOperationException"]);
const ctxOf = n => fileOf.get(n.tree) || { pkg: "", imports: new Map(), wild: [], local: new Map() };

function scanTypes(ctx, node, prefix) {
  for (const c of node.namedChildren) {
    if (TYPE_DECLS.has(c.type) && field(c, "name")) {
      const fqn = prefix + field(c, "name").text;
      declaredTypes.add(fqn);
      if (!ctx.local.has(field(c, "name").text)) ctx.local.set(field(c, "name").text, fqn);
      if (field(c, "body")) scanTypes(ctx, field(c, "body"), fqn + ".");
    } else if (BODIES.has(c.type)) scanTypes(ctx, c, prefix);
  }
}
/** The qualified name javac gives a written type name: imported, declared in this file, same package, `*` import, java.lang. */
function qualify(name, ctx) {
  if (PRIMITIVE.has(name)) return name;
  if (ctx.imports.has(name)) return ctx.imports.get(name);
  if (ctx.local.has(name)) return ctx.local.get(name);
  const pkg = ctx.pkg ? ctx.pkg + "." + name : name;
  if (declaredTypes.has(pkg)) return pkg;
  for (const w of ctx.wild) if (declaredTypes.has(w + "." + name)) return w + "." + name;
  if (JAVA_LANG.has(name)) return "java.lang." + name;
  // shortcut: a library type through one `*` import is taken to come from it; with several the name stays bare, as javac
  // without a classpath writes it. Upgrade: read the classpath's jar indexes.
  const lib = ctx.wild.filter(w => !declaredPkgs.has(w) && !declaredTypes.has(w));
  return lib.length === 1 ? lib[0] + "." + name : name;
}

// ---- types: the erased simple name of javac IDs (`Map.Entry<K,V>[]` -> Entry[]) or the qualified erased name of attrs
/** Type variables in scope at node: name -> bound type node (null: Object). */
function typeVars(n) {
  const vars = new Map();
  for (let p = n; p; p = p.parent) {
    const tp = field(p, "type_parameters");
    if (tp) for (const t of named(tp, "type_parameter")) {
      const name = t.namedChildren.find(c => c.type === "type_identifier" || c.type === "identifier");
      const bound = first(t, "type_bound");
      if (name && !vars.has(name.text)) vars.set(name.text, bound ? bound.namedChildren[0] : null);
    }
  }
  return vars;
}
function typeOf(t, vars, ctx, qualified, depth = 0) {
  if (!t || depth > 8) return "";
  const q = name => (qualified ? qualify(name, ctx) : name);
  switch (t.type) {
    case "integral_type": case "floating_point_type": case "boolean_type": case "void_type": return t.text;
    case "type_identifier":
      if (vars.has(t.text)) { const b = vars.get(t.text); return b ? typeOf(b, vars, ctx, qualified, depth + 1) : qualified ? "java.lang.Object" : "Object"; }
      return q(t.text);
    case "scoped_type_identifier": { // Map.Entry, java.util.Map.Entry
      const parts = t.text.replace(/@\w+(\([^)]*\))?\s*/g, "").split(".").map(s => s.trim());
      if (!qualified) return parts[parts.length - 1];
      return /^[A-Z]/.test(parts[0]) ? [q(parts[0]), ...parts.slice(1)].join(".") : parts.join(".");
    }
    case "generic_type": return typeOf(t.namedChildren.find(c => c.type !== "type_arguments"), vars, ctx, qualified, depth + 1);
    case "array_type": return typeOf(field(t, "element"), vars, ctx, qualified, depth + 1) + "[]".repeat(dims(field(t, "dimensions")));
    case "annotated_type": return typeOf(t.namedChildren[t.namedChildCount - 1], vars, ctx, qualified, depth + 1);
  }
  return t.text;
}
const dims = d => (d ? (d.text.match(/\[/g) || []).length : 0);
const sig = (t, vars, ctx, extra) => typeOf(t, vars, ctx, false) + "[]".repeat(extra || 0);
const fqType = (t, vars, ctx, extra) => typeOf(t, vars, ctx, true) + "[]".repeat(extra || 0);

// ---- modifiers and annotations, in javac's shape
const MOD_ORDER = ["public", "protected", "private", "abstract", "default", "static", "sealed", "non-sealed", "final", "transient", "volatile", "synchronized", "native", "strictfp"];
function modsOf(n) {
  const m = first(n, "modifiers");
  if (!m) return { mods: [], anns: [] };
  const mods = m.children.filter(c => MOD_ORDER.includes(c.type) || MOD_ORDER.includes(c.text)).map(c => c.text);
  mods.sort((a, b) => MOD_ORDER.indexOf(a) - MOD_ORDER.indexOf(b));
  return { mods, anns: m.namedChildren.filter(c => c.type === "marker_annotation" || c.type === "annotation") };
}
const unquote = s => s.replace(/^"""\s*\n?([\s\S]*?)"""$/, "$1").replace(/^"(.*)"$/s, "$1").replace(/^'(.*)'$/s, "$1");
function annValues(v) {
  if (!v) return [];
  if (v.type === "element_value_array_initializer") return v.namedChildren.filter(c => !comment(c)).flatMap(annValues);
  if (v.type === "string_literal" || v.type === "character_literal") return [unquote(v.text)];
  if (v.type === "field_access") return [field(v, "field").text]; // RequestMethod.GET -> GET
  if (v.type === "class_literal") return ["class"]; // javac reads `X.class` as a member select named class
  if (/^(decimal|hex|octal|binary)_integer_literal$/.test(v.type)) return [v.text.replace(/[lL_]/g, "")];
  return [v.text];
}
function annotations(anns, ctx) {
  return anns.map(a => {
    const args = {};
    const al = field(a, "arguments");
    for (const x of al ? al.namedChildren.filter(c => !comment(c)) : []) {
      if (x.type === "element_value_pair") args[field(x, "key").text] = annValues(field(x, "value"));
      else args.value = annValues(x);
    }
    const name = field(a, "name").text;
    return { name: /^[A-Z]/.test(name) ? qualify(name.split(".")[0], ctx) + name.slice(name.split(".")[0].length) : name, args };
  });
}
const annNamed = (anns, ...names) => anns.find(a => names.includes(field(a, "name").text.split(".").pop())) || null;
const GENERATED = [{ name: "lombok.Generated", args: {} }];

// ---- parameters: javac IDs use the erased simple type, attrs the qualified one with the parameter's annotations
function paramsOf(list, vars, ctx) {
  const out = [];
  for (const p of list ? list.namedChildren : []) {
    if (p.type === "formal_parameter") {
      out.push({ name: field(p, "name").text, t: field(p, "type"), extra: dims(field(p, "dimensions")), anns: modsOf(p).anns });
    } else if (p.type === "spread_parameter") { // T... xs is T[] xs
      const d = first(p, "variable_declarator"), t = p.namedChildren.find(c => c.type !== "modifiers" && c.type !== "variable_declarator");
      out.push({ name: d ? field(d, "name").text : "", t, extra: 1, anns: modsOf(p).anns, spread: true });
    }
  }
  return out;
}
const coreParams = (ps, vars, ctx) => ps.map(p => ({ name: p.name, type: sig(p.t, vars, ctx, p.extra) }));
const attrParams = (ps, vars, ctx) => ps.map(p => ({ name: p.name, type: fqType(p.t, vars, ctx, p.extra), annotations: annotations(p.anns, ctx) }));

// A synthetic declaration (default constructor, record member, Lombok member) has no node of its own: it stands at its class.
let synth = 0;
const fake = (at, decl, kids) => ({ type: "#synthetic", id: -(++synth), startPosition: at.startPosition, endPosition: at.endPosition, text: "",
  namedChildren: kids || [], namedChildCount: (kids || []).length, children: [], parent: null, decl });

function method(n, kind) {
  const ctx = ctxOf(n), vars = typeVars(n), m = modsOf(n);
  const compact = n.type === "compact_constructor_declaration";
  const ps = compact ? paramsOf(field(n.parent.parent, "parameters"), vars, ctx) : paramsOf(field(n, "parameters"), vars, ctx);
  const ret = field(n, "type"), extra = dims(field(n, "dimensions"));
  return { function: { name: kind === "constructor" ? "constructor" : field(n, "name").text, kind, params: coreParams(ps, vars, ctx),
    returns: kind === "constructor" ? "void" : ret ? sig(ret, vars, ctx, extra) : "", // erased: a type variable R is not class R
    body: field(n, "body"), expr: false, modifiers: m.mods,
    annotations: annotations(m.anns, ctx), variadic: ps.some(p => p.spread),
    attrs: { get annotations() { return annotations(m.anns, ctx); }, get params() { return attrParams(ps, vars, ctx); },
      get returns() { return kind === "constructor" ? "void" : fqType(ret, vars, ctx, extra); } } } };
}
/** A member javac or Lombok adds: name, params [{name, t (node) or sig/fq strings}], returns {sig, fq}. */
function synthetic(at, kind, name, ps, ret, mods, how) {
  return fake(at, { function: { name: kind === "constructor" ? "constructor" : name, kind, params: ps.map(p => ({ name: p.name, type: p.sig })),
    returns: ret ? ret.sig : kind === "constructor" ? "void" : "", body: null, expr: false, modifiers: mods, annotations: how === "lombok" ? GENERATED : [],
    attrs: { synthetic: how, get params() { return ps.map(p => ({ name: p.name, type: p.fq(), annotations: [] })); },
      get returns() { return ret ? ret.fq() : "void"; } } } });
}

// ---- classes: fields, and the members nobody wrote
function fieldsOf(decl, ctx, vars, implied) {
  const m = modsOf(decl), mods = implied || m.mods, t = field(decl, "type");
  return named(decl, "variable_declarator").map(d => {
    const extra = dims(field(d, "dimensions"));
    return { name: field(d, "name").text, type: t ? sig(t, vars, ctx, extra) : "", node: decl, modifiers: mods, init: !!field(d, "value"), t, extra, anns: m.anns,
      attrs: { get type() { return fqType(t, vars, ctx, extra); }, get annotations() { return annotations(m.anns, ctx); }, initialized: !!field(d, "value") } };
  });
}
const LOGS = [["CommonsLog", "org.apache.commons.logging.Log"], ["JBossLog", "org.jboss.logging.Logger"], ["Log", "java.util.logging.Logger"],
  ["Log4j", "org.apache.log4j.Logger"], ["Log4j2", "org.apache.logging.log4j.Logger"], ["Slf4j", "org.slf4j.Logger"], ["XSlf4j", "org.slf4j.ext.XLogger"]];
const cap = s => s[0].toUpperCase() + s.slice(1);
const isPrefixed = n => n.startsWith("is") && n.length > 2 && /[A-Z]/.test(n[2]);

function classDecl(n) {
  const ctx = ctxOf(n), vars = typeVars(n), m = modsOf(n), name = field(n, "name").text;
  const outer = enclosingClass(n);
  if (outer && (outer.type === "interface_declaration" || outer.type === "annotation_type_declaration")) { // a member type of an interface is public static
    for (const x of ["public", "static"]) if (!m.mods.includes(x)) m.mods.push(x);
    m.mods.sort((a, b) => MOD_ORDER.indexOf(a) - MOD_ORDER.indexOf(b));
  }
  const kind = { class_declaration: "class", interface_declaration: "interface", enum_declaration: "enum", record_declaration: "record",
    annotation_type_declaration: "annotation_type" }[n.type];
  const fqn = () => qualify(name, ctx);
  const supers = [];
  const sc = field(n, "superclass");
  if (sc) for (const t of sc.namedChildren) supers.push({ name: t.text, rel: "extends", node: t });
  const si = field(n, "interfaces") || first(n, "extends_interfaces");
  const tl = si && first(si, "type_list");
  if (tl) for (const t of tl.namedChildren) supers.push({ name: t.text, rel: kind === "interface" ? "extends" : "implements", node: t });

  const body = field(n, "body");
  const members = body ? [...body.namedChildren, ...(first(body, "enum_body_declarations") || { namedChildren: [] }).namedChildren] : [];
  const fieldDecls = members.filter(c => c.type === "field_declaration" || c.type === "constant_declaration");
  const fields = [];
  if (kind === "enum") for (const c of named(body, "enum_constant")) fields.push({ name: field(c, "name").text, type: name, node: c, modifiers: ["public", "static", "final"],
    attrs: { get type() { return fqn(); }, get annotations() { return annotations(modsOf(c).anns, ctx); }, initialized: true } });
  const comps = kind === "record" ? paramsOf(field(n, "parameters"), vars, ctx) : [];
  for (const p of comps) fields.push({ name: p.name, type: sig(p.t, vars, ctx, p.extra), node: n, modifiers: ["private", "final"], t: p.t, extra: p.extra,
    attrs: { get type() { return fqType(p.t, vars, ctx, p.extra); }, annotations: [], initialized: false } });
  const own = fieldDecls.flatMap(f => fieldsOf(f, ctx, vars));

  // what the class declares itself: name/arity of methods, field and nested type names (a generated member must not collide)
  const declared = new Set(own.map(f => f.name));
  const ctors = [];
  for (const c of members) {
    if (c.type === "method_declaration") declared.add(field(c, "name").text + "/" + paramsOf(field(c, "parameters")).length);
    else if (c.type === "constructor_declaration" || c.type === "compact_constructor_declaration") { ctors.push(c); declared.add("<init>/" + (c.type === "compact_constructor_declaration" ? comps.length : paramsOf(field(c, "parameters")).length)); }
    else if (TYPE_DECLS.has(c.type)) declared.add(field(c, "name").text);
  }
  const extra = [];
  const P = (pname, t, ex) => ({ name: pname, sig: sig(t, vars, ctx, ex), fq: () => fqType(t, vars, ctx, ex) });
  const R = (t, ex) => ({ sig: sig(t, vars, ctx, ex), fq: () => fqType(t, vars, ctx, ex) });
  if (kind === "record") {
    const canon = comps.map(p => sig(p.t, vars, ctx, p.extra)).join(",");
    const explicit = ctors.some(c => c.type === "compact_constructor_declaration" || paramsOf(field(c, "parameters")).map(p => sig(p.t, vars, ctx, p.extra)).join(",") === canon);
    if (!explicit) extra.push(synthetic(n, "constructor", "", comps.map(p => P(p.name, p.t, p.extra)), null, [], "implicit"));
    for (const p of comps) if (!declared.has(p.name + "/0")) extra.push(synthetic(n, "method", p.name, [], R(p.t, p.extra), [], "implicit"));
  }
  const lombok = kind === "class" || kind === "enum" || kind === "record" ? lombokMembers(n, kind, name, m.anns, own.filter(f => !f.modifiers.includes("static")), comps, declared, ctors.length > 0, P, R, vars, ctx) : { members: [], ctor: false };
  extra.push(...lombok.members);
  if ((kind === "class" || kind === "enum") && !ctors.length && !lombok.ctor) extra.push(synthetic(n, "constructor", "", [], null, [], "implicit"));

  const kids = body ? [...body.namedChildren, ...extra] : extra;
  return { class: { name, kind, supers, fields: [...fields, ...own], body: fake(body || n, null, kids), modifiers: m.mods, annotations: annotations(m.anns, ctx),
    attrs: { get annotations() { return annotations(m.anns, ctx); } } } };
}

/** The members Lombok generates, by the rules of AdapterLombokStubs (Adapter.java): accessors, constructors, builder, logger. */
function lombokMembers(n, kind, name, anns, fields, comps, declared, explicitCtor, P, R, vars, ctx) {
  const has = (...xs) => annNamed(anns, ...xs);
  const value = !!has("Value"), data = !!has("Data");
  const acc = has("Accessors"), chain = !!acc && /chain/.test(acc.text) && /true/.test(acc.text);
  const members = [];
  let ctor = false;
  const add = (key, make) => { if (!declared.has(key)) { declared.add(key); members.push(make()); } };
  const isFinal = f => f.modifiers.includes("final") || value;
  const wanted = (f, ann, implied) => { const own = annNamed(f.anns || [], ann); return own ? !/NONE/.test(own.text) : implied || !!has(ann); };
  const self = { sig: name, fq: () => qualify(name, ctx) };
  const pub = ["public"];
  if (kind !== "record") {
    for (const f of fields) {
      const t = f.t, ex = f.extra || 0, boolT = t && t.text === "boolean";
      if (wanted(f, "Getter", data || value)) {
        const g = boolT ? (isPrefixed(f.name) ? f.name : "is" + cap(f.name)) : "get" + cap(f.name);
        add(g + "/0", () => synthetic(n, "method", g, [], R(t, ex), pub, "lombok"));
      }
      if (wanted(f, "Setter", data) && !isFinal(f)) {
        const s = "set" + (boolT && isPrefixed(f.name) ? f.name.slice(2) : cap(f.name));
        add(s + "/1", () => synthetic(n, "method", s, [P(f.name, t, ex)], chain ? self : null, pub, "lombok"));
      }
    }
    const noArgs = !!has("NoArgsConstructor"), allArgs = !!has("AllArgsConstructor"), reqArgs = !!has("RequiredArgsConstructor");
    const noOther = (a, b) => !explicitCtor && !a && !b;
    const params = required => fields.filter(f => {
      const fin = isFinal(f), init = f.init;
      return required ? (fin || annNamed(f.anns || [], "NonNull")) && !init : !(fin && init);
    }).map(f => P(f.name, f.t, f.extra));
    const mk = ps => add("<init>/" + ps.length, () => { ctor = true; return synthetic(n, "constructor", "", ps, null, kind === "enum" ? [] : pub, "lombok"); });
    if (noArgs) mk([]);
    if (allArgs || ((value || has("Builder", "SuperBuilder")) && noOther(noArgs, reqArgs))) mk(params(false));
    if (reqArgs || (data && !value && noOther(noArgs, allArgs))) mk(params(true));
  }
  const b = has("Builder", "SuperBuilder");
  if (b) {
    const bn = name + "Builder", bfq = () => qualify(name, ctx) + "." + bn;
    const bself = { sig: bn, fq: bfq };
    add("builder/0", () => synthetic(n, "method", "builder", [], bself, ["public", "static"], "lombok"));
    if (/toBuilder/.test(b.text)) add("toBuilder/0", () => synthetic(n, "method", "toBuilder", [], bself, pub, "lombok"));
    if (!declared.has(bn)) {
      declared.add(bn);
      const parts = (kind === "record" ? comps : fields).map(f => synthetic(n, "method", f.name, [P(f.name, f.t, f.extra)], bself, pub, "lombok"));
      parts.push(synthetic(n, "method", "build", [], self, pub, "lombok"), synthetic(n, "constructor", "", [], null, [], "implicit"));
      members.push(fake(n, { class: { name: bn, kind: "class", supers: [], fields: [], body: fake(n, null, parts), modifiers: ["public", "static"],
        annotations: GENERATED, attrs: { synthetic: "lombok" } } }));
    }
  }
  if (!(kind === "enum" && !fields.length)) for (const [a, type] of LOGS) if (has(a) && !declared.has("log")) {
    declared.add("log");
    members.push(fake(n, { fields: [{ name: "log", type, node: n, modifiers: ["private", "static", "final"], attrs: { type, synthetic: "lombok", annotations: GENERATED, initialized: true } }] }));
  }
  return { members, ctor };
}

// ---- statements
const STMT_PARENTS = new Set(["block", "constructor_body", "switch_block_statement_group", "labeled_statement"]);
function enclosingClass(n) { for (let p = n.parent; p; p = p.parent) if (TYPE_DECLS.has(p.type)) return p; return null; }

module.exports = {
  name: "java", grammar: "java", prefix: "java", exts: [".java"], overloads: true,
  signatures: "always", ctorName: "<init>", importUses: false,
  // a library member: javac names it java:java.util.Map#get(Object), which syntax cannot know; leaving it out keeps
  // every ID one javac would write. shortcut: no library edges without a JDK; upgrade: qualify through the imports
  lib: () => "",
  outerMembers: true, // an inner or nested class calls its enclosing class's methods by bare name (read by core.patch)
  sigType: t => t, // the parameter types handed to the core are already javac's erased simple names
  fileIds: (rel, pkg) => ({ base: "java:" + pkg, container: "" }), // no file symbol: javac writes none (read by core.patch)
  // a supertype outside the repository, named as javac names it (read by core.patch): Spring Data finds repositories by it
  externalType: (written, node) => (node ? "java:" + fqType(node, typeVars(node), ctxOf(node)) : ""),
  common: new Set(["equals", "hashCode", "toString", "getClass", "valueOf", "of", "builder", "build", "stream", "collect", "orElse", "orElseThrow",
    "isPresent", "ifPresent", "forEach", "println", "info", "debug", "warn", "error", "trace", "getName", "getId", "setId", "name", "ordinal"]),
  package(r) {
    const p = first(r, "package_declaration");
    const pkg = p ? (p.namedChildren.find(c => c.type === "scoped_identifier" || c.type === "identifier") || { text: "" }).text : "";
    const ctx = { pkg, imports: new Map(), wild: [], local: new Map() };
    for (const i of named(r, "import_declaration")) {
      const q = i.namedChildren.find(c => c.type === "scoped_identifier" || c.type === "identifier");
      if (!q) continue;
      if (first(i, "asterisk")) { if (!kw(i, "static")) ctx.wild.push(q.text); } // `import static a.B.*` names members, not types
      else if (!kw(i, "static")) ctx.imports.set(q.text.split(".").pop(), q.text);
      else ctx.statics = (ctx.statics || []).concat({ name: q.text.split(".").pop(), path: q.text });
    }
    declaredPkgs.add(pkg);
    scanTypes(ctx, r, pkg ? pkg + "." : "");
    fileOf.set(r.tree, ctx);
    return pkg;
  },
  // single-type imports and `*` imports; `import static a.B.f` names the method f of B (read by core.patch)
  imports(r) {
    const ctx = ctxOf(r);
    return [...[...ctx.imports].map(([name, path]) => ({ name, path })), ...ctx.wild.map(path => ({ name: "*", path })), ...(ctx.statics || [])];
  },
  declare(n, where) {
    if (n.type === "#synthetic") return n.decl;
    if (where === "body") return null; // local and anonymous classes: javac reads their code as the enclosing method's
    switch (n.type) {
      case "class_declaration": case "interface_declaration": case "enum_declaration": case "record_declaration": case "annotation_type_declaration":
        return classDecl(n);
      case "method_declaration": return method(n, "method");
      case "constructor_declaration": case "compact_constructor_declaration": return method(n, "constructor");
      case "annotation_type_element_declaration": {
        const ctx = ctxOf(n), m = modsOf(n), t = field(n, "type"), ex = dims(field(n, "dimensions"));
        return { function: { name: field(n, "name").text, kind: "method", params: [], returns: t.text, body: null, modifiers: m.mods, annotations: annotations(m.anns, ctx),
          attrs: { params: [], get returns() { return fqType(t, new Map(), ctx, ex); } } } };
      }
      case "field_declaration": case "constant_declaration": return { fields: [] }; // read with their class (classDecl)
      // not walked for declarations: an enum constant's or initializer's anonymous classes belong to no named member
      case "enum_constant": case "static_initializer": case "block": return { fields: [] };
    }
    return null;
  },
  call(n) {
    const count = al => (al ? al.namedChildren.filter(c => !comment(c)).length : 0);
    switch (n.type) {
      case "method_invocation": return { name: field(n, "name").text, receiver: field(n, "object"), args: count(field(n, "arguments")) };
      case "object_creation_expression": // an anonymous class (`new T() {…}`) has no constructor of its own to call
        return first(n, "class_body") ? null : { name: field(n, "type").text, receiver: null, args: count(field(n, "arguments")), isNew: true };
      case "explicit_constructor_invocation": { // this(…), super(…)
        const c = enclosingClass(n), sup = c && field(c, "superclass");
        const target = field(n, "constructor").type === "this" ? c && field(c, "name").text : sup && sup.namedChildren[0] ? sup.namedChildren[0].text : "";
        return target ? { name: target, receiver: null, args: count(field(n, "arguments")), isNew: true } : null;
      }
      case "method_reference": { // Type::m, this::m, Type::new; the argument count is unknown
        const recv = n.namedChildren[0], last = n.children[n.childCount - 1];
        if (last.type === "new") return { name: recv.text, receiver: null, args: undefined, isNew: true };
        return last.type === "identifier" ? { name: last.text, receiver: recv, args: undefined } : null;
      }
    }
    return null;
  },
  locals(n) {
    switch (n.type) {
      case "local_variable_declaration": {
        const t = field(n, "type"), tt = t && t.text !== "var" ? t.text : "";
        return named(n, "variable_declarator").map(d => ({ name: field(d, "name").text, type: tt, init: field(d, "value") }));
      }
      case "enhanced_for_statement": { const t = field(n, "type"); return [{ name: field(n, "name").text, type: t && t.text !== "var" ? t.text : "", init: null }]; }
      case "catch_formal_parameter": { const t = first(n, "catch_type"); return [{ name: field(n, "name").text, type: t && t.namedChildCount === 1 ? t.namedChildren[0].text : "", init: null }]; }
      case "resource": return field(n, "name") ? [{ name: field(n, "name").text, type: field(n, "type") && field(n, "type").text !== "var" ? field(n, "type").text : "", init: field(n, "value") }] : null;
      case "instanceof_expression": return field(n, "name") ? [{ name: field(n, "name").text, type: field(n, "right") ? field(n, "right").text : "", init: null }] : null;
      case "lambda_expression": { // parameters shadow fields of the same name
        const p = field(n, "parameters");
        if (!p) return null;
        if (p.type === "identifier") return [{ name: p.text, type: "", init: null }];
        return p.namedChildren.map(x => x.type === "identifier" ? { name: x.text, type: "", init: null } : field(x, "name") ? { name: field(x, "name").text, type: field(x, "type") ? field(x, "type").text : "", init: null } : null).filter(Boolean);
      }
    }
    return null;
  },
  member(n) { // receiver.field
    if (n.type !== "field_access") return null;
    const f = field(n, "field");
    return f && f.type === "identifier" ? { receiver: field(n, "object"), name: f.text } : null;
  },
  isSelf: n => n.type === "this",
  isSuper: n => n.type === "super",
  ident(n) { // a bare name: not a method name, a member after a dot, a declared name or a label
    if (n.type !== "identifier") return "";
    const p = n.parent;
    if (!p) return n.text;
    if ((p.type === "method_invocation" && same(field(p, "name"), n)) || (p.type === "field_access" && same(field(p, "field"), n))
      || (p.type === "variable_declarator" && same(field(p, "name"), n)) || p.type === "labeled_statement" || p.type === "break_statement"
      || p.type === "continue_statement" || (p.type === "method_reference" && !same(p.namedChildren[0], n)) || p.type === "marker_annotation" || p.type === "annotation"
      || p.type === "element_value_pair" || p.type === "formal_parameter" || p.type === "catch_formal_parameter" || p.type === "enhanced_for_statement") return "";
    return n.text;
  },
  exprType(n) {
    if (n.type === "cast_expression") return field(n, "type") ? field(n, "type").text : "";
    if (n.type === "parenthesized_expression" && n.namedChildren[0]) return module.exports.exprType(n.namedChildren[0]);
    return "";
  },
  logical: n => (n.type === "binary_expression" && n.children.some(c => !c.isNamed && (c.type === "&&" || c.type === "||"))) || n.type === "ternary_expression",
  block(n) {
    if (n.type === "block" || n.type === "constructor_body") return n.namedChildren.filter(c => !comment(c));
    if (n.type === "switch_block_statement_group") return n.namedChildren.filter(c => c.type !== "switch_label" && !comment(c));
    return null;
  },
  control(n) {
    switch (n.type) {
      case "if_statement": {
        const els = field(n, "alternative");
        return { k: "if", cond: field(n, "condition"), then: field(n, "consequence"), else: els, elseIf: !!els && els.type === "if_statement" };
      }
      case "for_statement": case "enhanced_for_statement": case "while_statement":
        return { k: "loop", body: field(n, "body"), cond: n.type === "enhanced_for_statement" ? null : field(n, "condition") };
      case "do_statement":
        return { k: "loop", body: field(n, "body"), headText: "do … while " + (field(n, "condition") || { text: "" }).text, cond: field(n, "condition") };
      case "switch_expression": {
        const cases = [];
        for (const g of (field(n, "body") || n).namedChildren) {
          if (g.type !== "switch_block_statement_group" && g.type !== "switch_rule") continue;
          const labels = named(g, "switch_label");
          // `case 1: case 2:` are two cases, the statements belong to the last; `case 3, 4 ->` is one
          labels.forEach((l, i) => {
            const last = i === labels.length - 1, isDefault = /^default\b/.test(l.text);
            const body = !last ? null : g.type === "switch_rule" ? g.namedChildren.find(c => c.type !== "switch_label") : g;
            cases.push({ node: l, isDefault, label: l.text.replace(/\s+/g, " "), body });
          });
        }
        return { k: "switch", subject: field(n, "condition"), cases };
      }
      case "try_statement": case "try_with_resources_statement": {
        const fin = first(n, "finally_clause");
        return { k: "try", body: field(n, "body"), finally: fin ? first(fin, "block") : null,
          catches: named(n, "catch_clause").map(c => ({ node: c, label: "catch " + c.text.slice(0, c.text.indexOf("{")).replace(/^catch\s*/, "").trim(), body: field(c, "body") })) };
      }
      case "return_statement": case "yield_statement": return { k: "return" };
      case "throw_statement": return { k: "throw" };
      case "break_statement": return { k: "break" };
      case "continue_statement": return { k: "continue" };
      case "labeled_statement": return { k: "block", label: n.namedChildren[0].text + ":", body: n.namedChildren[1] || null };
      case "synchronized_statement": { const b = field(n, "body"); return { k: "block", label: b ? n.text.slice(0, b.startIndex - n.startIndex).trim() : "synchronized", body: b }; }
      case "block": return n.parent && STMT_PARENTS.has(n.parent.type) ? { k: "block", label: "", body: n } : null; // a bare { } statement
    }
    return null;
  },
};
