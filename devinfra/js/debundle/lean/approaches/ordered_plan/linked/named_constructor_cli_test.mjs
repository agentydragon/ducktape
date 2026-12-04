import assert from "node:assert/strict";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { split } from "../testing/split.mjs";

const root = process.env.TEST_TMPDIR;
const source = path.join(root, "source.mjs");
const spec = path.join(root, "spec.json");
const certificate = fileURLToPath(new URL("./fixtures/ordered_plan/seed-certificate.json", import.meta.url));
const placement = {
  entry: "entry.mjs",
  modules: { "part.mjs": ["#0"], "entry.mjs": ["#1"] },
  order: ["part.mjs"],
  sequential: true,
};
writeFileSync(spec, JSON.stringify(placement));
const run = (label, extra = {}) =>
  split({ source, spec, certificate, out: path.join(root, label), require: "all-outcomes", ...extra });

for (const [label, original, expected] of [
  ["const", "const seed = 7; export const result = seed;", 7],
  ["let", "let seed = 7; export let result = seed;", 7],
  ["uninitialized-let", "let seed; export let result = seed;", undefined],
  ["negation", "const seed = 7; export const result = !seed;", false],
  ["arithmetic", "let seed = 5; export let result = seed - 1;", 4],
  ["logical-and", "const seed = true; export const result = seed && 7;", 7],
  ["logical-or", "const seed = 0; export const result = seed || 7;", 7],
  ["logical-nullish", "const seed = null; export const result = seed ?? 7;", 7],
  ["logical-mixed", "const seed = 0; export const result = (seed ?? 1) || 7;", 7],
  ["logical-and-skipped", "const seed = false; export const result = seed && 7;", false],
  ["logical-or-skipped", "const seed = true; export const result = seed || 7;", true],
  ["logical-nullish-skipped", "const seed = 0; export const result = seed ?? 7;", 0],
  ["conditional", "const seed = 1; export const result = seed === 1 ? 2 : 3;", 2],
  ["hashbang", "#!/usr/bin/env node\nconst seed = 1; export const result = seed;", 1],
]) {
  writeFileSync(source, original);
  const result = run(label);
  assert.equal(result.status, "certified", result.log);
  assert.equal(result.scope, "ordered-plan");
  assert.equal(result.guarantee, "all-outcomes");
  assert.deepEqual(result.files, ["entry.mjs", "part.mjs"]);
  const emitted = path.join(root, label, "entry.mjs");
  assert.equal((await import(pathToFileURL(emitted))).result, expected);
  assert.equal(run(label, { checkOutput: true }).status, "certified");
}

// These source shapes still cannot pass the checked declaration fragment.
for (const [label, text] of [
  ["separate-export", "const seed = 7; const result = seed; export { result };"],
  ["omitted-debugger", "const seed = 7; export const result = seed; debugger;"],
  ["unknown-reference", "const seed = 1; export const result = seed ? seed : missing;"],
  ["forward-read", "const seed = result; export const result = 7;"],
  ["generator", "function* seed() { yield 1; } export const result = seed;"],
]) {
  writeFileSync(source, text);
  const refused = run(label);
  assert.equal(refused.status, "refused", label + ": " + refused.log);
  assert(!existsSync(path.join(root, label)));
}
// Each layout throws the same TDZ error for a lexical self-read.
const selfReadOut = "self-read";
writeFileSync(source, "const seed = seed; export const result = seed;");
const selfRead = run(selfReadOut);
assert.equal(selfRead.status, "certified", selfRead.log);
for (const file of [source, path.join(root, selfReadOut, "entry.mjs")]) {
  await assert.rejects(import(pathToFileURL(file)), ReferenceError);
}

writeFileSync(source, "const seed = 7; export const result = seed;");
const kept = path.join(root, "const", "entry.mjs");
const before = readFileSync(kept);
writeFileSync(spec, JSON.stringify({ ...placement, modules: { "part.mjs": ["#0"], "entry.mjs": ["#0", "#1"] } }));
assert.equal(run("const", { allowExistingOut: true }).status, "refused");
assert.deepEqual(readFileSync(kept), before);
