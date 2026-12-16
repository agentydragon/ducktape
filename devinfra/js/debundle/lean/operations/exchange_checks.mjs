import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import { certifyStartup, previewAfterRefusal, refuseFirstOperation } from "./check_move.mjs";

export function certify(source, operations, out, flags = []) {
  const verdict = certifyStartup([...flags, source, operations, out]);
  assert.deepEqual(
    verdict.guarantees,
    JSON.parse(readFileSync(operations)).map((_, i) => ({
      operation: i + 1,
      coverage: "covered",
      level: "all-outcomes",
    }))
  );
  return verdict;
}

export function windowFlags(out) {
  const file = out + "-window.json";
  writeFileSync(file, JSON.stringify({ version: 1, profile: "window" }));
  return ["--deployment", file];
}

export function certifyWindow(source, operations, out, flags = []) {
  const verdict = certify(source, operations, out, [...windowFlags(out), ...flags]);
  assert.equal(verdict.reference.world, "deployment");
  assert.equal(verdict.certificateStartup.world, "deployment");
  return verdict;
}

export function refuseExchange(source, operations, out) {
  return refuseFirstOperation([source, operations, out]);
}

// Only for Node comparisons that depend on an unmodeled host binding.
export function previewAfterStop(source, operations, out, binding, level) {
  assert.ok(binding, "expected an unsupported host binding");
  return previewAfterRefusal([source, operations, out], { stop: binding, level });
}
