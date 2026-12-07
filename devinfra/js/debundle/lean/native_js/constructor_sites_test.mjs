import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const file = path.join(process.env.TEST_TMPDIR, "frames.mjs");
const inspect = () =>
  JSON.parse(execFileSync(process.env.NATIVE_JS, ["constructor-sites", file], { encoding: "utf8" }));
const source =
  "// new Error()\r\n" +
  'const noise = "new Error() 🚲", first = () => new Error().stack, second = () => new Error().stack;\u2028' +
  "function nested() { return new (new Factory())(); }\r" +
  "function target() { return new.target; }\u2029" +
  "export { first, second };";
writeFileSync(file, source);
const sites = inspect();
assert.deepEqual(
  sites.map(({ unit, occurrence }) => [unit, occurrence]),
  [
    [1, 0],
    [2, 0],
    [3, 0],
    [3, 1],
  ]
);
assert.deepEqual(
  sites.map(({ offset }) => source.slice(offset, offset + 3)),
  Array(4).fill("new")
);
assert.deepEqual(
  sites.slice(2).map(({ line, column }) => [line, column]),
  [
    [3, 28],
    [3, 33],
  ]
);

// A fresh realm is unnecessary: the file exports two ordinary V8 stack
// captures. Their actual first frames distinguish the sites on one line.
const { first, second } = await import(pathToFileURL(file).href);
for (const [i, getStack] of [first, second].entries()) {
  const frame = getStack().split("\n")[1];
  const { line, column } = sites[i];
  assert.ok(frame.includes(pathToFileURL(file).href + ":" + line + ":" + column), frame);
}

// A property or string containing the keyword is not a capture.
writeFileSync(file, 'const obj = {new: "new Error()"}; obj.new;');
assert.deepEqual(inspect(), []);
