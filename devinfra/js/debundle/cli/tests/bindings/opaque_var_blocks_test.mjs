import assert from "node:assert/strict";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { previewAfterRefusal, strictRefusal } from "../../check_move.mjs";
import { stageExistingSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "opaque_var_blocks");
const entry = path.join(fixture, "entry.mjs");

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture observes vars declared in if, try and their writers", () => {
  assert.deepEqual(original, { output: "5 20 [1,2]\n6 60\n", exports: {} });
});

test("move an if with its writer and the constants that retained if and try blocks read", () => {
  const staged = stageExistingSelectorSpec(entry, [
    { id: "counter", members: ["offset", "counter", "bump"] },
    { id: "values", members: ["base", "flags"] },
  ]);
  const verdict = previewAfterRefusal(staged.args, {
    stop: "JSON",
  });
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/counter.mjs", "main/values.mjs"]);
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, reason: verdict.reference.reason },
    { end: "stopped", cause: "reference_world", reason: "unsupported host reference JSON" }
  );
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(staged.out, "consumer.mjs")), original);
});

test("refuse to move an if away from the writer of its var", () => {
  const staged = stageExistingSelectorSpec(entry, [{ id: "moved", members: ["offset", "counter"] }]);
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.refusal.operation, 1);
  assert.match(verdict.reason, /assignment to imported binding counter/);
});
