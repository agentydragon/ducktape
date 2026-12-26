import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";

// These layouts differ by the worker's back-edge. Each caller chooses one
// explicitly, or supplies its own target and ordered requests.
export const movedLeaf = { target: "moved.mjs", importOrder: [], imports: { "entry.mjs": ["moved.mjs"] } };
export const movedReadingEntry = {
  target: "moved.mjs",
  importOrder: ["entry.mjs"],
  imports: { "entry.mjs": ["moved.mjs"] },
};

export function stageMove(source, units, { target, importOrder, imports }) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "move-"));
  const entry = path.join(tmp, "entry.mjs");
  const operation = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(entry, source);
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target, units, importOrder, imports }]));
  return { entry, operation, out };
}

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
  assert.equal(verdict.status, ["accepted", "rejected", "partial"][status]);
  assert.equal(existsSync(args.at(-1)), status !== 1);
  return verdict;
}

export function certifyStartup(args, status = 0) {
  const verdict = debundle(args, status);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return verdict;
}

export function certify(source, operations, out, flags = []) {
  const verdict = certifyStartup([...flags, source, operations, out]);
  assert.deepEqual(
    verdict.guarantees,
    JSON.parse(readFileSync(operations)).map((_, i) => ({
      operation: i + 1,
      coverage: "covered",
    }))
  );
  return verdict;
}

export function certifyMove(entry, operation, out, flags = []) {
  const verdict = certifyStartup([...flags, entry, operation, out]);
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered" }]);
  return verdict;
}

export function strictRefusal(args) {
  const verdict = debundle(args, 1);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.certificateStartup, undefined);
  return verdict;
}

// No startup witness: the guarantee covers every host and every budget.
export function certifyEquivalence(args, status = 0) {
  const verdict = debundle(["--equivalence-only", ...args], status);
  assert.equal(verdict.mode, "equivalence-only");
  if (status === 0) {
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.agreement, "all-budget-runs");
  }
  return verdict;
}

export function refuseMove(source, units, layout, flags = []) {
  const { entry, operation, out } = stageMove(source, units, layout);
  return refuseFirstOperation([...flags, entry, operation, out]);
}

export function refuseFirstOperation(args) {
  const verdict = strictRefusal(args);
  assert.equal(verdict.refusal?.operation, 1, verdict.reason);
  return verdict;
}

export function refuseSchedule(source, units, layout, flags = []) {
  const { entry, operation, out } = stageMove(source, units, layout);
  return refuseStagedSchedule([...flags, entry, operation, out]);
}

export function refuseStagedSchedule(args) {
  const verdict = refuseFirstOperation(args);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  return verdict;
}

export function refuseAdvance(source, units, layout) {
  const { entry, operation, out } = stageMove(source, units, layout);
  const verdict = refuseStagedSchedule([entry, operation, out]);
  assertRefusedAdvance(verdict, units.at(-1));
  return entry;
}

function assertRefusedAdvance(verdict, unit) {
  const { units } = verdict.refusal.scheduleFailure;
  assert.ok(
    units.some(({ id }) => id === unit),
    verdict.reason
  );
}

export function placement(args, status = 0) {
  const verdict = debundle(["--placement-only", ...args], status);
  assert.equal(verdict.mode, "placement-only");
  assert.equal(verdict.certificateStartup, undefined);
  return verdict;
}

// The split starts up like the original, but the reference run stops before
// it completes. Use the same recipe and host promises in both modes.
export function previewAfterRefusal(args, { stop, reason = "unsupported host reference " + stop }) {
  const strict = strictRefusal([...args.slice(0, -1), args.at(-1) + "-strict"]);
  assert.equal(strict.guarantee, "all-outcomes");
  assert.equal(strict.reference.end, "stopped");
  assert.equal(strict.reference.reason, reason);
  assert.match(strict.reason, /^reference startup stopped at schedule position /);
  assert.ok(strict.reason.includes(`: ${reason}`), strict.reason);
  const verdict = placement(args);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.guarantees, strict.guarantees);
  assert.equal(verdict.reference.end, strict.reference.end);
  return verdict;
}

export function previewMove(source, units, layout, blocker, flags = []) {
  const { entry, operation, out } = stageMove(source, units, layout);
  previewAfterRefusal([...flags, entry, operation, out], blocker);
  return { entry, emitted: path.join(out, "entry.mjs") };
}
