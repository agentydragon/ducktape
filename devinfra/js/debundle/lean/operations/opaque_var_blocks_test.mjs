import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "opaque_var_blocks");
const entry = path.join(fixture, "entry.mjs");

function split(operations, expectedExit) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "opaque-var-blocks-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return { out, verdict: JSON.parse(run.stdout) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture observes vars declared in if, try and their writers", () => {
  assert.deepEqual(original, { output: "5 20 [1,2]\n6 60\n", exports: {} });
});

test("move an if with its writer and the constants that retained if and try blocks read", () => {
  const { out, verdict } = split(JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8")), 0);
  assert.deepEqual(verdict.modules.toSorted(), ["counter.mjs", "entry.mjs", "values.mjs"]);
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, reason: verdict.reference.reason },
    { end: "stopped", cause: "reference-world", reason: "opaque code" }
  );
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("refuse to move an if away from the writer of its var", () => {
  const { out, verdict } = split([{ source: "entry.mjs", target: "worker.mjs", units: [0, 1] }], 1);
  assert.match(verdict.reason, /assignment to imported binding counter/);
  assert.equal(existsSync(out), false);
});
