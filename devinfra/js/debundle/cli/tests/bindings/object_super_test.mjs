import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { standardBuiltins } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "object_super");

function splitAndObserve(operations) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "object-super-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.DEBUNDLE, [...standardBuiltins, path.join(fixture, "entry.mjs"), log, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  return {
    modules: verdict.modules.toSorted(),
    observed: observeModule(path.join(out, "consumer.mjs")),
  };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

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
  const { modules, observed } = splitAndObserve(operations.slice(0, 1));
  assert.deepEqual(modules, ["base.mjs", "entry.mjs"]);
  assert.deepEqual(observed, original);
});

test("move the prototype object, then the object literal whose methods use super", () => {
  const { modules, observed } = splitAndObserve(operations);
  assert.deepEqual(modules, ["base.mjs", "child.mjs", "entry.mjs"]);
  assert.deepEqual(observed, original);
});
