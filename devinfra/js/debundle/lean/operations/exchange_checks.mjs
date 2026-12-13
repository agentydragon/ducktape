import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";

function run(source, operations, out, status, flags = []) {
  const result = spawnSync(process.env.OPERATIONS, [...flags, source, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, status, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, status === 0 ? "accepted" : "rejected");
  assert.equal(existsSync(out), status === 0);
  if (status === 1) assert.equal(verdict.certificateStartup, undefined);
  return verdict;
}

export function certify(source, operations, out) {
  const verdict = run(source, operations, out, 0);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(
    verdict.guarantees,
    JSON.parse(readFileSync(operations)).map((_, i) => ({
      operation: i + 1,
      coverage: "covered",
      level: "all-outcomes",
    }))
  );
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return verdict;
}

export function refuseExchange(source, operations, out) {
  const verdict = run(source, operations, out, 1);
  assert.equal(verdict.refusal.operation, 1);
  return verdict;
}

// Only for Node comparisons that depend on an unmodeled host binding.
export function previewAfterStop(source, operations, out, binding, level) {
  const strict = run(source, operations, out + "-strict", 1);
  assert.equal(strict.reference.end, "stopped");
  assert.equal(strict.reference.reason, "unsupported host reference " + binding);
  assert.equal(strict.guarantee, level);
  if (level === "up-to-stop") {
    assert.equal(strict.reason, "startup requires all-outcomes equivalence; the final layout proves up-to-stop");
  } else {
    assert.match(strict.reason, /^reference startup stopped at schedule position /);
  }
  const verdict = run(source, operations, out, 0, ["--placement-only"]);
  assert.equal(verdict.mode, "placement-only");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(verdict.guarantee, level);
  return verdict;
}
