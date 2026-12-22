import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const root = process.env.TEST_TMPDIR;
execFileSync(process.env.SHARED_RUNNER, [root], { stdio: "inherit" });
const load = (file) => import(pathToFileURL(path.join(root, file)).href);

// Spell the unsplit control independently. The capture changes, the parameter and comment stay put.
const before =
  "function read(reason) { /* seed 🌱 A */ if (reason) throw new TypeError(reason); return seed + (function(seed){return seed;})(1); }";
const after =
  "function fetchValue(reason) { /* seed 🌱 A */ if (reason) throw new TypeError(reason); return initial + (function(seed){return seed;})(1); }";
for (const [file, match] of [
  ["respelled.mjs", before],
  ["throws.mjs", after],
]) {
  writeFileSync(
    path.join(root, file),
    `const initial = 7;
${after}
function describe(fn){return fn.toString();}
export {fetchValue as reader};
export function other(){return 8;}
export const text = describe(fetchValue);
export const label = fetchValue.name;
export const answer = fetchValue();
if (text === '${match}') fetchValue(label);`
  );
}

// V8 frame labels are a Node control only. The Lean result concerns the thrown value and heap.
async function checkError(file, name) {
  await assert.rejects(load(file), (error) => {
    assert.ok(error instanceof TypeError);
    assert.equal(error.message, name);
    assert.ok(error.stack.split("\n")[1].trimStart().startsWith(`at ${name} (`), error.stack);
    return true;
  });
}

await checkError("entry.mjs", "read");
for (const file of ["respelled.mjs", "split/entry.mjs"]) {
  const { reader, other, text, label, answer } = await load(file);
  assert.equal(text, after);
  assert.equal(Function.prototype.toString.call(reader), text);
  assert.equal(label, "fetchValue");
  assert.equal(reader.name, label);
  assert.equal(answer, 8);
  assert.equal(other(), answer);
  assert.notEqual(other, reader);
}
for (const file of ["throws.mjs", "raises/entry.mjs"]) {
  await checkError(file, "fetchValue");
}
assert.equal(existsSync(path.join(root, "stale")), false);
