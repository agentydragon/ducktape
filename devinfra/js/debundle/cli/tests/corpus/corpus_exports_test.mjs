import assert from "node:assert/strict";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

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

test("an exported writer's mutation survives its throw in the fixed split", async () => {
  const { entry, out, verdict } = runSpec("exports_live_throw");
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  const counter = verdict.modules.find((name) => name.endsWith("/counter.mjs"));
  assert.ok(counter, JSON.stringify(verdict.modules));
  const missing = runSpec("exports_live_throw", { config: "missing_imports.yaml", expected: 1 });
  assert.match(missing.verdict.reason, /authored import order/);

  async function observe(file) {
    const api = await import(pathToFileURL(file).href);
    const { read, write, writeThenThrow } = api;
    const state = () => {
      assert.strictEqual(api.read, read);
      return [read(), api.count, api.alias, api.snapshot];
    };
    const trace = [state()];
    assert.equal(write(2), 2);
    trace.push(state());
    for (const value of [5, 9]) {
      assert.throws(
        () => writeThenThrow(value),
        (error) => error === 7
      );
      trace.push(state());
    }
    return trace;
  }

  const original = await observe(entry);
  assert.deepEqual(original, [
    [0, 0, 0, 0],
    [2, 2, 2, 0],
    [5, 5, 5, 0],
    [9, 9, 9, 0],
  ]);
  assert.deepEqual(await observe(path.join(out, "entry.mjs")), original);
});
