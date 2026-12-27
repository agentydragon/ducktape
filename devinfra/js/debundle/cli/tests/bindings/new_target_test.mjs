import assert from "node:assert/strict";
import { copyFileSync, existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "new_target");

function splitAndObserve(modules) {
  const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), modules, {
    host: { builtins: ["ecmascript"] },
  });
  const verdict = debundle(staged.args);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
  return { modules: verdict.modules.toSorted(), observed: observeModule(path.join(staged.out, "consumer.mjs")) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("new.target is the constructed class, undefined for a call and lexical in arrows", () => {
  assert.deepEqual(original, {
    output:
      "called true true true\n" + "true Failure lost true Timeout\n" + "true Timeout direct called\n" + "true true\n",
    exports: {},
  });
});

test("move constructors and functions reading new.target", () => {
  const { modules, observed } = splitAndObserve([
    { id: "failure", members: ["Failure", "Timeout"] },
    { id: "made", members: ["Made"] },
    { id: "box", members: ["Box", "Crate"] },
  ]);
  assert.deepEqual(modules, ["entry.mjs", "main/box.mjs", "main/failure.mjs", "main/made.mjs"]);
  assert.deepEqual(observed, original);
});

function rejectMove(input, reason) {
  const staged = stageSelectorSpec(input, [{ id: "worker", members: ["Field"] }], {
    host: { builtins: ["ecmascript"] },
  });
  assert.match(debundle(staged.args, 1).reason, reason);
  assert.equal(existsSync(staged.out), false);
}

test("refuse new.target in a class field, which has no owning function", () => {
  rejectMove("class Field { target = () => new.target; } export { Field };", /method context/);
});
