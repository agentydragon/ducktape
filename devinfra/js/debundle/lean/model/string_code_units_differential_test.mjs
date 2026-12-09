import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const text = "a😀z";
const results = [
  ...[
    [],
    [1, 2],
    [2, 3],
    [-1.5],
    [-Infinity, Infinity],
    [Infinity],
    [3, 1],
    [NaN, undefined],
    ["0x1", true],
    [null, "2.9", 0],
  ].map((args) => text.slice(...args)),
  ...[
    [],
    [1, 2],
    [2, 3],
    [3, 1],
    [-2, 2.9],
    [Infinity, -Infinity],
    [2, undefined],
    [2, NaN],
    ["0x2", true],
    [1, null, 3],
  ].map((args) => text.substring(...args)),
  ...[[], [0xd83d, 0xde00], [0xdfff], [-1, 65537.9], [NaN, Infinity, -Infinity], ["0x41", true, null, undefined]].map(
    (args) => String.fromCharCode(...args)
  ),
];
const output = execFileSync(process.env.STRING_CODE_UNITS, { encoding: "utf8" });
const expected = results.map((s) => Array.from({ length: s.length }, (_, index) => s.charCodeAt(index)));
assert.deepEqual(
  output
    .trimEnd()
    .split("\n")
    .map((line) => JSON.parse(line)),
  expected
);
