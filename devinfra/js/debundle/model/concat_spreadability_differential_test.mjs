import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    const spreadable = value => {
      const result = [].concat(value);
      return result.length !== 1 || !Object.is(result[0], value);
    };
    const inheritedPrototype = Object.create(null);
    let inheritedGetterCalls = 0;
    Object.defineProperty(inheritedPrototype, Symbol.isConcatSpreadable, {
      get() { inheritedGetterCalls++; return 1; }
    });
    const inherited = Object.create(inheritedPrototype);
    const throwingPrototype = Object.create(null);
    Object.defineProperty(throwingPrototype, Symbol.isConcatSpreadable, {
      get() { throw "concat hook"; }
    });
    const throwing = Object.create(throwingPrototype);
    let getterThrew = false;
    try { [].concat(throwing); } catch (error) { getterThrew = error === "concat hook"; }
    const overriddenArray = ["array element"];
    overriddenArray[Symbol.isConcatSpreadable] = false;
    [spreadable(["array element"]), !spreadable({}),
      spreadable(inherited) && inheritedGetterCalls === 1, getterThrew,
      !spreadable(overriddenArray), !spreadable(42),
      typeof Symbol.isConcatSpreadable === "symbol"];
  `)
).map(String);
const model = execFileSync(process.env.CONCAT_SPREADABILITY_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
assert(node.every((result) => result === "true"));
