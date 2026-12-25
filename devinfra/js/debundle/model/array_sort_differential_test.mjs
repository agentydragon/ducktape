import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const input = [{ rank: "\uE000" }, { rank: "\u{10000}" }, { rank: "a" }];
const compare = (left, right) => (left.rank > right.rank ? 1 : -1);
const native = [...input].sort(compare);
const order = native.map((value) => input.indexOf(value));
const model = execFileSync(process.env.ARRAY_SORT_TEST, {
  input: order.join(","),
  encoding: "utf8",
})
  .trimEnd()
  .split("\n");

assert.equal(model[0], "true", "Array.sort returns its original receiver");
assert.deepEqual(
  model.slice(1),
  native.map(({ rank }) => rank)
);
assert.deepEqual(
  native.map(({ rank }) => rank),
  ["a", "\u{10000}", "\uE000"]
);
