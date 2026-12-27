import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { stageSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "fresh_symbol");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));
const standard = { builtins: ["ecmascript"] };

function split(host, source, imports, expectedExit) {
  const staged = stageSelectorSpec(source, [{ id: "early", members: ["key"], imports }], {
    flags: ["--placement-only"],
    host,
  });
  return { verdict: debundle(staged.args, expectedExit), out: staged.out };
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
    const { verdict, out } = split(standard, source, importOrder.length ? ["main"] : [], 1);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
    assert.equal(existsSync(out), false);
  });
}

test("a fresh symbol cannot run ahead of a read of its own binding", () => {
  const { verdict, out } = split(
    standard,
    'const state = {}; state.key = key; const key = Symbol("brand"); export { key };',
    [],
    1
  );
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});
