import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const native = Array.from(
  vm.runInNewContext(`
    const ordinary = [10];
    const ordinaryResult = ordinary.push(20, 30);
    const noArguments = ["first", "last"];
    const noArgumentsResult = noArguments.push();
    const ordinaryFacts = [
      ordinaryResult === 3,
      ordinary.length === 3,
      ordinary[1] === 20,
      ordinary[2] === 30,
      noArgumentsResult === 2,
      noArguments.length === 2,
      noArguments[1] === "last",
    ];

    const generic = { length: 0 };
    const genericResult = Array.prototype.push.call(generic, "value");
    const frozen = [];
    Object.defineProperty(frozen, "length", { writable: false });
    let frozenThrows;
    try {
      Array.prototype.push.call(frozen);
      frozenThrows = false;
    } catch (error) {
      frozenThrows = error instanceof TypeError;
    }

    let setterCalls = 0;
    Object.defineProperty(Array.prototype, "0", {
      set(value) { setterCalls += 1; },
      configurable: true,
    });
    const inheritedSetter = new Array();
    const inheritedSetterResult = Array.prototype.push.call(inheritedSetter, 7);
    const inheritedSetterFacts = [
      setterCalls === 1,
      inheritedSetterResult === 1,
      inheritedSetter.length === 1 && !Object.hasOwn(inheritedSetter, "0"),
    ];
    delete Array.prototype[0];

    [...ordinaryFacts, genericResult === 1, generic.length === 1, generic[0] === "value",
      frozenThrows, ...inheritedSetterFacts];
  `)
).map(String);

const model = execFileSync(process.env.ARRAY_PUSH_TEST, { encoding: "utf8" }).trimEnd().split("\n");

assert.deepEqual(model, [...native.slice(0, 7), "true", "true", "true"]);
assert.deepEqual(native.slice(7), Array(7).fill("true"));
