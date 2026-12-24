import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const workerLeaf = { target: "worker.mjs", importOrder: [], imports: { "entry.mjs": ["worker.mjs"] } };

// Top-level control flow moves as one unit, in source order with its neighbours.
function split(source, units, layout, flags = []) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "control-flow-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  const run = spawnSync(process.env.DEBUNDLE, [...flags, entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return { entry, out, run };
}

// Each case observes through the exported `seen`, so certified startup runs to
// the end of the module unless the reference world stops at `stop`.
for (const [kind, source, units, stop] of [
  [
    "an effectful `if` with its neighbours",
    'const seen = []; const a = 1; seen.push("before"); if (a) { seen.push("if"); } seen.push("after"); export { a, seen };',
    [0, 1, 2, 3, 4],
  ],
  [
    "an `if` whose hoisted `var` the entry imports back",
    "const seen = []; const base = 3; if (base) { var counter = base * 2; } seen.push(counter); export { counter, seen };",
    [0, 1, 2],
  ],
  [
    "a labeled block left by `break`",
    "const seen = []; let n = 0; done: { n++; if (n) break done; n = 9; } seen.push(n); export { n, seen };",
    [0, 1, 2],
  ],
  [
    "a `switch`",
    'const seen = []; const a = 2; switch (a) { case 2: seen.push("two"); } export { a, seen };',
    [0, 1, 2],
  ],
  [
    "a labeled loop",
    "const seen = []; const a = 2; out: for (let i = 0; i < 3; i++) { if (i == a) break out; seen.push(i); } export { a, seen };",
    [0, 1, 2],
  ],
  [
    "a `try`",
    'const seen = []; const a = 1; try { seen.push(a); } finally { seen.push("f"); } export { a, seen };',
    [0, 1, 2],
  ],
  // The reference run treats these loops and the block-scoped function as opaque code.
  [
    "loops",
    "const seen = []; const a = 1; while (false) {} for (const x of [a]) seen.push(x); export { a, seen };",
    [0, 1, 2, 3],
    "opaque code",
  ],
  [
    "a block declaring a block-scoped function",
    "const seen = []; const a = 1; { function f() { return a; } seen.push(f()); } export { a, seen };",
    [0, 1, 2],
    "opaque code",
  ],
]) {
  test(`move ${kind}`, () => {
    const { entry, out, run } = split(source, units, workerLeaf, stop ? ["--placement-only"] : []);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "worker.mjs"]);
    assert.equal(verdict.guarantee, "all-outcomes");
    if (stop) assert.equal(verdict.reference.reason, stop);
    else assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

test("the entry imports a `var` hoisted out of a moved `if`", () => {
  const { out, run } = split(
    "const base = 3; if (base) { var counter = base * 2; } export { counter };",
    [0, 1],
    workerLeaf
  );
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import \{counter\} from "\.\/worker\.mjs"/);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")).exports, { counter: 6 });
});

for (const [name, source, units, importOrder] of [
  [
    "an effectful `if` moved ahead of an earlier effect",
    'const a = 1; console.log("before"); if (a) { console.log("if"); } console.log("after"); export { a };',
    [2],
    ["entry.mjs"],
  ],
  [
    "a `switch` moved ahead of an earlier effect",
    'console.log("before"); switch (1) { case 1: console.log("switch"); } export const k = 1;',
    [1],
    [],
  ],
]) {
  test("refuse " + name, () => {
    const { out, run } = split(source, units, {
      target: "worker.mjs",
      importOrder: importOrder,
      imports: { "entry.mjs": ["worker.mjs"] },
    });
    assert.equal(run.status, 1, run.stdout + run.stderr);
    assert.ok(JSON.parse(run.stdout).refusal.scheduleFailure, JSON.parse(run.stdout).reason);
    assert.equal(existsSync(out), false);
  });
}
