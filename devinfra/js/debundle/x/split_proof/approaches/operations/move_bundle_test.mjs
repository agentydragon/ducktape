import assert from "node:assert/strict";
import { mkdirSync } from "node:fs";
import path from "node:path";
import { checkMove, applyMove, importEntry } from "./move.mjs";

const root = process.env.TEST_TMPDIR;
assert(root, "TEST_TMPDIR is required");
assert(process.env.OPERATIONS, "OPERATIONS is required");
const source = path.join(import.meta.dirname, "simple_bundle.mjs");
const work = path.join(root, "move_bundle");
mkdirSync(work, { recursive: true });
const operation = {
  source: "entry.mjs",
  target: "elements.mjs",
  units: [0],
  importOrder: [],
};

const verdict = checkMove(process.env.OPERATIONS, source, operation, work);
assert.deepEqual(verdict.modules, ["entry.mjs", "elements.mjs"]);
const emitted = path.join(work, "out");
const boundary = applyMove(source, operation, emitted);
assert.deepEqual(boundary, { imported: ["helper"], names: ["helper"] });

const original = await importEntry(path.dirname(source), path.basename(source));
const moved = await importEntry(emitted, "entry.mjs");
assert.deepEqual(Object.keys(moved), ["result"]);
assert.equal(original.result, 7);
assert.equal(moved.result, original.result);
