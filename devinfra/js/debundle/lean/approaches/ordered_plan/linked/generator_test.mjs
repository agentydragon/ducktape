import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

// The first resume can observe the state of a hoisted declaration before initialization.
for (const [name, source, expected] of [
  ["declaration", "function* run() { yield 1; } export const before = run().next().value;", 1],
  ["method", "const box = { *run() { yield 2; } }; export const before = box.run().next().value;", 2],
  ["async", "async function* run() { yield 3; } export const before = (await run().next()).value;", 3],
  [
    "before-initialization",
    "function* read() { yield later; } const before = read().next().value; var later = 7; export { before };",
    undefined,
  ],
]) {
  const file = path.join(process.env.TEST_TMPDIR, name + ".mjs");
  writeFileSync(file, source);
  assert.equal((await import(pathToFileURL(file))).before, expected);
}
