// Each host keeps the standard global bindings. It makes one evaluator step
// observable, so moving the initializer ahead of the log reverses two events.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const cases = [
  [
    "an enum IIFE writing its fresh object's first field",
    'Object.defineProperty(Object.prototype, "enumMember", { set(v) { console.log(v); } });',
    'var Kind = (e => (e.enumMember = "hook", e))(Kind || {});',
  ],
  [
    "a class heritage call",
    'globalThis.parentClass = () => { console.log("hook"); return class {}; };',
    "class Derived extends parentClass() {}",
  ],
  [
    "a computed class member key",
    'globalThis.key = { toString() { console.log("hook"); return "method"; } };',
    "class Table { [key]() {} }",
  ],
  [
    "an array literal spreading a fresh array",
    `const original = Array.prototype[Symbol.iterator];
     Array.prototype[Symbol.iterator] = function () {
       if (this.length === 1 && this[0] === "media") console.log("hook");
       return original.call(this);
     };`,
    'const media = [...["media"]];',
  ],
  [
    "a for-in table copying values of inherited enumerable keys",
    'Object.defineProperty(Object.prototype, "extraShortcut", { enumerable: true, get() { console.log("hook"); return 1; } });',
    "const shortcuts = (() => { const keys = { save: 1 }; const values = []; for (const key in keys) values.push(keys[key]); return values; })();",
  ],
  [
    "the intrinsic Map constructor consuming entries",
    `const original = Map.prototype.set;
     Map.prototype.set = function (k, v) {
       if (k === "shade") console.log("hook");
       return original.call(this, k, v);
     };`,
    'const colors = new Map([["shade", 1]]);',
  ],
];

for (const [name, setup, init] of cases) {
  test(`refuse moving ${name} past an observable call`, () => {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "initializer-effects-"));
    const host = path.join(dir, "host.mjs");
    const entry = path.join(dir, "entry.mjs");
    const reordered = path.join(dir, "reordered.mjs");
    const log = path.join(dir, "operations.json");
    const out = path.join(dir, "out");
    const before = 'console.log("before");';
    writeFileSync(host, setup);
    writeFileSync(entry, before + "\n" + init);
    writeFileSync(reordered, init + "\n" + before);
    assert.deepEqual(observeModule(entry, host), { output: "before\nhook\n", exports: {} });
    assert.deepEqual(observeModule(reordered, host), { output: "hook\nbefore\n", exports: {} });
    writeFileSync(log, JSON.stringify([{ source: "entry.mjs", target: "early.mjs", units: [1] }]));
    const result = spawnSync(process.env.OPERATIONS, ["--host-promise", "standard-globals", entry, log, out], {
      encoding: "utf8",
    });
    assert.ifError(result.error);
    assert.equal(result.status, 1, result.stdout + result.stderr);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.status, "rejected");
    assert.match(verdict.reason, /cannot exchange units 0 and 1/);
    assert.equal(existsSync(out), false);
  });
}
