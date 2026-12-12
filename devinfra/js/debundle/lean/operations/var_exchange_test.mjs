import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "var_exchange");

function checkMove(entry, operations, out, expectedStatus, flags = []) {
  const run = spawnSync(
    process.env.OPERATIONS,
    [...flags, path.join(fixture, entry), path.join(fixture, operations), out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  assert.equal(run.status, expectedStatus, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

test("exchange a closed var initializer with var, let and const initializers", () => {
  const out = path.join(process.env.TEST_TMPDIR, "var-exchange");
  const verdict = checkMove("consumer.mjs", "operations.json", out, 0);
  assert.equal(verdict.status, "accepted");
  // The exchange has no ordered link; its all-outcomes proof carries the certificate.
  assert.equal(verdict.orderedLinkedReadback, undefined);
  assert.equal(verdict.agreement, "equal-runs");
  assert.equal(verdict.physicalSyntaxReadback.status, "verified");
  assert.deepEqual(verdict.modules.toSorted(), ["consumer.mjs", "right.mjs", "startup.mjs", "values.mjs"]);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, {
    output: "",
    exports: { order: "startup values consumer", total: 60 },
  });
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  assert.deepEqual(observeModule(path.join(out, "right.mjs")), { output: "", exports: { right: 12 } });
});

test("refuse an exchange that would read a var before its initializer", () => {
  const out = path.join(process.env.TEST_TMPDIR, "var-read-exchange");
  const verdict = checkMove("dependent.mjs", "dependent_operations.json", out, 1);
  assert.match(verdict.reason, /cannot exchange units 0 and 1/);
  assert.equal(existsSync(out), false);
  assert.deepEqual(observeModule(path.join(fixture, "dependent.mjs")), {
    output: "",
    exports: { result: [42, 42] },
  });
  assert.deepEqual(observeModule(path.join(fixture, "dependent_swapped.mjs")), {
    output: "",
    exports: { result: [42, null] },
  });
});
