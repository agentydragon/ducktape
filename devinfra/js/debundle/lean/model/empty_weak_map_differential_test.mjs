import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    const fromArray = new WeakMap([]);
    const noArgument = new WeakMap();
    const nullArgument = new WeakMap(null);
    const undefArgument = new WeakMap(undefined);
    const prototype = Object.getPrototypeOf(noArgument);
    [fromArray !== noArgument, Object.getPrototypeOf(fromArray) === prototype,
      Object.getPrototypeOf(nullArgument) === prototype, Object.getPrototypeOf(undefArgument) === prototype,
      prototype.constructor === WeakMap];
  `)
).map(String);
const model = execFileSync(process.env.EMPTY_WEAK_MAP_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
assert(node.every((result) => result === "true"));
