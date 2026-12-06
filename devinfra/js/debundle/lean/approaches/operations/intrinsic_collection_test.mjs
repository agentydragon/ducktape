// `new X()` without arguments for the unreplaced intrinsic collection constructors
// (WeakMap, Map, Set, WeakSet) moves ahead of earlier code under `standard-globals`.
// Arguments, other constructors and a missing promise keep the unit in place.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "intrinsic_collection");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, unit, expectedExit) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "intrinsic-collection-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "early.mjs", units: [unit] }]));
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, [...flags, entry, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

const standard = ["--host-promise", "standard-globals"];

test("the fixture logs the prologue, then uses each collection", () => {
  assert.deepEqual(original, {
    output: "prologue\ntrue 1 2 [ 3 ] true [object Map] true true\n",
    exports: {},
  });
});

for (const [unit, name] of [
  [1, "WeakMap"],
  [2, "Map"],
  [3, "Set"],
  [4, "WeakSet"],
]) {
  test(`new ${name}() moves ahead of the prologue under standard-globals`, () => {
    const { verdict, out } = run(standard, unit, 0);
    assert.deepEqual(verdict.modules.toSorted(), ["early.mjs", "entry.mjs"]);
    for (const file of ["consumer.mjs", "setup.mjs"]) {
      copyFileSync(path.join(fixture, file), path.join(out, file));
    }
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

for (const [what, flags, unit] of [
  ["new WeakMap() without a promise on the global WeakMap", [], 1],
  ["new WeakMap([]), which iterates its argument", standard, 5],
  ["new Foo() for a global that is not an intrinsic", standard, 6],
]) {
  test(`${what} stays`, () => {
    const { verdict } = run(flags, unit, 1);
    assert.match(verdict.reason, new RegExp(`unit ${unit} may throw ahead of units it follows in the source`));
  });
}
