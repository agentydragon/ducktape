import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import path from "node:path";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/simple_move");
const source = path.join(fixture, "entry.mjs");
const out = path.join(process.env.TEST_TMPDIR, "out");
const verdict = JSON.parse(execFileSync(process.env.OPERATIONS, [source, path.join(fixture, "operation.json"), out]));
assert.equal(verdict.status, "accepted");
assert.deepEqual(verdict.modules, ["entry.mjs", "elements.mjs"]);

const original = await import(pathToFileURL(source));
const moved = await import(pathToFileURL(path.join(out, "entry.mjs")));
const elements = await import(pathToFileURL(path.join(out, "elements.mjs")));
assert.deepEqual({ ...elements }, { helper: 7 });
assert.deepEqual({ ...moved }, { result: original.result });
assert.equal(original.result, 7);
