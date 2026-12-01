// Scala 2 and 3 for the tree-sitter adapter (grammar tree-sitter-scala).
"use strict";
const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const field = (n, name) => n.childForFieldName(name);
const fields = (n, name) => { const r = []; for (let i = 0; i < n.childCount; i++) if (n.fieldNameForChild(i) === name) r.push(n.child(i)); return r; };
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const kw = (n, word) => n.children.some(c => !c.isNamed && c.type === word);
const TYPES = new Set(["definition", "class_definition", "trait_definition", "object_definition", "enum_definition"]);
const BLOCKS = new Set(["block", "indented_block", "template_body"]);

function mods(n) {
  const m = first(n, "modifiers");
  const list = m ? m.text.split(/\s+/).filter(Boolean) : [];
  if (kw(n, "case")) list.unshift("case");
  const anns = named(n, "annotation").map(a => {
    const args = field(a, "arguments");
    const value = args ? args.namedChildren.map(v => v.text.replace(/^"(.*)"$/s, "$1")) : [];
    return { name: (field(a, "name") || a).text, args: value.length ? { value: value.length === 1 ? value[0] : value } : {} };
  });
  return { modifiers: list, annotations: anns.length ? anns : undefined };
}
const paramList = ps => ps.flatMap(p => p.namedChildren.filter(c => c.type === "parameter" || c.type === "class_parameter"))
  .map(p => ({ name: (field(p, "name") || p).text, type: field(p, "type") ? field(p, "type").text : "" }));
/** The companion of `object X`: a class, trait or enum X declared next to it. */
function companion(obj) {
  const name = field(obj, "name"), up = obj.parent;
  return !!name && !!up && up.namedChildren.some(c => c.type !== "object_definition" && TYPES.has(c.type) && !same(c, obj) && field(c, "name") && field(c, "name").text === name.text);
}
/** `extension (x: T) def f()`: the extension around a function, if any. */
function extensionOf(fn) {
  for (let up = fn.parent, i = 0; up && i < 3; up = up.parent, i++) if (up.type === "extension_definition") return up;
  return null;
}
const caseClauses = n => n ? named(n, "case_clause") : [];
/** Names a pattern binds: `x`, `(a, b)`, `e: Foo` (typed). */
function binds(p) {
  if (!p) return [];
  if (p.type === "identifier") return [{ name: p.text, type: "" }];
  if (p.type === "typed_pattern") return binds(field(p, "pattern")).map(b => ({ ...b, type: field(p, "type") ? field(p, "type").text : "" }));
  if (p.type === "tuple_pattern") return p.namedChildren.flatMap(binds);
  return [];
}

