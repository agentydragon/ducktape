import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "symbol_keys");

function split(operations) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "symbol-keys-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return { out, run };
}

function accept(operations, modules) {
  const { out, run } = split(operations);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), modules);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the symbol-keys fixture iterates, counts and tags the class", () => {
  assert.deepEqual(original, {
    output: "alpha\nbeta\nalpha,beta 2 2 items\n[object Catalog] 0 2\n",
    exports: {},
  });
});

test("a class with symbol and computed keys stays behind while the units around it move", () => {
  accept(JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8")), [
    "empty.mjs",
    "entry.mjs",
    "names.mjs",
  ]);
});

test("the class moves with the constants its computed keys read", () => {
  accept([{ source: "entry.mjs", target: "catalog.mjs", units: [0, 1, 2] }], ["catalog.mjs", "entry.mjs"]);
});

test("refuse moving the class ahead of the constants its definition reads", () => {
  const { out, run } = split([{ source: "entry.mjs", target: "catalog.mjs", units: [2] }]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /cannot exchange units 1 and 2/);
  assert.equal(existsSync(out), false);
});
