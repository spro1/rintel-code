// rintel TypeScript / JavaScript / Vue adapter (protocol 1).
// Reads one JSON request on stdin, writes JSON Lines IR on stdout. It runs the TypeScript compiler that ships with
// rintel (./typescript), never one from the analyzed repository, and executes nothing from the repository.
"use strict";
const ts = require("./typescript/lib/typescript.js");
const path = require("path");
const fs = require("fs");

const req = JSON.parse(fs.readFileSync(0, "utf8"));
const root = req.root;
const emit = new Set(req.emit.map(f => path.join(root, f)));
const out = [];
const put = o => out.push(JSON.stringify(o));
put({ kind: "header", protocol: 1, adapter: "typescript", version: ts.version });

// ---- Vue single-file components: only the <script> blocks are code. Everything else is blanked out in place,
// so line and column numbers stay those of the .vue file.
const vueReal = f => (f.endsWith(".vue.ts") ? f.slice(0, -3) : null);
function vueScript(text) {
  let res = "", last = 0;
  const re = /<script\b[^>]*>([\s\S]*?)<\/script>/g;
  for (let m; (m = re.exec(text)); ) {
    const start = m.index + m[0].indexOf(">") + 1, end = start + m[1].length;
    res += text.slice(last, start).replace(/[^\n]/g, " ") + text.slice(start, end);
    last = end;
  }
  return res + text.slice(last).replace(/[^\n]/g, " ");
}
const realFile = sf => vueReal(sf.fileName) || sf.fileName;

// ---- program
let options = { allowJs: true, jsx: ts.JsxEmit.Preserve, target: ts.ScriptTarget.ESNext, module: ts.ModuleKind.ESNext, moduleResolution: ts.ModuleResolutionKind.Bundler };
const cfg = ts.findConfigFile(req.module, ts.sys.fileExists, "tsconfig.json") || ts.findConfigFile(req.module, ts.sys.fileExists, "jsconfig.json");
if (cfg && !path.relative(root, cfg).startsWith("..")) {
  try {
    const parsed = ts.getParsedCommandLineOfConfigFile(cfg, {}, { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} });
    if (parsed) options = { ...options, ...parsed.options };
  } catch { /* a config this compiler cannot read: analyze with defaults */ }
}
Object.assign(options, { allowJs: true, checkJs: false, noEmit: true, skipLibCheck: true, incremental: false, composite: false, tsBuildInfoFile: undefined, allowImportingTsExtensions: true });
delete options.outDir; delete options.rootDir; delete options.declaration; delete options.declarationDir;

const host = ts.createCompilerHost(options, true);
const hostExists = host.fileExists.bind(host), hostRead = host.readFile.bind(host), hostGet = host.getSourceFile.bind(host);
host.fileExists = f => (vueReal(f) ? fs.existsSync(vueReal(f)) : hostExists(f));
host.readFile = f => (vueReal(f) ? vueScript(fs.readFileSync(vueReal(f), "utf8")) : hostRead(f));
host.getSourceFile = (f, v, onErr, create) => (vueReal(f) ? ts.createSourceFile(f, host.readFile(f), v, true, ts.ScriptKind.TS) : hostGet(f, v, onErr, create));
host.resolveModuleNames = (names, containing) => names.map(n => {
  let r = ts.resolveModuleName(n, containing, options, host).resolvedModule;
  if (!r && n.endsWith(".vue")) {
    r = ts.resolveModuleName(n + ".ts", containing, options, host).resolvedModule;
    const p = n.startsWith(".") ? path.resolve(path.dirname(vueReal(containing) || containing), n) : null;
    if (!r && p && fs.existsSync(p)) r = { resolvedFileName: p + ".ts", extension: ".ts" };
  }
  return r;
});
const program = ts.createProgram(req.files.map(f => path.join(root, f)).map(f => (f.endsWith(".vue") ? f + ".ts" : f)), options, host);
const checker = program.getTypeChecker();

