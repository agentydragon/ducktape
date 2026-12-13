import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

// Top-level statements that are neither declarations nor expression statements
// stay in place while a neighbouring unit moves.
function split(source, units, flags = []) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "retained-statement-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const run = spawnSync(process.env.OPERATIONS, [...flags, entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return { entry, out, run };
}

for (const [kind, statement, flags = []] of [
  [
    "`switch`",
    'switch (a) { case 2: console.log("two", a); break; default: console.log("other"); }',
    ["--placement-only"],
  ],
  [
    "labeled block",
    'done: { if (a > 1) break done; console.log("unreached"); } console.log("after");',
    ["--placement-only"],
  ],
  ["labeled loop", "outer: for (let i = 0; ; i++) { for (;;) { if (i < a) continue outer; break outer; } }"],
  // Lexical case declarations do not lower concretely; the switch runs as a world request.
  [
    "`switch` with a lexical case declaration",
    "switch (a) { case 2: let q = a + 1; console.log(q); }",
    ["--placement-only"],
  ],
  ["empty and `debugger` statements", "; debugger;"],
  ["`throw`", "throw new TypeError(String(a));", ["--placement-only"]],
]) {
  test(`move a constant past a retained ${kind}`, () => {
    const { entry, out, run } = split(`const a = 2; ${statement} export { a };`, [0], flags);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", "worker.mjs"]);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

for (const [name, source, units, reason] of [
  [
    "a labeled block's reader moved ahead of it",
    "let n = 0; up: { n++; break up; } const k = [n]; export { k };",
    [2],
    /cannot exchange units 1 and 2/,
  ],
  [
    "an effect moved ahead of a retained `switch`",
    'function log(x) { console.log(x); return x; } switch (1) { case 1: log("switch"); } const c = log(2); export { c };',
    [2],
    /cannot exchange units 1 and 2/,
  ],
  // Direct eval reads cells that static lowering cannot see, so moving `a`
  // without importing it back would change what the retained unit observes.
  [
    "a module with a direct `eval` in a `switch`",
    'const a = 2; switch (1) { default: console.log(eval("a")); }',
    [0],
    /direct `eval`/,
  ],
  [
    "a module with a direct `eval` in a retained declaration",
    'const a = 2; const b = [eval("a")]; console.log(b[0]);',
    [0],
    /direct `eval`/,
  ],
]) {
  test("refuse " + name, () => {
    const { out, run } = split(source, units);
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.match(JSON.parse(run.stdout).reason, reason);
    assert.equal(existsSync(out), false);
  });
}

test("refuse a graph module with a direct `eval` in a retained declaration", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "eval-graph-"));
  const entry = path.join(tmp, "entry.js");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, 'import { result } from "./provider.js"; console.log(result);');
  writeFileSync(path.join(tmp, "provider.js"), 'const peer = 7; const b = [eval("peer")]; export const result = b[0];');
  writeFileSync(ops, JSON.stringify([{ source: "provider.js", target: "seed.mjs", units: [0] }]));
  const run = spawnSync(process.env.OPERATIONS, [entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /provider\.js: [^\n]*direct `eval`/);
  assert.equal(existsSync(out), false);
});
