import assert from "node:assert/strict";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { certifyMove, strictRefusal } from "./check_move.mjs";

function stage(source, units) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "block-"));
  const entry = path.join(dir, "entry.mjs");
  const recipe = path.join(dir, "move.json");
  writeFileSync(entry, source);
  writeFileSync(recipe, JSON.stringify([{ source: "entry.mjs", target: "state.mjs", units }]));
  return [entry, recipe, path.join(dir, "out")];
}

function check(source, units, expected) {
  const [entry, recipe, out] = stage(source, units);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: expected });
  certifyMove(entry, recipe, out);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
}

test("move a block with its array before the next write", () => {
  check('const trace = []; { trace.push("block", 2); } trace.push("after"); export { trace };', [0, 1], {
    trace: ["block", 2, "after"],
  });
});

test("a block updates its local and reads the moved binding again outside", () => {
  check(
    `const tag = 7;
    const trace = [tag];
    { let tag = 1; tag++; trace.push(tag); }
    trace.push(tag);
    export { trace };`,
    [0],
    { trace: [7, 2, 7] }
  );
});

test("a premature read sees the uninitialized local, not the moved binding", () => {
  const args = stage("const tag = 7; { tag; let tag = 1; } export { tag };", [0]);
  assert.deepEqual(observeModule(args[0]), { output: "", error: "ReferenceError" });
  const verdict = strictRefusal(args);
  assert.equal(verdict.reference.end, "threw");
  assert.match(verdict.reason, /reference startup threw/);
});

test("refuse to move a block past an earlier write to the same array", () => {
  const before = 'trace.push("before");';
  const block = '{ trace.push("block"); }';
  const args = stage("const trace = [];" + before + block + "export { trace };", [0, 2]);
  const verdict = strictRefusal(args);
  assert.equal(verdict.refusal.operation, 1);
  assert.match(verdict.refusal.reason, /cannot exchange units 1 and 2/);
  assert.deepEqual(observeModule(args[0]).exports, { trace: ["before", "block"] });
  writeFileSync(args[0], "const trace = [];" + block + before + "export { trace };");
  assert.deepEqual(observeModule(args[0]).exports, { trace: ["block", "before"] });
});

for (const block of ["{ var x = 1; }", "{ function f() {} f(); }"]) {
  test("retain unsupported block: " + block, () => {
    const verdict = strictRefusal(stage("const tag = 7; " + block + " export { tag };", [0]));
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, "opaque code");
  });
}
