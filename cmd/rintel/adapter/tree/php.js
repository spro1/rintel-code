// PHP for the tree-sitter adapter (grammar tree-sitter-php, the `php` flavour: HTML around `<?php` is ignored).
// Variables keep their `$` (`$user`), so a local never reads as a field; properties are named without it.
"use strict";
const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const field = (n, f) => (n ? n.childForFieldName(f) : null);
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const unq = t => t.replace(/^\\/, "");
const str = t => t.replace(/^(['"])(.*)\1$/s, "$2");
const CLASSES = { class_declaration: "class", interface_declaration: "interface", trait_declaration: "trait", enum_declaration: "enum" };
const SCOPED = new Set(["scoped_call_expression", "class_constant_access_expression", "scoped_property_access_expression"]);

/** A written type without `null` in a union and without the leading `\`: `?User`, `User|null`, `\App\User`. */
function typeText(t) {
  if (!t) return "";
  const parts = t.text.split("|").map(s => unq(s.trim())).filter(s => s && s.toLowerCase() !== "null");
  return parts.length === 1 ? parts[0] : t.text;
}
function modifiers(n) {
  return n.namedChildren.filter(c => /_modifier$/.test(c.type)).map(c => c.text);
}
function attributes(n) {
  const list = field(n, "attributes") || first(n, "attribute_list");
  if (!list) return undefined;
  const out = [];
  for (const g of named(list, "attribute_group")) for (const a of named(g, "attribute")) {
    const args = {}, ps = field(a, "parameters");
    const pos = [];
    for (const arg of ps ? named(ps, "argument") : []) {
      const key = field(arg, "name"), v = arg.namedChildren.filter(c => !same(c, key)).map(c => str(c.text)).join("");
      if (key) args[key.text] = v; else pos.push(v);
    }
    if (pos.length) args.value = pos.length === 1 ? pos[0] : pos;
    const nm = a.namedChildren[0];
    out.push({ name: nm ? unq(nm.text) : a.text, args });
  }
  return out.length ? out : undefined;
}
function params(list) {
  return list ? list.namedChildren.filter(p => /parameter$/.test(p.type))
    .map(p => ({ name: (field(p, "name") || p).text.replace(/^&/, ""), type: typeText(field(p, "type")) })) : [];
}
const varName = v => (v ? v.text.replace(/^\$/, "") : "");

function enclosing(n) {
  let c = n.parent;
  while (c && !CLASSES[c.type]) c = c.parent;
  return c && module.exports.declare(c);
}
/** `$this->prop` typed by the property or promoted constructor parameter of the enclosing class. */
function thisProp(e) {
  const o = field(e, "object"), nm = field(e, "name");
  if (!o || o.type !== "variable_name" || o.text !== "$this" || !nm || nm.type !== "name") return "";
  const d = enclosing(e);
  const f = d && d.class.fields.find(x => x.name === nm.text);
  return f ? f.type : "";
}

module.exports = {
  name: "php", grammar: "php", prefix: "php", exts: [".php"], overloads: false,
  package(r) {
    const ns = r.namedChildren.find(c => c.type === "namespace_definition");
    const nm = ns && field(ns, "name");
    return nm ? nm.text : "";
  },
  imports(r) { // `use A\B;`, `use A\B as C;`, `use A\{B, C as D};`, `use function A\f;`; in `namespace X { }` too
    const out = [];
    const decls = [...named(r, "namespace_use_declaration")];
    for (const ns of named(r, "namespace_definition")) { const b = field(ns, "body"); if (b) decls.push(...named(b, "namespace_use_declaration")); }
    for (const d of decls) {
      const group = field(d, "body"), prefix = group ? first(d, "namespace_name") : null;
      for (const cl of named(group || d, "namespace_use_clause")) {
        const alias = field(cl, "alias"), q = cl.namedChildren.find(c => !same(c, alias));
        if (!q) continue;
        const p = unq((prefix ? unq(prefix.text) + "\\" : "") + q.text);
        out.push({ name: alias ? alias.text : p.split("\\").pop(), path: p });
      }
    }
    return out;
  },
  declare(n) {
    const kind = CLASSES[n.type];
    if (kind) {
      const name = field(n, "name"), body = field(n, "body");
      const supers = [];
      for (const cl of [...named(n, "base_clause"), ...named(n, "class_interface_clause")])
        for (const t of cl.namedChildren) if (t.type === "name" || t.type === "qualified_name")
          supers.push({ name: unq(t.text), rel: cl.type === "base_clause" ? "extends" : "implements", node: t });
      const fields = [];
      for (const u of body ? named(body, "use_declaration") : []) // traits mixed in
        for (const t of u.namedChildren) if (t.type === "name" || t.type === "qualified_name") supers.push({ name: unq(t.text), rel: "", node: t });
      for (const m of body ? named(body, "method_declaration") : []) { // constructor property promotion
        if (!field(m, "name") || field(m, "name").text.toLowerCase() !== "__construct") continue;
        const ps = field(m, "parameters");
        for (const p of ps ? named(ps, "property_promotion_parameter") : [])
          fields.push({ name: varName(field(p, "name")), type: typeText(field(p, "type")), node: p, modifiers: modifiers(p) });
      }
      for (const p of body ? named(body, "property_declaration") : []) { // also read here so thisProp() sees them
        const t = typeText(field(p, "type"));
        for (const el of named(p, "property_element")) fields.push({ name: varName(field(el, "name")), type: t, node: p, modifiers: modifiers(p) });
      }
      return { class: { name: name ? name.text : "", kind, supers, fields, body, modifiers: modifiers(n), annotations: attributes(n), members: [] } };
    }
    switch (n.type) {
      case "method_declaration": case "function_definition": {
        const name = field(n, "name"), ctor = n.type === "method_declaration" && name && name.text.toLowerCase() === "__construct";
        const ps = params(field(n, "parameters"));
        return { function: { name: ctor ? "constructor" : name ? name.text : "", kind: ctor ? "constructor" : "method", params: ps, returns: typeText(field(n, "return_type")),
          body: field(n, "body"), expr: false, modifiers: modifiers(n), annotations: attributes(n), variadic: field(n, "parameters") ? named(field(n, "parameters"), "variadic_parameter").length > 0 : false } };
      }
      case "const_declaration": return { fields: named(n, "const_element").map(c => ({ name: (c.namedChildren[0] || c).text, type: "", node: n, modifiers: ["const", ...modifiers(n)] })) };
      case "enum_case": return { fields: [{ name: (field(n, "name") || n).text, type: "", node: n, modifiers: ["case"] }] };
    }
    return null;
  },
  // executable code outside functions: a script or the top of a namespace
  statement(n) {
    const p = n.parent;
    const top = p && (p.type === "program" || (p.type === "compound_statement" && p.parent && p.parent.type === "namespace_definition"));
    return !!top && /_statement$/.test(n.type) && n.type !== "compound_statement" && n.type !== "declare_statement" && n.type !== "empty_statement";
  },
  call(n) {
    const args = a => (a ? named(a, "argument").length : 0);
    switch (n.type) {
      case "function_call_expression": {
        const f = field(n, "function");
        if (!f || (f.type !== "name" && f.type !== "qualified_name")) return null; // `$fn()`, closures
        return { name: unq(f.text).split("\\").pop(), receiver: null, args: args(field(n, "arguments")) };
      }
      case "member_call_expression": case "nullsafe_member_call_expression": {
        const nm = field(n, "name");
        return nm && nm.type === "name" ? { name: nm.text, receiver: field(n, "object"), args: args(field(n, "arguments")) } : null;
      }
      case "scoped_call_expression": {
        const nm = field(n, "name");
        if (!nm || nm.type !== "name") return null;
        const ctor = nm.text.toLowerCase() === "__construct";
        return { name: ctor ? "constructor" : nm.text, receiver: field(n, "scope"), args: args(field(n, "arguments")) };
      }
      case "object_creation_expression": {
        const t = n.namedChildren[0], a = args(first(n, "arguments"));
        if (!t || (t.type !== "name" && t.type !== "qualified_name")) return null; // `new class {}`, `new $cls`
        if (/^(self|static)$/i.test(t.text)) return { name: "constructor", receiver: t, args: a }; // isSelf() reads it as this class
        return { name: unq(t.text), receiver: null, args: a, isNew: true };
      }
    }
    return null;
  },
  locals(n) {
    if (n.type === "assignment_expression") {
      const l = field(n, "left");
      return l && l.type === "variable_name" ? [{ name: l.text, type: "", init: field(n, "right") }] : null;
    }
    if (n.type === "catch_clause") { const v = field(n, "name"), t = field(n, "type"); return v ? [{ name: v.text, type: t ? unq(t.namedChildren[0] ? t.namedChildren[0].text : t.text) : "", init: null }] : null; }
    if (n.type === "foreach_statement") return n.namedChildren.filter(c => c.type === "variable_name").slice(1).map(v => ({ name: v.text, type: "", init: null }));
    return null;
  },
  member(n) { // `$obj->prop`, `$obj?->prop`, `self::CONST`, `static::$prop`
    if (n.type === "member_access_expression" || n.type === "nullsafe_member_access_expression") {
      const nm = field(n, "name");
      return nm && nm.type === "name" ? { receiver: field(n, "object"), name: nm.text } : null;
    }
    if (n.type === "class_constant_access_expression") { const [s, c] = n.namedChildren; return s && c ? { receiver: s, name: c.text } : null; }
    if (n.type === "scoped_property_access_expression") { const nm = field(n, "name"); return nm ? { receiver: field(n, "scope"), name: varName(nm) } : null; }
    return null;
  },
  isSelf: n => (n.type === "variable_name" && n.text === "$this") || ((n.type === "relative_scope" || n.type === "name") && /^(self|static)$/i.test(n.text)),
  ident(n) {
    if (n.type === "variable_name") return n.text;
    // a class name where a receiver stands: `Foo::bar()`, `Foo::X`
    if ((n.type === "name" || n.type === "qualified_name") && n.parent && SCOPED.has(n.parent.type) && same(n.parent.namedChildren[0], n)) return unq(n.text);
    return "";
  },
  exprType(e) {
    if (e.type === "member_access_expression" || e.type === "nullsafe_member_access_expression") return thisProp(e);
    if (e.type === "relative_scope" && e.text.toLowerCase() === "parent") { const d = enclosing(e), s = d && d.class.supers.find(x => x.rel === "extends"); return s ? s.name : ""; }
    if (e.type === "parenthesized_expression" && e.namedChildren[0]) return module.exports.exprType(e.namedChildren[0]);
    return "";
  },
  logical: n => n.type === "conditional_expression" ||
    (n.type === "binary_expression" && n.children.some(c => !c.isNamed && /^(&&|\|\||and|or|xor|\?\?)$/i.test(c.type))),
  block: n => (n.type === "compound_statement" || n.type === "colon_block" ? n.namedChildren.filter(c => c.type !== "comment")
    : n.type === "case_statement" || n.type === "default_statement" ? n.namedChildren.filter(c => c.type !== "comment" && !same(c, field(n, "value"))) : null),
  control(n) {
    switch (n.type) {
      case "if_statement": case "else_if_clause": {
        // if_statement holds every elseif/else as an `alternative`; an else_if_clause continues with its next sibling
        const alt = n.type === "if_statement" ? n.childrenForFieldName("alternative").filter(Boolean)[0] : n.nextNamedSibling;
        const next = alt && (alt.type === "else_if_clause" || alt.type === "else_clause") ? alt : null;
        return { k: "if", cond: field(n, "condition"), then: field(n, "body"), else: next && next.type === "else_clause" ? field(next, "body") : next, elseIf: !!next && next.type === "else_if_clause" };
      }
      case "foreach_statement": case "for_statement": case "while_statement":
        return { k: "loop", body: field(n, "body"), cond: field(n, "condition") };
      case "do_statement":
        return { k: "loop", body: field(n, "body"), headText: "do … while " + (field(n, "condition") || { text: "" }).text, cond: field(n, "condition") };
      case "switch_statement": {
        const b = field(n, "body");
        const cases = (b ? b.namedChildren : []).filter(c => c.type === "case_statement" || c.type === "default_statement").map(c => ({
          node: c, isDefault: c.type === "default_statement", label: c.type === "default_statement" ? "default" : "case " + (field(c, "value") || c).text, body: c }));
        return { k: "switch", subject: field(n, "condition"), cases };
      }
      case "match_expression": {
        const b = field(n, "body");
        const cases = (b ? b.namedChildren : []).filter(c => c.type === "match_conditional_expression" || c.type === "match_default_expression").map(c => {
          const d = c.type === "match_default_expression";
          return { node: c, isDefault: d, label: d ? "default" : (field(c, "conditional_expressions") || c).text, body: field(c, "return_expression") };
        });
        return { k: "switch", subject: field(n, "condition"), cases };
      }
      case "try_statement":
        return { k: "try", body: field(n, "body"),
          catches: named(n, "catch_clause").map(c => ({ node: c, label: "catch " + [field(c, "type"), field(c, "name")].filter(Boolean).map(x => x.text).join(" "), body: field(c, "body") })),
          finally: first(n, "finally_clause") ? field(first(n, "finally_clause"), "body") : null };
      case "return_statement": return { k: "return" };
      case "throw_statement": return { k: "throw" };
      case "expression_statement": return n.namedChildren[0] && n.namedChildren[0].type === "throw_expression" ? { k: "throw" } : null; // PHP 8: throw is an expression
      case "break_statement": return { k: "break" };
      case "continue_statement": return { k: "continue" };
    }
    return null;
  },
};