// ---- identifiers
const rel = f => path.relative(root, f).split(path.sep).join("/");
const noExt = r => r.replace(/\.(d\.ts|d\.mts|d\.cts|tsx?|jsx?|mts|cts|mjs|cjs|vue)$/, "");
const isRepo = f => !path.relative(root, f).startsWith("..") && !f.includes("/node_modules/");
const libDir = path.dirname(ts.getDefaultLibFilePath(options));
function pkgOf(file) { // library group of a declaration outside the repository
  if (file.startsWith(libDir)) return "lib/std";
  const i = file.lastIndexOf("/node_modules/");
  if (i < 0) return "lib/unknown";
  const parts = file.slice(i + 14).split("/");
  return "pkg/" + (parts[0].startsWith("@") ? parts[0] + "/" + parts[1] : parts[0]);
}
function declName(d) {
  if (ts.isConstructorDeclaration(d)) return "constructor";
  if (ts.isExportAssignment(d)) return "default";
  const n = d.name;
  if (!n) return d.modifiers && d.modifiers.some(m => m.kind === ts.SyntaxKind.DefaultKeyword) ? "default" : "";
  if (ts.isIdentifier(n) || ts.isPrivateIdentifier(n) || ts.isStringLiteralLike(n) || ts.isNumericLiteral(n)) return n.text;
  return "";
}
const isTop = d => ts.isSourceFile(d.parent) ||
  (ts.isVariableDeclaration(d) && d.parent && d.parent.parent && ts.isVariableStatement(d.parent.parent) && ts.isSourceFile(d.parent.parent.parent));
const isOwner = p => ts.isClassLike(p) || ts.isInterfaceDeclaration(p) || ts.isEnumDeclaration(p);
/** Stable ID of a declaration, or "" for locals, parameters and anonymous things. */
function declId(d) {
  if (!d || !d.getSourceFile) return "";
  const name = declName(d);
  if (!name) return "";
  const file = realFile(d.getSourceFile());
  return isRepo(file) ? repoDeclId(d, name, "ts:" + noExt(rel(file))) : libDeclId(d, name, "ts:" + pkgOf(file));
}
const isMemberOwner = o => !!o && (isOwner(o) || ts.isTypeAliasDeclaration(o));
function declOwner(d) { // a member of `type T = { ... }` belongs to T
  const owner = d.parent;
  return owner && ts.isTypeLiteralNode(owner) && owner.parent && ts.isTypeAliasDeclaration(owner.parent) ? owner.parent : owner;
}
function memberDeclId(base, owner, name, needTop) {
  const on = declName(owner);
  return on && (!needTop || isTop(owner)) ? base + "." + on + "#" + name : "";
}
function repoDeclId(d, name, base) {
  if (isTop(d)) return base + "." + name;
  const owner = declOwner(d);
  return isMemberOwner(owner) ? memberDeclId(base, owner, name, true) : "";
}
function libDeclId(d, name, base) {
  const owner = declOwner(d);
  if (isMemberOwner(owner)) return memberDeclId(base, owner, name, false);
  return ts.isSourceFile(d.parent) || ts.isModuleBlock(d.parent) || ts.isVariableDeclarationList(d.parent) ? base + "." + name : "";
}
const isLocal = d => { for (let p = d.parent; p; p = p.parent) if (ts.isFunctionLike(p) || ts.isBlock(p)) return true; return false; };
const inParameter = d => { for (let p = d.parent; p; p = p.parent) { if (ts.isParameter(p)) return true; if (ts.isVariableDeclaration(p)) return false; } return false; };
/** "missing-module" when the callee could not be typed because an import did not resolve, "dynamic-call" when it is `any`. */
function anyTyped(expr) {
  const t = checker.getTypeAtLocation(expr);
  return t && t.flags & ts.TypeFlags.Any ? (t.intrinsicName === "error" ? "missing-module" : "dynamic-call") : "";
}
function resolve(sym) {
  if (!sym) return undefined;
  if (sym.flags & ts.SymbolFlags.Alias) { try { sym = checker.getAliasedSymbol(sym); } catch { return undefined; } }
  return sym && sym.declarations && (sym.valueDeclaration || sym.declarations[0]);
}

