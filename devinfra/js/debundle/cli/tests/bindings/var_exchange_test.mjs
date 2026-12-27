import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/var_exchange");

test("exchange a closed var initializer across var, let and const initializers", () => {
  const source = `
    var order = "startup";
    var left = 6 * 7;
    let middle = 2 + 3;
    const bonus = 1;
    var right = 3 * 4;
    order += " values";
    export { order, left, middle, bonus, right };
    export const total = left + middle + bonus + right;
  `;
  const staged = stageSelectorSpec(source, [{ id: "right", members: ["right"] }]);
  const verdict = certifyStartup(staged.args);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(verdict.certificateStartup, { end: "normal", world: "reference", candidateCertifiedNormal: true });
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/right.mjs"]);
  const original = observeModule(staged.entry);
  assert.deepEqual(original, {
    output: "",
    exports: { order: "startup values", left: 42, middle: 5, bonus: 1, right: 12, total: 60 },
  });
  assert.deepEqual(observeModule(path.join(staged.out, "entry.mjs")), original);
  assert.deepEqual(observeModule(path.join(staged.out, "main", "right.mjs")), { output: "", exports: { right: 12 } });
});

test("refuse an exchange that would read a var before its initializer", () => {
  const staged = stageExistingSelectorSpec(path.join(fixture, "dependent.mjs"), [
    { id: "snapshot", members: ["snapshot"], imports: ["main"] },
  ]);
  const verdict = strictRefusal(staged.args);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(staged.out), false);
  assert.deepEqual(observeModule(path.join(fixture, "dependent.mjs")), {
    output: "",
    exports: { result: [42, 42] },
  });
  assert.deepEqual(observeModule(path.join(fixture, "dependent_swapped.mjs")), {
    output: "",
    exports: { result: [42, null] },
  });
});
