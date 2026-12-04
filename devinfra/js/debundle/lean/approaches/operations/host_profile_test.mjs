import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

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

for (const [kind, unit, target] of [
  ["const", 1, "angle.mjs"],
  ["var", 3, "half.mjs"],
]) {
  test(`a ${kind} Math.PI read moves ahead of the prologue only under standard-globals`, () => {
    const operations = operationsFile(unit, target);
    // The read may throw where earlier code replaced the global `Math`, suppressing the prologue's output.
    const refused = run([], operations, 1);
    assert.match(refused.verdict.reason, new RegExp(`unit ${unit} may throw ahead of units it follows in the source`));
    assert.equal(refused.verdict.hostProfile, undefined);
    assert.equal(existsSync(refused.out), false);

    const { verdict, out } = run(["--host-profile", "standard-globals"], operations, 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", target].toSorted());
    assert.equal(verdict.hostProfile.name, "standard-globals");
    assert.deepEqual(verdict.hostProfile.stableIntrinsics, ["Math.PI@2"]);
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

test("standard-globals offers no Math.E read", () => {
  const { verdict } = run(["--host-profile", "standard-globals"], operationsFile(2, "e.mjs"), 1);
  assert.match(verdict.reason, /unit 2 may throw ahead of units it follows in the source/);
  assert.equal(verdict.hostProfile.name, "standard-globals");
});

test("an unknown host profile is refused", () => {
  const { verdict } = run(["--host-profile", "node"], operationsFile(1, "angle.mjs"), 1);
  assert.match(verdict.reason, /unsupported host profile `node`/);
});