// ---- output helpers
function rng(sf, node) {
  const a = sf.getLineAndCharacterOfPosition(node.getStart(sf)), b = sf.getLineAndCharacterOfPosition(node.getEnd());
  return [a.line + 1, a.character + 1, b.line + 1, b.character + 1];
}
function typeText(n) { try { return n ? n.getText().replace(/\s+/g, " ").slice(0, 80) : ""; } catch { return ""; } }
const mods = n => {
  const m = ts.canHaveModifiers(n) && ts.getModifiers(n) || [];
  const has = k => m.some(x => x.kind === k);
  const out = [];
  if (has(ts.SyntaxKind.ExportKeyword)) out.push("public");
  for (const [k, v] of [[ts.SyntaxKind.AbstractKeyword, "abstract"], [ts.SyntaxKind.StaticKeyword, "static"], [ts.SyntaxKind.PrivateKeyword, "private"], [ts.SyntaxKind.ProtectedKeyword, "protected"], [ts.SyntaxKind.ReadonlyKeyword, "final"], [ts.SyntaxKind.AsyncKeyword, "async"]]) if (has(k)) out.push(v);
  return out;
};
const annotations = n => (ts.canHaveDecorators(n) && ts.getDecorators(n) || []).map(d => ({ name: typeText(ts.isCallExpression(d.expression) ? d.expression.expression : d.expression), args: {} }));
const params = fn => (fn.parameters || []).map(p => ({ name: typeText(p.name), type: typeText(p.type) }));

/** Cyclomatic complexity, deepest nesting and statement count, the same measure as the other adapters. */
function complexity(body) {
  const m = { cc: 1, max: 0, stmts: 0 };
  if (body) { if (body.kind === ts.SyntaxKind.Block) body.statements.forEach(s => cxWalk(m, s, 0)); else cxWalk(m, body, 0); }
  return { cc: m.cc, nest: m.max, stmts: m.stmts };
}
/** Visits `n` at nesting `depth`; a kind handler returns true when the children still need the plain walk. */
function cxWalk(m, n, depth) {
  if (!n) return;
  m.max = Math.max(m.max, depth);
  const h = CX_KIND[n.kind] || cxDefault;
  if (h(m, n, depth)) ts.forEachChild(n, c => cxWalk(m, c, depth));
}
function cxDefault(m, n) {
  if (n.kind >= ts.SyntaxKind.FirstStatement && n.kind <= ts.SyntaxKind.LastStatement) m.stmts++;
  return true;
}
function cxIf(m, n, depth) {
  m.cc++; m.stmts++; cxWalk(m, n.expression, depth); cxWalk(m, n.thenStatement, depth + 1);
  const e = n.elseStatement;
  if (e) cxWalk(m, e, e.kind === ts.SyntaxKind.IfStatement ? depth : depth + 1);
  return false;
}
function cxLoop(m, n, depth) {
  m.cc++; m.stmts++;
  ts.forEachChild(n, c => cxWalk(m, c, c === n.statement ? depth + 1 : depth));
  return false;
}
function cxSwitch(m, n, depth) {
  m.stmts++; cxWalk(m, n.expression, depth);
  for (const c of n.caseBlock.clauses) {
    if (c.kind === ts.SyntaxKind.CaseClause) m.cc++;
    c.statements.forEach(s => cxWalk(m, s, depth + 1));
  }
  return false;
}
function cxTry(m, n, depth) {
  m.stmts++; cxWalk(m, n.tryBlock, depth + 1); cxWalk(m, n.catchClause, depth);
  if (n.finallyBlock) cxWalk(m, n.finallyBlock, depth + 1);
  return false;
}
const LOGICAL_OPS = new Set([ts.SyntaxKind.AmpersandAmpersandToken, ts.SyntaxKind.BarBarToken, ts.SyntaxKind.QuestionQuestionToken]);
const CX_KIND = (() => {
  const K = ts.SyntaxKind, t = {};
  const on = (kinds, h) => { for (const k of kinds) t[k] = h; };
  on([K.IfStatement], cxIf);
  on([K.ForStatement, K.ForInStatement, K.ForOfStatement, K.WhileStatement, K.DoStatement], cxLoop);
  on([K.SwitchStatement], cxSwitch);
  on([K.TryStatement], cxTry);
  on([K.CatchClause], (m, n, depth) => { m.cc++; cxWalk(m, n.block, depth + 1); return false; });
  on([K.ConditionalExpression], m => { m.cc++; return true; });
  on([K.BinaryExpression], (m, n) => { if (LOGICAL_OPS.has(n.operatorToken.kind)) m.cc++; return true; });
  on([K.ArrowFunction, K.FunctionExpression, K.FunctionDeclaration, K.MethodDeclaration], (m, n, depth) => { cxWalk(m, n.body, depth + 1); return false; });
  on([K.ClassDeclaration, K.ClassExpression], () => false);
  on([K.Block], () => true);
  return t;
})();

