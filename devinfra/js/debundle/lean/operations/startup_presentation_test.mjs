import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { strictRefusal } from "./check_move.mjs";

const root = process.env.TEST_TMPDIR;
execFileSync(process.env.STARTUP_RUNNER, [root], { stdio: "inherit" });

const log = path.join(root, "move.json");
writeFileSync(
  log,
  JSON.stringify([
    { source: "entry.mjs", target: "reader.mjs", units: [0, 1] },
    { op: "rename", module: "reader.mjs", binding: "seed", to: "initial" },
    { op: "rename", module: "reader.mjs", binding: "read", to: "fetchValue" },
  ])
);
const refused = strictRefusal([path.join(root, "entry.mjs"), log, path.join(root, "strict")]);
assert.equal(refused.reference.end, "stopped");
assert.equal(refused.reference.reason, "unimplemented host function %Function.prototype.toString%");

// Independent single-file control: no emitter or staged text as input.
writeFileSync(
  path.join(root, "respelled.mjs"),
  `const initial = 7;
function fetchValue() { /* 🌱 A */ return initial + "seed"; }
function describe(fn){return fn.toString();}
export const text = describe(fetchValue);
export const branch = text === 'function read() { /* 🌱 A */ return seed + "seed"; }' ? 'original' : 'final';
export const label = fetchValue.name;
export const answer = fetchValue();
fetchValue.toString = function(){return this === fetchValue ? 'override' : 'wrong';};
export const custom = describe(fetchValue);`
);

const before = 'function read() { /* 🌱 A */ return seed + "seed"; }';
const after = 'function fetchValue() { /* 🌱 A */ return initial + "seed"; }';
assert.ok(readFileSync(path.join(root, "split", "reader.mjs"), "utf8").includes(after));
for (const [file, text, branch, label] of [
  ["entry.mjs", before, "original", "read"],
  ["respelled.mjs", after, "final", "fetchValue"],
  ["split/entry.mjs", after, "final", "fetchValue"],
]) {
  const mod = await import(pathToFileURL(path.join(root, file)).href);
  assert.deepEqual({ ...mod }, { text, branch, label, answer: "7seed", custom: "override" }, file);
}
for (const name of ["stripped", "fuel", "stale", "tamper", "wrong"]) {
  assert.equal(existsSync(path.join(root, name)), false, name);
}
