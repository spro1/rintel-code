// C for the tree-sitter adapter (grammar tree-sitter-c). cpp.js builds on the helpers exported here.
// Structs (and typedef'd structs, unions, enums) are classes; functions are free functions. Prototypes are not
// symbols: the definition in the .c file is the one symbol, wherever its header declares it.
"use strict";
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const NAMES = new Set(["identifier", "field_identifier", "type_identifier", "qualified_identifier", "destructor_name", "operator_name", "template_function", "operator_cast"]);
const SPECS = new Set(["struct_specifier", "union_specifier", "enum_specifier", "class_specifier"]);

/** The name node at the bottom of a declarator: `*p`, `a[3]`, `x = 1`, `(*fp)(int)`, `&r`. */
function declName(d) {
  while (d && !NAMES.has(d.type)) d = d.childForFieldName("declarator") || d.namedChildren.find(c => NAMES.has(c.type) || /declarator/.test(c.type)) || null;
  return d;
}
/** The function_declarator under a declarator (through `*` and `&` of the return type), or null. */
function funcDecl(d) {
  while (d && d.type !== "function_declarator") {
    if (!/^(pointer|reference)_declarator$/.test(d.type)) return null;
    d = d.childForFieldName("declarator") || d.namedChildren.find(c => /declarator/.test(c.type)) || null;
  }
  // `int (*fp)(int)` is a variable holding a function, not a function
  return d && d.childForFieldName("declarator") && d.childForFieldName("declarator").type !== "parenthesized_declarator" ? d : null;
}
const typeText = n => { const t = n.childForFieldName("type"); return t ? t.text : ""; };
function params(fd) {
  const ps = fd.childForFieldName("parameters");
  if (!ps) return [];
  return ps.namedChildren.filter(p => /parameter_declaration$/.test(p.type))
    .filter(p => p.childForFieldName("declarator") || typeText(p) !== "void") // f(void) takes nothing
    .map(p => { const d = declName(p.childForFieldName("declarator")); return { name: d ? d.text : "", type: typeText(p) }; });
}
const MODS = new Set(["storage_class_specifier", "virtual", "explicit_function_specifier", "type_qualifier", "virtual_specifier"]);
const modifiers = (...ns) => ns.flatMap(n => (n ? n.children.filter(c => (c.isNamed ? MODS.has(c.type) : c.type === "virtual")).map(c => c.text) : []));

