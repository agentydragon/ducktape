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

test("promised reads of the prototypes themselves still exchange", () => {
  const { args } = stageExchange(["const first = Object.prototype;", "const second = Array.prototype;"]);
  certifyEquivalence([...ecmascript, ...args]);
});

test("own properties of the program's objects still exchange without a promise", () => {
  const { args } = stageExchange(["const held = { a: 1, b: 2 };", "const first = held.a;", "const second = held.b;"]);
  certifyEquivalence(args);
});