/** Control-flow outline of a body: a tree of statements, the same "flow" shape as the other adapters. */
function flow(body, sf) {
  const f = { sf, count: 0, cut: false };
  return body.kind === ts.SyntaxKind.Block ? flowList(f, body.statements) : [flowClean({ k: "return", l: flowLine(f, body), t: flowTrim(body.getText(sf)) })];
}
const flowTrim = s => { s = s.replace(/\s+/g, " ").trim(); return s.length > 120 ? s.slice(0, 120) + "…" : s; };
const flowTxt = (f, n) => flowTrim(n.getText(f.sf).replace(/;\s*$/, ""));
const flowUpTo = (f, n, m) => flowTrim(f.sf.text.slice(n.getStart(f.sf), m.getStart(f.sf))); // a header: from the keyword to its body
const flowLine = (f, n) => f.sf.getLineAndCharacterOfPosition(n.getStart(f.sf)).line + 1;
function flowClean(o) {
  for (const k in o) if (o[k] === undefined || o[k] === "" || (Array.isArray(o[k]) && !o[k].length)) delete o[k];
  return o;
}
function flowList(f, stmts) {
  const out = [];
  for (const s of stmts) {
    if (f.count >= 400) { if (!f.cut) { f.cut = true; out.push({ k: "s", t: "…" }); } break; }
    const x = flowOne(f, s);
    if (x) out.push(x);
  }
  return out;
}
const flowSub = (f, s) => (!s ? [] : s.kind === ts.SyntaxKind.Block ? flowList(f, s.statements) : flowList(f, [s]));
function flowOne(f, n) {
  if (n.kind === ts.SyntaxKind.EmptyStatement) return null;
  f.count++;
  return (FLOW_KIND[n.kind] || flowStatement)(f, n, flowLine(f, n));
}
const flowStatement = (f, n, l) => flowClean({ k: "s", l, t: flowTxt(f, n) });
function flowIf(f, n, l) {
  const e = n.elseStatement;
  return flowClean({ k: "if", l, t: flowTxt(f, n.expression), b: flowSub(f, n.thenStatement), e: e && (e.kind === ts.SyntaxKind.IfStatement ? flowList(f, [e]) : flowSub(f, e)) });
}
function flowCase(f, c) {
  f.count++;
  return flowClean({ t: c.kind === ts.SyntaxKind.CaseClause ? "case " + flowTxt(f, c.expression) : "default", l: flowLine(f, c), b: flowList(f, c.statements) });
}
function flowCatch(f, cc) {
  f.count++;
  return flowClean({ t: flowUpTo(f, cc, cc.block), l: flowLine(f, cc), b: flowSub(f, cc.block) });
}
const flowTry = (f, n, l) => flowClean({ k: "try", l, b: flowSub(f, n.tryBlock), c: n.catchClause ? [flowCatch(f, n.catchClause)] : [], f: flowSub(f, n.finallyBlock) });
const flowJump = k => (f, n, l) => flowClean({ k, l, t: flowTxt(f, n) });
const FLOW_KIND = (() => {
  const K = ts.SyntaxKind, t = {};
  const on = (kinds, h) => { for (const k of kinds) t[k] = h; };
  on([K.IfStatement], flowIf);
  on([K.ForStatement, K.ForInStatement, K.ForOfStatement, K.WhileStatement], (f, n, l) => flowClean({ k: "loop", l, t: flowUpTo(f, n, n.statement), b: flowSub(f, n.statement) }));
  on([K.DoStatement], (f, n, l) => flowClean({ k: "loop", l, t: "do … while (" + flowTxt(f, n.expression) + ")", b: flowSub(f, n.statement) }));
  on([K.SwitchStatement], (f, n, l) => flowClean({ k: "switch", l, t: flowTxt(f, n.expression), c: n.caseBlock.clauses.map(c => flowCase(f, c)) }));
  on([K.TryStatement], flowTry);
  on([K.LabeledStatement], (f, n, l) => flowClean({ k: "block", l, t: n.label.text + ":", b: flowSub(f, n.statement) }));
  on([K.Block], (f, n, l) => flowClean({ k: "block", l, b: flowList(f, n.statements) }));
  for (const [k, name] of [[K.ReturnStatement, "return"], [K.ThrowStatement, "throw"], [K.BreakStatement, "break"], [K.ContinueStatement, "continue"]]) t[k] = flowJump(name);
  on([K.FunctionDeclaration], (f, n, l) => flowClean({ k: "s", l, t: flowTrim(n.getText(f.sf).split("\n")[0]) }));
  return t;
})();

