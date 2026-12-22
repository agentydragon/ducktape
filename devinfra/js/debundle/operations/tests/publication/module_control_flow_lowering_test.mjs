import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "module_control_flow");

test("concretely run a module-level if, try and for without module-scoped vars", () => {
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "module-control-flow-")), "out");
  const run = spawnSync(
    process.env.OPERATIONS,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);

  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.modules.toSorted(), ["control.mjs", "entry.mjs"]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantees[0].coverage, "covered");

  const original = observeModule(path.join(fixture, "consumer.mjs"));
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(original, { output: "7\n", exports: {} });
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});
