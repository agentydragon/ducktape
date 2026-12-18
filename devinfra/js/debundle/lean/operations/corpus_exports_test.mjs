import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

for (const [file, after] of [
  ["entry.mjs", 0],
  ["live.mjs", 1],
]) {
  test(`a call distinguishes a default expression from a live export in ${file}`, async () => {
    const { entry, importOutput } = runSpec("exports_defaults", { entry: file, flags: ["--renames=off"] });
    for (const api of [await import(entry), await importOutput()]) {
      assert.equal(api.default, 0);
      assert.equal(api.advance(), 1);
      assert.equal(api.current, 1);
      assert.equal(api.default, after);
    }
  });
}

test("moving just the counter would make advance write to a read-only import", () => {
  const { verdict } = runSpec("exports_defaults", { config: "state_only.yaml", flags: ["--renames=off"], expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/);
});

test("refuse a split that initializes the counter before the default snapshot", async () => {
  const { entry, verdict } = runSpec("exports_defaults", { entry: "early.mjs", flags: ["--renames=off"], expected: 1 });
  const api = await import(entry);
  assert.equal(api.default, undefined);
  assert.equal(api.current, 0);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});
