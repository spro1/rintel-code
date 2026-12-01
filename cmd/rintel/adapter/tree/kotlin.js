// Kotlin for the tree-sitter adapter (grammar @tree-sitter-grammars/tree-sitter-kotlin).
"use strict";
const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const TYPES = new Set(["user_type", "nullable_type", "function_type", "parenthesized_type", "non_nullable_type"]);
const typeChild = n => n.namedChildren.find(c => TYPES.has(c.type)) || null;
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const kw = (n, word) => n.children.some(c => !c.isNamed && c.type === word);

function modifiers(n) {
  const m = first(n, "modifiers");
  if (!m) return { modifiers: [], annotations: undefined };
  const mods = m.namedChildren.filter(c => c.type !== "annotation").map(c => c.text);
  const anns = named(m, "annotation").map(a => {
    const inv = first(a, "constructor_invocation");
    const t = inv ? first(inv, "user_type") : first(a, "user_type");
    const args = inv ? first(inv, "value_arguments") : null;
    const value = args ? args.namedChildren.map(v => v.text.replace(/^"(.*)"$/s, "$1")) : [];
    return { name: t ? t.text : a.text.slice(1), args: value.length ? { value: value.length === 1 ? value[0] : value } : {} };
  });
  return { modifiers: mods, annotations: anns.length ? anns : undefined };
}
function params(list) {
  return list ? list.namedChildren.filter(p => p.type === "parameter" || p.type === "class_parameter")
    .map(p => ({ name: (first(p, "identifier") || p).text, type: typeChild(p) ? typeChild(p).text : "" })) : [];
}
function fn(n, kind) {
  const ps = first(n, "function_value_parameters");
  const types = n.namedChildren.filter(c => TYPES.has(c.type));
  const name = n.childForFieldName("name");
  // `fun Receiver.name()`: an extension function reads as a method of its receiver type
  const receiver = types.length && name && types[0].startIndex < name.startIndex ? types[0].text : "";
  const ret = types.find(t => ps && t.startIndex > ps.startIndex);
  const fb = first(n, "function_body");
  const block = fb && first(fb, "block");
  const body = kind === "constructor" ? first(n, "block") : block || (fb && fb.namedChildren[0]) || null;
  const m = modifiers(n);
  return { function: { name: kind === "constructor" ? "constructor" : name ? name.text : "", kind, owner: receiver, params: params(ps), returns: ret ? ret.text : "",
    body, expr: !!(fb && !block && body), modifiers: m.modifiers, annotations: m.annotations, variadic: ps ? ps.text.includes("vararg") : false } };
}

