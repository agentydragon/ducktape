import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const fixture = path.join(import.meta.dirname, "fixtures", "export_alias");

test("add a readable worker export alias to the same live cell", async () => {
  const out = path.join(process.env.TEST_TMPDIR, "export-alias");
  const run = spawnSync(
    process.env.OPERATIONS,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);

  const original = await import(path.join(fixture, "entry.mjs"));
  const entry = await import(path.join(out, "entry.mjs"));
  const worker = await import(path.join(out, "counter.mjs"));
  assert.deepEqual(Object.keys(entry).toSorted(), Object.keys(original).toSorted());
  assert.deepEqual(Object.keys(worker).toSorted(), ["count", "currentCount", "increment", "incrementCount"]);
  assert.equal(worker.currentCount, entry.count);
  assert.equal(entry.marker, original.marker);
  assert.equal(worker.incrementCount, entry.increment);
  assert.equal(worker.incrementCount.name, original.increment.name);
  assert.equal(worker.incrementCount.toString(), original.increment.toString());

  worker.incrementCount();
  assert.equal(entry.count, 1);
  assert.equal(worker.currentCount, 1);
});

test("refuse a later move that would split the aliased cell from its writer", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "export-alias-move-"));
  const operations = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  const log = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  log.push({ source: "counter.mjs", target: "values.mjs", units: [0] });
  writeFileSync(operations, JSON.stringify(log));
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /assignment to imported binding count/);
  assert.equal(existsSync(out), false);
});

test("refuse a later rename to the worker export alias", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "export-alias-rename-"));
  const operations = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  const log = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  log.push({ op: "rename", module: "counter.mjs", binding: "increment", to: "currentCount" });
  writeFileSync(operations, JSON.stringify(log));
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, /existing worker export alias/);
  assert.equal(existsSync(out), false);
});
