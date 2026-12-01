// Ruby for the tree-sitter adapter (grammar tree-sitter-ruby).
// Ruby is dynamic: receivers are mostly untyped, so most calls resolve by self, a constant (`User.build`, `User.new`),
// a local assigned from `X.new`, or the core's method-name heuristic.
"use strict";
const named = (n, type) => n.namedChildren.filter(c => c.type === type);
const first = (n, type) => n.namedChildren.find(c => c.type === type) || null;
const same = (a, b) => !!a && !!b && a.id === b.id; // nodes are new objects on every access: compare ids
const field = (n, f) => n.childForFieldName(f);
const notComment = c => c.type !== "comment";

const ATTRS = new Set(["attr_accessor", "attr_reader", "attr_writer"]);
const MIXINS = new Set(["include", "prepend", "extend"]);
const VISIBILITY = new Set(["private", "protected", "public", "module_function"]);
// iterator calls whose block is the loop body
const ITERATORS = /^(each(_\w+)?|times|upto|downto|step|loop|map|flat_map|collect|select|filter|filter_map|reject|inject|reduce)$/;
const BLOCKS = new Set(["body_statement", "then", "else", "do", "ensure", "block_body", "$body"]);
const RESCUED = n => n.type === "body_statement" && n.namedChildren.some(c => c.type === "rescue" || c.type === "ensure");
// identifiers that name something rather than read it: never a call without parentheses
const BINDERS = new Set(["method_parameters", "lambda_parameters", "block_parameters", "optional_parameter", "keyword_parameter", "splat_parameter",
  "hash_splat_parameter", "block_parameter", "destructured_parameter", "exception_variable", "left_assignment_list", "rest_assignment", "alias", "undef", "as_pattern"]);

/** A statement list as a node-like value: the protected part of `begin … rescue … end`, which has no node of its own. */
const stmts = (n, list) => ({ type: "$body", namedChildren: list, startPosition: n.startPosition, startIndex: n.startIndex, text: n.text });
const typeName = n => (!n ? "" : n.type === "scope_resolution" ? (field(n, "name") || n).text : n.text);

/** Visibility and `def self.x`: a bare `private` above, `private def x`, a singleton method. */
function modifiers(n) {
  const mods = [];
  if (n.type === "singleton_method") mods.push("static");
  let vis = "";
  const p = n.parent;
  if (p && p.type === "argument_list" && p.parent && p.parent.type === "call") {
    const m = field(p.parent, "method");
    if (m && VISIBILITY.has(m.text)) vis = m.text;
  }
  for (let s = n.previousNamedSibling; s && !vis; s = s.previousNamedSibling) if (s.type === "identifier" && VISIBILITY.has(s.text)) vis = s.text;
  if (vis === "module_function") mods.push("public", "static");
  else mods.push(vis || "public");
  return mods;
}
function params(list) {
  if (!list) return [];
  return list.namedChildren.filter(notComment).map(p => ({ name: (p.type === "identifier" ? p : field(p, "name") || p).text, type: "" }));
}
/** Supertypes, attribute fields and every `@ivar` of a class or module body (nested types keep their own). */
function members(body, supers, fields) {
  const seen = new Set();
  const addField = (name, node, type, mods) => { if (!seen.has(name)) { seen.add(name); fields.push({ name, type, node, modifiers: mods }); } };
  for (const s of body ? body.namedChildren : []) {
    if (s.type !== "call" || field(s, "receiver")) continue;
    const m = field(s, "method"), args = field(s, "arguments");
    if (!m || !args) continue;
    if (MIXINS.has(m.text)) for (const a of args.namedChildren) if (a.type === "constant" || a.type === "scope_resolution") supers.push({ name: a.text, rel: "implements", node: s });
    if (ATTRS.has(m.text)) for (const a of named(args, "simple_symbol")) addField("@" + a.text.slice(1), a, "", [m.text]);
  }
  const walk = n => {
    for (const c of n.namedChildren) {
      if (c.type === "class" || c.type === "module") continue;
      if (c.type === "instance_variable") {
        const p = c.parent, right = p && p.type === "assignment" && same(field(p, "left"), c) ? field(p, "right") : null;
        const t = right && right.type === "call" && (field(right, "method") || {}).text === "new" ? (field(right, "receiver") || { text: "" }).text : "";
        addField(c.text, p && p.type === "assignment" ? p : c, t, []);
      }
      walk(c);
    }
  };
  if (body) walk(body);
}
/** The name of the class or module a node is written in. */
function owner(n) {
  for (let p = n.parent; p; p = p.parent) if (p.type === "class" || p.type === "module") return typeName(field(p, "name"));
  return "";
}
function call(n) {
  if (n.type === "call") {
    const m = field(n, "method");
    if (!m || m.type === "super") return null;
    const recv = field(n, "receiver"), args = field(n, "arguments");
    const count = (args ? args.namedChildren.filter(notComment).length : 0) + (field(n, "block") ? 1 : 0);
    if (m.text === "new" && recv && (recv.type === "constant" || recv.type === "scope_resolution")) return { name: recv.text, receiver: null, args: count - (field(n, "block") ? 1 : 0), isNew: true };
    if (m.text === "new" && !recv) { const c = owner(n); if (c) return { name: c, receiver: null, args: count - (field(n, "block") ? 1 : 0), isNew: true }; }
    return { name: m.text, receiver: recv || null, args: count - (field(n, "block") ? 1 : 0) };
  }
  if (n.type === "identifier") { // a call without receiver, parentheses or arguments, unless it names a local (the core checks)
    const p = n.parent;
    if (!p || BINDERS.has(p.type) || p.type === "method" || p.type === "singleton_method") return null;
    if ((p.type === "assignment" || p.type === "operator_assignment") && same(field(p, "left"), n)) return null;
    if (p.type === "call" && same(field(p, "method"), n)) return null;
    if (p.type === "for" && same(field(p, "pattern"), n)) return null;
    if (p.type === "body_statement" && VISIBILITY.has(n.text)) return null;
    if (n.text === "new" && owner(n)) return { name: owner(n), receiver: null, args: 0, isNew: true }; // `new` inside the class
    return { name: n.text, receiver: null, args: 0 };
  }
  return null;
}

