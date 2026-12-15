import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const node = (() => {
  const iterator = [37].values();
  const prototype = Object.getPrototypeOf(iterator);
  const saved = prototype.next;
  const replacement = function () {
    return 99;
  };
  prototype.next = replacement;
  const savedResult = saved.call(iterator);
  const current = prototype.next;
  const replacedResult = current.call(iterator);
  prototype.next = saved;
  const restored = prototype.next;
  return [
    saved !== replacement,
    savedResult.value === 37,
    savedResult.done === false,
    current === replacement,
    replacedResult === 99,
    restored === saved,
  ];
})().map(String);
const model = execFileSync(process.env.ARRAY_ITERATOR_TEST, { encoding: "utf8" }).trimEnd().split("\n");

assert.deepEqual(model, node);
assert(node.every((result) => result === "true"));
