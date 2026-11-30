import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

// Unit 0 moves; unit 1 is a declaration that cannot move and stays in place.
function split(source, units) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "retained-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const run = spawnSync(process.env.OPERATIONS, [entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return { entry, out, run };
}

for (const [kind, declaration, observe] of [
  ["`new C()`", "const b = new Array(a, a);", "console.log(b);"],
  ["object literal that calls", "const b = { x: a, y: String(a) };", "console.log(b);"],
  ["function expression", "const f = function () { return a + 1; };", "console.log(f());"],
  ["async arrow", "const f = async () => a + 1;", "f().then(console.log);"],
  ["destructuring", "const { x, y: [z] } = { x: a, y: [a + 1] };", "console.log(x, z);"],
  ["`let` with a non-primitive initializer", "let b = [a];", "b = [...b, a]; console.log(b);"],
  ["template literal with an expression", "const b = `v${a}`;", "console.log(b);"],
]) {
  test(`move a constant past a retained ${kind}`, () => {
    const { entry, out, run } = split(`const a = 2; ${declaration} ${observe}`, [0]);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", "worker.mjs"]);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

for (const [name, source, units, reason] of [
  [
    "moving the retained declaration",
    "const a = 2; const b = new Array(a, a); export { b };",
    [1],
    /unsupported unit 1/,
  ],
  [
    "an effect moved ahead of a retained declaration's effect",
    "function log(x) { console.log(x); return x; } const b = new Array(log(1)); const c = log(2); export { b, c };",
    [2],
    /cannot exchange units/,
  ],
  [
    "a reader of one destructured name moved away from its declaration",
    "const { x, y } = { x: 1, y: 2 }; const a = [y]; export { a, x };",
    [1],
    /import cycle between worker\.mjs and entry\.mjs/,
  ],
]) {
  test("refuse " + name, () => {
    const { out, run } = split(source, units);
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.match(JSON.parse(run.stdout).reason, reason);
    assert.equal(existsSync(out), false);
  });
}
