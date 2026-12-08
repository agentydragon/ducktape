import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { dump } from "./parser.mjs";

function stage(name, modules) {
  const root = path.join(process.env.TEST_TMPDIR, name);
  const out = path.join(root, "out");
  mkdirSync(out, { recursive: true });
  const parts = Object.entries(modules).map(([file, source]) => {
    writeFileSync(path.join(out, file), source);
    return { programs: { [file]: dump(source) }, source };
  });
  const manifest = path.join(root, "manifest.json");
  const checked = path.join(root, "checked.json");
  const entry = path.join(out, "entry.mjs");
  writeFileSync(manifest, JSON.stringify({ parts }));
  return {
    entry,
    checked,
    readback: () => spawnSync(process.env.MODULE_IO, ["--check-output", manifest, out, checked], { encoding: "utf8" }),
  };
}

// The expected ESTree agrees exactly with the file, including the assignments.
function check(name, body) {
  const { entry, checked, readback } = stage(name, {
    "helper.mjs": "export let count = 1; export const record = { count: 0 };",
    "entry.mjs": 'import { count as seed, record } from "./helper.mjs";\n' + body,
  });
  const result = readback();
  assert.ifError(result.error);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  const { files } = JSON.parse(readFileSync(checked, "utf8"));
  return { writtenImports: files["entry.mjs"].writtenImports, entry };
}

for (const [name, body] of [
  ["update", "seed++;"],
  ["closure", "export const update = () => { seed += 2; };"],
  ["destructuring", "export const update = () => { ({ seed } = { seed: 2 }); };"],
  ["loop-target", "for (seed of [2]) {}"],
]) {
  assert.deepEqual(check(name, body).writtenImports, ["seed"], name);
}

const { writtenImports, entry } = check(
  "shadow-and-property",
  "const update = (seed) => ++seed; record.count++; export const value = seed + update(2) + record.count;"
);
assert.deepEqual(writtenImports, []);
assert.equal((await import(pathToFileURL(entry))).value, 5);

// Both bindings start with the same value. Retargeting the export changes
// which live cell a consumer observes after advance().
const source =
  "let current = 3; const spare = 3; export { current as value }; export function advance() { current++; }";
const correct = stage("correct-cell", { "entry.mjs": source });
const pass = correct.readback();
assert.equal(pass.status, 0, pass.stdout + pass.stderr);
const altered = stage("wrong-cell", { "entry.mjs": source });
writeFileSync(altered.entry, source.replace("current as value", "spare as value"));
for (const [file, nextValue] of [
  [correct.entry, 4],
  [altered.entry, 3],
]) {
  const namespace = await import(pathToFileURL(file));
  assert.deepEqual(Object.keys(namespace), ["advance", "value"]);
  assert.equal(namespace.value, 3);
  namespace.advance();
  assert.equal(namespace.value, nextValue);
}
const refusal = altered.readback();
assert.equal(refusal.status, 1, refusal.stdout + refusal.stderr);
assert.match(refusal.stderr, /output module entry\.mjs differs from its generated ESTree/);
