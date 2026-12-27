import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";

// Observe exports that a JSON namespace snapshot would omit (undefined,
// constructors) or turn into an empty object (Set). Only for staged inputs.
export function stageConsumer(entry, body) {
  const consumer = path.join(path.dirname(entry), "consumer.mjs");
  writeFileSync(consumer, 'import * as api from "./entry.mjs";\n' + body);
  return consumer;
}

// `section` is the `host` section of a spec root, for an input without a spec.
export function hostFlags(section) {
  const file = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-")), "host.yaml");
  writeFileSync(file, `host: ${JSON.stringify(section)}\n`);
  return ["--host", file];
}

// The JS built-ins start untouched.
export const standardBuiltins = hostFlags({ builtins: ["ecmascript"] });

// The same in a page.
export const pageBuiltins = hostFlags({ builtins: ["ecmascript", "window"] });

// Prefer `debundle`. This one is for runs that have no output directory or whose
// exit status is itself under test.
export function runDebundle(args, env = {}) {
  const result = spawnSync(process.env.DEBUNDLE, args, { encoding: "utf8", env: { ...process.env, ...env } });
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return result;
}

// The last argument is the output directory: only a refusal leaves it absent.
export function debundle(args, status = 0) {
  const result = runDebundle(args);
  assert.equal(result.status, status, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, ["accepted", "rejected"][status]);
  assert.equal(existsSync(args.at(-1)), status !== 1);
  return verdict;
}

export function certifyStartup(args, status = 0) {
  const verdict = debundle(args, status);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return verdict;
}

export function strictRefusal(args) {
  const verdict = debundle(args, 1);
  assert.equal(verdict.mode, "certified_startup");
  assert.equal(verdict.certificateStartup, undefined);
  return verdict;
}

// No startup witness: the guarantee covers every host.
export function certifyEquivalence(args, status = 0) {
  const verdict = debundle(["--equivalence-only", ...args], status);
  assert.equal(verdict.mode, "equivalence_only");
  if (status === 0) {
    assert.equal(verdict.guarantee, "all_outcomes");
  }
  return verdict;
}

export function refuseFirstOperation(args) {
  const verdict = strictRefusal(args);
  assert.equal(verdict.refusal?.operation, 1, verdict.reason);
  return verdict;
}

export function refuseStagedSchedule(args) {
  const verdict = refuseFirstOperation(args);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  return verdict;
}

export function placement(args, status = 0) {
  const verdict = debundle(["--placement-only", ...args], status);
  assert.equal(verdict.mode, "placement_only");
  assert.equal(verdict.certificateStartup, undefined);
  return verdict;
}

// The split starts up like the original, but the reference run stops before
// it completes. Use the same recipe and host promises in both modes.
export function previewAfterRefusal(args, { stop, reason = "unsupported host reference " + stop }) {
  const strict = strictRefusal([...args.slice(0, -1), args.at(-1) + "-strict"]);
  assert.equal(strict.guarantee, "all_outcomes");
  assert.equal(strict.reference.end, "stopped");
  assert.equal(strict.reference.reason, reason);
  assert.match(strict.reason, /^reference startup stopped at schedule position /);
  assert.ok(strict.reason.includes(`: ${reason}`), strict.reason);
  const verdict = placement(args);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(verdict.guarantees, strict.guarantees);
  assert.equal(verdict.reference.end, strict.reference.end);
  return verdict;
}
