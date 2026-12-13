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

function expectRefusal(extra, reason) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "export-alias-"));
  const operations = path.join(tmp, "operations.json");
  const out = path.join(tmp, "out");
  const log = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  writeFileSync(operations, JSON.stringify([...log, ...extra]));
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.match(JSON.parse(run.stdout).reason, reason);
  assert.equal(existsSync(out), false);
}

test("refuse a later move that would split the aliased cell from its writer", () => {
  expectRefusal([{ source: "counter.mjs", target: "values.mjs", units: [0] }], /assignment to imported binding count/);
});

test("refuse a later rename to the worker export alias", () => {
  expectRefusal(
    [{ op: "rename", module: "counter.mjs", binding: "increment", to: "currentCount" }],
    /existing worker export alias/
  );
});

test("refuse an alias that a previous rename would silently rewrite", () => {
  expectRefusal(
    [
      { op: "rename", module: "marker.mjs", binding: "marker", to: "flag" },
      { op: "export_alias", module: "counter.mjs", from: "count", as: "marker" },
    ],
    /collides with a renamed binding/
  );
});

test("refuse adding an alias to the original public interface", () => {
  expectRefusal(
    [{ op: "export_alias", module: "entry.mjs", from: "count", as: "total" }],
    /must target a generated worker/
  );
});
