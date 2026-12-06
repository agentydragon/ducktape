import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const array = [10, 20, 30];
delete array[1];
const receiver = {};
const mapped = array.map(function () {
  return this;
}, receiver);
const filtered = array.filter((_, i) => i);
const reduced = array.reduce((acc, item) => acc + item, 2);
const visited = array.forEach((_, i) => i);
const native = [
  mapped.length === 3,
  !(1 in mapped),
  mapped[2] === receiver,
  filtered.length === 1,
  filtered[0] === 30,
  reduced === 42,
  visited === undefined,
];
const model = execFileSync(process.env.ARRAY_CALLBACKS_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, native.map(String));
