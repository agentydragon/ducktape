import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

const fixture = "captures_replacement";

function exercise(api) {
  const initial = api.apply(10);
  const plusThree = api.replace(3);
  const first = api.apply(10);
  api.replace(-2);
  return [initial, first, api.apply(10), plusThree(10), api.original(10)];
}

test("replacement updates the live dispatcher but preserves earlier function values", async () => {
  const { entry, importOutput, verdict } = runSpec(fixture);
  assert.ok(verdict.moves.length > 0);
  for (const api of [await import(entry), await importOutput()]) {
    assert.deepEqual(exercise(api), [10, 13, 8, 13, 10]);
  }
});

test("moving the function binding without its writer would assign to an import", () => {
  const { verdict } = runSpec(fixture, { config: "separated.yaml", expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/i);
});
