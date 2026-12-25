import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const read = (name) => readFileSync(new URL(`../../${name}`, import.meta.url), "utf8");

test("lean_debundle publishes the requested split with a normal deployment witness", async () => {
  const deployment = JSON.parse(read("fixtures/strict_action/deployment.json"));
  const verdict = JSON.parse(read("strict_split.json"));
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.deployment, deployment);
  assert.equal(verdict.reference.world, "deployment");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.world, "deployment");
  assert.equal(verdict.certificateStartup.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(
    verdict.moves.map(({ owner, target, units }) => ({ owner, target, units })),
    [{ owner: "math/offset", target: "main/math/offset.mjs", units: [0] }]
  );

  assert.match(read("strict_split/entry.mjs"), /import .*from ["']\.\/main\/math\/offset\.mjs["']/);
  Object.defineProperty(globalThis, "navigator", { value: deployment.navigator, configurable: true });
  const input = await import("../../fixtures/strict_action/entry.mjs");
  const emitted = await import("../../strict_split/entry.mjs");
  assert.deepEqual(Object.keys(emitted), Object.keys(input));
  assert.equal(input.adjust(25), 42);
  for (const value of [-17, 0, 25]) assert.equal(emitted.adjust(value), input.adjust(value));
});

test("equivalence publishes without a deployment and preserves a startup throw", async () => {
  const verdict = JSON.parse(read("equivalent_split.json"));
  assert.equal(verdict.mode, "equivalence-only");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.agreement, "all-budget-runs");
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.match(read("equivalent_split/entry.mjs"), /main\/math\/offset\.mjs/);
  Object.defineProperty(globalThis, "navigator", { value: { userAgent: "other" }, configurable: true });
  await assert.rejects(import("../../fixtures/strict_action/entry.mjs?throws"), (value) => value === 1);
  await assert.rejects(import("../../equivalent_split/entry.mjs"), (value) => value === 1);
});
