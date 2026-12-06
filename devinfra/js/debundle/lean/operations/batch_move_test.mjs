// A batch is checked once, after its last move.
import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const fixture = path.join(import.meta.dirname, "fixtures/batch_moves");
const entry = path.join(fixture, "entry.mjs");
const moves = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
const tmp = process.env.TEST_TMPDIR;

function split(name, operations) {
  const file = path.join(tmp, `${name}.json`);
  writeFileSync(file, JSON.stringify(operations));
  const out = path.join(tmp, name);
  const result = spawnSync(process.env.OPERATIONS, [entry, file, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  return { out, status: result.status, verdict: JSON.parse(result.stdout) };
}

const tree = (dir) =>
  Object.fromEntries(readdirSync(dir).map((file) => [file, readFileSync(path.join(dir, file), "utf8")]));

// Prints the log and the exports in a fresh process.
const observe = (file) =>
  execFileSync(
    process.execPath,
    ["--input-type=module", "-e", `const m = await import(${JSON.stringify(file)}); console.log(JSON.stringify(m));`],
    { encoding: "utf8" }
  );

test("operation tags distinguish omitted moves from malformed tags", () => {
  const omitted = split("omitted-tag", [moves[0]]);
  const explicit = split("explicit-tag", [{ ...moves[0], op: "move" }]);
  assert.equal(omitted.status, 0, JSON.stringify(omitted.verdict));
  assert.equal(explicit.status, 0, JSON.stringify(explicit.verdict));
  assert.deepEqual(tree(omitted.out), tree(explicit.out));

  for (const [name, op] of [
    ["number", 123],
    ["null", null],
    ["unknown", "unknown"],
  ]) {
    const result = split(`bad-op-${name}`, [{ ...moves[0], op }]);
    assert.equal(result.status, 1, JSON.stringify(result.verdict));
    assert.match(result.verdict.reason, /operation 1: (field `op` must be a string|unknown operation)/);
    assert.equal(existsSync(result.out), false);
  }

  const batch = split("bad-batch-tag", [{ op: "batch", moves: [{ ...moves[0], op: 123 }] }]);
  assert.equal(batch.status, 1, JSON.stringify(batch.verdict));
  assert.match(batch.verdict.reason, /operation 1: move 1: a batch holds only moves/);
  assert.equal(existsSync(batch.out), false);
});

test("a batch publishes the same modules as its moves one at a time", () => {
  const batch = split("batch", [{ op: "batch", moves }]);
  assert.equal(batch.status, 0, JSON.stringify(batch.verdict));
  const sequential = split("sequential", moves);
  assert.equal(sequential.status, 0, JSON.stringify(sequential.verdict));
  assert.deepEqual(tree(batch.out), tree(sequential.out));
  assert.deepEqual(Object.keys(tree(batch.out)).sort(), ["a.mjs", "b.mjs", "entry.mjs"]);
  assert.equal(observe(path.join(batch.out, "entry.mjs")), observe(entry));
});

test("a batch accepts moves whose intermediate layout is refused", () => {
  // Alone, `b` must import `a` from the entry, which would gain an export.
  const reversed = [{ ...moves[1], importOrder: ["entry.mjs"] }, moves[0]];
  const sequential = split("reversed-sequential", reversed);
  assert.equal(sequential.status, 1);
  assert.equal(sequential.verdict.refusal.operation, 1);
  // In a batch, `b` declares its imports in the final layout: `a.mjs`, which the next move creates.
  const batch = split("reversed-batch", [{ op: "batch", moves: [moves[1], moves[0]] }]);
  assert.equal(batch.status, 0, JSON.stringify(batch.verdict));
  assert.equal(observe(path.join(batch.out, "entry.mjs")), observe(entry));
});

test("a refused batch implicates the move that runs an effect early, and publishes nothing", () => {
  const early = { source: "entry.mjs", target: "late.mjs", units: [3] };
  const { out, status, verdict } = split("refused", [{ op: "batch", moves: [...moves, early] }]);
  assert.equal(status, 1);
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.refusal.operation, 1);
  assert.deepEqual(verdict.refusal.implicated, [3]);
  assert.equal(existsSync(out), false);
});

test("a batch move that cannot be planned is implicated by position", () => {
  const stale = { source: "entry.mjs", target: "again.mjs", units: [0] };
  const { status, verdict } = split("stale", [{ op: "batch", moves: [...moves, stale] }]);
  assert.equal(status, 1);
  assert.equal(verdict.refusal.operation, 1);
  assert.deepEqual(verdict.refusal.implicated, [3]);
});
