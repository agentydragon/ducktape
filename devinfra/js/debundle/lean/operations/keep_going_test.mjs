// `operations --keep-going`: refused operations are reported and skipped, and
// the published split equals the run without them.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "keep_going");
const entry = path.join(fixture, "entry.mjs");
const log = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
const tmp = process.env.TEST_TMPDIR;

function operations(args) {
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", ...args], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.signal, null, run.stderr);
  return { status: run.status, verdict: JSON.parse(run.stdout) };
}

function writeLog(name, rows) {
  const file = path.join(tmp, `${name}.json`);
  writeFileSync(file, JSON.stringify(rows));
  return file;
}

function tree(dir) {
  return Object.fromEntries(
    readdirSync(dir, { recursive: true })
      .toSorted()
      .map((file) => [file, readFileSync(path.join(dir, file), "utf8")])
  );
}

test("refused operations are listed and skipped; the accepted ones are published", () => {
  const out = path.join(tmp, "keep-going");
  const { status, verdict } = operations(["--keep-going", entry, path.join(fixture, "operations.json"), out]);
  assert.equal(status, 2, JSON.stringify(verdict));
  assert.equal(verdict.status, "partial");
  assert.deepEqual(verdict.accepted, [1, 5, 7, 8]);
  assert.deepEqual(
    verdict.refused.map(({ operation, request }) => [operation, request]),
    [2, 3, 4, 6].map((n) => [n, log[n - 1]])
  );
  const [count, stale, rename, importOrder] = verdict.refused.map((r) => r.reason);
  assert.match(count, /assignment to imported binding count/);
  assert.match(stale, /source unit 0 belongs to `a.mjs`/);
  // Operations that depend on the refused move of `count` are refused, not reinterpreted.
  assert.match(rename, /rename module `count.mjs` does not name a current module/);
  assert.match(importOrder, /dependency import order for `counter.mjs` must list exactly \[\]/);
  assert.deepEqual(verdict.modules.toSorted(), ["a.mjs", "b.mjs", "counter.mjs", "entry.mjs"]);

  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, { output: "loaded 14\n15 2 3\n", exports: {} });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("the result equals a strict run of the log without the refused operations", () => {
  const kept = path.join(tmp, "kept");
  const { verdict } = operations(["--keep-going", entry, path.join(fixture, "operations.json"), kept]);
  const refused = new Set(verdict.refused.map((r) => r.operation));
  const strict = path.join(tmp, "strict");
  const accepted = writeLog(
    "accepted",
    log.filter((_, i) => !refused.has(i + 1))
  );
  const run = operations([entry, accepted, strict]);
  assert.equal(run.status, 0, JSON.stringify(run.verdict));
  assert.deepEqual(run.verdict.modules, verdict.modules);
  assert.deepEqual(tree(kept), tree(strict));
});

test("without --keep-going the first refusal refuses the log", () => {
  const out = path.join(tmp, "strict-refused");
  const { status, verdict } = operations([entry, path.join(fixture, "operations.json"), out]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /^operation 2: /);
  assert.equal(verdict.refused, undefined);
  assert.equal(existsSync(out), false);
});

test("every operation refused publishes nothing", () => {
  const out = path.join(tmp, "none");
  const { status, verdict } = operations(["--keep-going", entry, writeLog("none", [log[1], log[3]]), out]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.deepEqual(
    verdict.refused.map((r) => r.operation),
    [1, 2]
  );
  assert.equal(existsSync(out), false);
});

test("every operation accepted exits 0 with an empty refusal list", () => {
  const { status, verdict } = operations([
    "--keep-going",
    entry,
    writeLog("all", [log[0], log[4]]),
    path.join(tmp, "all"),
  ]);
  assert.equal(status, 0, JSON.stringify(verdict));
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.accepted, [1, 2]);
  assert.deepEqual(verdict.refused, []);
});
