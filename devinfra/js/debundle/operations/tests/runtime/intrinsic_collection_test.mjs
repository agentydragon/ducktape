// `new X()` without arguments for the unreplaced intrinsic collection constructors
// (WeakMap, Map, Set, WeakSet) moves ahead of earlier code under `ecmascript`,
// including in object data properties. An iterable can execute arbitrary code.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "intrinsic_collection");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, unit, expectedExit) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "intrinsic-collection-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(
    operations,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "early.mjs",
        units: [unit],
        importOrder: [],
        imports: { "entry.mjs": ["early.mjs"] },
      },
    ])
  );
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...flags, entry, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

const standard = ["--host-promise", "ecmascript"];

test("the fixture logs the prologue, then uses each collection", () => {
  assert.deepEqual(original, {
    output:
      "prologue\nreading Map.prototype.set\niterating\nreading Map.prototype.set\nreading Map.prototype.set\n" +
      "true 1 2 [ 3 ] true [object Map] true true 5 true null null 4\n",
    exports: {},
  });
});

for (const [unit, initializer] of [
  [1, "new WeakMap()"],
  [2, "new Map()"],
  [3, "new Set()"],
  [4, "new WeakSet()"],
  [7, "an object containing new Map()"],
]) {
  test(`${initializer} moves ahead of the prologue under ecmascript`, () => {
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
  ["an object containing new Map() without a promise on Map", [], 7],
  ["an object containing new Map(iterable) with an effectful iterator", standard, 8],
]) {
  test(`${what} stays`, () => {
    const { verdict } = run(flags, unit, 1);
    assert.match(verdict.reason, new RegExp(`unit ${unit} may throw ahead of units it follows in the source`));
  });
}
