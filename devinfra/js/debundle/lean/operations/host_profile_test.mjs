import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "host_profile");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, operations, expectedExit) {
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-")), "out");
  const result = spawnSync(process.env.OPERATIONS, [...flags, entry, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

function operationsFile(unit, target) {
  const file = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-ops-")), "operations.json");
  writeFileSync(file, JSON.stringify([{ source: "entry.mjs", target, units: [unit] }]));
  return file;
}

test("the fixture logs the prologue and reads Math.PI and Math.E", () => {
  assert.deepEqual(original, {
    output: "prologue\n0.2617993877991494 true 1.3591409142295225 1.5707963267948966\n",
    exports: {},
  });
});

const bundle = [
  { id: "standard-globals", impliedBy: null },
  { id: "unreplaced-Math", impliedBy: "standard-globals" },
  { id: "unreplaced-Symbol", impliedBy: "standard-globals" },
  { id: "unreplaced-Map", impliedBy: "standard-globals" },
  { id: "unreplaced-Set", impliedBy: "standard-globals" },
  { id: "unreplaced-WeakMap", impliedBy: "standard-globals" },
  { id: "unreplaced-WeakSet", impliedBy: "standard-globals" },
];

/** `hostPromises` without the promise texts. */
function promises(verdict) {
  return verdict.hostPromises?.map(({ id, impliedBy }) => ({ id, impliedBy }));
}

for (const [kind, unit, target] of [
  ["const", 1, "angle.mjs"],
  ["var", 3, "half.mjs"],
]) {
  for (const [how, flags, expected] of [
    ["the standard-globals promise", ["--host-promise", "standard-globals"], bundle],
  ]) {
    test(`a ${kind} Math.PI read moves ahead of the prologue only under ${how}`, () => {
      const operations = operationsFile(unit, target);
      // The read may throw where earlier code replaced the global `Math`, suppressing the prologue's output.
      const refused = run([], operations, 1);
      assert.match(
        refused.verdict.reason,
        new RegExp(`unit ${unit} may throw ahead of units it follows in the source`)
      );
      assert.equal(refused.verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
      assert.equal(refused.verdict.refusal.scheduleFailure.pivotUnit, unit);
      assert.equal(refused.verdict.hostPromises, undefined);
      assert.equal(existsSync(refused.out), false);

      const { verdict, out } = run(flags, operations, 0);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", target].toSorted());
      assert.deepEqual(promises(verdict), expected);
      copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
      assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
    });
  }
}

test("standard-globals offers no Math.E read", () => {
  const { verdict } = run(["--host-promise", "standard-globals"], operationsFile(2, "e.mjs"), 1);
  assert.match(verdict.reason, /unit 2 may throw ahead of units it follows in the source/);
  assert.deepEqual(promises(verdict), bundle);
});

for (const [name, flags, reason] of [
  ["an unknown host promise", ["--host-promise", "Math.E"], /unknown host promise `Math.E`/],
  [
    "a promise given twice",
    ["--host-promise", "standard-globals", "--host-promise", "standard-globals"],
    /host promise `standard-globals` is given twice \(already given\)/,
  ],
  // A fact `standard-globals` implies is not a promise of its own.
  ["an implied fact", ["--host-promise", "unreplaced-Math"], /unknown host promise `unreplaced-Math`/],
]) {
  test(`${name} is refused`, () => {
    const { verdict } = run(flags, operationsFile(1, "angle.mjs"), 1);
    assert.match(verdict.reason, reason);
  });
}
