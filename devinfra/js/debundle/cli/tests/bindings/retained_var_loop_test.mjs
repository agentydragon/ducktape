import assert from "node:assert/strict";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "retained_var_loop");

for (const [name, selected, modules] of [
  [
    "a retained loop keeps its var cells while a constant it reads moves",
    [{ id: "letters", members: ["letters"] }],
    ["entry.mjs", "main/letters.mjs"],
  ],
  [
    "a loop moves with its var cells and their writer",
    [{ id: "loop", members: ["letters", "table", "register", "index", "letter", "advance"] }],
    ["entry.mjs", "main/loop.mjs"],
  ],
]) {
  test(name, () => {
    const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), selected);
    const verdict = certifyStartup(staged.args);
    assert.deepEqual(verdict.modules.toSorted(), modules);
    const original = observeModule(path.join(fixture, "consumer.mjs"));
    assert.deepEqual(original, { output: '3 c {"a":"A","b":"B","c":"C"}\n4\n', exports: {} });
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(staged.out, "consumer.mjs")), original);
  });
}

test("a loop redeclaring a var stays with that var while a constant it reads moves", () => {
  const staged = stageSelectorSpec("var i = 5; const n = 2; for (var i = 0; i < n; i++) {} export { i };", [
    { id: "worker", members: ["n"] },
  ]);
  certifyStartup(staged.args);
  assert.deepEqual(observeModule(path.join(staged.out, "entry.mjs")), observeModule(staged.entry));
});

for (const [name, source, module, reason] of [
  [
    "writer moved away from the loop's var",
    "for (var i = 0; i < 2; i++) {} i = 10; export { i };",
    { sourceMatches: [{ match: "i = 10;", claimStatement: true }], imports: ["main"] },
    /assignment to imported binding i/,
  ],
  [
    "loop moved away from a writer of its var",
    "const n = 2; for (var i = 0; i < n; i++) {} i = 10; export { i };",
    { members: ["n", "i"] },
    /assignment to imported binding i/,
  ],
  [
    "outer var moved away from the retained loop that writes it",
    "var total = 0; const n = 3; for (var i = 0; i < n; i++) { total += i; } export { total, i };",
    { members: ["total"] },
    /assignment to imported binding total/,
  ],
  [
    "reader of a retained loop's var moved into a module the entry imports",
    "const n = 3; var total = 0; for (var i = 0; i < n; i++) { total += i; } const read = () => total; export { read };",
    { members: ["read"], imports: ["main"] },
    /entry exports .*extra 1: "total"/,
  ],
]) {
  test("refuse " + name, () => {
    const staged = stageSelectorSpec(source, [{ id: "moved", ...module }]);
    const verdict = strictRefusal(staged.args);
    assert.equal(verdict.refusal.operation, 1);
    assert.match(verdict.reason, reason);
  });
}
