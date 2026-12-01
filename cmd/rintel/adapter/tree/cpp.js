// C++ for the tree-sitter adapter (grammar tree-sitter-cpp), on top of the C module.
// A method declared in its class and defined outside it (`double Circle::area() const { … }`) is one symbol: the
// in-class prototype is skipped and the definition carries `owner: "Circle"`, which the core attaches to the class.
// Only pure virtual prototypes (`= 0`) are kept, since nothing else defines them.
"use strict";
const C = require("./c.js");
const { declName, funcDecl, fnDecl, fields, classDecl, typeText } = C.helpers;

const classNames = new Set(); // every class seen while declarations are read, before any call is resolved
const pure = n => { const v = n.childForFieldName("default_value"); return !!v && v.text === "0"; };
const supers = spec => {
  const b = spec.namedChildren.find(c => c.type === "base_class_clause");
  return b ? b.namedChildren.filter(c => /type_identifier|qualified_identifier|template_type/.test(c.type)).map(c => ({ name: c.text, rel: "extends", node: c })) : [];
};
/** The innermost `scope::name` of a qualified name: `app::Registry::create` → scope Registry, name create. */
function lastScope(q) {
  for (let nm = q.childForFieldName("name"); nm && nm.type === "qualified_identifier"; nm = q.childForFieldName("name")) q = nm;
  return { scope: q.childForFieldName("scope"), name: q.childForFieldName("name") };
}
const plain = n => (n && n.type === "template_function" ? n.childForFieldName("name").text : n ? n.text : "");

/** Every qualified name the file writes (`geo::Shape`, `geo::total_area`, `using geo::Circle`) reads as an import:
 * the namespace written at the use is what tells two same-named declarations apart. */
function imports(r) {
  const out = [], stack = [r];
  while (stack.length) {
    const n = stack.pop();
    if (n.type === "qualified_identifier" && !(n.parent && /^(qualified_identifier|function_declarator)$/.test(n.parent.type))) { // not `A::f` being defined
      const parts = n.text.replace(/<[^<>]*>/g, "").split("::").map(s => s.trim());
      if (parts[0] && parts[0] !== "std") out.push({ name: parts[parts.length - 1], path: parts.join("::") });
      continue;
    }
    for (const c of n.namedChildren) stack.push(c);
  }
  return out;
}

module.exports = {
  ...C,
  name: "cpp", grammar: "cpp", prefix: "cpp", exts: [".cc", ".cpp", ".cxx", ".hpp", ".hh", ".hxx"], overloads: true,
  packages: true, helpers: undefined,
  importUses: false, // the qualified names above are not libraries
  package(r) {
    const find = n => { for (const c of n.namedChildren) { if (c.type === "namespace_definition") return c; if (/^preproc_|linkage_specification|declaration_list/.test(c.type)) { const x = find(c); if (x) return x; } } return null; };
    const ns = find(r), nm = ns && ns.childForFieldName("name");
    return nm ? nm.text : "";
  },
  imports,
  declare(n, ctx) {
    switch (n.type) {
      case "namespace_definition": return n.childForFieldName("body") ? { namespace: n.childForFieldName("body") } : null;
      case "class_specifier": case "struct_specifier": case "union_specifier": case "enum_specifier": {
        const d = classDecl(n, "", supers);
        if (d) classNames.add(d.class.name);
        return d;
      }
      case "function_definition": return fnDecl(n, () => true, true); // `= default` / `= delete` have no body
      case "declaration": case "field_declaration": {
        if (ctx === "class") {
          const f = fnDecl(n, pure, true);
          if (f) f.function.modifiers.push("abstract"); // only a pure virtual prototype gets here
          if (f || funcDecl(n.childForFieldName("declarator"))) return f; // a method prototype: kept only when pure virtual
          if (n.type === "field_declaration") { const fs = fields(n); return fs.length ? { fields: fs } : null; } // else a nested type: walk it
        }
        return null;
      }
    }
    return null;
  },
  call(n) {
    if (n.type === "new_expression") {
      const a = n.childForFieldName("arguments");
      return { name: typeText(n), receiver: null, args: a ? a.namedChildren.length : 0, isNew: true };
    }
    if (n.type === "declaration") { // `geo::Circle c(2.0);` constructs a Circle
      const ds = n.childrenForFieldName("declarator");
      const v = ds.length === 1 && ds[0].type === "init_declarator" ? ds[0].childForFieldName("value") : null;
      return v && v.type === "argument_list" && declName(ds[0]) && declName(ds[0]).type === "identifier" ? { name: typeText(n), receiver: null, args: v.namedChildren.length, isNew: true } : null;
    }
    const c = C.call(n);
    if (c || n.type !== "call_expression") return c;
    const f = n.childForFieldName("function"), a = n.childForFieldName("arguments");
    const args = a ? a.namedChildren.filter(x => !/comment/.test(x.type)).length : 0;
    if (f.type === "template_function") return { name: plain(f), receiver: null, args };
    if (f.type !== "qualified_identifier") return null;
    const { scope, name } = lastScope(f);
    if (!name) return null;
    // `Registry::create()` is a static call; `geo::total_area()` a free function the import of its qualified name finds
    const cls = scope && classNames.has(scope.text.replace(/<.*$/s, ""));
    return { name: plain(name), receiver: cls ? scope : null, args };
  },
  isSelf: n => n.type === "this",
  ident: n => (n.type === "identifier" || (n.type === "namespace_identifier" && n.parent && n.parent.type === "qualified_identifier") ? n.text : ""),
};
