import assert from "node:assert/strict";
import { copyFileSync, existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";
import { stageExistingSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "private_super");

function move(modules) {
  const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), modules);
  const run = runDebundle(staged.args);
  return { out: staged.out, status: run.status, verdict: JSON.parse(run.stdout), log: run.stdout + run.stderr };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture observes super from private methods and accessors, before and after patching the parent", () => {
  assert.deepEqual(original, {
    output: "made? 4,base! 4 6\nmade? 4,base! 4 6 base! 4 6 made? 4\npatched! 7 6 remade? 6\n",
    exports: {},
  });
});

test("a subclass using super in private members moves after its parent", () => {
  const { out, status, verdict, log } = move([
    { id: "log", members: ["log"] },
    { id: "base", members: ["Base"] },
    { id: "child", members: ["Child"], imports: ["log", "base"] },
  ]);
  assert.equal(status, 0, log);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/base.mjs", "main/child.mjs", "main/log.mjs"]);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("refuse moving the subclass ahead of the parent that stays behind", () => {
  const { out, status, verdict } = move([
    { id: "log", members: ["log"] },
    { id: "child", members: ["Child"], imports: ["log", "main"] },
  ]);
  assert.equal(status, 1);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
});
