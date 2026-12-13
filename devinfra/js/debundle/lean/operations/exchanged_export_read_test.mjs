import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";

const fixture = path.join(import.meta.dirname, "fixtures", "exchanged_export_read");

function observeThrow(file) {
  const script = [
    "try {",
    "  await import(process.argv[1]);",
    "  process.stderr.write(JSON.stringify({ end: 'normal' }));",
    "} catch (error) {",
    "  process.stderr.write(JSON.stringify({ end: 'throw', name: error.name, seen: error.seen, live: error.live }));",
    "}",
  ].join("\n");
  const run = spawnSync(process.execPath, ["--input-type=module", "-e", script, pathToFileURL(file).href], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stderr);
}

function observeLive(file) {
  const script = [
    "try {",
    "  const entry = await import(process.argv[1]);",
    "  process.stdout.write(JSON.stringify({ end: 'normal', live: entry.live, moved: entry.moved, result: entry.result }));",
    "} catch (error) {",
    "  process.stdout.write(JSON.stringify({ end: 'throw', name: error.name }));",
    "}",
  ].join("\n");
  const run = spawnSync(process.execPath, ["--input-type=module", "-e", script, pathToFileURL(file).href], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stdout);
}

function check(entry, operations, out, status) {
  const run = spawnSync(process.env.OPERATIONS, [entry, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.status, status === 0 ? "accepted" : "rejected");
  assert.equal(existsSync(out), status === 0);
  return verdict;
}

test("strict startup refuses the throwing exchange while Node observes the original throw", () => {
  const entry = path.join(fixture, "entry.mjs");
  assert.deepEqual(observeThrow(entry), { end: "throw", name: "Stopped", seen: 7, live: 8 });

  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "exchanged-export-read-"));
  const out = path.join(root, "out");
  const verdict = check(entry, path.join(fixture, "operations.json"), out, 1);
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("the checker refuses a TDZ near-miss in strict mode without publishing output", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "exchanged-export-read-refusal-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    "export let live = 0; function readMoved() { live = moved; } readMoved(); export const moved = 7;\n"
  );
  writeFileSync(operations, JSON.stringify([{ source: "entry.mjs", target: "moved.mjs", units: [3] }]));
  const verdict = check(entry, operations, out, 1);
  assert.equal(verdict.refusal.primaryCause, "direct");
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

const normalFixture = path.join(import.meta.dirname, "fixtures", "certified_exchanged_export_read");

test("certify a normal exchanged startup after an effectful prefix and preserve its live export", () => {
  const entry = path.join(normalFixture, "entry.mjs");
  const original = observeLive(entry);
  assert.deepEqual(original, { end: "normal", live: 8, moved: 7, result: 8 });

  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "certified-exchanged-export-read-")), "out");
  const verdict = check(entry, path.join(normalFixture, "operations.json"), out, 0);
  assert.ok(verdict.modules.includes("moved.mjs"), JSON.stringify(verdict.modules));
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.certificateStartup, {
    end: "normal",
    world: "reference",
    candidateCertifiedNormal: true,
  });
  assert.deepEqual(observeLive(path.join(out, "entry.mjs")), original);
});

test("strict startup refuses a move that crosses a live write and changes initializer order", () => {
  const negative = path.join(normalFixture, "changed_order");
  const entry = path.join(negative, "entry.mjs");
  assert.deepEqual(observeLive(entry), { end: "normal", live: 1, moved: 1, result: 1 });

  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "changed-exchange-order-"));
  const changed = path.join(root, "changed");
  mkdirSync(changed);
  writeFileSync(path.join(root, "prefix.mjs"), readFileSync(path.join(negative, "prefix.mjs"), "utf8"));
  writeFileSync(
    path.join(changed, "entry.mjs"),
    [
      'import { phase } from "../prefix.mjs";',
      'import { moved } from "./moved.mjs";',
      "export let live = 0;",
      "function writeLive() { live = phase; }",
      "writeLive();",
      "export { moved };",
      "export const result = moved;",
    ].join("\n")
  );
  writeFileSync(path.join(changed, "moved.mjs"), 'import { live } from "./entry.mjs"; export const moved = live;\n');
  assert.deepEqual(observeLive(path.join(changed, "entry.mjs")), { end: "throw", name: "ReferenceError" });

  const out = path.join(root, "out");
  const verdict = check(entry, path.join(negative, "operations.json"), out, 1);
  assert.equal(verdict.refusal.primaryCause, "direct");
  assert.ok(verdict.refusal.scheduleFailure, JSON.stringify(verdict));
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});
