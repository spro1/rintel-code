// Go for the tree-sitter adapter (grammar tree-sitter-go): the reader used when the Go toolchain is missing.
// IDs are those of the compiler adapter (goadapter.go): `go:<import path>.<Name>`, methods `#<name>`, the file
// container `go:<import path>.<file_go>`. A package is all files of a directory, and imports name packages, which
// the core reads through `packageScope`.
"use strict";
const fs = require("fs");
const path = require("path");

const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const field = (n, f) => n.childForFieldName(f);
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const vis = name => [/^\p{Lu}/u.test(name) ? "public" : "private"];
const typeName = t => t.replace(/^[*\s]+/, "").replace(/\[.*$/s, ""); // `*Memory`, `List[T]` -> Memory, List

// ---- package and IDs: the import path is the module path of the nearest go.mod plus the directory below it
const clauses = new Map(); // rel -> package clause name
const mods = new Map();    // directory -> {dir, path} of the go.mod that owns it, or null
function goMod(root, dir) {
  if (mods.has(dir)) return mods.get(dir);
  let m = null;
  try {
    const src = fs.readFileSync(path.join(root, dir, "go.mod"), "utf8");
    const mm = /^\s*module\s+"?([^\s"]+)/m.exec(src);
    if (mm) m = { dir, path: mm[1] };
  } catch { /* none here */ }
  if (!m && dir) m = goMod(root, path.posix.dirname(dir) === "." ? "" : path.posix.dirname(dir));
  mods.set(dir, m);
  return m;
}
const dirOf = rel => (path.posix.dirname(rel) === "." ? "" : path.posix.dirname(rel));

function params(list) {
  const out = [];
  if (!list) return out;
  for (const p of list.namedChildren) {
    if (p.type !== "parameter_declaration" && p.type !== "variadic_parameter_declaration") continue;
    const t = field(p, "type"), ty = (p.type === "variadic_parameter_declaration" ? "..." : "") + (t ? t.text : "");
    const names = p.namedChildren.filter(c => c.type === "identifier");
    for (const n of names.length ? names : [{ text: "_" }]) out.push({ name: n.text, type: ty });
  }
  return out;
}
/** The first result type: `(*User, error)` -> *User; what a call's value is typed as. */
function returns(n) {
  const r = field(n, "result");
  if (!r) return "";
  if (r.type !== "parameter_list") return r.text;
  const p = r.namedChildren[0], t = p && field(p, "type");
  return t ? t.text : "";
}
function fn(n, owner) {
  const name = field(n, "name"), ps = field(n, "parameters");
  if (!name || name.text === "_") return null;
  const abstract = n.type === "method_elem";
  return { function: { name: name.text, kind: "method", owner, params: params(ps), returns: returns(n), body: field(n, "body"),
    modifiers: abstract ? [...vis(name.text), "abstract"] : vis(name.text), variadic: !!ps && named(ps, "variadic_parameter_declaration").length > 0 } };
}
function typeSpec(n) {
  const name = field(n, "name"), t = field(n, "type");
  if (!name || name.text === "_") return null;
  const cls = { name: name.text, kind: "type", supers: [], fields: [], members: [], body: null, modifiers: vis(name.text) };
  if (t && t.type === "struct_type") {
    cls.kind = "struct";
    const list = first(t, "field_declaration_list");
    for (const f of list ? named(list, "field_declaration") : []) {
      const ft = field(f, "type"), names = named(f, "field_identifier");
      if (!names.length) { if (ft) cls.supers.push({ name: typeName(ft.text), rel: "extends", node: f }); continue; } // embedding
      for (const fi of names) if (fi.text !== "_") cls.fields.push({ name: fi.text, type: ft ? ft.text : "", node: fi, modifiers: vis(fi.text) });
    }
  } else if (t && t.type === "interface_type") {
    cls.kind = "interface";
    for (const m of t.namedChildren) {
      if (m.type === "method_elem") cls.members.push(m);
      else if (m.type === "type_elem" && m.namedChildCount === 1) cls.supers.push({ name: typeName(m.namedChildren[0].text), rel: "extends", node: m }); // an embedded interface, not a union
    }
  }
  return { class: cls };
}
/** `var`/`const` specs: one field per name, each with its own initializer when there is one per name. */
function specs(n, kind) {
  const out = [];
  const all = n.namedChildren.flatMap(c => (c.type === "var_spec_list" ? c.namedChildren : [c])).filter(c => c.type === "var_spec" || c.type === "const_spec");
  for (const s of all) {
    const names = s.namedChildren.filter(c => c.type === "identifier"), t = field(s, "type"), v = field(s, "value");
    const vals = v ? v.namedChildren : [];
    names.forEach((nm, i) => {
      if (nm.text === "_") return;
      const init = vals.length === names.length ? vals[i] : i === 0 ? v : null;
      out.push({ name: nm.text, type: t ? t.text : "", node: nm, kind, modifiers: vis(nm.text), init });
    });
  }
  return out;
}
const caseBody = c => first(c, "statement_list");

