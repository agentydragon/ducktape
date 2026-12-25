import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const workerLeaf = { target: "worker.mjs", importOrder: [], imports: { "entry.mjs": ["worker.mjs"] } };

function move(source, operations, out, expectedExit) {
  const run = spawnSync(process.env.DEBUNDLE, ["--placement-only", source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

function rejectMove(input, units, layout, { extraFiles = {}, reason } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "effect-refusal-"));
  const source = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(source, input);
  for (const [file, contents] of Object.entries(extraFiles)) writeFileSync(path.join(root, file), contents);
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  const verdict = move(source, log, out, 1);
  if (reason) assert.match(verdict.reason, reason);
  else assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
}

test("refuse an initializer that reads a cell an earlier effect writes", () => {
  // The source table holds 2; the moved one would hold 1. The hoisted `bump`
  // that the crossed call runs captures `shared`.
  rejectMove(
    "let shared = 1; function bump() { shared = 2; } bump(); const table = [shared]; export { table };",
    [0, 1, 3],
    workerLeaf
  );
});

test("refuse an initializer whose crossed unit writes the binding it reads", () => {
  // The source index holds 2; the moved one would read `undefined` from the
  // entry, which links `shared` before the worker runs.
  rejectMove("var shared = 1; shared = 2; const index = { shared: shared }; export { index, shared };", [2], {
    target: "worker.mjs",
    importOrder: ["entry.mjs"],
    imports: { "entry.mjs": ["worker.mjs"] },
  });
});

test("refuse an initializer that reads a binding in its TDZ", () => {
  // The worker runs first and reads `table` before the entry declares it.
  rejectMove(
    '!(function () { globalThis.seen = "prologue"; })(); const table = [1]; const index = { table: table }; export { index, table };',
    [2],
    { target: "worker.mjs", importOrder: ["entry.mjs"], imports: { "entry.mjs": ["worker.mjs"] } }
  );
});

test("refuse to initialize a binding that an earlier effect reads in its TDZ", () => {
  rejectMove(
    '!(function () { try { console.log(table.length); } catch (error) { console.log("before table"); } })(); const table = [1, 2]; export { table };',
    [1],
    workerLeaf
  );
});

test("refuse to initialize a binding captured by an earlier opaque effect", () => {
  // The host may call the callback before the table exists.
  rejectMove("register(() => table.length); const table = [1, 2]; export { table };", [1], workerLeaf);
});

test("refuse to initialize a binding a hoisted function reads before it runs", () => {
  rejectMove(
    "function peek() { return table.length; } console.log(peek()); const table = [1, 2]; export { table };",
    [2],
    workerLeaf
  );
});

test("refuse to initialize a binding whose hoisted observers a crossed unit hands to the host", () => {
  // The host may call `peek` before `table` exists; `peek` and `echo` capture each other.
  rejectMove(
    'import "./empty.mjs"; globalThis.hook = peek; const table = [1, 2]; function peek() { return table.length + echo(); } function echo() { return peek.length; } export { table };',
    [2],
    { target: "worker.mjs", importOrder: [], imports: { "entry.mjs": ["empty.mjs", "worker.mjs"] } },
    { extraFiles: { "empty.mjs": "" } }
  );
});

test("a static field cannot run before the external binding it reads", () => {
  rejectMove("const flag = true; class Box { static enabled = flag; } export { Box, flag };", [1], {
    ...workerLeaf,
    importOrder: ["entry.mjs"],
  });
});

test("refuse an object literal key with an isolated surrogate before the move check", () => {
  // Decoding already refuses it; the completion fragment excludes it as well.
  rejectMove(
    '!(function () { globalThis.seen = "prologue"; })(); const record = { "\\uD800": 1 }; export { record };',
    [1],
    workerLeaf,
    { reason: /string literal differs from its annotation/ }
  );
});

test("refuse a move that would change which uncaught exception escapes", () => {
  // The original throws naming `first`; running `second` first would throw
  // naming `second`. The guarantee relates uncaught exceptions, so it stays.
  rejectMove("const first = first; const second = second; export const result = second;", [1], workerLeaf);
});

function hoistedReaders(effect) {
  return [
    "function read() { return dispatch(); }",
    effect,
    "const table = { value: 12 };",
    "function dispatch() { return lookup(); }",
    'function lookup() { return table["value"]; }',
    "console.log(read());",
  ].join("\n");
}

for (const [label, effect] of [
  ["called", "read();"],
  ["handed to the host", "register(read);"],
  ["stored on a host object", "globalThis.exposed = read;"],
]) {
  test(`refuse the table move when its transitive reader is ${label}`, () => {
    rejectMove(hoistedReaders(effect), [0, 2, 3, 4], workerLeaf);
  });
}