/** A function definition or (keepProto) prototype; cpp: a nameless return type means a constructor. {function: ...}, or null when n declares no function. */
function fnDecl(n, keepProto, cpp) {
  const fd = funcDecl(n.childForFieldName("declarator"));
  if (!fd) return null;
  const body = n.childForFieldName("body");
  if (!body && !keepProto(n)) return null;
  const nm = fd.childForFieldName("declarator");
  let name = nm.type === "template_function" ? nm.childForFieldName("name").text : nm.text, owner = "";
  if (nm.type === "qualified_identifier") { // C++ `A::f` defined outside its class
    const parts = nm.text.split("::");
    name = parts.pop(); owner = parts.join("::");
  }
  const ret = typeText(n);
  const ctor = !!cpp && !ret && !name.startsWith("~") && nm.type !== "destructor_name" && !name.startsWith("operator") && (!owner || name === owner.split("::").pop().replace(/<.*$/s, ""));
  return { function: { name: ctor ? "constructor" : name, kind: ctor ? "constructor" : "method", owner, params: params(fd), returns: ret,
    body, expr: false, modifiers: modifiers(n, fd), variadic: fd.childForFieldName("parameters").text.includes("...") } };
}
/** Fields of a field_declaration: each declarator that is not a method. */
function fields(n) {
  const t = typeText(n);
  return n.childrenForFieldName("declarator").map(d => declName(d)).filter(Boolean)
    .map(d => ({ name: d.text, type: t, node: n, modifiers: modifiers(n) }));
}
/** A struct/union/enum/class specifier with a body, named name (defaults to its tag). */
function classDecl(spec, name, supers) {
  const body = spec.childForFieldName("body");
  const nm = name || (spec.childForFieldName("name") ? spec.childForFieldName("name").text : "");
  if (!body || !nm) return null;
  const kind = spec.type === "enum_specifier" ? "enum" : spec.type === "class_specifier" ? "class" : "struct";
  return { class: { name: nm.replace(/<.*$/s, "").split("::").pop(), kind, supers: supers ? supers(spec) : [], fields: [], body: kind === "enum" ? null : body, modifiers: [] } };
}
function control(n) {
  switch (n.type) {
    case "if_statement": {
      let els = n.childForFieldName("alternative");
      if (els && els.type === "else_clause") els = els.namedChildren[0] || null;
      return { k: "if", cond: n.childForFieldName("condition"), then: n.childForFieldName("consequence"), else: els, elseIf: !!els && els.type === "if_statement" };
    }
    case "for_statement": case "for_range_loop": case "while_statement":
      return { k: "loop", body: n.childForFieldName("body"), cond: n.childForFieldName("condition") };
    case "do_statement":
      return { k: "loop", body: n.childForFieldName("body"), headText: "do … while " + (n.childForFieldName("condition") || { text: "" }).text, cond: n.childForFieldName("condition") };
    case "switch_statement": {
      const b = n.childForFieldName("body");
      const cases = (b ? b.namedChildren : []).filter(c => c.type === "case_statement").map(c => {
        const v = c.childForFieldName("value");
        return { node: c, isDefault: !v, label: v ? "case " + v.text : "default", body: c };
      });
      return { k: "switch", subject: n.childForFieldName("condition"), cases };
    }
    case "try_statement":
      return { k: "try", body: n.childForFieldName("body"), finally: null, catches: n.namedChildren.filter(c => c.type === "catch_clause")
        .map(c => ({ node: c, label: "catch " + (c.childForFieldName("parameters") || { text: "(...)" }).text, body: c.childForFieldName("body") })) };
    case "labeled_statement": return { k: "block", label: n.childForFieldName("label").text + ":", body: n.namedChildren[n.namedChildren.length - 1] };
    // shortcut: a bare { } block stays one statement (its body would be itself, which the core walks forever); upgrade with a core block kind.
    case "return_statement": return { k: "return" };
    case "throw_statement": return { k: "throw" };
    case "break_statement": return { k: "break" };
    case "continue_statement": return { k: "continue" };
  }
  return null;
}
function block(n) {
  if (n.type === "compound_statement") return n.namedChildren.filter(c => !/comment/.test(c.type));
  if (n.type === "case_statement") { const v = n.childForFieldName("value"); return n.namedChildren.filter(c => !same(c, v) && !/comment/.test(c.type)); }
  return null;
}
/** Local variables: `T x = e;`, `T *p, q;`, and C++ `for (T x : xs)`. */
function locals(n) {
  if (n.type !== "declaration" && n.type !== "for_range_loop") return null;
  if (funcDecl(n.childForFieldName("declarator"))) return null; // a prototype inside a body
  const t = n.childForFieldName("type");
  const auto = !t || t.type === "placeholder_type_specifier";
  const ds = n.type === "for_range_loop" ? [n.childForFieldName("declarator")] : n.childrenForFieldName("declarator");
  return ds.filter(Boolean).map(d => {
    const v = d.type === "init_declarator" ? d.childForFieldName("value") : null;
    const nm = declName(d);
    return { name: nm ? nm.text : "", type: auto ? "" : t.text, init: auto && n.type === "declaration" && v && v.type !== "argument_list" ? v : null };
  }).filter(v => v.name);
}
function call(n) {
  if (n.type !== "call_expression") return null;
  const f = n.childForFieldName("function"), a = n.childForFieldName("arguments");
  const args = a ? a.namedChildren.filter(c => !/comment/.test(c.type)).length : 0;
  if (f.type === "identifier") return { name: f.text, receiver: null, args };
  // `s->area(s)`: a field of the receiver's struct holding a function. The core finds no method there and records nothing.
  if (f.type === "field_expression") return { name: f.childForFieldName("field").text, receiver: f.childForFieldName("argument"), args };
  return null;
}
function member(n) { // s->x, s.x when it is not the callee of a call
  if (n.type !== "field_expression") return null;
  const p = n.parent;
  if (p && p.type === "call_expression" && same(p.childForFieldName("function"), n)) return null;
  const f = n.childForFieldName("field");
  return f ? { receiver: n.childForFieldName("argument"), name: f.text } : null;
}
const logical = n => n.type === "conditional_expression" || (n.type === "binary_expression" && n.children.some(c => !c.isNamed && /^(&&|\|\||and|or)$/.test(c.type)));
/** `#include <stdio.h>`: a library the file uses. `#include "x.h"` is a repository file and adds nothing a name lookup needs. */
function includes(r) {
  const out = [];
  const walk = n => { for (const c of n.namedChildren) {
    if (c.type === "preproc_include") { const p = c.childForFieldName("path"); if (p && p.type === "system_lib_string") { const h = p.text.slice(1, -1); out.push({ name: h, path: h }); } }
    else if (/^preproc_(if|ifdef|else|elif)/.test(c.type)) walk(c);
  } };
  walk(r);
  return out;
}

module.exports = {
  name: "c", grammar: "c", prefix: "c", exts: [".c", ".h"], overloads: false,
  packages: false, // one global namespace: a struct name unique in the repository is that struct
  // shortcut: every function shares one link namespace, so a call to a name another file defines resolves; a
  // `static` function of another file with that name is wrongly accepted. Upgrade by skipping foreign statics in the core.
  package: () => "c",
  imports: includes,
  declare(n) {
    switch (n.type) {
      case "function_definition": return fnDecl(n, () => false);
      case "struct_specifier": case "union_specifier": case "enum_specifier": return classDecl(n);
      case "type_definition": { // typedef struct { ... } Name;
        const t = n.childForFieldName("type"), d = n.childForFieldName("declarator");
        return t && SPECS.has(t.type) && d ? classDecl(t, declName(d) ? declName(d).text : "") : null;
      }
      case "field_declaration": return { fields: fields(n) };
    }
    return null;
  },
  call, member, locals, control, block, logical,
  isSelf: () => false,
  ident: n => (n.type === "identifier" ? n.text : ""),
  helpers: { first, same, declName, funcDecl, fnDecl, fields, classDecl, typeText, modifiers, includes },
};