module.exports = {
  name: "scala", grammar: "scala", prefix: "scala", exts: [".scala", ".sc"], overloads: true,
  uniformAccess: true, // `x.total` and bare `total` may call a parameterless `def total` (read by the core with core.patch)
  common: new Set(["foreach", "flatMap", "getOrElse", "mkString", "toList", "toSeq", "toMap", "exists", "forall", "fold", "foldLeft", "unapply", "withFilter"]),
  package(r) { return named(r, "package_clause").map(p => (field(p, "name") || p).text).join("."); },
  imports(r) {
    const res = [];
    for (const d of named(r, "import_declaration")) {
      // `import a.B, c.D` puts every path in one node: split at the commas
      let path = [];
      const flush = () => { if (path.length) res.push({ name: path[path.length - 1], path: path.join(".") }); path = []; };
      for (const c of d.children) {
        if (!c.isNamed) { if (c.type === ",") flush(); continue; }
        if (c.type === "identifier") path.push(c.text);
        else if (c.type === "namespace_wildcard") path = [];
        else if (c.type === "namespace_selectors") {
          for (const s of c.namedChildren) {
            if (s.type === "identifier") res.push({ name: s.text, path: path.concat(s.text).join(".") });
            else if (s.type === "arrow_renamed_identifier" && field(s, "alias") && field(s, "alias").text !== "_")
              res.push({ name: field(s, "alias").text, path: path.concat(field(s, "name").text).join(".") });
          }
          path = [];
        }
      }
      flush();
    }
    return res.filter(i => i.name && i.name !== "_");
  },
  declare(n) {
    switch (n.type) {
      case "class_definition": case "trait_definition": case "object_definition": case "enum_definition": {
        if (n.type === "object_definition" && companion(n)) return { namespace: field(n, "body") || n }; // its defs join the class
        const name = field(n, "name"), m = mods(n);
        const kind = n.type === "trait_definition" ? "trait" : n.type === "object_definition" ? "object" : n.type === "enum_definition" ? "enum" : "class";
        const supers = [], ext = field(n, "extend");
        if (ext) ext.namedChildren.forEach((t, i, all) => {
          if (t.type === "arguments") return;
          const next = all[i + 1];
          supers.push({ name: t.text, rel: next && next.type === "arguments" ? "extends" : "", node: t });
        });
        // every class parameter is reachable in the body, `val` or not (case class parameters are vals)
        const fs = [];
        for (const ps of fields(n, "class_parameters")) for (const p of named(ps, "class_parameter"))
          fs.push({ name: (field(p, "name") || p).text, type: field(p, "type") ? field(p, "type").text : "", node: p, modifiers: mods(p).modifiers });
        return { class: { name: name ? name.text : "", kind, supers, fields: fs, body: field(n, "body"), modifiers: m.modifiers, annotations: m.annotations } };
      }
      case "package_object": return { namespace: field(n, "body") || n };
      case "function_definition": case "function_declaration": {
        const name = field(n, "name"), m = mods(n), body = field(n, "body");
        const ps = fields(n, "parameters");
        const up = n.parent && n.parent.type === "template_body" ? n.parent.parent : null;
        const ctor = !!name && name.text === "this";
        const ext = extensionOf(n), recv = ext && paramList(fields(ext, "parameters"))[0];
        // companion object: a method of the class; extension: a method of the extended type, as Kotlin's `fun T.f()`
        const owner = up && up.type === "object_definition" && companion(up) ? field(up, "name").text : recv ? recv.type : "";
        return { function: { name: ctor ? "constructor" : name ? name.text : "", kind: ctor ? "constructor" : "method", owner,
          params: paramList(ps), returns: field(n, "return_type") ? field(n, "return_type").text : "", body,
          expr: !!body && !BLOCKS.has(body.type), modifiers: m.modifiers, annotations: m.annotations,
          variadic: ps.some(p => p.text.includes("*")) } };
      }
      case "val_definition": case "var_definition": case "val_declaration": case "var_declaration": {
        const t = field(n, "type"), m = mods(n).modifiers;
        const names = n.type.endsWith("declaration") ? fields(n, "name").map(x => ({ name: x.text, type: "" })) : binds(field(n, "pattern"));
        return names.length ? { fields: names.map(b => ({ name: b.name, type: t ? t.text : b.type, node: n, modifiers: m })) } : null;
      }
    }
    return null;
  },
  call(n) {
    if (n.type === "instance_expression") {
      const t = n.namedChildren.find(c => c.type !== "arguments" && c.type !== "template_body");
      const args = field(n, "arguments");
      return t ? { name: t.text, receiver: null, args: args ? args.namedChildCount : 0, isNew: true } : null;
    }
    if (n.type === "infix_expression") { // `xs contains x`: an alphanumeric operator is a method call
      const op = field(n, "operator");
      return op && op.type === "identifier" ? { name: op.text, receiver: field(n, "left"), args: 1 } : null;
    }
    if (n.type !== "call_expression") return null;
    let f = field(n, "function");
    if (f && f.type === "generic_function") f = field(f, "function");
    const a = field(n, "arguments");
    const args = a ? (a.type === "arguments" ? a.namedChildCount : 1) : 0;
    if (!f) return null;
    if (f.type === "identifier") return f.text === "this" || f.text === "super" ? null : { name: f.text, receiver: null, args };
    if (f.type === "field_expression") return { name: field(f, "field").text, receiver: field(f, "value"), args };
    return null;
  },
  locals(n) {
    const fn = n.parent;
    if (fn && fn.type === "function_definition" && same(field(fn, "body"), n) && extensionOf(fn)) // the extended value is in scope
      return paramList(fields(extensionOf(fn), "parameters")).map(p => ({ ...p, init: null }));
    switch (n.type) {
      case "val_definition": case "var_definition": {
        const t = field(n, "type");
        return binds(field(n, "pattern")).map(b => ({ name: b.name, type: t ? t.text : b.type, init: field(n, "value") }));
      }
      case "enumerator": return binds(n.namedChildren[0]).map(b => ({ ...b, init: null }));
      case "case_clause": return binds(field(n, "pattern")).map(b => ({ ...b, init: null }));
      case "lambda_expression": {
        const p = field(n, "parameters");
        if (!p) return null;
        if (p.type === "identifier") return [{ name: p.text, type: "", init: null }];
        return p.namedChildren.filter(b => b.type === "binding" || b.type === "identifier")
          .map(b => ({ name: (field(b, "name") || b).text, type: field(b, "type") ? field(b, "type").text : "", init: null }));
      }
    }
    return null;
  },
  member(n) { // receiver.name, when it is not the callee of a call
    if (n.type !== "field_expression") return null;
    const up = n.parent;
    if (up && (up.type === "call_expression" || up.type === "generic_function") && same(field(up, "function"), n)) return null;
    return { receiver: field(n, "value"), name: field(n, "field").text };
  },
  isSelf: n => n.type === "identifier" && n.text === "this",
  ident(n) { // a name standing alone: not `this`, not the member name in `x.name`
    if (n.type !== "identifier" || n.text === "this" || n.text === "super") return "";
    const up = n.parent;
    return up && up.type === "field_expression" && same(field(up, "field"), n) ? "" : n.text;
  },
  logical: n => n.type === "infix_expression" && /^(&&|\|\|)$/.test((field(n, "operator") || n).text),
  block(n) {
    if (BLOCKS.has(n.type)) return n.namedChildren.filter(c => !/comment/.test(c.type));
    if (n.type === "case_clause") { // its statements follow the arrow
      const b = fields(n, "body");
      return b.length === 1 && b[0].type === "block" ? b[0].namedChildren.filter(c => !/comment/.test(c.type)) : b;
    }
    return null;
  },
  control(n) {
    switch (n.type) {
      case "if_expression": {
        const els = field(n, "alternative");
        return { k: "if", cond: field(n, "condition"), then: field(n, "consequence"), else: els, elseIf: !!els && els.type === "if_expression" };
      }
      case "while_expression": case "for_expression":
        return { k: "loop", body: field(n, "body"), cond: field(n, "condition") };
      case "do_while_expression":
        return { k: "loop", body: field(n, "body"), headText: "do … while " + (field(n, "condition") || { text: "" }).text, cond: field(n, "condition") };
      case "match_expression": {
        const b = field(n, "body");
        const cases = caseClauses(b).map(c => {
          const p = field(c, "pattern"), g = first(c, "guard");
          return { node: c, isDefault: !!p && p.type === "wildcard" && !g, label: "case " + (p ? p.text : "") + (g ? " " + g.text : ""), body: c };
        });
        return { k: "switch", subject: field(n, "value"), cases };
      }
      case "try_expression": {
        const cc = first(n, "catch_clause"), fc = first(n, "finally_clause");
        const cb = cc && (first(cc, "case_block") || first(cc, "indented_cases"));
        const catches = !cc ? [] : cb ? caseClauses(cb).map(c => ({ node: c, label: "catch " + (field(c, "pattern") || c).text, body: c }))
          : [{ node: cc, label: cc.text, body: cc.namedChildren[0] || null }]; // `catch handler`
        return { k: "try", body: field(n, "body"), catches, finally: fc ? fc.namedChildren[0] || null : null };
      }
      case "return_expression": return { k: "return" };
      case "throw_expression": return { k: "throw" };
    }
    return null;
  },
};
