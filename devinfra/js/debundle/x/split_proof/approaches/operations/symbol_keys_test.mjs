import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "symbol_keys");

test("a class with symbol and computed keys stays behind while the units around it move", () => {
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, {
    output: "alpha\nbeta\nalpha,beta 2 2 items\n[object Catalog] 0 2\n",
    exports: {},
  });
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "symbol-keys-")), "out");
  const run = spawnSync(
    process.env.OPERATIONS,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["empty.mjs", "entry.mjs", "names.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("the class itself does not move: its definition evaluates computed keys", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "symbol-keys-class-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", target: "catalog.mjs", units: [2] }]));
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), log, path.join(root, "out")], {
    encoding: "utf8",
  });
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /unsupported class at unit 2/);
});
