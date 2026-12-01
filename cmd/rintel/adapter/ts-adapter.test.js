// Unit test for ts-adapter.js: run by adapter_ts_test.go, or by hand with
//   RINTEL_TS_DIR=<unpacked adapter dir> node --test cmd/rintel/adapter/ts-adapter.test.js
// The adapter reads its request from stdin as it loads, so each case loads it in a child process (this file again,
// with RINTEL_TS_CHILD set) and checks the IR lines it prints.
"use strict";
const path = require("node:path");

if (process.env.RINTEL_TS_CHILD) {
  // the adapter loads ./typescript next to itself; that is the bundled compiler, unpacked under RINTEL_TS_DIR
  const Module = require("node:module");
  const resolve = Module._resolveFilename;
  Module._resolveFilename = function (req, ...rest) {
    const ts = req === "./typescript/lib/typescript.js" ? path.join(process.env.RINTEL_TS_DIR, "typescript/lib/typescript.js") : req;
    return resolve.call(this, ts, ...rest);
  };
  require("./ts-adapter.js");
} else {
  const { test } = require("node:test");
  const assert = require("node:assert");
  const fs = require("node:fs");
  const os = require("node:os");
  const { execFileSync } = require("node:child_process");

  const SRC = `export interface Shape { area(): number; }
export class Square implements Shape {
  constructor(private side: number) {}
  area(): number {
    if (this.side < 0) { return 0; }
    return this.side * this.side;
  }
}
export function total(shapes: Shape[]): number {
  let t = 0;
  for (const s of shapes) t += s.area();
  return t;
}
export const make = () => new Square(2);
`;

  function analyze(files) {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), "rintel-ts-"));
    try {
      for (const [f, text] of Object.entries(files)) fs.writeFileSync(path.join(root, f), text);
      const req = { protocol: 1, root, module: root, files: Object.keys(files), emit: Object.keys(files) };
      const out = execFileSync(process.execPath, [__filename], { input: JSON.stringify(req), env: { ...process.env, RINTEL_TS_CHILD: "1" }, encoding: "utf8" });
      return out.trim().split("\n").map(l => JSON.parse(l));
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  }

  test("emits a header, the file, its symbols and their edges", () => {
    const ir = analyze({ "shapes.ts": SRC });
    assert.deepStrictEqual([ir[0].kind, ir[0].protocol, ir[0].adapter], ["header", 1, "typescript"]);
    const file = ir.find(l => l.kind === "file");
    assert.strictEqual(file.file, "shapes.ts");
    assert.strictEqual(file.code, 14);

    const sym = id => ir.find(l => l.kind === "symbol" && l.id === id);
    assert.deepStrictEqual(sym("ts:shapes.ts").attrs.kind, "file");
    assert.deepStrictEqual(sym("ts:shapes.Shape").attrs, { kind: "interface", modifiers: ["public"] });
    assert.strictEqual(sym("ts:shapes.Square").attrs.kind, "class");
    assert.strictEqual(sym("ts:shapes.Square#constructor").type, "constructor");
    assert.deepStrictEqual(sym("ts:shapes.total").attrs.params, [{ name: "shapes", type: "Shape[]" }]);
    assert.strictEqual(sym("ts:shapes.make").type, "method");

    const has = (from, to, relation) => ir.some(l => l.kind === "ref" && l.from === from && l.to === to && l.relation === relation);
    assert.ok(has("ts:shapes.Square", "ts:shapes.Shape", "implements"));
    assert.ok(has("ts:shapes.Square#area", "ts:shapes.Shape#area", "overrides"));
    assert.ok(has("ts:shapes.total", "ts:shapes.Shape#area", "calls"));
    assert.ok(has("ts:shapes.make", "ts:shapes.Square#constructor", "calls"));
    assert.ok(has("ts:shapes.total", "ts:shapes.Shape", "uses"));
  });

  test("measures complexity and outlines control flow", () => {
    const area = analyze({ "shapes.ts": SRC }).find(l => l.id === "ts:shapes.Square#area");
    assert.deepStrictEqual(area.attrs.m, { cc: 2, nest: 1, stmts: 3 });
    assert.deepStrictEqual(area.attrs.flow, [
      { k: "if", l: 5, t: "this.side < 0", b: [{ k: "return", l: 5, t: "return 0" }] },
      { k: "return", l: 6, t: "return this.side * this.side" },
    ]);
  });

  test("keeps only the script blocks of a Vue component, at their own lines", () => {
    const vue = `<template><div>{{ n }}</div></template>\n<script lang="ts">\nexport function bump(n: number) { return n + 1; }\n</script>\n`;
    const bump = analyze({ "C.vue": vue }).find(l => l.kind === "symbol" && l.id === "ts:C.bump");
    assert.ok(bump, "the function in <script> is a symbol");
    assert.strictEqual(bump.file, "C.vue");
    assert.strictEqual(bump.range[0], 3);
  });
}
