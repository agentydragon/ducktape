import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { previewAfterRefusal, stageMove, strictRefusal } from "./check_move.mjs";
import { certify, certifyWindow } from "./exchange_checks.mjs";

// Top-level statements that are neither declarations nor expression statements
// stay in place while a neighbouring unit moves.
for (const [kind, statement, mode, expected = { output: "", exports: { a: 2 } }] of [
  [
    "`switch`",
    'switch (a) { case 2: console.log("two", a); break; default: console.log("other"); }',
    "window",
    { output: "two 2\n", exports: { a: 2 } },
  ],
  [
    "labeled block",
    'done: { if (a > 1) break done; console.log("unreached"); } console.log("after");',
    "window",
    { output: "after\n", exports: { a: 2 } },
  ],
  ["labeled loop", "outer: for (let i = 0; ; i++) { for (;;) { if (i < a) continue outer; break outer; } }"],
  // Lexical case declarations do not lower concretely; the switch runs as a world request.
  [
    "`switch` with a lexical case declaration",
    "switch (a) { case 2: let q = a + 1; console.log(q); }",
    "opaque code",
    { output: "3\n", exports: { a: 2 } },
  ],
  ["empty and `debugger` statements", "; debugger;"],
]) {
  test(`move a constant past a retained ${kind}`, () => {
    const { entry, operation, out } = stageMove(`const a = 2; ${statement} export { a };`, [0]);
    const verdict =
      mode === "window"
        ? certifyWindow(entry, operation, out)
        : mode
          ? previewAfterRefusal([entry, operation, out], { level: "all-outcomes", reason: mode })
          : certify(entry, operation, out);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    const original = observeModule(entry);
    assert.deepEqual(original, expected);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  });
}

// The Node realm supplies TypeError and the ECMAScript promise resolves String.
test("retained throw: strict startup refuses the throw, both Node modules throw TypeError", () => {
  const { entry, operation, out } = stageMove("const a = 2; throw new TypeError(String(a)); export { a };", [0]);
  const flags = ["--host-promise", "ecmascript", "--reference-error-realm", "node"];
  const args = [...flags, entry, operation];
  const strict = strictRefusal([...args, out + "-strict"]);
  assert.equal(strict.referenceErrorRealm, "node");
  assert.ok(strict.hostPromises.some(({ id }) => id === "ecmascript"));
  assert.equal(strict.guarantee, "all-outcomes");
  assert.equal(strict.reference.end, "threw");
  assert.equal(strict.reference.position, 1);
  assert.equal(strict.reason, "reference startup threw at schedule position 1");

  // Only the existing placement preview emits a module for comparison in Node.
  const preview = JSON.parse(execFileSync(process.env.OPERATIONS, ["--placement-only", ...args, out]));
  assert.equal(preview.status, "accepted");
  assert.equal(preview.mode, "placement-only");
  assert.equal(preview.certificateStartup, undefined);
  assert.equal(preview.guarantee, strict.guarantee);
  assert.deepEqual(preview.guarantees, strict.guarantees);
  assert.deepEqual(preview.reference, strict.reference);
  assert.equal(preview.referenceErrorRealm, "node");
  assert.ok(preview.hostPromises.some(({ id }) => id === "ecmascript"));
  assert.deepEqual(preview.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", error: "TypeError" });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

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
    const { entry, operation, out } = stageMove(source, units);
    const verdict = strictRefusal([entry, operation, out]);
    assert.match(verdict.reason, reason);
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
  const verdict = strictRefusal([entry, ops, out]);
  assert.match(verdict.reason, /provider\.js: [^\n]*direct `eval`/);
});
