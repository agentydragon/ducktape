import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const out = path.join(process.env.TEST_TMPDIR, "split");
const input = (file) => path.join(import.meta.dirname, file);
const run = spawnSync(
  process.env.OPERATIONS,
  ["--deployment", input("deployment.json"), input("entry.mjs"), input("operations.json"), out],
  { encoding: "utf8" }
);
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);
const verdict = JSON.parse(run.stdout);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "certified-startup");
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
assert.match(readFileSync(path.join(out, "balance.mjs"), "utf8"), /function deposit\(/);
assert.match(readFileSync(path.join(out, "sales.mjs"), "utf8"), /function makeSale\(/);

function consume(api) {
  const history = [api.balance, api.sell(4), api.balance, api.credit(1)];
  assert.throws(
    () => api.sell(-1),
    (err) => err === "negative units"
  );
  return [...history, api.balance, api.opening];
}

const original = await import("./entry.mjs");
const split = await import(pathToFileURL(path.join(out, "entry.mjs")).href);
assert.deepEqual(Object.keys(split), Object.keys(original));
const expected = consume(original);
assert.deepEqual(expected, [6, 18, 18, 19, 19, 6]);
assert.deepEqual(consume(split), expected);
