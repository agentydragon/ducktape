import assert from "node:assert/strict";
import { copyFileSync, existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyStartup, refuseStagedSchedule, strictRefusal } from "../../check_move.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "var_binding");

test("var cells start as undefined, bare var preserves a prior write, and the imports stay live", () => {
  const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), [
    {
      id: "state",
      members: ["initial", "saved", "value", "alias", "bump"],
      sourceMatches: [{ match: "saved = 7;", claimStatement: true }],
    },
  ]);
  const verdict = certifyStartup(staged.args);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/state.mjs"]);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "undefined undefined\n7 true [ 7 ]\n8 true [ 7, 8 ]\n", exports: {} });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(staged.out, "consumer.mjs")), original);
});

function stage(source, members, sourceMatches = []) {
  return stageSelectorSpec(source, [{ id: "value", members, sourceMatches }]);
}

test("refuse to initialize a var before its early read", () => {
  const read = "console.log(value);";
  const init = "var value = 1;";
  const staged = stage(read + init + "export { value };", ["value"]);
  const verdict = refuseStagedSchedule(staged.args);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  const entry = staged.entry;
  assert.deepEqual(observeModule(entry), { output: "undefined\n", exports: { value: 1 } });
  writeFileSync(entry, init + read + "export { value };");
  assert.deepEqual(observeModule(entry), { output: "1\n", exports: { value: 1 } });
});

test("a binding selector refuses ambiguous var redeclarations", () => {
  const staged = stage("var x = 1; var x = 2; export { x };", ["x"]);
  const verdict = strictRefusal(staged.args);
  assert.match(verdict.reason, /binding x has multiple source declarations/);
  assert.equal(existsSync(staged.out), false);
});

for (const [name, source, member, reason] of [
  [
    "writer stranded in the entry",
    "var value = 1; value++; export { value };",
    "value",
    /assignment to imported binding value/,
  ],
  [
    "source-relative initializer",
    "var value = [import.meta.url]; export { value };",
    "value",
    /unit 0 uses import\(\) or import\.meta and must stay/,
  ],
]) {
  test("refuse " + name, () => {
    const verdict = strictRefusal(stage(source, [member]).args);
    assert.equal(verdict.refusal?.operation, 1);
    assert.match(verdict.reason, reason);
  });
}

test("refuse a hidden lexical read during scope resolution", () => {
  const source = "var value = [function () { return eval('hidden') }]; const hidden = 1; export { value };";
  const verdict = strictRefusal(stage(source, ["value"]).args);
  assert.equal(verdict.refusal, undefined);
  assert.match(verdict.reason, /scope resolution does not support direct `eval`/);
});
