import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "symbol_keys");

function split(operations, entry = path.join(fixture, "entry.mjs"), hostArgs = []) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "symbol-keys-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", ...hostArgs, entry, log, out], {
    encoding: "utf8",
  });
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

const standard = ["--host-promise", "ecmascript"];

test("an intrinsic iterator method key can run ahead of a logging prologue", () => {
  const entry = path.join(fixture, "advance.mjs");
  const operations = [{ source: "advance.mjs", target: "catalog.mjs", units: [1] }];
  const { out, run } = split(operations, entry, standard);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["advance.mjs", "catalog.mjs"]);
  const before = observeModule(entry);
  assert.deepEqual(before, { output: "before\npng,avif [Symbol.iterator]\n", exports: {} });
  assert.deepEqual(observeModule(path.join(out, "advance.mjs")), before);

  const open = split(operations, entry);
  assert.equal(open.run.status, 1, open.run.stdout + open.run.stderr);
  assert.match(JSON.parse(open.run.stdout).reason, /cannot exchange units 0 and 1/);
  assert.equal(existsSync(open.out), false);
});

test("a shadowed Symbol getter still runs where the class is initialized", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "shadowed-symbol-"));
  const entry = path.join(root, "entry.mjs");
  const shadow = 'const Symbol = { get iterator() { console.log("key"); return "each"; } };';
  const log = 'console.log("before");';
  const cls = "class Catalog { [Symbol.iterator]() {} }";
  writeFileSync(entry, [shadow, log, cls].join("\n"));
  const reordered = path.join(root, "reordered.mjs");
  writeFileSync(reordered, [shadow, cls, log].join("\n"));
  assert.deepEqual(observeModule(entry), { output: "before\nkey\n", exports: {} });
  assert.deepEqual(observeModule(reordered), { output: "key\nbefore\n", exports: {} });

  const { out, run } = split([{ source: "entry.mjs", target: "catalog.mjs", units: [0, 2] }], entry, standard);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /cannot exchange units 1 and 2/);
  assert.equal(existsSync(out), false);
});
