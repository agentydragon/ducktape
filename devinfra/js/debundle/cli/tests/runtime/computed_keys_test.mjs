import assert from "node:assert/strict";
import { copyFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import {
  movedReadingEntry,
  movedLeaf,
  certifyMove,
  refuseMove,
  stageMove,
  strictRefusal,
  standardBuiltins,
} from "../../check_move.mjs";

const earlyLeaf = { target: "early.mjs", importOrder: [], imports: { "entry.mjs": ["early.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "computed_keys");

test("move computed primitive keys across a disjoint observable write", () => {
  // The var initializer writes the linked cell from undefined to "sizes".
  // Unit 3 must cross that write to join the two key suppliers.
  const source = `var small = "s";
    const large = "l";
    var observed = "sizes";
    var sizes = { [small]: 100, [large]: 1e3, [2 * 3]: "six", [null]: true };
    export { sizes, observed };`;
  const { entry, operation, out } = stageMove(source, [0, 1, 3], earlyLeaf);
  certifyMove(entry, operation, out);
  const sizes = { 6: "six", s: 100, l: 1000, null: true };
  assert.deepEqual(observeModule(path.join(out, "early.mjs")), { output: "", exports: { sizes } });
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), { output: "", exports: { sizes, observed: "sizes" } });
    const consumer = path.join(path.dirname(file), "consumer.mjs");
    copyFileSync(path.join(fixture, "consumer.mjs"), consumer);
    assert.deepEqual(observeModule(consumer), {
      output: '{"6":"six","s":100,"l":1000,"null":true} 6,s,l,null\n',
      exports: {},
    });
  }
});

test("refuse moving computed keys ahead of a write to the key", () => {
  const source = `var small = "s"; const large = "l"; small = "changed";
    var sizes = { [small]: 100, [large]: 1e3, [2 * 3]: "six", [null]: true };
    export { sizes };`;
  const { entry, operation, out } = stageMove(source, [0, 1, 3], earlyLeaf);
  assert.deepEqual(observeModule(entry), {
    output: "",
    exports: { sizes: { 6: "six", changed: 100, l: 1000, null: true } },
  });
  strictRefusal([entry, operation, out]);
});

test("refuse a computed key that reads a binding before its initialization", () => {
  // The worker runs first and reads `key` before the entry declares it.
  const source =
    '!(function () { globalThis.seen = "prologue"; })(); const key = "k"; const table = { [key]: 1 }; export { table, key };';
  const verdict = refuseMove(source, [2], movedReadingEntry);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

for (const kind of ["const", "var"]) {
  test(`refuse a computed key whose ${kind} binding holds an object with toString`, () => {
    const source = `${kind} key = { toString() { return "k"; } }; report(0); const table = { [key]: 1 }; export { table };`;
    const verdict = refuseMove(source, [0, 2], movedLeaf);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  });
}

test("move functions named by computed keys with the constants their keys read", () => {
  const source = `const key = "k"; const step = 2;
    const table = {
      [key]: (x) => x + step,
      [key + 1]: function () { return new.target === undefined; },
      [key + 2]: async () => step,
      [Symbol.iterator]: function* () { yield step; },
    };
    export const names = [table.k.name, table.k1.name, table.k2.name, table[Symbol.iterator].name];
    export const results = [table.k(1), table.k1(), typeof table.k1.prototype, typeof table.k.prototype];`;
  const { entry, operation, out } = stageMove(source, [0, 1, 2], movedLeaf);
  certifyMove(entry, operation, out, standardBuiltins);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file), {
      output: "",
      exports: { names: ["k", "k1", "k2", "[Symbol.iterator]"], results: [3, true, "object", "undefined"] },
    });
  }
});

test("an arrow under a computed key keeps the `this` and `super` around it", () => {
  // The object literal is not the arrow's home object, so the model leaves the method's body unread.
  const source = `const key = "k";
    class Base { label() { return "base " + this.id; } }
    class Item extends Base {
      id = 7;
      bare() { return { [key]: () => this.id }; }
      label() { return { [key]: () => super.label() }; }
    }
    export { Item };`;
  const { entry, operation, out } = stageMove(source, [0, 1, 2], movedLeaf);
  certifyMove(entry, operation, out);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const consumer = path.join(path.dirname(file), "consumer.mjs");
    writeFileSync(
      consumer,
      'import { Item } from "./entry.mjs"; const i = new Item(); export const seen = [i.bare().k(), i.label().k()];'
    );
    assert.deepEqual(observeModule(consumer), { output: "", exports: { seen: [7, "base 7"] } });
  }
});

test("refuse moving a function named by a computed key ahead of a write to the key", () => {
  const source = `let key = "k"; key = "changed"; const table = { [key]: () => 1 }; export { table };`;
  const { entry, operation, out } = stageMove(source, [0, 2], earlyLeaf);
  strictRefusal([entry, operation, out]);
});
