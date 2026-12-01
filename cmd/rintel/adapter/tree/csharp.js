// C# for the tree-sitter adapter (grammar tree-sitter-c-sharp).
"use strict";
const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const field = (n, f) => (n && n.childForFieldName(f)) || null;
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const kw = (n, word) => n.children.some(c => !c.isNamed && c.type === word);
const typeText = t => (t && t.type !== "implicit_type" ? t.text : ""); // `var` says nothing
const isStmt = c => c.type === "block" || c.type.endsWith("_statement");
const unquote = s => s.replace(/^@?"(.*)"$/s, "$1");

function attrs(n) {
  const mods = named(n, "modifier").map(m => m.text);
  const anns = [];
  for (const l of named(n, "attribute_list")) for (const a of named(l, "attribute")) {
    const al = first(a, "attribute_argument_list");
    const value = al ? named(al, "attribute_argument").map(v => unquote(v.text)) : [];
    anns.push({ name: field(a, "name") ? field(a, "name").text : a.text, args: value.length ? { value: value.length === 1 ? value[0] : value } : {} });
  }
  return { modifiers: mods, annotations: anns.length ? anns : undefined };
}
function params(list) {
  if (!list) return { ps: [], variadic: false };
  const ps = named(list, "parameter").map(p => ({ name: field(p, "name") ? field(p, "name").text : "", type: typeText(field(p, "type")) }));
  // `params T[] xs` is not a parameter node in this grammar: its type and name sit on the list itself
  const variadic = kw(list, "params");
  if (variadic && field(list, "name")) ps.push({ name: field(list, "name").text, type: typeText(field(list, "type")) });
  return { ps, variadic };
}
function fn(n, kind) {
  const p = params(field(n, "parameters")), m = attrs(n), body = field(n, "body");
  const expr = !!body && body.type === "arrow_expression_clause";
  return { function: { name: kind === "constructor" ? "constructor" : field(n, "name").text, kind, params: p.ps, returns: kind === "constructor" ? "" : typeText(field(n, "returns") || field(n, "type")),
    body: expr ? body.namedChildren[0] : body, expr, modifiers: m.modifiers, annotations: m.annotations, variadic: p.variadic } };
}
const KINDS = { class_declaration: "class", struct_declaration: "struct", interface_declaration: "interface", enum_declaration: "enum", record_declaration: "class" };

