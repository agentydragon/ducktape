import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import vm from "node:vm";

const node = Array.from(
  vm.runInNewContext(`
    const last = ["z", "last"];
    const pairs = [["z", "KeyZ"], ["y", "KeyY"], last, [NaN, null], [-0, "zero"]];
    const shortcut = new Map(pairs);
    last[1] = "changed";
    const empty = new Map();
    const prototype = Object.getPrototypeOf(empty);
    const lookalike = Object.create(prototype);
    let badGetReceiver = false;
    let badSetReceiver = false;
    let badHasReceiver = false;
    try { lookalike.get("z"); } catch (error) { badGetReceiver = error instanceof TypeError; }
    try { lookalike.set("z", "value"); } catch (error) { badSetReceiver = error instanceof TypeError; }
    try { lookalike.has("z"); } catch (error) { badHasReceiver = error instanceof TypeError; }
    const mutation = new Map();
    const firstSet = mutation.set("a", 1);
    const nan = mutation.set(NaN, "first NaN");
    const duplicateNan = mutation.set(Number.NaN, "last NaN");
    const zero = mutation.set(-0, "first zero");
    const duplicateZero = mutation.set(0, "last zero");
    const undefinedKey = new Map([[undefined, undefined]]);
    const mutationKeys = [...mutation.keys()];
    const original = [1];
    const pair = ["object", original];
    const objectMap = new Map([pair]);
    pair[1] = null;
    const initialIdentity = objectMap.get("object") === original;
    const replacement = [2];
    const updated = objectMap.set("object", replacement);
    const retrieved = objectMap.get("object");
    replacement[0] = 3;
    const pairTrap = () => { throw new Error("Map read pair length or iterator"); };
    const genericPair = { 0: "generic", 1: "pair", get length() { return pairTrap(); },
      get [Symbol.iterator]() { return pairTrap(); } };
    const genericPairMap = new Map([genericPair]);
    const shortPairMap = new Map([["short"]]);
    const rerouted = new Map();
    rerouted.set("entry", 42);
    rerouted.get = rerouted.has;
    [shortcut !== empty, Object.getPrototypeOf(shortcut) === prototype, prototype.constructor === Map,
      shortcut.get("z") === "last", shortcut.get("y") === "KeyY", shortcut.get("x") === undefined,
      shortcut.get(NaN) === null, shortcut.get(0) === "zero", empty.get("z") === undefined,
      badGetReceiver, badSetReceiver, firstSet === mutation, nan === mutation, duplicateNan === mutation,
      zero === mutation, duplicateZero === mutation, mutation.get(NaN) === "last NaN",
      mutation.get(-0) === "last zero", mutation.get(0) === "last zero", mutation.size === 3,
      mutationKeys.length === 3 && mutationKeys[0] === "a" && Number.isNaN(mutationKeys[1]) &&
        Object.is(mutationKeys[2], 0),
      initialIdentity, updated === objectMap, retrieved === replacement, retrieved[0] === 3,
      shortcut.has("z"), !shortcut.has("x"), shortcut.has(NaN), shortcut.has(0),
      undefinedKey.has(), !empty.has(), badHasReceiver,
      genericPairMap.get("generic") === "pair", shortPairMap.has("short"),
      shortPairMap.get("short") === undefined, rerouted.get("entry") === true];
  `)
).map(String);
const model = execFileSync(process.env.PRIMITIVE_MAP_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, node);
assert(node.every((result) => result === "true"));
