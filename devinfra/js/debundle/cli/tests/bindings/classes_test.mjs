import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "classes");

function move(source, operations, out, expectedExit) {
  const run = spawnSync(process.env.DEBUNDLE, ["--placement-only", source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

function splitAndObserve(operations) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "classes-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const verdict = move(path.join(fixture, "entry.mjs"), log, out, 0);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  return { modules: verdict.modules.toSorted(), observed: observeModule(path.join(out, "consumer.mjs")) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

test("the class fixture observes identity, statics, getters and inheritance", () => {
  assert.deepEqual(original, {
    output:
      "point:1 true\n" +
      "true true bad token 3\n" +
      "true true 5 Span range\n" +
      "true true point:1 true\n" +
      "1 true false\n" +
      "true true Failure lost\n",
    exports: {},
  });
});

test("a moved class keeps its identity for the prototype patch that stays behind", () => {
  const { modules, observed } = splitAndObserve(operations.slice(0, 1));
  assert.deepEqual(modules, ["entry.mjs", "errors.mjs"]);
  assert.deepEqual(observed, original);
});

test("peel classes front to back, moving subclasses after their parents", () => {
  const { modules, observed } = splitAndObserve(operations);
  assert.deepEqual(modules, ["entry.mjs", "errors.mjs", "failure.mjs", "patch.mjs", "point.mjs", "span.mjs"]);
  assert.deepEqual(observed, original);
});

function rejectMove(input, units, importOrder, reason) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "class-refusal-"));
  const source = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(source, input);
  writeFileSync(
    log,
    JSON.stringify([
      { source: "entry.mjs", target: "worker.mjs", units, importOrder, imports: { "entry.mjs": ["worker.mjs"] } },
    ])
  );
  assert.match(move(source, log, out, 1).reason, reason);
  assert.equal(existsSync(out), false);
}

test("refuse moving a subclass ahead of the parent that stays behind", () => {
  rejectMove(
    "class Base { method() { return 1; } } class Derived extends Base {} console.log(new Derived().method());",
    [1],
    ["entry.mjs"],
    /entry exports resolve to different linked cells/
  );
});

test("refuse a class with a static member named prototype", () => {
  // An early SyntaxError: the parser refuses it before CoreJS sees the class.
  rejectMove(
    "class Box { static prototype() { return 1; } } export { Box };",
    [0],
    [],
    /static (?:property named|class method called) prototype/
  );
});
