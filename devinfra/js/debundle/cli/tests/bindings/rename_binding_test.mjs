import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { certifyStartup, runDebundle, strictRefusal } from "../../check_move.mjs";
import { stageSelectorSpec } from "./spec_helpers.mjs";

test("a moved binding rename reaches nested closures and keeps its public exports", async () => {
  const staged = stageSelectorSpec(
    "const seed = 7; function make() { return function read() { return seed; }; } " +
      "export const read = make(); export { make as makeReader };",
    [{ id: "value", members: [{ name: "seed", readableName: "initial" }] }],
    { flags: ["--renames=on"] }
  );
  const trialArgs = staged.args.slice(0, -1);
  trialArgs.splice(trialArgs.indexOf("--spec-config"), 0, "--trial-only");
  const trial = runDebundle(["--equivalence-only", ...trialArgs]);
  assert.equal(trial.status, 0, trial.stdout + trial.stderr);
  const layout = JSON.parse(trial.stdout);
  assert.equal(layout.status, "provisional");
  assert.equal(layout.comparisonBasis, "input_with_output_spellings");
  assert.equal(layout.guarantee, undefined);

  const verdict = certifyStartup(staged.args);
  assert.deepEqual(
    verdict.renames.map(({ binding, to }) => [binding, to]),
    [["seed", "initial"]]
  );
  const api = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  assert.equal(api.read(), 7);
  assert.match(api.read.toString(), /return initial/);
  assert.equal(api.makeReader.name, "make");
});

test("a renamed class keeps self references and shadowed method bindings", async () => {
  const staged = stageSelectorSpec(
    "class B { static of(v) { return new B(v); } constructor(v) { this.v = v; } " +
      "same(B) { return B; } local({ values: [, ...B] = [] }) { return { B }; } " +
      "fallback({ values: [item = B] }) { return item; } next() { return B.of(this.v + 1); } } " +
      "export { B as PublicBox };",
    [{ id: "types", members: [{ name: "B", readableName: "Box" }] }],
    { flags: ["--renames=on"] }
  );
  certifyStartup(staged.args);
  const { PublicBox } = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  assert.equal(PublicBox.name, "Box");
  assert.deepEqual([PublicBox.of(1).next().v, PublicBox.of(1).same(7)], [2, 7]);
  assert.deepEqual(PublicBox.of(1).local({ values: [0, 7] }), { B: [7] });
  assert.equal(PublicBox.of(1).fallback({ values: [] }), PublicBox);
});

test("anonymous class names follow readable names without changing export keys", async () => {
  const staged = stageSelectorSpec(
    "const Item = class {}; const Other = class Fixed {}; export { Item as default, Other };",
    [
      {
        id: "types",
        members: [
          { name: "Item", readableName: "Box" },
          { name: "Other", readableName: "Alias" },
        ],
      },
    ],
    { flags: ["--renames=on"] }
  );
  certifyStartup(staged.args);
  const api = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  assert.deepEqual(Object.keys(api), ["Other", "default"]);
  assert.deepEqual([api.default.name, api.Other.name], ["Box", "Fixed"]);
});

for (const observedName of ["handler", "printed", "neither"]) {
  test(`startup checks the renamed function name when the source compares ${observedName}`, async () => {
    const source =
      `function handler() { return 7; } if (handler.name === "${observedName}") throw "observed"; ` +
      "export { handler as run };";
    const staged = stageSelectorSpec(
      source,
      [{ id: "callback", members: [{ name: "handler", readableName: "printed" }] }],
      { flags: ["--renames=on"] }
    );
    if (observedName === "printed") {
      const refused = strictRefusal(staged.args);
      assert.equal(refused.reference.end, "threw");
      assert.equal(refused.guarantee, "all_outcomes");
      assert.equal(refused.comparisonBasis, "input_with_output_spellings");
      assert.equal(refused.certificateStartup, undefined);
      assert.equal(existsSync(staged.out), false);

      const preview = runDebundle(["--placement-only", ...staged.args]);
      assert.equal(preview.status, 0, preview.stdout + preview.stderr);
      const verdict = JSON.parse(preview.stdout);
      assert.equal(verdict.reference.end, "threw");
      assert.equal(verdict.comparisonBasis, refused.comparisonBasis);
      const events = preview.stderr.trim().split("\n").map(JSON.parse);
      assert.equal(events.find((event) => event.kind === "proof").claims.comparisonBasis, verdict.comparisonBasis);
    } else {
      if (observedName === "handler") {
        await assert.rejects(import(pathToFileURL(staged.entry)), (reason) => reason === "observed");
      }
      const certified = certifyStartup(staged.args);
      assert.equal(certified.comparisonBasis, "input_with_output_spellings");
      assert.equal(certified.reference.end, "normal");
      assert.equal(certified.certificateStartup.candidateCertifiedNormal, true);
      const { run } = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
      assert.deepEqual([run.name, run()], ["printed", 7]);
    }
  });
}

