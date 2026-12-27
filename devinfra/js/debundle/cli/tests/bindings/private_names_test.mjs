import assert from "node:assert/strict";
import { copyFileSync, existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";
import { stageExistingSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "private_names");

function move(modules) {
  const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), modules);
  const run = runDebundle(staged.args);
  return { out: staged.out, status: run.status, verdict: JSON.parse(run.stdout), log: run.stdout + run.stderr };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture observes private fields, methods, accessors, statics and brand checks", () => {
  assert.deepEqual(original, {
    output:
      "start,counter false true,gauge 10 50,done\n" +
      "2 2 true false\n" +
      "TypeError TypeError\n" +
      "base d! true false true\n" +
      "true false true\n" +
      "gauge 100 212 2 true false TypeError\n",
    exports: {},
  });
});

test("classes with private names move one at a time in source order", () => {
  const { out, status, verdict, log } = move([
    { id: "notes", members: ["log", "note"] },
    { id: "start", imports: ["notes"], sourceMatches: [{ match: 'note("start");', claimStatement: true }] },
    { id: "counter", members: ["Counter"], imports: ["notes"] },
    { id: "base", members: ["Base"] },
    { id: "derived", members: ["Derived"], imports: ["base"] },
    { id: "branded", members: ["branded", "First", "Second"] },
    { id: "gauge", members: ["Gauge"], imports: ["notes"] },
  ]);
  assert.equal(status, 0, log);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), [
    "entry.mjs",
    "main/base.mjs",
    "main/branded.mjs",
    "main/counter.mjs",
    "main/derived.mjs",
    "main/gauge.mjs",
    "main/notes.mjs",
    "main/start.mjs",
  ]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("refuse running a class with private names ahead of an earlier effect", () => {
  const { out, status, verdict, log } = move([
    { id: "notes", members: ["log", "note"] },
    { id: "counter", members: ["Counter"], imports: ["notes"] },
  ]);
  assert.equal(status, 1, log);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});
