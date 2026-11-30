import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { checkMove, applyMove, importEntry } from "./move.mjs";

const root = process.env.TEST_TMPDIR;
assert(root, "TEST_TMPDIR is required");
assert(process.env.OPERATIONS, "OPERATIONS is required");
const fixture = path.join(import.meta.dirname, "fixtures/simple_move");
const operationFile = path.join(fixture, "operation.json");
const operation = JSON.parse(readFileSync(operationFile, "utf8"));
const source = path.join(fixture, operation.source);
const work = path.join(root, "move_bundle");

const verdict = checkMove(process.env.OPERATIONS, source, operationFile, work);
assert.deepEqual(verdict.modules, ["entry.mjs", "elements.mjs"]);
const emitted = path.join(work, "out");
const boundary = applyMove(source, operation, emitted);
assert.deepEqual(boundary, { imported: ["helper"], names: ["helper"] });

const original = await importEntry(fixture, operation.source);
const moved = await importEntry(emitted, "entry.mjs");
const elements = await importEntry(emitted, "elements.mjs");
assert.deepEqual({ ...elements }, { helper: 7 });
assert.deepEqual(Object.keys(moved), ["result"]);
assert.equal(original.result, 7);
assert.equal(moved.result, original.result);
