import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    const nested = [1, , 3];
    const result = [0, nested, 4].flat();
    const child = [7];
    const zeroDepth = [child].flat(0);
    const depthTwo = [[[9]]].flat(2);
    [result.length === 4 && result[0] === 0 && result[1] === 1 &&
      result[2] === 3 && result[3] === 4,
      [0, 1, 2, 3].every(index => index in result),
      zeroDepth.length === 1 && zeroDepth[0] === child,
      depthTwo.length === 1 && depthTwo[0] === 9];
  `)
).map(String);

const model = execFileSync(process.env.ARRAY_FLAT_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model.slice(0, node.length), node);
assert.deepEqual(model.slice(node.length), ["true"]);
assert(node.every((result) => result === "true"));
