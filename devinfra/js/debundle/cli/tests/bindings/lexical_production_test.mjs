import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { runDebundle } from "../../check_move.mjs";
import { stageSelectorSpec } from "./spec_helpers.mjs";

async function split(source, members, imports, expected) {
  const staged = stageSelectorSpec(source, [{ id: "copies", members, imports }]);
  const run = runDebundle(staged.args);
  assert.equal(run.status, expected ? 0 : 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(staged.out), expected);
  if (!expected) {
    assert.equal(verdict.certificateStartup, undefined);
    assert.ok(verdict.refusal.scheduleFailure, run.stdout);
    return;
  }
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.match(readFileSync(path.join(staged.out, "main", "copies.mjs"), "utf8"), /right/);
  const original = await import(pathToFileURL(staged.entry));
  const emitted = await import(pathToFileURL(path.join(staged.out, "entry.mjs")));
  assert.deepEqual({ ...emitted }, { ...original });
}

const copiesLeaf = [];

await split(
  "const seed = 42; const left = seed; const right = seed; export { left, right };",
  ["seed", "right"],
  copiesLeaf,
  true
);
// Moving both the seed and right initializer keeps the independent left copy in the entry.
await split(
  "const seed = 7; let copy = seed; const left = copy; const marker = true; const right = copy; export { left, right, marker };",
  ["seed", "copy", "right"],
  copiesLeaf,
  true
);
await split(
  "const seed = 42; const left = seed; const right = left; export { left, right };",
  ["seed", "right"],
  ["main"],
  false
);

// A proved numeric conversion can move across an independent copy, but
// reading the crossed declaration itself would hit its temporal dead zone.
await split(
  "const seed = 42; const left = seed; const right = +seed; export { left, right };",
  ["seed", "right"],
  copiesLeaf,
  true
);
await split(
  "const seed = 42; const left = seed; const right = +left; export { left, right };",
  ["seed", "right"],
  ["main"],
  false
);
