import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { standardBuiltins } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "new_target");

function move(source, operations, out, expectedExit) {
  const run = spawnSync(process.env.DEBUNDLE, [...standardBuiltins, source, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

function splitAndObserve(operations) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "new-target-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const verdict = move(path.join(fixture, "entry.mjs"), log, out, 0);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  return { modules: verdict.modules.toSorted(), observed: observeModule(path.join(out, "consumer.mjs")) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

test("new.target is the constructed class, undefined for a call and lexical in arrows", () => {
  assert.deepEqual(original, {
    output:
      "called true true true\n" + "true Failure lost true Timeout\n" + "true Timeout direct called\n" + "true true\n",
    exports: {},
  });
});

test("move constructors and functions reading new.target", () => {
  const { modules, observed } = splitAndObserve(operations);
  assert.deepEqual(modules, ["box.mjs", "entry.mjs", "failure.mjs", "made.mjs"]);
  assert.deepEqual(observed, original);
});

function rejectMove(input, units, reason) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "new-target-refusal-"));
  const source = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(source, input);
  writeFileSync(
    log,
    JSON.stringify([
      { source: "entry.mjs", target: "worker.mjs", units, importOrder: [], imports: { "entry.mjs": ["worker.mjs"] } },
    ])
  );
  assert.match(move(source, log, out, 1).reason, reason);
  assert.equal(existsSync(out), false);
}

test("refuse new.target in a class field, which has no owning function", () => {
  rejectMove("class Field { target = () => new.target; } export { Field };", [0], /method context/);
});
