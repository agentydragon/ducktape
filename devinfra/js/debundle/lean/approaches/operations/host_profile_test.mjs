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

const profile = {
  profile: "standard-globals",
  premises: [
    { id: "unreplaced-Math", source: "profile:standard-globals" },
    { id: "unreplaced-Symbol", source: "profile:standard-globals" },
  ],
};
const flagged = { profile: null, premises: [{ id: "unreplaced-Math", source: "flag" }] };

/** `hostAssumptions` without the premise texts. */
function assumptions(verdict) {
  const host = verdict.hostAssumptions;
  return host && { profile: host.profile, premises: host.premises.map(({ id, source }) => ({ id, source })) };
}

for (const [kind, unit, target] of [
  ["const", 1, "angle.mjs"],
  ["var", 3, "half.mjs"],
]) {
  for (const [how, flags, expected] of [
    ["the standard-globals profile", ["--host-profile", "standard-globals"], profile],
    ["an explicit unreplaced-Math premise", ["--host-premise", "unreplaced-Math"], flagged],
  ]) {
    test(`a ${kind} Math.PI read moves ahead of the prologue only under ${how}`, () => {
      const operations = operationsFile(unit, target);
      // The read may throw where earlier code replaced the global `Math`, suppressing the prologue's output.
      const refused = run([], operations, 1);
      assert.match(
        refused.verdict.reason,
        new RegExp(`unit ${unit} may throw ahead of units it follows in the source`)
      );
      assert.equal(refused.verdict.hostAssumptions, undefined);
      assert.equal(existsSync(refused.out), false);

      const { verdict, out } = run(flags, operations, 0);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", target].toSorted());
      assert.deepEqual(assumptions(verdict), expected);
      copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
      assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
    });
  }
}

test("standard-globals offers no Math.E read", () => {
  const { verdict } = run(["--host-profile", "standard-globals"], operationsFile(2, "e.mjs"), 1);
  assert.match(verdict.reason, /unit 2 may throw ahead of units it follows in the source/);
  assert.deepEqual(assumptions(verdict), profile);
});

for (const [name, flags, reason] of [
  ["an unknown host profile", ["--host-profile", "node"], /unknown host profile `node`/],
  ["an unknown host premise", ["--host-premise", "Math.E"], /unknown host premise `Math.E`/],
  [
    "a second host profile",
    ["--host-profile", "standard-globals", "--host-profile", "standard-globals"],
    /--host-profile is given twice/,
  ],
  [
    "a premise the profile already has",
    ["--host-profile", "standard-globals", "--host-premise", "unreplaced-Math"],
    /host premise `unreplaced-Math` is given twice \(already from profile:standard-globals\)/,
  ],
  [
    "a premise given twice",
    ["--host-premise", "unreplaced-Math", "--host-premise", "unreplaced-Math"],
    /host premise `unreplaced-Math` is given twice \(already from flag\)/,
  ],
]) {
  test(`${name} is refused`, () => {
    const { verdict } = run(flags, operationsFile(1, "angle.mjs"), 1);
    assert.match(verdict.reason, reason);
  });
}
