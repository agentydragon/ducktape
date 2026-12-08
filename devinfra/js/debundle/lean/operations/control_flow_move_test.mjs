import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

// Top-level control flow moves as one unit, in source order with its neighbours.
function split(source, units) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "control-flow-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return { entry, out, run };
}

for (const [kind, source, units] of [
  [
    "an effectful `if` with its neighbours",
    'const a = 1; console.log("before"); if (a) { console.log("if"); } console.log("after"); export { a };',
    [0, 1, 2, 3],
  ],
  [
    "an `if` whose hoisted `var` the entry imports back",
    "const base = 3; if (base) { var counter = base * 2; } console.log(counter); export { counter };",
    [0, 1],
  ],
  [
    "a labeled block left by `break`",
    "let n = 0; done: { n++; if (n) break done; n = 9; } console.log(n); export { n };",
    [0, 1],
  ],
  ["a `switch`", 'const a = 2; switch (a) { case 2: console.log("two"); } export { a };', [0, 1]],
  [
    "a labeled loop",
    "const a = 2; out: for (let i = 0; i < 3; i++) { if (i == a) break out; console.log(i); } export { a };",
    [0, 1],
  ],
  ["a `try`", 'const a = 1; try { console.log(a); } finally { console.log("f"); } export { a };', [0, 1]],
  ["loops", "const a = 1; while (false) {} for (const x of [a]) console.log(x); export { a };", [0, 1, 2]],
  [
    "a block declaring a block-scoped function",
    "const a = 1; { function f() { return a; } console.log(f()); } export { a };",
    [0, 1],
  ],
]) {
  test(`move ${kind}`, () => {
    const { entry, out, run } = split(source, units);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", "worker.mjs"]);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

test("the entry imports a `var` hoisted out of a moved `if`", () => {
  const { out, run } = split("const base = 3; if (base) { var counter = base * 2; } export { counter };", [0, 1]);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import \{counter\} from "\.\/worker\.mjs"/);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")).exports, { counter: 6 });
});

for (const [name, source, units] of [
  [
    "an effectful `if` moved ahead of an earlier effect",
    'const a = 1; console.log("before"); if (a) { console.log("if"); } console.log("after"); export { a };',
    [2],
  ],
  [
    "a `switch` moved ahead of an earlier effect",
    'console.log("before"); switch (1) { case 1: console.log("switch"); } export const k = 1;',
    [1],
  ],
]) {
  test("refuse " + name, () => {
    const { out, run } = split(source, units);
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.match(JSON.parse(run.stdout).reason, /cannot exchange units/);
    assert.equal(existsSync(out), false);
  });
}
