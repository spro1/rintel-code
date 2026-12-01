// Rust for the tree-sitter adapter (grammar tree-sitter-rust). Structs, enums and traits are classes; `impl T` and
// `impl Trait for T` blocks give T its methods (owner T), and `impl Trait for T` in T's file makes T implement Trait.
"use strict";
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const field = (n, f) => n.childForFieldName(f);
const isComment = n => /comment/.test(n.type);
const SELF = n => n.type === "self";
const upper = s => /^[A-Z]/.test(s);
// wrappers whose methods are those of what they wrap
const WRAP = /^(?:Box|Arc|Rc)<(.*)>$/s;

/** Generic parameters in scope of n (its own, its impl's) → their first bound: `R: Repo` makes `R` mean `Repo`. */
function generics(n) {
  const g = new Map();
  for (let x = n; x; x = x.parent) {
    for (const tp of (field(x, "type_parameters") || { namedChildren: [] }).namedChildren) {
      const b = field(tp, "bounds"), name = field(tp, "name");
      if (name && b && b.namedChildren[0] && !g.has(name.text)) g.set(name.text, b.namedChildren[0].text);
    }
    for (const w of x.namedChildren.filter(c => c.type === "where_clause")) for (const p of w.namedChildren) {
      const b = field(p, "bounds"), l = field(p, "left");
      if (l && b && b.namedChildren[0] && !g.has(l.text)) g.set(l.text, b.namedChildren[0].text);
    }
    if (x.type === "impl_item" || x.type === "trait_item" || x.type === "struct_item" || x.type === "enum_item") break;
  }
  return g;
}
/** The type a written type stands for: `Box<dyn Repo>` → `Repo`, `&mut R` with `R: Repo` → `Repo`, `Self` → the owner. */
function norm(t, g, owner) {
  if (!t) return "";
  t = t.replace(/^&\s*(?:'\w+\s+)?(?:mut\s+)?/, "").replace(/^(?:dyn|impl)\s+/, "").trim();
  const w = t.match(WRAP);
  if (w) return norm(w[1], g, owner);
  if (t === "Self" && owner) return owner;
  if (g && g.has(t)) return norm(g.get(t), null, owner);
  return t;
}
/** The type an `impl` block is for, as a plain name. */
function implOf(n) {
  for (let x = n.parent; x; x = x.parent) {
    if (x.type === "impl_item") { const t = field(x, "type"); return t ? t.text.replace(/<.*$/s, "").split("::").pop() : ""; }
    if (x.type === "trait_item" || x.type === "function_item" || x.type === "source_file") return "";
  }
  return "";
}

function attrs(n) {
  const anns = [];
  for (let p = n.previousNamedSibling; p && (p.type === "attribute_item" || isComment(p)); p = p.previousNamedSibling) {
    const a = first(p, "attribute");
    if (!a) continue;
    const name = a.namedChildren[0], args = field(a, "arguments");
    const value = args ? args.namedChildren.filter(c => !isComment(c)).map(c => c.text.replace(/^"(.*)"$/s, "$1")) : [];
    anns.unshift({ name: name ? name.text : a.text, args: value.length ? { value: value.length === 1 ? value[0] : value } : {} });
  }
  return anns.length ? anns : undefined;
}
function mods(n) {
  const m = [];
  const v = first(n, "visibility_modifier");
  if (v) m.push(v.text);
  const fm = first(n, "function_modifiers");
  if (fm) for (const c of fm.children) m.push(c.text);
  return m;
}
function fn(n) {
  const owner = implOf(n), g = generics(n);
  const ps = field(n, "parameters");
  const list = ps ? ps.namedChildren : [];
  const params = list.filter(p => p.type === "parameter").map(p => ({ name: (field(p, "pattern") || p).text, type: norm((field(p, "type") || { text: "" }).text, g, owner) }));
  const m = mods(n);
  if ((owner || (n.parent && n.parent.parent && n.parent.parent.type === "trait_item")) && !list.some(p => p.type === "self_parameter")) m.push("static"); // an associated function
  const ret = field(n, "return_type");
  return { function: { name: field(n, "name").text, kind: "method", owner, params, returns: ret ? norm(ret.text, g, owner) : "", body: field(n, "body"),
    expr: false, modifiers: m, annotations: attrs(n), variadic: list.some(p => p.type === "variadic_parameter") } };
}
/** `impl Trait for Name` blocks in the file that declares Name. */
function impls(n, name) {
  let r = n;
  while (r.parent) r = r.parent;
  const out = [];
  const walk = x => {
    for (const c of x.namedChildren) {
      if (c.type === "impl_item") {
        const tr = field(c, "trait"), t = field(c, "type");
        if (tr && t && t.text.replace(/<.*$/s, "").split("::").pop() === name) out.push({ name: tr.text, rel: "implements", node: c });
      } else if (c.type === "mod_item") { const b = field(c, "body"); if (b) walk(b); }
    }
  };
  walk(r);
  return out;
}
/** Names a pattern binds: `Some(x)` → x, `(a, b)` → a, b; not the type or variant names in it. */
function bound(p, out) {
  if (!p) return out;
  if (p.type === "identifier") { out.push({ name: p.text, type: "" }); return out; }
  if (p.type === "shorthand_field_identifier") { out.push({ name: p.text, type: "" }); return out; }
  for (let i = 0; i < p.childCount; i++) {
    const c = p.child(i), f = p.fieldNameForChild(i);
    if (c.isNamed && f !== "type" && c.type !== "scoped_identifier" && f !== "condition" && f !== "value") bound(c, out);
  }
  return out;
}
/** A call's path `a::b::f`: a module (lowercase, crate, super, self) rather than a type. */
const modulePath = p => !p || p.type === "crate" || p.type === "super" || p.type === "self" || (p.type === "identifier" && !upper(p.text) && p.text !== "Self")
  || (p.type === "scoped_identifier" && !upper(field(p, "name").text));

module.exports = {
  name: "rust", grammar: "rust", prefix: "rs", exts: [".rs"], overloads: false, packages: false,
  importUses: false, // `use` names crate modules and functions too; only types and calls are recorded
  imports(r) {
    const out = [];
    const expand = (n, prefix) => {
      const join = s => (prefix ? prefix + "::" + s : s);
      switch (n.type) {
        case "identifier": case "scoped_identifier": case "crate": case "super":
          out.push({ name: n.text.split("::").pop(), path: join(n.text) }); break;
        case "self": if (prefix) out.push({ name: prefix.split("::").pop(), path: prefix }); break;
        case "use_as_clause": out.push({ name: field(n, "alias").text, path: join(field(n, "path").text) }); break;
        case "scoped_use_list": { const p = field(n, "path"); for (const c of field(n, "list").namedChildren) expand(c, join(p ? p.text : "")); break; }
        case "use_list": for (const c of n.namedChildren) expand(c, prefix); break;
      }
    };
    const walk = x => { for (const c of x.namedChildren) if (c.type === "use_declaration") expand(field(c, "argument"), ""); else if (c.type === "mod_item" && field(c, "body")) walk(field(c, "body")); };
    walk(r);
    // `pricing::describe(x)` names the function as fully as a `use` would
    const calls = [];
    const scan = x => {
      if (x.type === "call_expression") {
        const f = field(x, "function");
        if (f && f.type === "scoped_identifier" && field(f, "path") && modulePath(field(f, "path"))) calls.push({ name: field(f, "name").text, path: f.text });
      }
      for (const c of x.namedChildren) scan(c);
    };
    scan(r);
    const have = new Set(out.map(i => i.name));
    return out.concat(calls.filter(c => !have.has(c.name) && (have.add(c.name), true))).filter(i => i.name && i.name !== "self");
  },
  declare(n) {
    switch (n.type) {
      case "struct_item": case "enum_item": case "union_item": case "trait_item": {
        const name = field(n, "name").text, g = generics(n);
        const kind = n.type === "trait_item" ? "trait" : n.type === "enum_item" ? "enum" : "struct";
        const supers = n.type === "trait_item"
          ? (field(n, "bounds") ? field(n, "bounds").namedChildren.map(b => ({ name: b.text, rel: "extends", node: b })) : [])
          : impls(n, name);
        const body = field(n, "body");
        const fields = n.type !== "trait_item" && body && body.type === "field_declaration_list"
          ? body.namedChildren.filter(f => f.type === "field_declaration").map(f => ({ name: field(f, "name").text, type: norm(field(f, "type").text, g, name), node: f, modifiers: mods(f) }))
          : [];
        return { class: { name, kind, supers, fields, body: n.type === "trait_item" ? body : null, modifiers: mods(n), annotations: attrs(n) } };
      }
      case "impl_item": case "mod_item": { const b = field(n, "body"); return b ? { namespace: b } : null; }
      case "function_item": case "function_signature_item": return fn(n);
    }
    return null;
  },
  call(n) {
    if (n.type === "struct_expression") { // `User { .. }` builds a User
      const t = field(n, "name");
      const name = t ? t.text.replace(/<.*$/s, "") : "";
      return { name: name === "Self" ? implOf(n) : name, receiver: null, args: 0, isNew: true };
    }
    if (n.type !== "call_expression") return null;
    let f = field(n, "function");
    if (f && f.type === "generic_function") f = field(f, "function");
    const a = field(n, "arguments");
    const args = a ? a.namedChildren.filter(c => !isComment(c)).length : 0;
    if (!f) return null;
    if (f.type === "identifier") return { name: f.text, receiver: null, args };
    if (f.type === "field_expression") { const name = field(f, "field"); return name.type === "field_identifier" ? { name: name.text, receiver: field(f, "value"), args } : null; }
    if (f.type === "scoped_identifier") {
      const p = field(f, "path");
      return { name: field(f, "name").text, receiver: modulePath(p) ? null : p, args }; // `Type::f()` is a static call
    }
    return null;
  },
  locals(n) {
    switch (n.type) {
      case "let_declaration": {
        const p = field(n, "pattern"), t = field(n, "type");
        if (p && p.type === "identifier") return [{ name: p.text, type: t ? norm(t.text, generics(n), implOf(n)) : "", init: field(n, "value") }];
        return bound(p, []);
      }
      case "for_expression": case "let_condition": case "match_arm": return bound(field(n, "pattern"), []);
      case "closure_expression": return bound(field(n, "parameters"), []);
    }
    return null;
  },
  member(n) { // receiver.field, when it is not the callee of a call
    if (n.type !== "field_expression" || (n.parent && n.parent.type === "call_expression" && same(field(n.parent, "function"), n))) return null;
    const f = field(n, "field");
    return f && f.type === "field_identifier" ? { receiver: field(n, "value"), name: f.text } : null;
  },
  isSelf: n => SELF(n) || (n.type === "identifier" && n.text === "Self"),
  ident(n) {
    // `self.repo` reads as the bare field name, so the core types it from the field (Rust has no bare field access)
    if (n.type === "field_expression" && SELF(field(n, "value")) && field(n, "field").type === "field_identifier") return field(n, "field").text;
    if (n.type === "scoped_identifier" || n.type === "scoped_type_identifier") { const x = field(n, "name"); return x && upper(x.text) ? x.text : ""; } // crate::a::Type
    if (n.type !== "identifier" || n.text === "Self") return "";
    const p = n.parent;
    if (p && (p.type === "token_tree" || p.type === "macro_invocation" || (p.type === "scoped_identifier" && same(field(p, "name"), n)) || (p.type === "call_expression" && same(field(p, "function"), n)))) return "";
    return n.text;
  },
  exprType(n) { // `Repo::new(..)` is a Repo by convention
    if (n.type !== "call_expression") return "";
    const f = field(n, "function");
    if (!f || f.type !== "scoped_identifier" || field(f, "name").text !== "new") return "";
    const p = field(f, "path");
    return p && !modulePath(p) && p.text !== "Self" ? p.text : "";
  },
  logical: n => n.type === "binary_expression" && n.children.some(c => !c.isNamed && (c.type === "&&" || c.type === "||")),
  block(n) {
    if (n.type !== "block" && n.type !== "declaration_list") return null;
    return n.namedChildren.filter(c => !isComment(c) && c.type !== "empty_statement" && c.type !== "label").map(c => (c.type === "expression_statement" && c.namedChildren[0] ? c.namedChildren[0] : c));
  },
  control(n) {
    switch (n.type) {
      case "if_expression": {
        const alt = field(n, "alternative");
        const els = alt ? alt.namedChildren[0] || null : null;
        return { k: "if", cond: field(n, "condition"), then: field(n, "consequence"), else: els, elseIf: !!els && els.type === "if_expression" };
      }
      case "loop_expression": case "while_expression": case "for_expression":
        return { k: "loop", body: field(n, "body"), cond: field(n, "condition") || field(n, "value") };
      case "match_expression": {
        const b = field(n, "body");
        const cases = (b ? b.namedChildren.filter(c => c.type === "match_arm") : []).map(arm => {
          const p = field(arm, "pattern");
          return { node: arm, isDefault: !!p && p.text === "_", label: p ? p.text : "", body: field(arm, "value") };
        });
        return { k: "switch", subject: field(n, "value"), cases };
      }
      case "unsafe_block": case "async_block": case "const_block": return { k: "block", label: n.type.replace("_block", ""), body: first(n, "block") };
      case "block": return n.parent && n.parent.type === "expression_statement" ? { k: "block", label: "", body: n } : null;
      case "return_expression": return { k: "return" };
      case "break_expression": return { k: "break" };
      case "continue_expression": return { k: "continue" };
      case "macro_invocation": return /^(panic|unreachable|todo|unimplemented)$/.test((field(n, "macro") || n).text) ? { k: "throw" } : null;
    }
    return null;
  },
};