module.exports = {
  name: "csharp", grammar: "c_sharp", prefix: "cs", exts: [".cs"], overloads: true,
  common: new Set(["Add", "Remove", "Contains", "ContainsKey", "TryGetValue", "Get", "Set", "Clear", "Count", "Any", "All", "Where", "Select",
    "First", "FirstOrDefault", "Single", "SingleOrDefault", "ToList", "ToArray", "ToDictionary", "OrderBy", "GroupBy", "Sum", "Max", "Min",
    "Parse", "TryParse", "Invoke", "Execute", "Run", "Start", "Stop", "Close", "Read", "Write", "Format", "Append", "Insert", "Clone"]),
  // shortcut: one namespace per file (the first one), nested namespaces read as their outermost; enough for one-namespace-per-file code
  package(r) {
    const ns = r.namedChildren.find(c => c.type === "file_scoped_namespace_declaration" || c.type === "namespace_declaration");
    return ns && field(ns, "name") ? field(ns, "name").text : "";
  },
  // `using A.B;` imports a namespace ("*"), `using X = A.B.C;` and `using static A.B.C;` name one type
  imports(r) {
    const all = named(r, "using_directive");
    for (const ns of r.namedChildren) if (ns.type === "namespace_declaration" && field(ns, "body")) all.push(...named(field(ns, "body"), "using_directive"));
    return all.map(u => {
      const alias = field(u, "name");
      const q = u.namedChildren.filter(c => !same(c, alias)).pop();
      if (!q) return null;
      if (alias) return { name: alias.text, path: q.text };
      if (kw(u, "static")) return { name: q.text.split(".").pop(), path: q.text };
      return { name: "*", path: q.text };
    }).filter(Boolean);
  },
  declare(n) {
    switch (n.type) {
      case "class_declaration": case "struct_declaration": case "interface_declaration": case "enum_declaration": case "record_declaration": {
        const m = attrs(n);
        const bl = first(n, "base_list");
        const supers = bl ? bl.namedChildren.filter(c => c.type !== "argument_list").map(c => ({ name: c.type === "primary_constructor_base_type" ? c.namedChildren[0].text : c.text, rel: "", node: c })) : [];
        // record and C# 12 primary constructor parameters: properties (records) or captured state (classes)
        const fields = params(first(n, "parameter_list")).ps.map(p => ({ name: p.name, type: p.type, node: n }));
        const kind = n.type === "record_declaration" && kw(n, "struct") ? "struct" : KINDS[n.type];
        return { class: { name: field(n, "name").text, kind, supers, fields, body: field(n, "body"), modifiers: m.modifiers, annotations: m.annotations } };
      }
      case "namespace_declaration": return { namespace: field(n, "body") || n };
      case "method_declaration": return fn(n, "method");
      case "constructor_declaration": return fn(n, "constructor");
      case "property_declaration": {
        const m = attrs(n);
        return { fields: [{ name: field(n, "name").text, type: typeText(field(n, "type")), node: n, modifiers: m.modifiers }] };
      }
      case "field_declaration": case "event_field_declaration": {
        const v = first(n, "variable_declaration"), m = attrs(n);
        return v ? { fields: named(v, "variable_declarator").map(d => ({ name: field(d, "name").text, type: typeText(field(v, "type")), node: n, modifiers: m.modifiers })) } : null;
      }
    }
    return null;
  },
  call(n) {
    if (n.type === "object_creation_expression") {
      const al = field(n, "arguments");
      return { name: field(n, "type").text, receiver: null, args: al ? named(al, "argument").length : 0, isNew: true };
    }
    if (n.type !== "invocation_expression") return null;
    const f = field(n, "function"), al = field(n, "arguments");
    const args = al ? named(al, "argument").length : 0;
    const nm = x => (x.type === "generic_name" ? first(x, "identifier") : x.type === "identifier" ? x : null);
    if (f.type === "member_access_expression") { const x = nm(field(f, "name")); return x ? { name: x.text, receiver: field(f, "expression"), args } : null; }
    if (f.type === "conditional_access_expression") { // a?.M()
      const b = first(f, "member_binding_expression"), x = b && nm(field(b, "name"));
      return x ? { name: x.text, receiver: field(f, "condition"), args } : null;
    }
    const x = nm(f);
    return x ? { name: x.text, receiver: null, args } : null;
  },
  locals(n) {
    switch (n.type) {
      case "variable_declaration": {
        const t = typeText(field(n, "type"));
        return named(n, "variable_declarator").map(d => ({ name: field(d, "name").text, type: t, init: d.namedChildren.find(c => !same(c, field(d, "name"))) || null }));
      }
      case "foreach_statement": { const l = field(n, "left"); return l && l.type === "identifier" ? [{ name: l.text, type: typeText(field(n, "type")), init: null }] : null; }
      case "catch_declaration": case "declaration_expression": case "declaration_pattern":
        return field(n, "name") ? [{ name: field(n, "name").text, type: typeText(field(n, "type")), init: null }] : null;
      case "local_function_statement": return [{ name: field(n, "name").text, type: "", init: null }]; // its calls are not repository calls
    }
    return null;
  },
  member(n) { // receiver.Property, when it is not the callee of a call
    if (n.type !== "member_access_expression" || (n.parent && n.parent.type === "invocation_expression" && same(field(n.parent, "function"), n))) return null;
    const name = field(n, "name");
    return name && name.type === "identifier" ? { receiver: field(n, "expression"), name: name.text } : null;
  },
  isSelf: n => n.type === "this",
  isSuper: n => n.type === "base", // read by core.patch; without it `base.M()` is a method-name guess
  ident(n) { // a bare name; not the member after a dot
    if (n.type !== "identifier") return "";
    const p = n.parent;
    if (p && (p.type === "member_access_expression" || p.type === "member_binding_expression") && same(field(p, "name"), n)) return "";
    return n.text;
  },
  exprType(n) {
    if (n.type === "cast_expression") return typeText(field(n, "type"));
    if (n.type === "parenthesized_expression" && n.namedChildren[0]) return module.exports.exprType(n.namedChildren[0]);
    return "";
  },
  statement: n => n.type === "global_statement", // top-level statements (Program.cs)
  logical: n => (n.type === "binary_expression" && n.children.some(c => !c.isNamed && (c.type === "&&" || c.type === "||" || c.type === "??"))) || n.type === "conditional_expression",
  block(n) {
    if (n.type === "block") return n.namedChildren.filter(c => !/comment/.test(c.type));
    if (n.type === "switch_section") return n.namedChildren.filter(isStmt);
    return null;
  },
  control(n) {
    switch (n.type) {
      case "if_statement": {
        const els = field(n, "alternative");
        return { k: "if", cond: field(n, "condition"), then: field(n, "consequence"), else: els, elseIf: !!els && els.type === "if_statement" };
      }
      case "for_statement": case "foreach_statement": case "while_statement":
        return { k: "loop", body: field(n, "body"), cond: n.type === "foreach_statement" ? null : field(n, "condition") };
      case "do_statement":
        return { k: "loop", body: field(n, "body"), headText: "do … while (" + (field(n, "condition") || { text: "" }).text + ")", cond: field(n, "condition") };
      case "switch_statement": {
        const cases = named(field(n, "body") || n, "switch_section").map(s => {
          const labels = s.namedChildren.filter(c => !isStmt(c) && !/comment/.test(c.type));
          const isDefault = kw(s, "default");
          return { node: s, isDefault, label: isDefault ? "default" : labels.map(c => c.text).join(", "), body: s };
        });
        return { k: "switch", subject: field(n, "value"), cases };
      }
      case "switch_expression": {
        const cases = named(n, "switch_expression_arm").map(a => {
          const body = a.namedChildren[a.namedChildren.length - 1];
          const pat = a.namedChildren.filter(c => !same(c, body));
          const isDefault = pat.length === 1 && pat[0].type === "discard";
          return { node: a, isDefault, label: pat.map(c => c.text).join(" "), body };
        });
        return { k: "switch", subject: n.namedChildren[0], cases };
      }
      case "try_statement":
        return { k: "try", body: field(n, "body"), catches: named(n, "catch_clause").map(c => ({ node: c, label: "catch " + c.text.slice(0, c.text.indexOf("{")).replace(/^catch\s*/, "").trim(), body: field(c, "body") })),
          finally: first(n, "finally_clause") ? first(first(n, "finally_clause"), "block") : null };
      case "return_statement": return { k: "return" };
      case "throw_statement": case "throw_expression": return { k: "throw" };
      case "break_statement": return { k: "break" };
      case "continue_statement": return { k: "continue" };
      case "labeled_statement": return { k: "block", label: n.namedChildren[0].text + ":", body: n.namedChildren[1] || null };
      case "using_statement": case "lock_statement": case "checked_statement": case "unsafe_statement": case "fixed_statement": {
        const body = field(n, "body") || first(n, "block");
        return { k: "block", label: body ? n.text.slice(0, body.startIndex - n.startIndex).trim() : n.type, body };
      }
    }
    return null;
  },
};