test("destructuring assignment keeps inferred function names and refuses an unsafe rename", async () => {
  const source = "let task; function init(opts) { ({ run: task = () => 7 } = opts); } export { task, init };";
  const modules = [{ id: "worker", members: ["task", "init"] }];
  const staged = stageSelectorSpec(source, modules, { flags: ["--renames=on"] });
  const unchanged = certifyStartup(staged.args);
  assert.equal(unchanged.renameMembers, true);
  assert.equal(unchanged.comparisonBasis, "original_binding_spellings");
  assert.equal(unchanged.warnings?.some((w) => w.kind === "renamed_bindings") ?? false, false);
  const api = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  api.init({});
  assert.deepEqual([api.task.name, api.task()], ["task", 7]);
  const unsafe = stageSelectorSpec(
    source,
    [{ id: "worker", members: ["init", { name: "task", readableName: "job" }] }],
    { flags: ["--renames=on"] }
  );
  const refused = strictRefusal(unsafe.args);
  assert.match(refused.reason, /function body assigns.*task/);
  assert.equal(existsSync(unsafe.out), false);
});

test("renaming a moved initializer preserves its inferred arrow name", async () => {
  const source = "const answer = 42; let task; function init() { task = () => answer; } export { task, init };";
  const staged = stageSelectorSpec(
    source,
    [{ id: "worker", members: [{ name: "answer", readableName: "result" }, "task", "init"] }],
    { flags: ["--renames=on"] }
  );
  const verdict = certifyStartup(staged.args);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(staged.out, "main", "worker.mjs"), "utf8"), /task = \(\) => result/);
  const original = await import(pathToFileURL(staged.entry));
  const emitted = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  original.init();
  emitted.init();
  assert.deepEqual([original.task.name, original.task()], ["task", 42]);
  assert.deepEqual([emitted.task.name, emitted.task()], ["task", 42]);
});

test("a renamed outer binding leaves a shadowing shorthand parameter intact", async () => {
  const staged = stageSelectorSpec(
    "const size = 7; function pack(size) { return { size }; } export { size, pack };",
    [{ id: "values", members: [{ name: "size", readableName: "limit" }] }],
    { flags: ["--renames=on"] }
  );
  certifyStartup(staged.args);
  assert.match(readFileSync(path.join(staged.out, "main", "values.mjs"), "utf8"), /const limit = 7/);
  const { size, pack } = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  assert.deepEqual([size, pack(11)], [7, { size: 11 }]);
});

for (const [label, source, members, to, reason] of [
  ["an invalid identifier", "const a = 1; export { a };", ["a"], "class", /valid binding name/],
  ["a module binding", "const a = 1; const b = 2; export { a, b };", ["a"], "b", /already names/],
  [
    "a name captured by an inner binding",
    "const a = 1; export function f() { const y = 2; return a + y; }",
    ["a", "f"],
    "y",
    /already names/,
  ],
  ["a shorthand property", "const a = 1; export const o = { a };", ["a", "o"], "b", /shorthand/],
  [
    "a binding assigned inside a function body",
    "let f; function init() { f = () => 1; } init(); export { f, init };",
    ["f", "init"],
    "g",
    /function body assigns/,
  ],
]) {
  test(`refuse renaming ${label} through a selector`, () => {
    const staged = stageSelectorSpec(
      source,
      [{ id: "worker", members: members.map((name) => (name === members[0] ? { name, readableName: to } : name)) }],
      { flags: ["--renames=on"] }
    );
    const refused = strictRefusal(staged.args);
    assert.match(refused.reason, reason);
    assert.equal(refused.comparisonBasis, undefined);
    assert.equal(existsSync(staged.out), false);
  });
}

test("a renamed writer keeps its live export updated when it throws", async () => {
  const source =
    "let flag = false; let spare = false; function commit() { flag = true; throw 'written'; } " +
    "export { flag as selected, spare as backup, commit };";
  const staged = stageSelectorSpec(
    source,
    [{ id: "cells", members: [{ name: "flag", readableName: "changed" }, "spare", "commit"] }],
    { flags: ["--renames=on"] }
  );
  certifyStartup(staged.args);
  assert.match(readFileSync(path.join(staged.out, "main", "cells.mjs"), "utf8"), /changed = true/);
  const { selected, backup, commit } = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  assert.equal(selected, false);
  assert.equal(backup, false);
  assert.throws(
    () => commit(),
    (error) => error === "written"
  );
});
