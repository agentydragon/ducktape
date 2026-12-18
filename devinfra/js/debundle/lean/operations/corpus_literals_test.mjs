import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

const fixture = "literals_order";

test("extract a leading literal statement without changing the entry", async () => {
  const { entry, importOutput } = runSpec(fixture, { entry: "first.mjs", ecmascript: true });
  await importOutput("main/marker.mjs");
  assert.deepEqual({ ...(await importOutput()) }, { ...(await import(entry)) });
});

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
