import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const native = Array.from(
  vm.runInNewContext(`
    const nested = [2, 3];
    const receiver = [1, nested];
    const sparse = [7, 8];
    delete sparse[0];
    const inheritedPrototype = {0: "inherited"};
    const spreadable = Object.assign(Object.create(inheritedPrototype), {
      length: 2,
      1: "object",
      [Symbol.isConcatSpreadable]: true,
    });
    const plain = {kind: "plain"};
    const notSpreadable = [9];
    notSpreadable[Symbol.isConcatSpreadable] = false;
    const result = receiver.concat(sparse, spreadable, plain, notSpreadable);

    const receiverWithHook = [4];
    receiverWithHook[Symbol.isConcatSpreadable] = false;
    const receiverResult = receiverWithHook.concat("tail");

    const throwing = {};
    const marker = {};
    Object.defineProperty(throwing, Symbol.isConcatSpreadable, {
      get() { throw marker; },
    });
    let getterThrew = false;
    try {
      [].concat(throwing);
    } catch (error) {
      getterThrew = error === marker;
    }

    const originalIsArray = Array.isArray;
    Array.isArray = () => false;
    const withReplacedIsArray = [1].concat([2]);
    Array.isArray = originalIsArray;

    const generic = {length: 1, 0: "first"};
    const genericResult = Array.prototype.concat.call(generic, "tail");
    class SpeciesArray extends Array {}
    const customSpecies = [3];
    customSpecies.constructor = {[Symbol.species]: SpeciesArray};
    const speciesResult = customSpecies.concat([4]);
    const fractional = {
      length: 1.5,
      0: "first",
      1: "second",
      [Symbol.isConcatSpreadable]: true,
    };
    const fractionalResult = [].concat(fractional);

    [
      result.length === 8,
      result[0] === 1,
      result[1] === nested,
      !Object.hasOwn(result, "2"),
      result[3] === 8,
      Object.hasOwn(result, "4"),
      result[4] === "inherited",
      result[5] === "object",
      result[6] === plain,
      result[7] === notSpreadable,
      receiverResult.length === 2,
      receiverResult[0] === receiverWithHook,
      receiverResult[1] === "tail",
      getterThrew,
      withReplacedIsArray.length === 2 && withReplacedIsArray[1] === 2,
      genericResult.length === 2 && genericResult[0] === generic && genericResult[1] === "tail",
      speciesResult instanceof SpeciesArray && speciesResult.length === 2 && speciesResult[1] === 4,
      fractionalResult.length === 1 && fractionalResult[0] === "first",
    ];
  `)
).map(String);

const model = execFileSync(process.env.ARRAY_CONCAT_TEST, { encoding: "utf8" }).trimEnd().split("\n");

assert.deepEqual(model, native);
assert(native.every((result) => result === "true"));
