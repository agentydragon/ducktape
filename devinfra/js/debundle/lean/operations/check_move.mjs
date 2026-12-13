import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";

export function stageMove(source, units) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "move-"));
  const entry = path.join(tmp, "entry.mjs");
  const operation = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(entry, source);
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  return { entry, operation, out };
}

export function checkMove(source, units, expectedExit, flags = []) {
  const { entry, operation, out } = stageMove(source, units);
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...flags, entry, operation, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, expectedExit === 0 ? "accepted" : "rejected", result.stdout);
  assert.equal(existsSync(out), expectedExit === 0);
  // Even normal completion here is diagnostic: this helper requests a preview.
  assert.equal(verdict.certificateStartup, undefined);
  if (expectedExit === 0) assert.equal(verdict.mode, "placement-only");
  if (expectedExit === 1) assert.equal(verdict.refusal?.operation, 1, result.stdout);
  return verdict;
}
