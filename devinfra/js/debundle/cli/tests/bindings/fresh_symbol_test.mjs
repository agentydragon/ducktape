import assert from "node:assert/strict";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { debundle, standardBuiltins } from "../../check_move.mjs";

const earlyLeaf = { target: "early.mjs", importOrder: [], imports: { "entry.mjs": ["early.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "fresh_symbol");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));
const standard = standardBuiltins;

function split(flags, units, expectedExit, layout, source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "fresh-symbol-"));
  const input = source === undefined ? entry : path.join(dir, "entry.mjs");
  if (source !== undefined) writeFileSync(input, source);
  const operations = path.join(dir, "operations.json");
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  const out = path.join(dir, "out");
  const verdict = debundle(["--placement-only", ...flags, input, operations, out], expectedExit);
  return { verdict, out };
}

test("the fixture has two fresh identities and a registered identity for the same description", () => {
  assert.deepEqual(original, {
    output: "true true true true\nbrand brand undefined brand\n1 2 3\n",
    exports: {},
  });
});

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
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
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
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});
