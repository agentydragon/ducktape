// Refused operations are diagnosed independently without publishing a subset.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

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

test("independent refusals are listed and the destination is untouched", () => {
  const out = path.join(tmp, "keep-going");
  const { status, verdict } = operations(["--keep-going", entry, path.join(fixture, "operations.json"), out]);
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.status, "rejected");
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
  assert.deepEqual(
    verdict.refused.map((r) => r.disposition),
    ["unproved", "unproved", "blocked", "blocked"]
  );
  assert.deepEqual(
    verdict.refused.slice(2).map((r) => r.blockedBy),
    [[2], [2]]
  );
  assert.equal(existsSync(out), false);
});

test("the accepted diagnostic subset can be requested explicitly", () => {
  const kept = path.join(tmp, "kept");
  const diagnostic = operations([entry, path.join(fixture, "operations.json"), kept]);
  assert.equal(diagnostic.status, 1);
  assert.equal(existsSync(kept), false);
  const { verdict } = diagnostic;
  const refused = new Set(verdict.refused.map((r) => r.operation));
  const strict = path.join(tmp, "strict");
  const accepted = writeLog(
    "accepted",
    log.filter((_, i) => !refused.has(i + 1))
  );
  const run = operations([entry, accepted, strict]);
  assert.equal(run.status, 0, JSON.stringify(run.verdict));
  assert.deepEqual(run.verdict.modules.toSorted(), ["a.mjs", "b.mjs", "counter.mjs", "entry.mjs"]);
  assert.equal(existsSync(path.join(strict, "entry.mjs")), true);
});

test("without --keep-going all refusals are still reported", () => {
  const out = path.join(tmp, "strict-refused");
  mkdirSync(out);
  writeFileSync(path.join(out, "sentinel"), "untouched");
  const { status, verdict } = operations([entry, path.join(fixture, "operations.json"), out]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /^operation 2: /);
  assert.deepEqual(
    verdict.refused.map((r) => r.operation),
    [2, 3, 4, 6]
  );
  assert.equal(readFileSync(path.join(out, "sentinel"), "utf8"), "untouched");
  assert.deepEqual(readdirSync(out), ["sentinel"]);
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
