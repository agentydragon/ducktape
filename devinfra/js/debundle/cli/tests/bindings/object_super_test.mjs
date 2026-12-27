import assert from "node:assert/strict";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { stageExistingSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "object_super");

function splitAndObserve(modules) {
  const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), modules, {
    host: { builtins: ["ecmascript"] },
  });
  const verdict = debundle(staged.args);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
  return {
    modules: verdict.modules.toSorted(),
    observed: observeModule(path.join(staged.out, "consumer.mjs")),
  };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("object-literal methods look up super from their home object's current prototype", () => {
  assert.deepEqual(original, {
    output:
      "base plain/child\n" +
      "base plain own plain true\n" +
      "base borrowed/child\n" +
      "5 7 99 false false\n" +
      "patched own/child\n" +
      "other/child other/child\n" +
      "14 160 99 false false\n",
    exports: {},
  });
});

test("an object literal using super stays in place while its prototype object moves", () => {
  const { modules, observed } = splitAndObserve([{ id: "base", members: ["base"] }]);
  assert.deepEqual(modules, ["entry.mjs", "main/base.mjs"]);
  assert.deepEqual(observed, original);
});

test("move the prototype object, then the object literal whose methods use super", () => {
  const { modules, observed } = splitAndObserve([
    { id: "base", members: ["base"] },
    { id: "child", members: ["child"] },
  ]);
  assert.deepEqual(modules, ["entry.mjs", "main/base.mjs", "main/child.mjs"]);
  assert.deepEqual(observed, original);
});
