import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

// The verdict's `reference`: where a run of the original stops in the
// reference world, and whether each accepted move's units run before it.
function split(files, units) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reference-stop-"));
  for (const [name, source] of Object.entries(files)) writeFileSync(path.join(root, name), source);
  const ops = path.join(root, "operations.json");
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const run = spawnSync(process.env.OPERATIONS, [path.join(root, "entry.mjs"), ops, path.join(root, "out")], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

const pushing = {
  "entry.mjs":
    "const early = { k: 1 }; const registry = []; registry.push(1); const late = { k: 2 };" +
    " export const result = [early, registry, late];",
};

test("a run that ends normally covers every move", () => {
  const verdict = split({ "entry.mjs": "const a = [1]; const b = { k: 2 }; export const result = [a, b];" }, [1]);
  assert.equal(verdict.reference.end, "normal");
  assert.deepEqual(
    verdict.guarantees.map((g) => g.coverage),
    ["covered"]
  );
});

test("a model stop: a move after it is not covered", () => {
  const verdict = split(pushing, [3]);
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, ordinal: verdict.reference.ordinal },
    { end: "stopped", cause: "model", ordinal: 2 }
  );
  assert.equal(verdict.guarantees[0].coverage, "after-stop");
});

test("a model stop: a move before it is covered", () => {
  const verdict = split(pushing, [0]);
  assert.equal(verdict.guarantees[0].coverage, "before-stop");
});

test("a host binding other than an intrinsic is declined", () => {
  const verdict = split(
    {
      "entry.mjs":
        'const early = { k: 1 }; console.log("x"); const late = { k: 2 }; export const result = [early, late];',
    },
    [2]
  );
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, ordinal: verdict.reference.ordinal },
    { end: "stopped", cause: "reference-world", ordinal: 1 }
  );
  assert.equal(verdict.guarantees[0].coverage, "after-stop");
});

test("an untouched dependency is a stand-in the reference world does not run", () => {
  const verdict = split(
    {
      "entry.mjs": 'import { x } from "./dep.mjs"; const late = { k: 1 }; export const result = [x, late];',
      "dep.mjs": "export const x = 1;",
    },
    [1]
  );
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, module: verdict.reference.module },
    { end: "stopped", cause: "reference-world", module: "dep.mjs" }
  );
  assert.equal(verdict.guarantees[0].coverage, "after-stop");
});
