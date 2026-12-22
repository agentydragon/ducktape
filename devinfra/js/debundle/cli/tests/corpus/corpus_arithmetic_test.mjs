import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

const fixture = "arithmetic_order";
const flags = ["--renames=off"];

for (const [config, feature] of [
  ["config.yaml", "a fee and its base"],
  ["cross.yaml", "independent multiplication ahead of the fee calculation"],
  ["independent.yaml", "the calculation, balance, snapshot and posted assignment ahead of area"],
  ["together.yaml", "the balance, snapshot and assignment together"],
]) {
  test(`extract ${feature}`, async () => {
    const { entry, importOutput } = runSpec(fixture, { config, flags });
    const original = { ...(await import(entry)) };
    assert.deepEqual(original, { base: 3, fee: 5, area: 42, balance: 15, before: 10, posted: 15, after: 15 });
    assert.deepEqual({ ...(await importOutput()) }, original);
    await importOutput("main/values.mjs");
  });
}

test("move a mutable binding and its snapshot across independent multiplication", async () => {
  const { entry, importOutput } = runSpec(fixture, { entry: "snapshot.mjs", config: "snapshot.yaml", flags });
  const original = { ...(await import(entry)) };
  assert.deepEqual(original, { area: 42, balance: 10, before: 10 });
  assert.deepEqual({ ...(await importOutput()) }, original);
  await importOutput("main/values.mjs");
});

for (const [config, effect] of [
  ["early.yaml", "the fee would read base before initialization"],
  ["advance.yaml", "the snapshot would see 15 instead of 10"],
]) {
  test(`refuse a split where ${effect}`, () => {
    const { verdict } = runSpec(fixture, { config, flags, expected: 1 });
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}

test("leaving the assignment behind would write to an imported balance", () => {
  const { verdict } = runSpec(fixture, { config: "split.yaml", flags, expected: 1 });
  assert.match(verdict.reason, /assignment to imported binding/);
});

for (const [name, expected] of [
  ["negative_zero", [-0, 11]],
  ["string_assignment", [42, "11"]],
  ["nan_argument", [13, NaN]],
  ["string_argument", [13, "88"]],
]) {
  test(`initialize ${name} before an independent marker`, async () => {
    const { entry, importOutput } = runSpec("arithmetic_primitives", { entry: name + ".mjs", flags });
    for (const { marker, moved } of [await import(entry), await importOutput()]) {
      assert.deepEqual([marker, moved], expected);
    }
    const values = await importOutput("main/values.mjs");
    assert.deepEqual(values.moved, expected[1]);
  });
}

for (const [name, effect] of [
  ["snapshot", "the marker would see the concatenation instead of the original string"],
  ["early_argument", "the argument would read an uninitialized marker"],
  ["early_negation", "negation would read an uninitialized marker"],
  ["early_capture", "the return expression would read an uninitialized marker"],
]) {
  test(`refuse a split where ${effect}`, () => {
    const { verdict } = runSpec("arithmetic_primitives", {
      entry: name + ".mjs",
      config: name === "snapshot" ? "config.yaml" : "backedge.yaml",
      flags,
      expected: 1,
    });
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}
