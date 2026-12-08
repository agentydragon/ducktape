import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "host_profile");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, operations, expectedExit, source = entry) {
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-")), "out");
  const result = spawnSync(process.env.OPERATIONS, [...flags, source, operations, out], { encoding: "utf8" });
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
  { id: "ecmascript", impliedBy: null },
  { id: "unreplaced-Math", impliedBy: "ecmascript" },
  { id: "unreplaced-Symbol", impliedBy: "ecmascript" },
  { id: "Object.defineProperty", impliedBy: "ecmascript" },
  { id: "Object.defineProperties", impliedBy: "ecmascript" },
  { id: "native-math-min", impliedBy: "ecmascript" },
  { id: "unreplaced-Map", impliedBy: "ecmascript" },
  { id: "unreplaced-Set", impliedBy: "ecmascript" },
  { id: "unreplaced-WeakMap", impliedBy: "ecmascript" },
  { id: "unreplaced-WeakSet", impliedBy: "ecmascript" },
];

/** `hostPromises` without the promise texts. */
function promises(verdict) {
  return verdict.hostPromises?.map(({ id, impliedBy }) => ({ id, impliedBy }));
}

for (const [kind, unit, target] of [
  ["const", 1, "angle.mjs"],
  ["var", 3, "half.mjs"],
]) {
  for (const [how, flags, expected] of [["the ecmascript promise", ["--host-promise", "ecmascript"], bundle]]) {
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

      const { verdict, out } = run(["--placement-only", ...flags], operations, 0);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", target].toSorted());
      assert.deepEqual(promises(verdict), expected);
      copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
      assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
    });
  }
}

test("ecmascript offers no Math.E read", () => {
  const { verdict } = run(["--host-promise", "ecmascript"], operationsFile(2, "e.mjs"), 1);
  assert.match(verdict.reason, /unit 2 may throw ahead of units it follows in the source/);
  assert.deepEqual(promises(verdict), bundle);
});

for (const [name, flags, reason] of [
  ["an unknown host promise", ["--host-promise", "Math.E"], /unknown host promise `Math.E`/],
  [
    "a promise given twice",
    ["--host-promise", "ecmascript", "--host-promise", "ecmascript"],
    /host promise `ecmascript` is given twice \(already given\)/,
  ],
  // A fact `ecmascript` implies is not a promise of its own.
  ["an implied fact", ["--host-promise", "unreplaced-Math"], /unknown host promise `unreplaced-Math`/],
]) {
  test(`${name} is refused`, () => {
    const { verdict } = run(flags, operationsFile(1, "angle.mjs"), 1);
    assert.match(verdict.reason, reason);
  });
}

test("the inherited and global Array constructors dispatch identically", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "array-identity-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    "const marker = 1; export const result = [Array(2).length, [].constructor(2).length, [].constructor === Array];"
  );
  const { verdict, out } = run(["--host-promise", "ecmascript"], operationsFile(0, "marker.mjs"), 0, source);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.deepEqual(observeModule(source).exports.result, [2, 2, true]);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(source));
});