function lineCounts(text) { // a line with code and a comment is code
  const counts = { lines: 0, code: 0, comment: 0, blank: 0 }, st = { block: false, tpl: false };
  for (const line of text.split("\n")) { counts.lines++; counts[lineKind(st, line)]++; }
  if (text.endsWith("\n")) { counts.lines--; counts.blank--; }
  return counts;
}
/** "code", "comment" or "blank"; `st` carries an open block comment or template string to the next line. */
function lineKind(st, line) {
  const ln = { hasCode: st.tpl, hasComment: st.block, str: "" };
  for (let i = 0; i < line.length; i++) i = lineStep(st, ln, line, i);
  return ln.hasCode ? "code" : ln.hasComment ? "comment" : "blank";
}
/** Consumes the character at `i` and returns the index of the last character it used. */
function lineStep(st, ln, line, i) {
  const ch = line[i];
  if (st.block) { if (ch === "*" && line[i + 1] === "/") { st.block = false; return i + 1; } return i; }
  if (st.tpl) { if (ch === "\\") return i + 1; if (ch === "`") st.tpl = false; return i; }
  if (ln.str) { if (ch === "\\") return i + 1; if (ch === ln.str) ln.str = ""; return i; }
  return lineCode(st, ln, line, i);
}
function lineCode(st, ln, line, i) {
  const ch = line[i], nx = line[i + 1];
  if (ch === "/" && nx === "/") { ln.hasComment = true; return line.length; }
  if (ch === "/" && nx === "*") { st.block = true; ln.hasComment = true; return i + 1; }
  if (ch === "`") { st.tpl = true; ln.hasCode = true; return i; }
  if (ch === '"' || ch === "'") { ln.str = ch; ln.hasCode = true; return i; }
  if (!" \t\r".includes(ch)) ln.hasCode = true;
  return i;
}

const ROUTERS = /^pkg\/(hono|express|@types\/express|@types\/express-serve-static-core|fastify|koa-router|@koa\/router|@hono\/[\w-]+)$/;
const VERBS = { get: "GET", post: "POST", put: "PUT", delete: "DELETE", patch: "PATCH", head: "HEAD", options: "OPTIONS", all: "ANY" };

const EVIDENCE = { calls: "resolved", uses: "resolved", overrides: "resolved", routes: "declared", implements: "declared", extends: "declared" };
const isFnExpr = n => !!n && (ts.isArrowFunction(n) || ts.isFunctionExpression(n));
const isProperty = m => ts.isPropertyDeclaration(m) || ts.isPropertySignature(m);
const isMethodLike = m => ts.isMethodDeclaration(m) || ts.isConstructorDeclaration(m) || ts.isGetAccessor(m) || ts.isSetAccessor(m) || ts.isMethodSignature(m);
/** An identifier that reads a declaration: not a callee already counted, not the name being declared. */
const isUse = (n, callee) => ts.isIdentifier(n) && !callee.has(n) && !(n.parent && n.parent.name === n && !ts.isPropertyAccessExpression(n.parent));
/** A callback parameter or a function-typed field of our own types: the target is only known at run time.
 *  A local variable holding a function stays inside this function, so nothing is hidden. */