module.exports = {
  name: "go", grammar: "go", prefix: "go", exts: [".go"], overloads: false, packageScope: true, fileFields: true, importUses: false,
  lib: p => "go:" + p, // library names as the compiler adapter writes them: go:net/http.ResponseWriter#WriteHeader
  statement: n => n.type === "var_declaration" || n.type === "const_declaration", // package-level initializers run in the file container
  common: new Set(["Error", "String", "Len", "Less", "Swap", "Close", "Read", "Write", "Get", "Set"]),
  package(r, rel) {
    const c = first(r, "package_clause"), id = c && first(c, "package_identifier");
    clauses.set(rel, id ? id.text : "");
    return dirOf(rel); // without the core's ids.pkg: still one package per directory
  },
  fileIds(rel, pkg, root) {
    const dir = dirOf(rel), m = goMod(root, dir);
    let p = m ? m.path + (dir === m.dir ? "" : "/" + (m.dir ? dir.slice(m.dir.length + 1) : dir)) : dir || clauses.get(rel) || "main";
    if ((clauses.get(rel) || "").endsWith("_test")) p += "_test"; // the external test package
    const base = "go:" + p;
    return { base, container: base + "." + path.posix.basename(rel).replace(/\./g, "_"), pkg: p };
  },
  imports(r) {
    const out = [];
    for (const d of named(r, "import_declaration")) {
      const list = first(d, "import_spec_list");
      for (const s of list ? named(list, "import_spec") : named(d, "import_spec")) {
        const p = field(s, "path"), alias = field(s, "name");
        const ip = p ? p.text.replace(/^["`]|["`]$/g, "") : "";
        if (!ip || (alias && alias.type === "blank_identifier")) continue;
        if (alias && alias.type === "dot") { out.push({ name: "*", path: ip }); continue; }
        // shortcut: the package name is guessed from the path (`echo/v4` -> echo, `yaml.v3` -> yaml); upgrade by reading its package clause
        const guess = ip.replace(/\/v\d+$/, "").split("/").pop().replace(/\.v\d+$/, "").replace(/^go-/, "").replace(/-go$/, "").replace(/[^\w]/g, "_");
        out.push({ name: alias ? alias.text : guess, path: ip });
      }
    }
    return out;
  },
  declare(n, ctx) {
    switch (n.type) {
      case "type_declaration": return { namespace: n };
      case "type_spec": case "type_alias": return typeSpec(n);
      case "function_declaration": return fn(n, "");
      case "method_declaration": {
        const r = field(n, "receiver"), p = r && r.namedChildren.find(c => c.type === "parameter_declaration"), t = p && field(p, "type");
        return t ? fn(n, typeName(t.text.replace(/^\(|\)$/g, ""))) : null;
      }
      case "method_elem": return fn(n, "");
      case "var_declaration": case "const_declaration": return ctx === "file" ? { fields: specs(n, n.type === "var_declaration" ? "var" : "const") } : null;
    }
    return null;
  },
  call(n) {
    if (n.type === "composite_literal") { const t = field(n, "type"); return t ? { name: t.text, receiver: null, args: 0, isNew: true } : null; } // User{...}
    if (n.type !== "call_expression") return null;
    const f = field(n, "function"), a = field(n, "arguments"), args = a ? a.namedChildCount : 0;
    if (!f) return null;
    if (f.type === "identifier") return { name: f.text, receiver: null, args };
    if (f.type === "selector_expression") return { name: field(f, "field").text, receiver: field(f, "operand"), args };
    return null;
  },
  locals(n) {
    switch (n.type) {
      case "short_var_declaration": case "range_clause": {
        const l = field(n, "left"), r = field(n, "right");
        if (!l) return null;
        const names = l.namedChildren.filter(c => c.type === "identifier"), vals = n.type === "range_clause" || !r ? [] : r.namedChildren;
        return names.map((nm, i) => ({ name: nm.text, type: "", init: vals.length === names.length ? vals[i] : i === 0 && vals.length === 1 ? vals[0] : null }));
      }
      case "var_declaration": return specs(n, "var").map(f => ({ name: f.name, type: f.type, init: f.init }));
      case "func_literal": return params(field(n, "parameters"));
      case "type_switch_statement": { const a = field(n, "alias"); return a ? a.namedChildren.map(c => ({ name: c.text, type: "" })) : null; }
    }
    return null;
  },
  member(n) { // receiver.field, when it is not the callee of a call; the key of `User{Name: x}`
    if (n.type === "literal_element" && n.parent && n.parent.type === "keyed_element" && same(field(n.parent, "key"), n) && n.namedChildren[0] && n.namedChildren[0].type === "identifier") {
      const lit = n.parent.parent && n.parent.parent.parent;
      return lit && lit.type === "composite_literal" ? { receiver: lit, name: n.text } : null;
    }
    if (n.type !== "selector_expression" || (n.parent && n.parent.type === "call_expression" && same(field(n.parent, "function"), n))) return null;
    return { receiver: field(n, "operand"), name: field(n, "field").text };
  },
  isSelf(n) { // the receiver of the enclosing method: `m` in `func (m *Memory) Find()`
    if (n.type !== "identifier") return false;
    for (let p = n.parent; p; p = p.parent) if (p.type === "method_declaration") {
      const r = field(p, "receiver"), d = r && r.namedChildren.find(c => c.type === "parameter_declaration"), id = d && first(d, "identifier");
      return !!id && id.text === n.text;
    }
    return false;
  },
  ident: n => (n.type === "identifier" ? n.text : ""),
  exprType(e) { // `&Memory{}` and `Memory{}` are of type Memory
    if (e.type === "unary_expression" && e.text.startsWith("&")) e = field(e, "operand") || e;
    const t = e.type === "composite_literal" && field(e, "type");
    return t ? t.text : "";
  },
  logical: n => n.type === "binary_expression" && n.children.some(c => !c.isNamed && (c.type === "&&" || c.type === "||")),
  block(n) {
    if (n.type === "block") { const l = first(n, "statement_list"); return l ? l.namedChildren.filter(c => !/comment/.test(c.type)) : []; }
    return n.type === "statement_list" ? n.namedChildren.filter(c => !/comment/.test(c.type)) : null;
  },
  control(n) {
    switch (n.type) {
      case "if_statement": {
        const els = field(n, "alternative");
        return { k: "if", cond: field(n, "condition"), then: field(n, "consequence"), else: els, elseIf: !!els && els.type === "if_statement" };
      }
      case "for_statement": {
        const c = first(n, "for_clause"), r = first(n, "range_clause");
        return { k: "loop", body: field(n, "body"), cond: c ? field(c, "condition") : r ? field(r, "right") : n.namedChildren.find(x => !same(x, field(n, "body"))) || null };
      }
      case "expression_switch_statement": case "type_switch_statement": case "select_statement": {
        const cases = n.namedChildren.filter(c => /_case$/.test(c.type)).map(c => {
          const isDefault = c.type === "default_case";
          const head = c.text.slice(0, c.text.indexOf(":")).trim();
          return { node: c, isDefault, label: head, body: caseBody(c) };
        });
        return { k: "switch", subject: field(n, "value"), cases };
      }
      case "labeled_statement": return { k: "block", label: (field(n, "label") || n).text + ":", body: n.namedChildren[n.namedChildren.length - 1] };
      case "return_statement": return { k: "return" };
      case "break_statement": return { k: "break" };
      case "continue_statement": return { k: "continue" };
      case "expression_statement": { // panic(...) ends the function as a throw does
        const c = n.namedChildren[0], f = c && c.type === "call_expression" && field(c, "function");
        return f && f.type === "identifier" && f.text === "panic" ? { k: "throw" } : null;
      }
    }
    return null;
  },
};
