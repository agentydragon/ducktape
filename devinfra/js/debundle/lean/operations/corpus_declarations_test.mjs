import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

const flags = ["--renames=off"];

for (const [file, snapshot] of [
  ["entry.mjs", undefined],
  ["lexical.mjs", 7],
]) {
  test(`moving both declarations preserves the early read in ${file}`, async () => {
    const { entry, importOutput } = runSpec("declarations_reads", { entry: file, flags });
    for (const api of [await import(entry), await importOutput()]) {
      assert.ok(Object.hasOwn(api, "snapshot"));
      assert.equal(api.snapshot, snapshot);
      assert.equal(api.current, 7);
      assert.equal(api.read(), 7);
    }
  });
}

test("moving only the var initializer would change the snapshot from undefined to 7", () => {
  const { verdict } = runSpec("declarations_reads", { config: "initialize.yaml", flags, expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("moving only the call would let the hoisted reader access current in its TDZ", () => {
  const { verdict } = runSpec("declarations_reads", {
    entry: "lexical.mjs",
    config: "capture.yaml",
    flags,
    expected: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});
