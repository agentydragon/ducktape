import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { standardBuiltins } from "./check_move.mjs";

export const providerResultMove = {
  source: "provider.mjs",
  target: "result.mjs",
  units: [0],
  importOrder: [],
  imports: { "provider.mjs": ["result.mjs"], "entry.mjs": ["provider.mjs"] },
};

// Exercise the same public entry in Node before and after a certified move.
// A refused graph still has an independently observable native outcome.
export async function checkMovedResult({ provider, entry, move, observe, failure }) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "moved-result-"));
  const input = path.join(root, "entry.mjs");
  const log = path.join(root, "move.json");
  const out = path.join(root, "out");
  writeFileSync(path.join(root, "provider.mjs"), provider);
  writeFileSync(input, entry);
  writeFileSync(log, JSON.stringify([move]));
  const run = spawnSync(process.env.DEBUNDLE, [...standardBuiltins, input, log, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, failure ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes", verdict.reason);
  await observe(pathToFileURL(input));
  if (failure) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(verdict.reference.end, failure.end, JSON.stringify(verdict.reference));
    if (failure.cause) assert.equal(verdict.reference.cause, failure.cause);
    if (failure.reason) assert.equal(verdict.reference.reason, failure.reason);
    assert.equal(existsSync(out), false);
    return;
  }
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.ok(verdict.modules.includes("result.mjs"));
  await observe(pathToFileURL(path.join(out, "entry.mjs")));
}
