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
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "placement-only");
  assert.equal(verdict.status, status === 0 ? "accepted" : "rejected");
  assert.equal(existsSync(out), status === 0);
  return verdict;
}

test("the checked exchange preserves an effectful prefix, callback observation, and thrown live export", () => {
  const entry = path.join(fixture, "entry.mjs");
  const original = observeThrow(entry);
  assert.deepEqual(original, { end: "throw", name: "Stopped", seen: 7, live: 8 });

  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "exchanged-export-read-"));
  const out = path.join(root, "out");
  const verdict = check(entry, path.join(fixture, "operations.json"), out, 0);
  assert.ok(verdict.modules.includes("moved.mjs"), JSON.stringify(verdict.modules));
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(observeThrow(path.join(out, "entry.mjs")), original);
});

test("the checker refuses moving an export ahead of a callback that reads it in its TDZ", () => {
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
