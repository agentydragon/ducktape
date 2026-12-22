import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "private_names");
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

function move(operationList) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "private-names-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operationList));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), log, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  return { out, status: run.status, verdict: JSON.parse(run.stdout), log: run.stdout + run.stderr };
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
  const { out, status, verdict, log } = move(operations);
  assert.equal(status, 0, log);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), [
    "base.mjs",
    "branded.mjs",
    "counter.mjs",
    "derived.mjs",
    "entry.mjs",
    "gauge.mjs",
    "notes.mjs",
    "start.mjs",
  ]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("refuse running a class with private names ahead of an earlier effect", () => {
  const [notes] = operations;
  const { out, status, verdict, log } = move([
    notes,
    {
      source: "entry.mjs",
      target: "counter.mjs",
      units: [3],
      importOrder: ["notes.mjs"],
      imports: { "entry.mjs": ["notes.mjs", "counter.mjs"] },
    },
  ]);
  assert.equal(status, 1, log);
  assert.match(verdict.reason, /^operation 2: .*cannot exchange units 2 and 3/);
  assert.equal(existsSync(out), false);
});
