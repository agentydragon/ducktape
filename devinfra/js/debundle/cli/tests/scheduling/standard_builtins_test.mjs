// The `ecmascript` promise keeps standard built-in references stable through initialization.
import assert from "node:assert/strict";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

function split(source, bindings, { host, expectedExit = 0 } = {}) {
  return runSelectorSpec({
    source,
    owners: [{ name: "moved", bindings }],
    host,
    mode: "equivalence_only",
    expectedExit,
  });
}

function observe(entry) {
  const consumer = path.join(path.dirname(entry), "consumer.mjs");
  writeFileSync(consumer, 'import * as api from "./entry.mjs"; export const choice = [api.first, api.second];');
  return observeModule(consumer);
}

test("the standard built-ins promise permits a split across independent reads", () => {
  const source = "export const first = Object.hasOwn; export const second = Array.isArray;";
  const { entry, out, verdict } = split(source, ["second"], { host: { builtins: ["ecmascript"] } });
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.hostPromisesUsed, true);
  assert.deepEqual(observe(path.join(out, "entry.mjs")), observe(entry));
});

test("without the promise, independent built-in reads can have observable getters", () => {
  const source = "export const first = Object.hasOwn; export const second = Array.isArray;";
  const { out, verdict } = split(source, ["second"], { expectedExit: 1 });
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("an unknown call can invalidate the built-ins promise before the split", () => {
  const source = [
    "const held = Object.prototype;",
    "external();",
    "const first = held.isPrototypeOf;",
    "const second = held.propertyIsEnumerable;",
  ].join("\n");
  const { verdict } = runSelectorSpec({
    source,
    owners: [{ name: "moved", bindings: ["second"], imports: [{ chunk: "main" }] }],
    host: { builtins: ["ecmascript"] },
    mode: "equivalence_only",
    expectedExit: 1,
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("own properties of program objects need no host promise", () => {
  const source = "const held = { a: 1, b: 2 }; export const first = held.a; export const second = held.b;";
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [
      { name: "state", bindings: ["held"] },
      { name: "moved", bindings: ["second"], imports: ["state"] },
    ],
    mode: "equivalence_only",
  });
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(observe(path.join(out, "entry.mjs")), observe(entry));
});
