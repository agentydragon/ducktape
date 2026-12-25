import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const text = "a😀z";
const codePointArgs = [
  [],
  [1],
  [2],
  [3],
  [4],
  [-1],
  [-0.5],
  [1.9],
  [NaN],
  [Infinity],
  [-Infinity],
  ["0x2"],
  ["bad"],
  [null],
  [true],
];
const isolated = String.fromCharCode(0xd83d, 65, 0xdc00);
const codePoints = [
  ...codePointArgs.map((args) => text.codePointAt(...args) ?? null),
  ...[[], [1], [2], [3]].map((args) => isolated.codePointAt(...args) ?? null),
];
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
const expected = [
  ...codePoints,
  ...results.map((s) => Array.from({ length: s.length }, (_, index) => s.charCodeAt(index))),
];
const positions = [
  [],
  [undefined],
  [-Infinity],
  [-1.5],
  [NaN],
  [0],
  [1.9],
  [2],
  [3],
  [4],
  [9],
  [Infinity],
  ["2.7"],
  [true],
  [null],
];
for (const source of [text, isolated]) {
  for (const position of positions) {
    const result = source.charAt(...position);
    expected.push(result.length ? [result.charCodeAt(0)] : []);
  }
}
for (const method of ["startsWith", "endsWith", "includes", "indexOf"]) {
  for (const query of ["", "a", "😀", "z", "a😀z", "a😀zz", "\ud83d", "\ude00"]) {
    for (const position of positions) expected.push(text[method](query, ...position));
  }
}
assert.deepEqual(
  output
    .trimEnd()
    .split("\n")
    .map((line) => JSON.parse(line)),
  expected
);
