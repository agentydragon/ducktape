import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { dump } from "./parser.mjs";

// Exercise the artifact gate used by staging and --check-output. The
// expected ESTree agrees exactly with the file, including the assignments.
function check(name, body) {
  const root = path.join(process.env.TEST_TMPDIR, name);
  const out = path.join(root, "out");
  mkdirSync(out, { recursive: true });
  const modules = {
    "helper.mjs": "export let count = 1; export const record = { count: 0 };",
    "entry.mjs": 'import { count as seed, record } from "./helper.mjs";\n' + body,
  };
  const parts = Object.entries(modules).map(([file, source]) => {
    writeFileSync(path.join(out, file), source);
    return { programs: { [file]: dump(source) }, source };
  });
  const manifest = path.join(root, "manifest.json");
  const checked = path.join(root, "checked.json");
  writeFileSync(manifest, JSON.stringify({ parts }));
  const result = spawnSync(process.env.MODULE_IO, ["--check-output", manifest, out, checked], { encoding: "utf8" });
  assert.ifError(result.error);
  return { result, checked, entry: path.join(out, "entry.mjs") };
}

for (const [name, body] of [
  ["update", "seed++;"],
  ["closure", "export const update = () => { seed += 2; };"],
  ["destructuring", "export const update = () => { ({ seed } = { seed: 2 }); };"],
  ["loop-target", "for (seed of [2]) {}"],
]) {
  const { result, checked } = check(name, body);
  assert.equal(result.status, 1, result.stdout + result.stderr || name);
  assert.match(result.stderr, /assignment to imported binding seed/);
  assert(!existsSync(checked));
}

const { result, checked, entry } = check(
  "shadow-and-property",
  "const update = (seed) => ++seed; record.count++; export const value = seed + update(2) + record.count;"
);
assert.equal(result.status, 0, result.stdout + result.stderr);
assert(existsSync(checked));
assert.equal((await import(pathToFileURL(entry))).value, 5);