module.exports = {
  name: "ruby", grammar: "ruby", prefix: "rb", exts: [".rb"], overloads: false, packages: false,
  common: new Set(["to_a", "to_h", "to_i", "to_f", "to_sym", "nil?", "empty?", "any?", "none?", "include?", "key?", "present?", "blank?", "merge",
    "fetch", "dig", "send", "tap", "then", "select", "reject", "sort", "sort_by", "group_by", "sum", "min", "max", "round", "strip", "zero?", "size"]),
  // shortcut: only `require "lib"` is recorded (as a library use); require_relative names files, and resolution goes by constant names anyway
  imports(r) {
    return named(r, "call").filter(c => (field(c, "method") || {}).text === "require").map(c => {
      const s = field(c, "arguments") && first(field(c, "arguments"), "string");
      const p = s ? s.text.replace(/^["']|["']$/g, "") : "";
      return { name: "require " + p, path: p }; // a key no Ruby name can be, so a bare call never matches it
    }).filter(i => i.path);
  },
  declare(n, ctx) {
    switch (n.type) {
      case "class": case "module": {
        const supers = [], fields = [], body = field(n, "body");
        const sc = field(n, "superclass");
        if (sc && sc.namedChildren[0]) supers.push({ name: sc.namedChildren[0].text, rel: "extends", node: sc });
        members(body, supers, fields);
        return { class: { name: typeName(field(n, "name")), kind: n.type, supers, fields, body, modifiers: [] } };
      }
      case "singleton_class": return ctx === "body" ? null : { namespace: field(n, "body") || n }; // class << self
      case "method": case "singleton_method": {
        const name = field(n, "name");
        const ps = field(n, "parameters");
        const ctor = n.type === "method" && name && name.text === "initialize" && ctx === "class";
        return { function: { name: ctor ? "constructor" : name ? name.text : "", kind: ctor ? "constructor" : "method", params: params(ps), returns: "",
          body: field(n, "body"), expr: !!field(n, "body") && field(n, "body").type !== "body_statement", modifiers: modifiers(n), variadic: !!ps && ps.namedChildren.some(p => p.type === "splat_parameter") } };
      }
    }
    return null;
  },
  call,
  statement: n => !!n.parent && n.parent.type === "program" && n.type !== "comment",
  locals(n) {
    const one = (id, init) => (id && id.type === "identifier" ? [{ name: id.text, type: "", init }] : []);
    switch (n.type) {
      case "assignment": case "operator_assignment": {
        const l = field(n, "left");
        if (l && l.type === "left_assignment_list") return l.namedChildren.flatMap(c => one(c.type === "rest_assignment" ? c.namedChildren[0] : c, null));
        return one(l, field(n, "right"));
      }
      case "block_parameters": case "lambda_parameters": return params(n).map(p => ({ name: p.name, type: "" }));
      case "exception_variable": return one(n.namedChildren[0], null);
      case "for": return one(field(n, "pattern"), null);
      case "as_pattern": return one(field(n, "name"), null);
    }
    return null;
  },
  isSelf: n => n.type === "self",
  ident: n => (n.type === "identifier" || n.type === "constant" || n.type === "instance_variable" ? n.text : ""), // `@x` is the field "@x" of self
  exprType: n => (n.type === "constant" || n.type === "scope_resolution" ? n.text : ""), // `JSON.parse`, `Billing::Tax.apply`
  logical: n => n.type === "binary" && n.children.some(c => !c.isNamed && (c.type === "&&" || c.type === "||" || c.type === "and" || c.type === "or")),
  block(n) {
    if (RESCUED(n)) return [n]; // a body with rescue/ensure is one try statement
    if (n.type === "begin" && !n.namedChildren.some(c => c.type === "rescue" || c.type === "ensure")) return null;
    return BLOCKS.has(n.type) ? n.namedChildren.filter(notComment) : null;
  },
  control(n) {
    switch (n.type) {
      case "if": case "unless": case "elsif": case "conditional": {
        const els = field(n, "alternative");
        return { k: "if", cond: field(n, "condition"), then: field(n, "consequence"), else: els, elseIf: !!els && els.type === "elsif" };
      }
      case "if_modifier": case "unless_modifier": return { k: "if", cond: field(n, "condition"), then: field(n, "body"), else: null };
      case "while": case "until": case "for": return { k: "loop", body: field(n, "body"), cond: field(n, "condition") };
      case "while_modifier": case "until_modifier": return { k: "loop", body: field(n, "body"), cond: field(n, "condition"), headText: n.type.split("_")[0] + " " + (field(n, "condition") || { text: "" }).text };
      case "call": {
        const m = field(n, "method"), b = field(n, "block");
        if (m && m.text === "raise" && !field(n, "receiver")) return { k: "throw" };
        if (!b || !m || !ITERATORS.test(m.text)) return null;
        return { k: "loop", body: field(b, "body"), headText: n.text.slice(0, (field(b, "body") || b).startIndex - n.startIndex).trim() };
      }
      case "case": case "case_match": {
        const cases = n.namedChildren.filter(c => c.type === "when" || c.type === "in_clause" || c.type === "else").map(c => {
          if (c.type === "else") return { node: c, isDefault: true, label: "else", body: c };
          const pats = c.type === "when" ? c.namedChildren.filter(x => x.type === "pattern") : [field(c, "pattern")].filter(Boolean);
          return { node: c, isDefault: false, label: (c.type === "when" ? "when " : "in ") + pats.map(x => x.text).join(", "), body: field(c, "body") };
        });
        return { k: "switch", subject: field(n, "value"), cases };
      }
      case "begin": case "body_statement": {
        const kids = n.namedChildren.filter(notComment);
        const rescues = named(n, "rescue"), ens = first(n, "ensure");
        if (n.type === "body_statement" && !rescues.length && !ens) return null;
        const main = kids.filter(c => c.type !== "rescue" && c.type !== "ensure" && c.type !== "else");
        const els = first(n, "else"); // runs when nothing was raised: read it as the end of the protected part
        const body = stmts(n, els ? main.concat(els.namedChildren.filter(notComment)) : main);
        if (!rescues.length && !ens) return { k: "block", label: "begin", body };
        return { k: "try", body, catches: rescues.map(r => ({ node: r, label: r.text.split("\n")[0].trim(), body: field(r, "body") })), finally: ens };
      }
      case "return": return { k: "return" };
      case "break": return { k: "break" };
      case "next": return { k: "continue" };
    }
    return null;
  },
};
