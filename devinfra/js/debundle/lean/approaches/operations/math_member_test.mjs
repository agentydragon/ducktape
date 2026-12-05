// A `var` holding a method of the unreplaced global `Math` (`Math.min`) moves ahead
// of earlier code under `standard-globals`; its other reads and calls do not.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "math_member");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, unit, target, expectedExit) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "math-member-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target, units: [unit] }]));
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, [...flags, entry, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

const standard = ["--host-promise", "standard-globals"];

test("the fixture logs the prologue, then the Math reads", () => {
  assert.deepEqual(original, { output: "prologue\n1 true 2.718281828459045 2 undefined\n", exports: {} });
});

test("Math.min moves ahead of the prologue under standard-globals", () => {
  const { verdict, out } = run(standard, 1, "min.mjs", 0);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "min.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("Math.min stays without a premise on the global Math", () => {
  const { verdict } = run([], 1, "min.mjs", 1);
  assert.match(verdict.reason, /unit 1 may throw ahead of units it follows in the source/);
});

for (const [unit, what] of [
  [2, "a Number constant the model does not define (Math.E)"],
  [3, "a call (Math.max(1, 2))"],
  [4, "a key that is not a Math method (Math.tau)"],
]) {
  test(`${what} stays under standard-globals`, () => {
    const { verdict } = run(standard, unit, "other.mjs", 1);
    assert.match(verdict.reason, new RegExp(`unit ${unit} may throw ahead of units it follows in the source`));
  });
}
