import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { cpSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/getter_order");
const entry = "entry.mjs";
const order = ["length.mjs", "resolve.mjs"];
const moves = order.map((target, i) => ({ source: entry, target, units: [i + 1], importOrder: ["provider.mjs"] }));

function split(phases, expectedExit) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "getter-order-"));
  const log = path.join(dir, "moves.json");
  const out = path.join(dir, "out");
  const imports = { [entry]: ["provider.mjs", ...phases] };
  writeFileSync(log, JSON.stringify([{ op: "batch", moves, imports }]));
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", path.join(fixture, entry), log, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  assert.equal(existsSync(out), expectedExit === 0);
  return { out, verdict: JSON.parse(run.stdout) };
}

async function observe(dir) {
  const { answer, effects } = await import(pathToFileURL(path.join(dir, entry)));
  return { answer, effects };
}

test("advancing Promise.resolve over a borrowed Array method preserves the answer but reorders getters", async () => {
  const { out, verdict } = split(order, 0);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "all-outcomes", coverage: "covered" }]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const expected = { answer: true, effects: ["length", "constructor"] };
  assert.deepEqual(await observe(fixture), expected);
  assert.deepEqual(await observe(out), expected);

  const refused = split(order.toReversed(), 1).verdict;
  assert.equal(refused.status, "rejected");
  assert.equal(refused.certificateStartup, undefined);
  const { movedUnits, crossedUnits } = refused.refusal.scheduleFailure;
  assert.ok(movedUnits.some((unit) => unit.candidate.module === "resolve.mjs"));
  assert.ok(crossedUnits.some((unit) => unit.candidate.module === "length.mjs"));

  // Preload the emitted resolve phase in a fresh graph. Node caches it, so
  // importing the unchanged entry runs each initializer exactly once.
  const early = mkdtempSync(path.join(process.env.TEST_TMPDIR, "early-resolve-"));
  cpSync(out, early, { recursive: true });
  await import(pathToFileURL(path.join(early, "resolve.mjs")));
  assert.deepEqual(await observe(early), { answer: true, effects: ["constructor", "length"] });
});
