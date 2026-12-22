import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

const fixture = "literals_order";

for (const [source, expected] of [
  ["first.mjs", { size: 4 }],
  ["second.mjs", { size: 4 }],
  ["entry.mjs", { size: 4, label: "tile", saved: 4 }],
]) {
  test(`extract the discarded number in ${source} without changing public values`, async () => {
    const { entry, importOutput } = runSpec(fixture, { entry: source, ecmascript: true });
    await importOutput("main/marker.mjs");
    const original = { ...(await import(entry)) };
    assert.deepEqual(original, expected);
    assert.deepEqual({ ...(await importOutput()) }, original);
  });
}

for (const [config, feature, owners] of [
  ["independent.yaml", "an independent string constant", ["title"]],
  ["ordered.yaml", "a constant and its reader in dependency order", ["dimensions", "snapshot"]],
]) {
  test(`split off ${feature}`, async () => {
    const { entry, importOutput } = runSpec(fixture, { config, ecmascript: true });
    const original = { ...(await import(entry)) };
    assert.deepEqual(original, { size: 4, label: "tile", saved: 4 });
    assert.deepEqual({ ...(await importOutput()) }, original);
    for (const owner of owners) await importOutput(`main/${owner}.mjs`);
  });
}

test("moving just the reader would read size before initialization", () => {
  const { verdict } = runSpec(fixture, { config: "early.yaml", ecmascript: true, expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});