function isDynamicTarget(d) {
  const param = ts.isParameter(d) || (ts.isBindingElement(d) && inParameter(d));
  return param || (isProperty(d) && !(d.initializer && ts.isFunctionLike(d.initializer)) && isRepo(realFile(d.getSourceFile())));
}
/** "GET /path" when `call` registers a route on a known router, else "". */
function routeVia(call, calleeId) {
  const acc = call.expression, a0 = call.arguments[0];
  if (!ts.isPropertyAccessExpression(acc) || !VERBS[acc.name.text] || call.arguments.length < 2) return "";
  if (!ROUTERS.test(calleeId.slice(3).split(".")[0])) return "";
  if (!ts.isStringLiteralLike(a0) || !a0.text.startsWith("/")) return "";
  return VERBS[acc.name.text] + " " + a0.text;
}
/** The repository declaration a route handler argument names, or "". */
function handlerId(arg) {
  if (!ts.isIdentifier(arg) && !ts.isPropertyAccessExpression(arg)) return "";
  const d = resolve(checker.getSymbolAtLocation(ts.isIdentifier(arg) ? arg : arg.name));
  const id = d ? declId(d) : "";
  return id && id.startsWith("ts:") && !id.startsWith("ts:pkg/") && !id.startsWith("ts:lib/") ? id : "";
}

// ---- one source file
let cur; // the file being scanned: sf, relFile, base, container, and the symbols and uses already written
function scan(sf) {
  const relFile = rel(realFile(sf)), base = "ts:" + noExt(relFile);
  cur = { sf, relFile, base, container: fileId(relFile), seen: new Set(), used: new Set() };
  put({ kind: "file", file: relFile, ...lineCounts(sf.text) });
  symbol(cur.container, "class", "", sf, { kind: "file", modifiers: [] });
  for (const st of sf.statements) statement(st);
}
/** The id of the symbol that stands for a whole file. */
function fileId(relFile) { return "ts:" + noExt(relFile) + "." + /\.([a-z]+)$/.exec(relFile)[1]; }
const REQUIRE_EXT = ["", ".js", ".cjs", ".mjs", ".jsx", ".ts", ".tsx", ".vue.ts"];
/** The repository file `require("./x")` loads (CommonJS), as its file symbol id, or "". */
function requiredFile(n) {
  const a = n.arguments && n.arguments[0];
  if (!ts.isIdentifier(n.expression) || n.expression.text !== "require" || n.arguments.length !== 1 || !ts.isStringLiteral(a) || !a.text.startsWith(".")) return "";
  const p = path.resolve(path.dirname(cur.sf.fileName), a.text);
  for (const c of [...REQUIRE_EXT.map(e => p + e), ...REQUIRE_EXT.slice(1).map(e => path.join(p, "index" + e))]) {
    const sf = program.getSourceFile(c);
    if (sf && isRepo(realFile(sf))) return fileId(rel(realFile(sf)));
  }
  return "";
}
function symbol(id, type, parent, node, attrs) { if (cur.seen.has(id)) return; cur.seen.add(id); put({ kind: "symbol", id, type, parent, file: cur.relFile, range: rng(cur.sf, node), attrs }); }
function ref(from, to, relation, node, via) { if (from && to) put({ kind: "ref", from, to, via, relation, evidence: EVIDENCE[relation], file: cur.relFile, range: rng(cur.sf, node) }); }
function use(from, to, node) {
  if (!to || to === from || to.startsWith(from + "#") || cur.used.has(from + "|" + to)) return;
  cur.used.add(from + "|" + to); ref(from, to, "uses", node);
}
function unresolved(from, node, reason) { put({ kind: "unresolved", from, text: node.getText(cur.sf).replace(/\s+/g, " ").slice(0, 120), reason, file: cur.relFile, range: rng(cur.sf, node) }); }

