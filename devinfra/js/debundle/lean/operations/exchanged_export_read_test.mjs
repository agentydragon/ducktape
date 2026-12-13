import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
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
  assert.match(verdict.reason, /schedule|TDZ|initialization|cannot exchange/i);
  assert.equal(existsSync(out), false);
});
