import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const earlyLeaf = { target: "early.mjs", importOrder: [], imports: { "entry.mjs": ["early.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "fresh_symbol");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));
const standard = ["--host-promise", "ecmascript"];

function split(flags, units, expectedExit, layout, source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "fresh-symbol-"));
  const input = source === undefined ? entry : path.join(dir, "entry.mjs");
  if (source !== undefined) writeFileSync(input, source);
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...flags, input, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

test("the fixture has two fresh identities and a registered identity for the same description", () => {
  assert.deepEqual(original, {
    output: "true true true true\nbrand brand undefined brand\n1 2 3\n",
    exports: {},
  });
});

for (const [name, units] of [
  ["both declarations", [2, 3]],
  ["the second declaration alone", [3]],
]) {
  test(`${name} move ahead only when the global Symbol binding is promised`, () => {
    const refused = split([], units, 1, earlyLeaf);
    assert.match(refused.verdict.reason, /may throw ahead of units it follows in the source/);
    assert.equal(existsSync(refused.out), false);

    const { verdict, out } = split(standard, units, 0, earlyLeaf);
    assert.deepEqual(verdict.modules.toSorted(), ["early.mjs", "entry.mjs"]);
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.guarantees[0].coverage, "covered");
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

for (const [name, source, importOrder] of [
  [
    "a description converted by user code",
    'const state = {}; state.ready = true; export const key = Symbol({ toString() { return "brand"; } });',
    [],
  ],
  [
    "a local Symbol function",
    'function Symbol() { throw "local"; } console.log("before"); export const key = Symbol("brand");',
    ["entry.mjs"],
  ],
]) {
  test(`${name} stays under ecmascript`, () => {
    const { verdict, out } = split(
      standard,
      [2],
      1,
      { target: "early.mjs", importOrder: importOrder, imports: { "entry.mjs": ["early.mjs"] } },
      source
    );
    assert.match(verdict.reason, /unit 2 may throw ahead of units it follows in the source/);
    assert.equal(existsSync(out), false);
  });
}

test("a fresh symbol cannot run ahead of a read of its own binding", () => {
  const { verdict, out } = split(
    standard,
    [2],
    1,
    earlyLeaf,
    'const state = {}; state.key = key; const key = Symbol("brand"); export { key };'
  );
  assert.match(verdict.reason, /region of unit 2/);
  assert.equal(existsSync(out), false);
});