function statement(st) {
  if (typeDeclaration(st)) return;
  if (ts.isFunctionDeclaration(st)) topFunction(st);
  else if (ts.isVariableStatement(st)) for (const d of st.declarationList.declarations) variable(st, d);
  else if (ts.isExportAssignment(st)) exportAssignment(st);
  else if (!ts.isImportDeclaration(st) && !ts.isExportDeclaration(st)) refs(st, cur.container); // top-level statements: route registrations, bootstrapping
}
function typeDeclaration(st) {
  if (ts.isClassDeclaration(st) && declName(st)) classLike(st, declName(st), { kind: "class", modifiers: mods(st), annotations: annotations(st) });
  else if (ts.isInterfaceDeclaration(st)) classLike(st, st.name.text, { kind: "interface", modifiers: mods(st) });
  else if (ts.isTypeAliasDeclaration(st)) typeAlias(st);
  else if (ts.isEnumDeclaration(st)) classLike(st, st.name.text, { kind: "enum", modifiers: mods(st) }); // an enum has no heritage clauses
  else return false;
  return true;
}
function topFunction(st) {
  const name = declName(st);
  if (name) fn(cur.base + "." + name, cur.container, st, st, {}); else refs(st, cur.container);
}
function classLike(st, name, attrs) {
  const id = cur.base + "." + name;
  symbol(id, "class", "", st, attrs);
  heritage(st, id); members(st, id, st.members);
}
function typeAlias(st) {
  const id = cur.base + "." + st.name.text;
  symbol(id, "class", "", st, { kind: "type", modifiers: mods(st) });
  if (ts.isTypeLiteralNode(st.type)) members(st, id, st.type.members); else refs(st.type, id);
}
function variable(st, d) {
  if (!ts.isIdentifier(d.name)) { refs(d.initializer, cur.container); return; }
  const id = cur.base + "." + d.name.text, init = d.initializer;
  if (isFnExpr(init)) { fn(id, cur.container, st, init, { modifiers: mods(st) }); return; }
  symbol(id, "field", cur.container, d, { kind: "var", type: typeText(d.type), modifiers: mods(st) });
  refs(d.type, id); refs(init, id);
}
function exportAssignment(st) {
  if (ts.isIdentifier(st.expression)) { refs(st.expression, cur.container); return; }
  symbol(cur.base + ".default", "field", cur.container, st, { kind: "var", type: "", modifiers: ["public"] });
  refs(st.expression, cur.base + ".default");
}

