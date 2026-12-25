// A page can change the realm's own objects before the program starts. A read
// of one is known only through a host promise that covers that exact read.
import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { certifyEquivalence, movedLeaf, stageMove } from "../../check_move.mjs";

const ecmascript = ["--host-promise", "ecmascript"];

// Exchange the last two rows by moving everything else, and the last row, out
// of the entry.
function stageExchange(rows) {
  const last = rows.length - 1;
  const source = (order) => [...order, "export { first, second };"].join("\n");
  const units = rows.map((_, i) => i).filter((i) => i !== last - 1);
  const staged = stageMove(source(rows), units, movedLeaf);
  const swapped = path.join(path.dirname(staged.entry), "swapped.mjs");
  writeFileSync(swapped, source([...rows.slice(0, last - 1), rows[last], rows[last - 1]]));
  return { args: [staged.entry, staged.operation, staged.out], entry: staged.entry, swapped };
}

// Each patched getter returns how many patched reads ran before it.
function countReads(entry, owner, keys) {
  const preload = path.join(path.dirname(entry), "count.mjs");
  const define = (key) =>
    `Object.defineProperty(${owner}, "${key}", { configurable: true, get() { return reads++; }, set() {} });`;
  writeFileSync(preload, ["let reads = 0;", ...keys.map(define)].join("\n"));
  return preload;
}

function refusesExchange(rows, owner, keys, flags) {
  const { args, entry, swapped } = stageExchange(rows);
  const preload = countReads(entry, owner, keys);
  assert.deepEqual(observeModule(entry, preload).exports, { first: 0, second: 1 });
  assert.deepEqual(observeModule(swapped, preload).exports, { first: 1, second: 0 });
  const verdict = certifyEquivalence([...flags, ...args], 1);
  assert.equal(verdict.refusal?.operation, 1, verdict.reason);
}

for (const [owner, keys] of [
  ["Object.prototype", ["isPrototypeOf", "propertyIsEnumerable"]],
  ["Array.prototype", ["copyWithin", "fill"]],
  ["Function.prototype", ["name", "length"]],
  ["Map.prototype", ["get", "has"]],
  ["Set.prototype", ["add", "has"]],
]) {
  const [first, second] = keys;
  test(`own properties of ${owner} have no promise`, () =>
    refusesExchange(
      [`const first = ${owner}.${first};`, `const second = ${owner}.${second};`],
      owner,
      keys,
      ecmascript
    ));

  test(`own properties of ${owner} have no promise when a binding holds it`, () =>
    refusesExchange(
      [`const held = ${owner};`, `const first = held.${first};`, `const second = held.${second};`],
      owner,
      keys,
      ecmascript
    ));
}

// The value read can also choose a branch. In the changed realm the untaken
// one runs and reads a later binding.
for (const [name, owner, picked, change] of [
  ["a presence test", "Map.prototype", '"forEach" in held ? "a" : tag', "delete Map.prototype.forEach;"],
  [
    "Object.isExtensible",
    "Set.prototype",
    'Object.isExtensible(held) ? "a" : tag',
    "Object.preventExtensions(Set.prototype);",
  ],
  ["Object.isFrozen", "Set.prototype", 'Object.isFrozen(held) ? tag : "a"', "Object.freeze(Set.prototype);"],
  ["Object.isSealed", "Set.prototype", 'Object.isSealed(held) ? tag : "a"', "Object.seal(Set.prototype);"],
]) {
  test(`${name} on a realm object does not decide a branch`, () => {
    const held = `const held = ${owner};`;
    const pick = `const picked = ${picked};`;
    const tag = 'const tag = "y";';
    const source = (rows) => [...rows, "export { picked, tag };"].join("\n");
    const { entry, operation, out } = stageMove(source([held, pick, tag]), [2], movedLeaf);
    const swapped = path.join(path.dirname(entry), "swapped.mjs");
    const preload = path.join(path.dirname(entry), "change.mjs");
    writeFileSync(swapped, source([held, tag, pick]));
    writeFileSync(preload, change);
    assert.equal(observeModule(entry, preload).error, "ReferenceError");
    assert.deepEqual(observeModule(swapped, preload).exports, { picked: "y", tag: "y" });
    const verdict = certifyEquivalence([...ecmascript, entry, operation, out], 1);
    assert.equal(verdict.refusal?.operation, 1, verdict.reason);
  });
}

test("a computed key that a realm object holds is not known", () => {
  const rows = [
    "const held = Function.prototype;",
    "const first = { [held.name]: 1 };",
    "const second = { [held.name]: 2 };",
  ];
  const { args, entry, swapped } = stageExchange(rows);
  const preload = path.join(path.dirname(entry), "names.mjs");
  writeFileSync(
    preload,
    'let reads = 0; Object.defineProperty(Function.prototype, "name", { get: () => `k${reads++}` });'
  );
  assert.deepEqual(observeModule(entry, preload).exports, { first: { k0: 1 }, second: { k1: 2 } });
  assert.deepEqual(observeModule(swapped, preload).exports, { first: { k1: 1 }, second: { k0: 2 } });
  const verdict = certifyEquivalence([...ecmascript, ...args], 1);
  assert.equal(verdict.refusal?.operation, 1, verdict.reason);
});

test("promised reads of the prototypes themselves still exchange", () => {
  const { args } = stageExchange(["const first = Object.prototype;", "const second = Array.prototype;"]);
  certifyEquivalence([...ecmascript, ...args]);
});

test("own properties of the program's objects still exchange without a promise", () => {
  const { args } = stageExchange(["const held = { a: 1, b: 2 };", "const first = held.a;", "const second = held.b;"]);
  certifyEquivalence(args);
});