module.exports = {
  name: "kotlin", grammar: "kotlin", prefix: "kt", exts: [".kt", ".kts"], overloads: true,
  package(r) { const h = first(r, "package_header"); const q = h && first(h, "qualified_identifier"); return q ? q.text : ""; },
  imports(r) {
    return named(r, "import").map(i => {
      const q = first(i, "qualified_identifier"), alias = i.namedChildren.find(c => !same(c, q) && c.type === "identifier");
      const p = q ? q.text : "";
      return { name: alias ? alias.text : p.split(".").pop(), path: p };
    }).filter(i => i.name && i.name !== "*");
  },
  declare(n) {
    switch (n.type) {
      case "class_declaration": case "object_declaration": {
        const name = n.childForFieldName("name");
        const mods = first(n, "modifiers"), m = modifiers(n);
        const enumish = mods && mods.text.includes("enum");
        const kind = kw(n, "interface") ? "interface" : enumish ? "enum" : n.type === "object_declaration" ? "object" : "class";
        const supers = [];
        const ds = first(n, "delegation_specifiers");
        for (const s of ds ? named(ds, "delegation_specifier") : []) {
          const inv = first(s, "constructor_invocation");
          const t = inv ? first(inv, "user_type") : typeChild(s);
          if (t) supers.push({ name: t.text, rel: inv ? "extends" : "", node: s });
        }
        const pc = first(n, "primary_constructor");
        const fields = [];
        for (const p of pc ? named(first(pc, "class_parameters") || pc, "class_parameter") : [])
          if (kw(p, "val") || kw(p, "var")) fields.push({ name: (first(p, "identifier") || p).text, type: typeChild(p) ? typeChild(p).text : "", node: p });
        const members = [];
        if (pc && (first(pc, "modifiers") || kw(pc, "constructor"))) members.push(pc);
        return { class: { name: name ? name.text : "", kind, supers, fields, body: first(n, "class_body") || first(n, "enum_class_body"), modifiers: m.modifiers, annotations: m.annotations, members: [] } };
      }
      case "companion_object": return { namespace: first(n, "class_body") || n };
      case "function_declaration": return fn(n, "method");
      case "secondary_constructor": return fn(n, "constructor");
      case "property_declaration": {
        const v = first(n, "variable_declaration");
        return v ? { fields: [{ name: (first(v, "identifier") || v).text, type: typeChild(v) ? typeChild(v).text : "", node: n, modifiers: modifiers(n).modifiers }] } : null;
      }
    }
    return null;
  },
  call(n) {
    if (n.type !== "call_expression") return null;
    const f = n.namedChildren[0];
    const args = (first(n, "value_arguments") ? named(first(n, "value_arguments"), "value_argument").length : 0) + named(n, "annotated_lambda").length;
    if (f.type === "identifier") return { name: f.text, receiver: null, args };
    if (f.type === "navigation_expression") {
      const parts = f.namedChildren;
      const last = parts[parts.length - 1];
      return last && last.type === "identifier" ? { name: last.text, receiver: parts[0], args } : null;
    }
    return null;
  },
  locals(n) {
    if (n.type !== "property_declaration") return null;
    const v = first(n, "variable_declaration");
    if (!v) return null;
    const init = n.namedChildren.find(c => c.startIndex > v.startIndex && c.type !== "modifiers");
    return [{ name: (first(v, "identifier") || v).text, type: typeChild(v) ? typeChild(v).text : "", init }];
  },
  member(n) { // receiver.property, when it is not the callee of a call
    if (n.type !== "navigation_expression" || (n.parent && n.parent.type === "call_expression" && n.parent.namedChildren[0].id === n.id)) return null;
    const parts = n.namedChildren, last = parts[parts.length - 1];
    return last && last.type === "identifier" ? { receiver: parts[0], name: last.text } : null;
  },
  isSelf: n => n.type === "this_expression",
  ident: n => (n.type === "identifier" ? n.text : ""),
  logical: n => n.type === "binary_expression" && n.children.some(c => !c.isNamed && (c.type === "&&" || c.type === "||" || c.type === "?:")),
  block: n => (n.type === "block" || n.type === "statements" || n.type === "class_body" ? n.namedChildren.filter(c => !/comment/.test(c.type)) : null),
  control(n) {
    switch (n.type) {
      case "if_expression": {
        const cond = n.childForFieldName("condition");
        const rest = n.namedChildren.filter(c => !same(c, cond));
        const els = rest[1] || null;
        return { k: "if", cond, then: rest[0] || null, else: els, elseIf: !!els && els.type === "if_expression" };
      }
      case "for_statement": case "while_statement": case "do_while_statement": {
        const body = first(n, "block") || n.namedChildren.filter(c => !same(c, n.childForFieldName("condition"))).pop() || null;
        const head = n.type === "do_while_statement" ? "do … while (" + (n.childForFieldName("condition") || { text: "" }).text + ")" : "";
        return { k: "loop", body, headText: head, cond: n.childForFieldName("condition") };
      }
      case "when_expression": {
        const subject = first(n, "when_subject");
        const cases = named(n, "when_entry").map(e => {
          const isDefault = e.children.some(c => !c.isNamed && c.type === "else");
          const body = e.namedChildren[e.namedChildren.length - 1];
          const conds = e.namedChildren.filter(c => !same(c, body));
          return { node: e, isDefault, label: isDefault ? "else" : conds.map(c => c.text).join(", "), body };
        });
        return { k: "switch", subject: subject ? subject.namedChildren[0] : null, cases };
      }
      case "try_expression":
        return { k: "try", body: first(n, "block"), catches: named(n, "catch_block").map(c => ({ node: c, label: "catch " + c.text.slice(0, c.text.indexOf("{")).replace(/^catch\s*/, "").trim(), body: first(c, "block") })),
          finally: first(n, "finally_block") ? first(first(n, "finally_block"), "block") : null };
      case "return_expression": return { k: "return" };
      case "throw_expression": return { k: "throw" };
      case "jump_expression": return { k: n.text.startsWith("continue") ? "continue" : "break" };
      case "identifier": return n.text === "break" || n.text === "continue" ? { k: n.text } : null; // how this grammar reads a bare jump
      case "labeled_expression": return { k: "block", label: n.text.split("@")[0] + "@", body: n.namedChildren[n.namedChildren.length - 1] };
    }
    return null;
  },
};