function refs(node, from) { if (node) visit(node, from, new Set()); }
/** Records the calls, renders and uses made from `from` under `n`; `callee` holds the names already counted as calls. */
function visit(n, from, callee) {
  if (ts.isCallExpression(n) && n.expression.kind === ts.SyntaxKind.ImportKeyword) {
    // import("./x"): loads a module, calls nothing. The names used from it are referenced where they are used.
  } else if (ts.isCallExpression(n) || ts.isNewExpression(n)) {
    if (call(n, from, callee)) return;
  } else if (ts.isJsxOpeningElement(n) || ts.isJsxSelfClosingElement(n)) {
    render(n, from, callee);
  } else if (isUse(n, callee)) {
    reference(n, from);
  }
  ts.forEachChild(n, c => { visit(c, from, callee); }); // the callback must return nothing: a value stops forEachChild
}
/** A call or `new`; true when it registered an inline route handler, whose parts are then already visited. */
function call(n, from, callee) {
  const required = ts.isCallExpression(n) && requiredFile(n);
  if (required) { use(from, required, n); return false; } // loads a file: a use of it, not a call that could fail to resolve
  let name = n.expression;
  while (ts.isParenthesizedExpression(name) || ts.isNonNullExpression(name)) name = name.expression;
  if (ts.isPropertyAccessExpression(name)) name = name.name;
  callee.add(name);
  const id = calleeId(n, from, resolve(checker.getSymbolAtLocation(name)));
  if (!id) return false;
  ref(from, id, "calls", n);
  const inline = route(n, id, from);
  if (!inline) return false;
  // the handler is written in place: it becomes a symbol of its own, so each endpoint has its own call graph
  visit(n.expression, from, callee);
  n.arguments.slice(0, -1).forEach(a => visit(a, from, callee));
  fn(inline.id, cur.container, inline.fn, inline.fn, { kind: "route", annotations: [{ name: "route", args: {} }] });
  return true;
}
/** Names the callee by its declaration (function, method, or a function-typed member of a library type), or "". */
function calleeId(n, from, d) {
  if (ts.isNewExpression(n)) return constructorId(n, from, d);
  if (!d) { if (anyTyped(n.expression)) unresolved(from, n, anyTyped(n.expression)); return ""; }
  if (isDynamicTarget(d)) { unresolved(from, n, "dynamic-call"); return ""; }
  return !isLocal(d) || !isRepo(realFile(d.getSourceFile())) ? declId(d) : "";
}
function constructorId(n, from, d) {
  let ctor;
  try { const sig = checker.getResolvedSignature(n); ctor = sig && sig.declaration; } catch { /* malformed call */ }
  if (ctor && ts.isConstructorDeclaration(ctor)) return declId(ctor); // a class without a constructor is covered by the `uses` edge
  if (!d && anyTyped(n.expression)) unresolved(from, n, anyTyped(n.expression));
  return "";
}
function render(n, from, callee) {
  const tag = n.tagName, last = ts.isPropertyAccessExpression(tag) ? tag.name : tag;
  if (!ts.isIdentifier(last) || !/^[A-Z]/.test(last.text)) return;
  callee.add(last); // rendering a component invokes it
  const d = resolve(checker.getSymbolAtLocation(last));
  const id = d ? declId(d) : "";
  if (id) ref(from, id, "calls", n);
}
function reference(n, from) {
  const d = resolve(checker.getSymbolAtLocation(n));
  const id = d && !ts.isParameter(d) ? declId(d) : "";
  if (id && !id.startsWith("ts:lib/")) use(from, id, n); // the standard library is not worth a reference edge
}
function route(call, calleeId, from) {
  const via = routeVia(call, calleeId);
  if (!via) return null;
  const lastArg = call.arguments[call.arguments.length - 1];
  let handler = handlerId(lastArg) || from, inline = null;
  if (isFnExpr(lastArg)) {
    handler = from + (from.includes("#") ? "~" : "#") + via.replace(/[^A-Za-z0-9]+/g, "_").replace(/_+$/, "");
    inline = { id: handler, fn: lastArg };
  }
  ref(from, handler, "routes", call, via);
  return inline;
}
/** A function-like symbol: a constructor when `node` is one, otherwise a method. */
function fn(id, parent, node, f, extra) {
  const type = ts.isConstructorDeclaration(node) ? "constructor" : "method";
  symbol(id, type, parent, node, { modifiers: mods(node), annotations: annotations(node), params: params(f), ...(f.body ? { m: complexity(f.body), flow: flow(f.body, cur.sf) } : {}), ...extra });
  refs(f.body, id);
  for (const p of f.parameters || []) { refs(p.type, id); refs(p.initializer, id); }
  refs(f.type, id);
}
function heritage(node, id) {
  for (const h of node.heritageClauses || []) for (const t of h.types) {
    const d = resolve(checker.getSymbolAtLocation(t.expression));
    const to = d ? declId(d) : "";
    if (to) ref(id, to, h.token === ts.SyntaxKind.ImplementsKeyword ? "implements" : "extends", t);
  }
}
function overrides(cls, member, id) {
  const name = declName(member);
  for (const h of cls.heritageClauses || []) for (const t of h.types) {
    const p = checker.getTypeAtLocation(t).getProperty(name);
    const d = p && (p.valueDeclaration || (p.declarations || [])[0]);
    const to = d ? declId(d) : "";
    if (to && to !== id) ref(id, to, "overrides", member);
  }
}
function members(node, id, list) { for (const m of list) member(node, id, m); }
function member(node, id, m) {
  const name = declName(m);
  if (!name) return;
  const mid = id + "#" + name;
  if (isMethodLike(m)) {
    fn(mid, id, m, m, ts.isMethodSignature(m) ? { modifiers: ["abstract"] } : {});
    if (ts.isClassLike(node)) overrides(node, m, mid);
  } else if (isProperty(m) && isFnExpr(m.initializer)) {
    fn(mid, id, m, m.initializer, {});
  } else if (isProperty(m) || ts.isEnumMember(m)) {
    symbol(mid, "field", id, m, { type: typeText(m.type), modifiers: mods(m), annotations: annotations(m), initialized: !!m.initializer });
    refs(m.type, id); refs(m.initializer, mid);
  }
}

for (const sf of program.getSourceFiles()) {
  if (!emit.has(realFile(sf))) continue;
  try { scan(sf); } catch (e) { process.stderr.write(`${rel(realFile(sf))}: ${e && e.message}\n`); }
}
process.stdout.write(out.join("\n") + "\n");
