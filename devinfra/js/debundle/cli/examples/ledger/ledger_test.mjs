import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const root = import.meta.dirname;
const input = (file) => path.join(root, file);
const out = path.join(process.env.TEST_TMPDIR, "split");
const run = spawnSync(
  process.env.DEBUNDLE,
  [
    "--lower-all",
    "--renames=on",
    "--deployment",
    input("deployment.json"),
    "--spec-config",
    input("config.yaml"),
    "--modules-root",
    input("modules"),
    "--chunk",
    "main=entry.mjs",
    input("entry.mjs"),
    out,
  ],
  { encoding: "utf8" }
);
assert.ifError(run.error);
assert.equal(run.status, 0, run.stdout + run.stderr);
const verdict = JSON.parse(run.stdout);
assert.equal(verdict.status, "accepted");
assert.equal(verdict.mode, "certified_startup");
assert.equal(verdict.guarantee, "all_outcomes");
assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
assert.deepEqual(
  verdict.moves.map(({ owner }) => owner),
  ["balance", "sales"]
);

function emitted(owner) {
  const move = verdict.moves.find((candidate) => candidate.owner === owner);
  assert.ok(move, `missing ${owner} move`);
  return readFileSync(path.join(out, move.target), "utf8");
}
assert.match(emitted("balance"), /function deposit\(/);
assert.match(emitted("sales"), /function makeSale\(/);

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
