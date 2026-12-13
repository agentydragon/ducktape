import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

// Split the provider so Operations must check the retained entry before publishing.
function check(name, body, accepted = false) {
  const root = path.join(process.env.TEST_TMPDIR, name);
  mkdirSync(root);
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(path.join(root, "helper.mjs"), "export let count = 1; export const record = { count: 0 };");
  writeFileSync(entry, 'import { count as seed, record } from "./helper.mjs";\n' + body);
  writeFileSync(log, JSON.stringify([{ source: "helper.mjs", target: "count.mjs", units: [0] }]));
  // A top-level seed++ throws at startup. Check publication without requiring normal startup.
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, log, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, accepted ? 0 : 1, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, accepted ? "accepted" : "rejected");
  if (!accepted) assert.equal(verdict.reason, "entry.mjs: assignment to imported binding seed", name);
  assert.equal(existsSync(out), accepted);
  return path.join(out, "entry.mjs");
}

for (const [name, body] of [
  ["update", "seed++;"],
  ["closure", "export const update = () => { seed += 2; };"],
  ["destructuring", "export const update = () => { ({ seed } = { seed: 2 }); };"],
  ["loop-target", "for (seed of [2]) {}"],
]) {
  check(name, body);
}

const entry = check(
  "shadow-and-property",
  "const update = (seed) => ++seed; record.count++; export const value = seed + update(2) + record.count;",
  true
);
assert.equal((await import(pathToFileURL(entry))).value, 5);

// Both bindings start with the same value. Retargeting the export changes
// which live cell a consumer observes after advance().
const source =
  "let current = 3; const spare = 3; export { current as value }; export function advance() { current++; }";
for (const [name, emitted, nextValue] of [
  ["correct-cell", "\n" + source, 4],
  ["wrong-cell", source.replace("current as value", "spare as value"), 3],
]) {
  const file = path.join(process.env.TEST_TMPDIR, name + ".mjs");
  writeFileSync(file, emitted);
  const namespace = await import(pathToFileURL(file));
  assert.deepEqual(Object.keys(namespace), ["advance", "value"]);
  assert.equal(namespace.value, 3);
  namespace.advance();
  assert.equal(namespace.value, nextValue);

  const result = spawnSync(process.env.BINDING_READBACK, [source, file], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, name === "correct-cell" ? 0 : 1, result.stderr);
  if (name === "wrong-cell") assert.match(result.stderr, /module syntax differs at statement 2/);
}
